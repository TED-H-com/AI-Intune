package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type reportIndexView struct {
	Index       operator.ReportIndex
	HasNotifier bool
}

type machineTimelineView struct {
	Result        operator.MachineTimelineResult
	MachineHref   string
	ExportHref    string
	WindowOptions []timelineWindowOption
	Sources       []timelineSourceView
	Entries       []timelineEntryView
}

type timelineSourceView struct {
	Label, Evidence displayText
	Count           int
	Complete        bool
	NextStep        displayText
	NextHref        string
}

// timelineEntryView is one row in the page's language. Detail is nil when
// the row has none.
type timelineEntryView struct {
	At                      time.Time
	Source, Summary, Detail displayText
	Href                    string
}

type timelineWindowOption struct {
	Days     int
	Href     string
	Selected bool
}

// reports 是報告的落地頁：每一份報告算的是什麼、看得到多遠、能不能把列帶走。
func (s *Server) reports(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL != nil && (r.URL.ForceQuery || r.URL.RawQuery != "") {
		s.renderQueryRefusal(w, r, http.StatusBadRequest, localized("gaps.link_invalid"))
		return
	}
	now := time.Now().UTC()
	index, err := s.operator.ReportIndex(s.retentionPolicy, now)
	if err != nil {
		s.fail(w, r, "讀取報告清單失敗", err)
		return
	}
	s.render(w, r, "reports.html", page{
		TitleText: localized("reports.heading"), Nav: "reports", Now: now.Local().Format("2006-01-02 15:04"),
		Reports: &reportIndexView{Index: index, HasNotifier: s.dailyReportNotifier},
	})
}

// machineTimeline 是單機事件時間軸：名冊、健康判定、工作單與操作員動作排成一條。
func (s *Server) machineTimeline(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	result, ok := s.readMachineTimeline(w, r)
	if !ok {
		return
	}
	s.render(w, r, "machine_timeline.html", page{
		Title: result.DisplayName + " 事件時間軸", TitleText: localized("timeline.page", result.DisplayName), Nav: "machines-detail",
		Now:             time.Now().Local().Format("2006-01-02 15:04"),
		MachineTimeline: buildMachineTimelineView(result),
	})
}

// machineTimelineCSV exports the displayed events and a notice for each incomplete source.
func (s *Server) machineTimelineCSV(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	result, ok := s.readMachineTimeline(w, r)
	if !ok {
		return
	}
	s.writeReportCSV(w, r, operator.MachineTimelineCSV(result), "產生單機事件時間軸 CSV 失敗")
}

func (s *Server) readMachineTimeline(w http.ResponseWriter, r *http.Request) (operator.MachineTimelineResult, bool) {
	days, err := parseTimelineDays(r)
	if err != nil {
		s.reportQueryError(w, r, http.StatusBadRequest, localized("timeline.refusal.range"))
		return operator.MachineTimelineResult{}, false
	}
	result, err := s.operator.MachineTimeline(operator.MachineTimelineRequest{
		MachineID: r.PathValue("id"), Days: days,
	}, time.Now().UTC())
	if err != nil {
		if errors.Is(err, operator.ErrInvalidMachineTimeline) {
			s.reportQueryError(w, r, http.StatusBadRequest, localized("timeline.refusal.range"))
			return operator.MachineTimelineResult{}, false
		}
		s.reportReadError(w, r, http.StatusNotFound, "/machines", localized("action.refusal.machine_not_found"))
		return operator.MachineTimelineResult{}, false
	}
	return result, true
}

func parseTimelineDays(r *http.Request) (int, error) {
	if r == nil || r.URL == nil {
		return 0, errors.New("missing timeline URL")
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return 0, errors.New("invalid timeline query encoding")
	}
	for key := range values {
		if key != "days" && key != "section" {
			return 0, fmt.Errorf("unknown timeline query %q", key)
		}
	}
	raw, present := values["days"]
	if !present {
		return 0, nil
	}
	if len(raw) != 1 || raw[0] == "" {
		return 0, errors.New("days must appear once")
	}
	days, err := strconv.Atoi(raw[0])
	if err != nil || strconv.Itoa(days) != raw[0] || days < 1 {
		return 0, errors.New("days must be canonical")
	}
	return days, nil
}

// reportPeriods keeps a valid requested period alongside the sorted presets.
func reportPeriods(selected int, presets ...int) []int {
	if i, found := slices.BinarySearch(presets, selected); !found {
		return slices.Insert(presets, i, selected)
	}
	return presets
}

func buildMachineTimelineView(result operator.MachineTimelineResult) *machineTimelineView {
	view := &machineTimelineView{
		Result:      result,
		MachineHref: "/machines/" + result.MachineID,
		ExportHref:  timelineHref(operator.MachineTimelineExportPath(result.MachineID), result.Window.Days),
	}
	for _, days := range reportPeriods(result.Window.Days, 1, 7, operator.MaxMachineTimelineDays) {
		view.WindowOptions = append(view.WindowOptions, timelineWindowOption{
			Days:     days,
			Href:     timelineHref(operator.MachineTimelinePath(result.MachineID), days),
			Selected: days == result.Window.Days,
		})
	}
	for _, read := range result.Sources {
		source := timelineSourceView{
			Label:    codeSentence(timelineSourceLabelIDs, read.Source),
			Evidence: codeSentence(timelineSourceEvidenceIDs, read.Source),
			Count:    read.Count, Complete: read.Complete,
		}
		if !read.Complete {
			source.NextStep = timelineNextStep(read, result.Window.Days)
			source.NextHref = result.IncompleteSourceHref(read.Source)
		}
		view.Sources = append(view.Sources, source)
	}
	for _, entry := range result.Entries {
		view.Entries = append(view.Entries, timelineEntry(entry))
	}
	return view
}

