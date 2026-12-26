package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// dailyReportPath is the console page that previews the daily report.
const dailyReportPath = "/reports/daily"

// DailyReportReader builds the daily report the Hub would send at now for the
// period of window before it. The Hub installs the same builder the operator
// API answers from, so the page shows the text the channels receive.
type DailyReportReader func(now time.Time, window time.Duration) (operator.DailyReportResult, error)

// SetDailyReport installs the preview builder, the local send time (HH:MM)
// and whether the Hub has a notifier for delivery.
func (s *Server) SetDailyReport(reader DailyReportReader, sendAt string, hasNotifier bool) {
	s.dailyReportNotifier = hasNotifier
	s.dailyReport = reader
	s.dailyReportSendAt = sendAt
}

// dailyReportDays are the periods the page offers. The first is the default
// and matches the API's default window; the last is the API's limit.
var dailyReportDays = []int{
	int(operator.DefaultDailyReportWindow / (24 * time.Hour)), 3, 7,
	int(operator.MaxDailyReportWindow / (24 * time.Hour)),
}

type dailyReportView struct {
	// Available is false when this Hub was started without a report builder.
	Available   bool
	Result      operator.DailyReportResult
	HasNotifier bool
	SendAt      string
	Days        int
	Options     []timelineWindowOption
}

// dailyReportPage previews the daily report for a chosen period. It sends
// nothing and records nothing: the text is built from the same reads the
// morning report uses, now.
func (s *Server) dailyReportPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	days, err := parseDailyReportDays(r)
	if err != nil {
		s.renderQueryRefusal(w, r, http.StatusBadRequest, localized("daily_report.refusal.period"))
		return
	}
	now := time.Now().UTC()
	view := &dailyReportView{HasNotifier: s.dailyReportNotifier, SendAt: s.dailyReportSendAt, Days: days}
	for _, option := range dailyReportDays {
		view.Options = append(view.Options, timelineWindowOption{
			Days: option, Href: dailyReportHref(option), Selected: option == days,
		})
	}
	if s.dailyReport != nil {
		result, err := s.dailyReport(now, time.Duration(days)*24*time.Hour)
		if err != nil {
			s.fail(w, r, "failed to build the daily report preview", err)
			return
		}
		view.Available, view.Result = true, result
	}
	s.render(w, r, "daily_report.html", page{
		TitleText: localized("daily_report.heading"), Nav: "daily-report",
		Now: now.Local().Format("2006-01-02 15:04"), DailyReport: view,
	})
}

// parseDailyReportDays accepts no query, or days once as one of the offered
// periods, so a link names exactly one page.
func parseDailyReportDays(r *http.Request) (int, error) {
	if r == nil || r.URL == nil {
		return 0, errors.New("missing daily report URL")
	}
	if r.URL.ForceQuery && r.URL.RawQuery == "" {
		return 0, errors.New("empty daily report query marker")
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return 0, errors.New("invalid daily report query encoding")
	}
	for key := range values {
		if key != "days" {
			return 0, fmt.Errorf("unknown daily report query %q", key)
		}
	}
	raw, present := values["days"]
	if !present {
		return dailyReportDays[0], nil
	}
	if len(raw) != 1 {
		return 0, errors.New("days must appear once")
	}
	days, err := strconv.Atoi(raw[0])
	if err != nil || strconv.Itoa(days) != raw[0] {
		return 0, errors.New("days must be canonical")
	}
	for _, option := range dailyReportDays {
		if days == option {
			return days, nil
		}
	}
	return 0, fmt.Errorf("days %d is not an offered period", days)
}

func dailyReportHref(days int) string {
	if days == dailyReportDays[0] {
		return dailyReportPath
	}
	return dailyReportPath + "?days=" + strconv.Itoa(days)
}
