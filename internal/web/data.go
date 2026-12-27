package web

import (
	"errors"
	"net/http"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
	"github.com/TED-H-com/AI-Intune/internal/operator"
)

type dataDisclosureView struct {
	Disclosure operator.DataDisclosure
	Categories []dataCategoryRow
}

// dataCategoryRow is one data category with its sentences in the page's
// language.
type dataCategoryRow struct {
	Category operator.DataCategory
	Text     dataCategoryText
}

type machineDataView struct {
	Result      operator.MachineDataResult
	MachineHref string
	ExportHref  string
	Categories  []machineDataRow
	// Timed 是會被保留期清掉的類別，單獨列出來，因為只有這些類別的列會消失。
	Timed []machineDataRow
	// Kept 是剩下那些不按時間清的類別。
	//
	// ⚠ 這一份是分出來的，不是在版面上寫「其餘 N 類」再填總數。摘要卡講的是
	// 「其餘」，而總數不是其餘——那句話會在畫面上印出一個比事實大的數字。
	Kept []machineDataRow
	// FreeText 是含自由文字的類別，那是這一頁唯一真正敏感的部分。
	FreeText []machineDataRow
}

// machineDataRow is what the Hub holds for one category on one device, with
// the category's sentences in the page's language.
type machineDataRow struct {
	operator.MachineDataCategory
	Text dataCategoryText
}

// dataDisclosure 是租用戶層的揭露面：這個 Hub 對每一台機器留了什麼。
func (s *Server) dataDisclosure(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL != nil && (r.URL.ForceQuery || r.URL.RawQuery != "") {
		s.renderQueryRefusal(w, r, http.StatusBadRequest, localized("timeline.disclosure.refusal.query"))
		return
	}
	now := time.Now().UTC()
	disclosure, err := s.operator.DataDisclosure(s.retentionPolicy, now)
	if err != nil {
		s.fail(w, r, "讀取資料揭露面失敗", err)
		return
	}
	view := &dataDisclosureView{Disclosure: disclosure}
	for _, category := range disclosure.Categories {
		view.Categories = append(view.Categories, dataCategoryRow{Category: category, Text: dataCategoryTextOf(category)})
	}
	s.render(w, r, "data_disclosure.html", page{
		Title: "資料揭露", TitleText: localized("timeline.disclosure.page"), Nav: "tenant-data",
		Now: now.Local().Format("2006-01-02 15:04"), DataDisclosure: view,
	})
}

// machineData 是單機的揭露面：Hub 現在替這一台留著多少列、最舊的一列有多舊。
func (s *Server) machineData(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	result, ok := s.readMachineData(w, r)
	if !ok {
		return
	}
	s.render(w, r, "machine_data.html", page{
		Title: result.DisplayName + " 的資料", TitleText: localized("timeline.data.page", result.DisplayName), Nav: "machines-detail",
		Now:         time.Now().Local().Format("2006-01-02 15:04"),
		MachineData: buildMachineDataView(result),
	})
}

// machineDataCSV 匯出的就是畫面上那些列，一列不多一列不少。
func (s *Server) machineDataCSV(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	result, ok := s.readMachineData(w, r)
	if !ok {
		return
	}
	s.writeReportCSV(w, r, operator.MachineDataCSV(result), "產生單機資料揭露 CSV 失敗")
}

func (s *Server) readMachineData(w http.ResponseWriter, r *http.Request) (operator.MachineDataResult, bool) {
	if r.URL != nil && (r.URL.ForceQuery || r.URL.RawQuery != "") {
		s.reportQueryError(w, r, http.StatusBadRequest, localized("timeline.data.refusal.query"))
		return operator.MachineDataResult{}, false
	}
	result, err := s.operator.MachineData(r.PathValue("id"), s.retentionPolicy, time.Now().UTC())
	if err != nil {
		if errors.Is(err, operator.ErrInvalidDataDisclosure) {
			s.reportReadError(w, r, http.StatusBadRequest, "/machines", localized("timeline.data.refusal.invalid"))
			return operator.MachineDataResult{}, false
		}
		s.reportReadError(w, r, http.StatusNotFound, "/machines", localized("action.refusal.machine_not_found"))
		return operator.MachineDataResult{}, false
	}
	return result, true
}

