package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type usageReportView struct {
	First, Last, Zone string
	ExportHref        string
	WindowOptions     []ticketWindowOption
	Rows              []usageFleetRow
}

type usageFleetRow struct {
	MachineID, DisplayName string
	store.UsageTotals
	Lights *store.UsageLights
}

type machineUsageView struct {
	Lights                   store.UsageLights
	BudgetDetail, RateDetail localizedText
	Receiver                 localizedText
	Claude, OpenClaw         localizedText
	ShowClaude, ShowOpenClaw bool
	Rows                     []store.UsageDay
	Partial                  bool
	ExportHref               string
}

var usageLightLabels = map[string]string{
	"off":             "usage.light.off",
	"within":          "usage.light.within",
	"over":            "usage.light.over",
	"not_enough_data": "usage.light.not_enough_data",
	"below":           "usage.light.below",
	"high":            "usage.light.high",
	"none":            "usage.light.none",
	"suspected":       "usage.light.suspected",
}

func (v navigationLocaleView) UsageLight(state string) (string, error) {
	return v.T(usageLightLabels[state])
}

func usageStateText(state string) localizedText {
	switch state {
	case store.UsageStateData:
		return localized("usage.state.data")
	case store.UsageStateNoData:
		return localized("usage.state.no_data")
	case store.UsageStateOff:
		return localized("usage.state.off")
	case store.UsageStateNotInstalled:
		return localized("usage.state.not_installed")
	case model.UsageReceiverListening:
		return localized("machine.usage.receiver.listening")
	case model.UsageReceiverUnavailable:
		return localized("machine.usage.receiver.unavailable")
	default:
		return localized("usage.state.not_reported")
	}
}

func machineUsage(m store.UsageMachine) *machineUsageView {
	v := &machineUsageView{
		Lights: m.Lights, Receiver: localized("usage.state.not_reported"),
		Claude: usageStateText(m.Claude.State), OpenClaw: usageStateText(m.OpenClaw.State),
		ShowClaude:   m.Claude.State != store.UsageStateOff,
		ShowOpenClaw: m.OpenClaw.State == store.UsageStateData || m.OpenClaw.State == store.UsageStateNoData,
		Partial:      m.Partial, ExportHref: "/reports/usage.csv?days=7&machine=" + url.QueryEscape(m.MachineID),
	}
	if b := m.Lights.Budget; b.Threshold != nil {
		v.BudgetDetail = localized("usage.light.budget_detail", b.TokensToday, *b.Threshold)
	}
	if r := m.Lights.Rate; r.State == "not_enough_data" {
		v.RateDetail = localized("usage.light.rate_data", r.DataMinutes)
	} else if r.Threshold != nil {
		v.RateDetail = localized("usage.light.rate_detail", r.Tokens15m)
	}
	if m.Receiver != nil {
		v.Receiver = usageStateText(m.Receiver.State)
	}
	if v.ShowClaude || v.ShowOpenClaw {
		// A blank day names the final period row.
		v.Rows = append(m.ByDay, store.UsageDay{Claude: m.Claude.Counts, OpenClaw: m.OpenClaw.Counts, TotalTokens: m.TotalTokens})
	}
	return v
}

func usageMachineNotFound(err error) bool {
	var rejection *store.OperatorRequestError
	return errors.As(err, &rejection) && rejection.Code == store.OperatorCodeMachineNotFound
}

func parseUsageQuery(r *http.Request, csv bool) (string, int, bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || r.URL.ForceQuery {
		return "", 0, false
	}
	var days int
	for key, values := range q {
		if len(values) != 1 || values[0] == "" || strings.TrimSpace(values[0]) != values[0] {
			return "", 0, false
		}
		switch {
		case key == "days":
			days, err = strconv.Atoi(values[0])
			if err != nil || strconv.Itoa(days) != values[0] || days < 1 || days > operator.MaxUsageReportDays {
				return "", 0, false
			}
		case key == "machine" && csv:
		default:
			return "", 0, false
		}
	}
	return q.Get("machine"), days, true
}

func (s *Server) usageReport(w http.ResponseWriter, r *http.Request) {
	s.serveUsageReport(w, r, false)
}

func (s *Server) usageReportCSV(w http.ResponseWriter, r *http.Request) {
	s.serveUsageReport(w, r, true)
}

func (s *Server) serveUsageReport(w http.ResponseWriter, r *http.Request, csv bool) {
	w.Header().Set("Cache-Control", "no-store")
	machine, days, ok := parseUsageQuery(r, csv)
	if !ok {
		s.reportQueryError(w, r, http.StatusBadRequest, localized("usage.query_invalid"))
		return
	}
	now := s.store.Now().UTC()
	report, err := s.operator.UsageReport(machine, days, now)
	if err != nil {
		if usageMachineNotFound(err) {
			s.reportReadError(w, r, http.StatusNotFound, "/reports/usage", localized("action.refusal.machine_not_found"))
		} else {
			s.fail(w, r, "Read AI usage", err)
		}
		return
	}
	if csv {
		s.writeReportCSV(w, r, operator.UsageReportCSV(report), "Export AI usage")
		return
	}
	v := &usageReportView{ExportHref: "/reports/usage.csv?days=" + strconv.Itoa(report.Days)}
	v.First, v.Last = operator.UsageDates(report)
	v.Zone = report.Zone
	for _, n := range reportPeriods(report.Days, 1, 7, 14, 30) {
		v.WindowOptions = append(v.WindowOptions, ticketWindowOption{Days: n, Selected: n == report.Days})
	}
	for _, m := range report.Machines {
		v.Rows = append(v.Rows, usageFleetRow{Lights: &m.Lights, MachineID: m.MachineID, DisplayName: m.DisplayName,
			UsageTotals: store.UsageTotals{Claude: m.Claude, OpenClaw: m.OpenClaw, TotalTokens: m.TotalTokens, Partial: m.Partial}})
	}
	if len(v.Rows) > 0 {
		v.Rows = append(v.Rows, usageFleetRow{UsageTotals: report.Totals})
	}
	s.render(w, r, "usage_report.html", page{
		TitleText: localized("usage.title"), Nav: "usage-report", Now: now.Local().Format("2006-01-02 15:04"), UsageReport: v,
	})
}
