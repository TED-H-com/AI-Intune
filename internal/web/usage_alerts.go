package web

import (
	"math"
	"net/http"
	"net/url"
	"strconv"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const usageAlertsBack = "/tenant/usage-alerts"

type usageAlertsPage struct {
	Settings     store.UsageAlertSettings
	Budget, Rate localizedText
	Preview      *store.UsageAlertSettingsPreview
	Reason, Key  string
	Changes      []localizedText
}

func usageTokensText(n *int64, key string) localizedText {
	if n == nil {
		return localized("usage_alerts.off")
	}
	return localized(key, *n)
}

func usageAlertChanges(p store.UsageAlertSettingsPreview) []localizedText {
	var changes []localizedText
	a, b := p.Current, p.Values
	if a.DayZone != b.DayZone {
		changes = append(changes, localized("usage_alerts.change.zone", a.DayZone, b.DayZone))
	}
	tokens := func(key string, old, next *int64) {
		if old == next || old != nil && next != nil && *old == *next {
			return
		}
		changes = append(changes, localized(key, usageTokensText(old, "usage_alerts.tokens"), usageTokensText(next, "usage_alerts.tokens")))
	}
	tokens("usage_alerts.change.budget", a.DailyBudgetTokens, b.DailyBudgetTokens)
	tokens("usage_alerts.change.rate", a.Rate15mTokens, b.Rate15mTokens)
	if a.StallRuns != b.StallRuns {
		changes = append(changes, localized("usage_alerts.change.stall_runs", a.StallRuns, b.StallRuns))
	}
	if a.StallFailures != b.StallFailures {
		changes = append(changes, localized("usage_alerts.change.stall_failures", a.StallFailures, b.StallFailures))
	}
	if a.StallHours != b.StallHours {
		changes = append(changes, localized("usage_alerts.change.stall_hours", a.StallHours, b.StallHours))
	}
	return changes
}

func (s *Server) usageAlertsRoutes(mux *http.ServeMux) []string {
	patterns := []string{"GET /tenant/usage-alerts", "POST /tenant/usage-alerts/preview", "POST /tenant/usage-alerts/apply"}
	for _, p := range patterns {
		mux.HandleFunc(p, s.usageAlerts)
	}
	return patterns
}

func usageAlertForm(form url.Values) store.UsageAlertValues {
	number := func(key string) int64 {
		raw := form.Get(key)
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || strconv.FormatInt(n, 10) != raw {
			return 0
		}
		return n
	}
	tokens := func(key string) *int64 {
		if form.Get(key) == "" {
			return nil
		}
		n := number(key)
		return &n
	}
	// A count beyond 32 bits is out of range like any other value the store refuses.
	count := func(key string) int {
		if n := number(key); n >= math.MinInt32 && n <= math.MaxInt32 {
			return int(n)
		}
		return 0
	}
	return store.UsageAlertValues{DayZone: form.Get("day_zone"), DailyBudgetTokens: tokens("daily_budget_tokens"),
		Rate15mTokens: tokens("rate_15m_tokens"), StallRuns: count("stall_runs"),
		StallFailures: count("stall_failures"), StallHours: count("stall_hours")}
}

func (s *Server) usageAlerts(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		s.renderQueryRefusal(w, r, http.StatusBadRequest, localized("usage_alerts.query"))
		return
	}
	var view usageAlertsPage
	if r.Method == http.MethodGet {
		settings, err := s.operator.UsageAlertSettings()
		if err != nil {
			s.fail(w, r, "Read usage alert settings", err)
			return
		}
		view.Settings = settings
	} else {
		preview := r.URL.Path == usageAlertsBack+"/preview"
		fields := []string{"day_zone", "daily_budget_tokens", "rate_15m_tokens", "stall_runs", "stall_failures", "stall_hours", "reason"}
		if !preview {
			fields = append(fields, "expected_revision", "preview_digest", "idempotency_key", "confirm")
		}
		if !operatorWebForm(w, r, nil, fields...) || !r.PostForm.Has("daily_budget_tokens") || !r.PostForm.Has("rate_15m_tokens") {
			s.usageAlertFormError(w, r, "form")
			return
		}
		form := r.PostForm
		values := usageAlertForm(form)
		if field := store.InvalidUsageAlertField(values); field != "" {
			s.usageAlertFormError(w, r, field)
			return
		}
		if preview {
			reason, ok := s.previewReason(w, r, form.Get("reason"), "", usageAlertsBack, localized("usage_alerts.failed"))
			if !ok {
				return
			}
			p, err := s.operator.PreviewUsageAlertSettings(values)
			if err != nil {
				s.usageAlertError(w, r, err)
				return
			}
			key, err := operator.NewIdempotencyKey("web-usage-alerts")
			if err != nil {
				s.fail(w, r, "Unable to create request key", err)
				return
			}
			view = usageAlertsPage{Settings: p.Current, Preview: &p, Changes: usageAlertChanges(p), Reason: reason, Key: key}
		} else {
			rev, err := strconv.ParseInt(form.Get("expected_revision"), 10, 64)
			if err != nil || rev < 0 || form.Get("idempotency_key") == "" {
				s.usageAlertFormError(w, r, "form")
				return
			}
			req := store.UsageAlertSettingsRequest{UsageAlertValues: values, ExpectedRevision: &rev, PreviewDigest: form.Get("preview_digest"), Reason: form.Get("reason"), Confirm: form.Get("confirm")}
			_, err = s.operator.ApplyUsageAlertSettings(req, form.Get("idempotency_key"), operator.ActorFromRequest(r, operator.SourceKindWeb))
			if err != nil {
				s.usageAlertError(w, r, err)
				return
			}
			http.Redirect(w, r, usageAlertsBack, http.StatusSeeOther)
			return
		}
	}
	view.Budget = usageTokensText(view.Settings.DailyBudgetTokens, "usage_alerts.budget_value")
	view.Rate = usageTokensText(view.Settings.Rate15mTokens, "usage_alerts.rate_value")
	s.render(w, r, "usage_alerts.html", page{ReturnTo: usageAlertsBack, TitleText: localized("usage_alerts.heading"), Nav: "tenant-usage-alerts", Now: s.store.Now().Local().Format("2006-01-02 15:04"), UsageAlerts: &view})
}