func buildMachineDataView(result operator.MachineDataResult) *machineDataView {
	view := &machineDataView{
		Result:      result,
		MachineHref: "/machines/" + result.MachineID,
		ExportHref:  operator.MachineDataExportPath(result.MachineID),
	}
	for _, measured := range result.Categories {
		row := machineDataRow{MachineDataCategory: measured, Text: dataCategoryTextOf(measured.Category)}
		view.Categories = append(view.Categories, row)
		if measured.Category.Retention.Kind.PrunesByAge() {
			view.Timed = append(view.Timed, row)
		} else {
			view.Kept = append(view.Kept, row)
		}
		if measured.Category.FreeText != "" {
			view.FreeText = append(view.FreeText, row)
		}
	}
	return view
}

// dataCategoryText is a data category's sentences in the page's language. The
// English catalog text is the operator's own sentence, the one the export and
// the operator API carry.
type dataCategoryText struct {
	Title, Holds, Source, Retention, Retirement, FreeText, FreeTextSentence displayText
}

// dataCategoryIDs names each category's catalog text: its title, what it
// holds, its free text ("" when it has none) and, for a category that keeps
// only its latest rows of one kind, the sentence that says so.
var dataCategoryIDs = map[operator.DataCategoryKey]struct{ title, holds, freeText, ring string }{
	operator.DataCategoryRegistry:             {"timeline.category.registry", "timeline.category.registry.holds", "timeline.category.registry.free_text", ""},
	operator.DataCategoryIdentity:             {"timeline.category.identity", "timeline.category.identity.holds", "", ""},
	operator.DataCategoryCheckins:             {"timeline.category.checkins", "timeline.category.checkins.holds", "", ""},
	operator.DataCategoryObservations:         {"timeline.category.observations", "timeline.category.observations.holds", "timeline.category.observations.free_text", ""},
	operator.DataCategoryObservedLatest:       {"timeline.category.observed_latest", "timeline.category.observed_latest.holds", "timeline.category.observed_latest.free_text", ""},
	operator.DataCategoryTickets:              {"timeline.category.tickets", "timeline.category.tickets.holds", "timeline.category.tickets.free_text", ""},
	operator.DataCategoryCredentials:          {"timeline.category.credentials", "timeline.category.credentials.holds", "timeline.category.credentials.free_text", ""},
	operator.DataCategoryVerifications:        {"timeline.category.verifications", "timeline.category.verifications.holds", "timeline.category.verifications.free_text", ""},
	operator.DataCategoryErrorRecords:         {"timeline.category.error_records", "timeline.category.error_records.holds", "timeline.category.error_records.free_text", ""},
	operator.DataCategoryState:                {"timeline.category.state", "timeline.category.state.holds", "timeline.category.state.free_text", ""},
	operator.DataCategoryWorkload:             {"timeline.category.workload", "timeline.category.workload.holds", "", ""},
	operator.DataCategoryFindings:             {"timeline.category.findings", "timeline.category.findings.holds", "timeline.category.findings.free_text", ""},
	operator.DataCategoryCanary:               {"timeline.category.canary", "timeline.category.canary.holds", "timeline.category.canary.free_text", ""},
	operator.DataCategoryLoops:                {"timeline.category.loops", "timeline.category.loops.holds", "", ""},
	operator.DataCategoryJobs:                 {"timeline.category.jobs", "timeline.category.jobs.holds", "", ""},
	operator.DataCategoryDiskClean:            {"timeline.category.disk_clean", "timeline.category.disk_clean.holds", "timeline.category.disk_clean.free_text", ""},
	operator.DataCategoryAssignments:          {"timeline.category.assignments", "timeline.category.assignments.holds", "timeline.category.assignments.free_text", ""},
	operator.DataCategoryUsageRecords:         {"timeline.category.usage_records", "timeline.category.usage_records.holds", "", ""},
	operator.DataCategoryUsageRecommendations: {"timeline.category.usage_recommendations", "timeline.category.usage_recommendations.holds", "timeline.category.usage_recommendations.free_text", ""},
	operator.DataCategoryAudit:                {"timeline.category.audit", "timeline.category.audit.holds", "timeline.category.audit.free_text", "timeline.category.audit.ring"},
}