var timelineSourceLabelIDs = map[operator.MachineTimelineSource]string{
	operator.MachineTimelineSourceRegistry: "timeline.source.registry",
	operator.MachineTimelineSourceState:    "timeline.source.state",
	operator.MachineTimelineSourceJob:      "timeline.source.job",
	operator.MachineTimelineSourceAction:   "timeline.source.action",
}

var timelineSourceEvidenceIDs = map[operator.MachineTimelineSource]string{
	operator.MachineTimelineSourceRegistry: "timeline.source.registry.evidence",
	operator.MachineTimelineSourceState:    "timeline.source.state.evidence",
	operator.MachineTimelineSourceJob:      "timeline.source.job.evidence",
	operator.MachineTimelineSourceAction:   "timeline.source.action.evidence",
}

var timelineSourceNextStepIDs = map[operator.MachineTimelineSource]string{
	operator.MachineTimelineSourceRegistry: "timeline.source.registry.next_step",
	operator.MachineTimelineSourceState:    "timeline.source.state.next_step",
	operator.MachineTimelineSourceJob:      "timeline.source.job.next_step",
	operator.MachineTimelineSourceAction:   "timeline.source.action.next_step",
}

func timelineNextStep(read operator.MachineTimelineSourceRead, days int) displayText {
	if days == 1 {
		switch read.Source {
		case operator.MachineTimelineSourceRegistry:
			return localized("timeline.source.registry.newest", read.Count)
		case operator.MachineTimelineSourceState:
			return localized("timeline.source.state.newest", read.Count)
		case operator.MachineTimelineSourceJob:
			return localized("timeline.source.job.newest", read.Count)
		}
	}
	return codeSentence(timelineSourceNextStepIDs, read.Source)
}

var timelineJobOutcomeIDs = map[deploy.JobState]string{
	deploy.Succeeded:          "timeline.entry.job.succeeded",
	deploy.Failed:             "timeline.entry.job.failed",
	deploy.Rejected:           "timeline.entry.job.rejected",
	deploy.LeaseExpired:       "timeline.entry.job.lease_expired",
	deploy.ManualIntervention: "timeline.entry.job.manual_intervention",
}

// timelineEntry words one row from the record it was read from, in the page's
// language; the operator's English summary and detail use the same words.
func timelineEntry(entry operator.MachineTimelineEntry) timelineEntryView {
	view := timelineEntryView{
		At: entry.At, Href: entry.Href,
		Source: codeSentence(timelineSourceLabelIDs, entry.Source),
	}
	var summary, detail localizedText
	switch {
	case entry.Kind == operator.MachineTimelineEnrolled:
		summary = localized("timeline.entry.enrolled")
	case entry.Kind == operator.MachineTimelineRetired:
		summary = localized("timeline.entry.retired")
	case entry.StateSpan != nil:
		summary = localized("timeline.entry.state_entered", localized(stateLabelID(entry.StateSpan.State)))
		if entry.Detail != "" {
			view.Detail = stateSpanReasonText(*entry.StateSpan)
		}
	case entry.Job != nil:
		summary = localized("timeline.entry.job_opened")
		if entry.Kind == operator.MachineTimelineJobFinished {
			summary = localized("timeline.entry.job.other", string(entry.Job.State))
			if id, ok := timelineJobOutcomeIDs[entry.Job.State]; ok {
				summary = localized(id)
			}
		}
		detail = localized("timeline.entry.job.resource", entry.Job.ResourceKind, entry.Job.ResourceID)
	case entry.Action != nil:
		view.Summary = auditActionText(entry.Action.Action)
		if entry.Action.Action == "" {
			view.Summary = localized("history.audit.action_unreadable")
		}
		view.Detail = localized("timeline.entry.action.detail",
			timelineActionOutcome(entry.Action.Outcome), auditWho(*entry.Action))
		if findingAction(entry.Action.Action) || entry.Action.Action == string(store.AuditIdentityAccept) {
			view.Detail = decisionTimelineDetail(*entry.Action, view.Detail)
		}
		return view
	default:
		view.Summary = verbatimText(entry.Kind)
		return view
	}
	view.Summary = summary
	if detail.ID != "" {
		view.Detail = detail
	}
	return view
}

func decisionTimelineDetail(event operator.AuditEvent, outcome displayText) displayText {
	parts := localizedList{outcome}
	finding := findingAction(event.Action)
	if event.Subject != "" {
		var subject displayText = verbatimText(event.Subject)
		if finding {
			subject = findingSubject(event.Subject)
		}
		parts = append(parts, subject)
	}
	if finding && event.Detail != nil {
		for _, field := range strings.Fields(*event.Detail) {
			if raw, ok := strings.CutPrefix(field, "until="); ok {
				if until, err := time.Parse(time.RFC3339, raw); err == nil {
					parts = append(parts, localized("timeline.finding_until", until.Local().Format("2006-01-02 15:04:05")))
				}
				break
			}
		}
	}
	if event.Reason != nil {
		parts = append(parts, verbatimText(*event.Reason))
	}
	if evidence := event.IdentityEvidence(); evidence != "" {
		parts = append(parts, identityEvidenceText(evidence))
	}
	return parts
}

// timelineActionOutcome is an audit row's outcome in the audit page's words.
func timelineActionOutcome(outcome *store.AuditOutcome) displayText {
	switch {
	case outcome == nil:
		return localized("timeline.entry.action.outcome_unknown")
	case *outcome == store.AuditOutcomeOK:
		return localized("history.audit.result.ok")
	case *outcome == store.AuditOutcomeFailed:
		return localized("history.audit.result.failed")
	default:
		return verbatimText(*outcome)
	}
}

func timelineHref(path string, days int) string {
	return path + "?days=" + strconv.Itoa(days)
}