var usageRefusals = map[string]string{
	"day_zone":            "usage_alerts.refusal.day_zone",
	"daily_budget_tokens": "usage_alerts.refusal.daily_budget_tokens",
	"rate_15m_tokens":     "usage_alerts.refusal.rate_15m_tokens",
	"stall_runs":          "usage_alerts.refusal.stall_runs",
	"stall_failures":      "usage_alerts.refusal.stall_failures",
	"stall_hours":         "usage_alerts.refusal.stall_hours",
	"form":                "usage_alerts.refusal.form",
}

func (s *Server) usageAlertFormError(w http.ResponseWriter, r *http.Request, field string) {
	if err := s.operator.RecordUsageAlertTransportRejection(operator.ActorFromRequest(r, operator.SourceKindWeb)); err != nil {
		s.fail(w, r, "Unable to record usage alert settings rejection", err)
		return
	}
	s.renderRefusal(w, r, http.StatusBadRequest, "", usageAlertsBack, localized("usage_alerts.failed"), localized(usageRefusals[field]))
}

func (s *Server) usageAlertError(w http.ResponseWriter, r *http.Request, err error) {
	status, result := scheduleRefusal(localized("usage_alerts.failed"), err)
	_, code, _ := operator.HTTPError(err)
	switch code {
	case store.OperatorCodeSettingPolicyConflict, store.OperatorCodePreviewStale:
		result.Detail[len(result.Detail)-1] = localized("usage_alerts.refusal.change")
	case store.OperatorCodeConfirmationMismatch:
		result.Detail[len(result.Detail)-1] = localized("usage_alerts.refusal.confirm")
	case store.OperatorCodePreconditionRequired:
		result.Detail[len(result.Detail)-1] = localized("usage_alerts.refusal.form")
	}
	s.renderAction(w, r, status, actionResult{Back: usageAlertsBack, Status: result})
}