var dataSourceIDs = map[operator.DataSource]string{
	operator.DataSourceMachine:  "timeline.data.source.machine",
	operator.DataSourceHub:      "timeline.data.source.hub",
	operator.DataSourceOperator: "timeline.data.source.operator",
}

var dataRetirementIDs = map[operator.DataRetentionKind]string{
	operator.DataRetentionTimed:       "timeline.data.retirement.timed",
	operator.DataRetentionKept:        "timeline.data.retirement.kept",
	operator.DataRetentionUsagePolicy: "timeline.data.retirement.usage_policy",
	operator.DataRetentionDiskClean:   "timeline.data.retirement.disk_clean",
	operator.DataRetentionLoops:       "timeline.data.retirement.loops",
}

func dataCategoryTextOf(category operator.DataCategory) dataCategoryText {
	ids, known := dataCategoryIDs[category.Key]
	if !known {
		code := verbatimText(category.Key)
		return dataCategoryText{Title: code, Holds: code, Source: code, Retention: code, Retirement: code, FreeText: code, FreeTextSentence: code}
	}
	text := dataCategoryText{
		Title:            localized(ids.title),
		Holds:            localized(ids.holds),
		Source:           codeSentence(dataSourceIDs, category.Source),
		Retirement:       codeSentence(dataRetirementIDs, category.Retention.Kind),
		FreeTextSentence: localized("timeline.data.free_text.none"),
	}
	if category.Key == operator.DataCategoryErrorRecords {
		text.Holds = localized(ids.holds, errlog.MaxMachineRecordsPerHour)
	}
	if ids.freeText != "" {
		text.FreeText = localized(ids.freeText)
		text.FreeTextSentence = localized("timeline.data.free_text.some", localized(ids.freeText))
	}
	var retention localizedText
	switch category.Retention.Kind {
	case operator.DataRetentionTimed:
		switch category.Key {
		case operator.DataCategoryErrorRecords:
			retention = localized("timeline.data.retention.error_records", category.Retention.Days)
		case operator.DataCategoryFindings:
			retention = localized("timeline.data.retention.findings", category.Retention.Days)
		default:
			retention = localized("timeline.data.retention.timed", category.Retention.Days)
		}
	case operator.DataRetentionKept:
		retention = localized("timeline.data.retention.kept")
	case operator.DataRetentionDiskClean:
		retention = localized("timeline.data.retention.disk_clean", category.Retention.PeriodArgs()...)
	case operator.DataRetentionLoops:
		retention = localized("timeline.data.retention.loops", category.Retention.PeriodArgs()...)
	case operator.DataRetentionUsagePolicy:
		retention = localized("timeline.data.retention.usage_policy", category.Retention.PeriodArgs()...)
	default:
		text.Retention = verbatimText(category.Retention.Kind)
		return text
	}
	if category.Retention.RingRows > 0 && ids.ring != "" {
		retention = localized("timeline.data.retention.ring", retention, localized(ids.ring, category.Retention.RingRows))
	}
	text.Retention = retention
	return text
}

// codeSentence is the catalog text ids names for code, in the page's language,
// or code itself when the catalog does not know it. The operator's English
// sentence for a known code uses the same words.
func codeSentence[K ~string](ids map[K]string, code K) displayText {
	if id, ok := ids[code]; ok {
		return localized(id)
	}
	return verbatimText(code)
}
