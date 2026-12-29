package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/TED-H-com/AI-Intune/docs/runbooks"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type checksMachine struct {
	ID, Name string
	Reports  []operator.ReadReport
}
type checksPage struct {
	Machines          []checksMachine
	Targets           []scheduleMachine
	Target            scheduleMachine
	TargetUnavailable bool
	Previews          []schedulePage
	Manage, Admin     bool
}

func (s *Server) checksRoutes(mux *http.ServeMux) []string {
	mux.HandleFunc("GET /checks", s.checks)
	mux.HandleFunc("POST /checks/schedules/preview", s.checkSchedulesPreview)
	return []string{"GET /checks", "POST /checks/schedules/preview"}
}

func (s *Server) canRunChecks(id string, retiredAt *time.Time) bool {
	return retiredAt == nil && s.store.MachineExecutionAllowed(id) == nil
}

func (s *Server) checks(w http.ResponseWriter, r *http.Request) {
	if !s.scheduleAllowed(w, r, false) {
		return
	}
	roster, err := s.operator.Roster()
	if err != nil {
		s.scheduleError(w, r, err)
		return
	}
	v := &checksPage{}
	_, v.Manage, v.Admin = scheduleAccess(r)
	// Bounded machine page; retain the existing roster's cursor contract.
	query := r.URL.Query()
	req := operator.MachineListRequest{Limit: 25, Cursor: query.Get("cursor")}
	if operator.ValidateMachineListRequest(req) != nil {
		s.renderQueryRefusal(w, r, http.StatusBadRequest, localized("checks.query.cursor"))
		return
	}
	machines, err := s.operator.ListMachinesPage(req, time.Now().UTC())
	if err != nil {
		s.scheduleError(w, r, err)
		return
	}
	names := make(deviceNames)
	target := query.Get("target")
	v.TargetUnavailable = v.Manage && query.Has("target")
	for _, m := range roster {
		if v.Manage && s.canRunChecks(m.MachineID, m.RetiredAt) {
			selected := target == m.MachineID
			if selected {
				v.TargetUnavailable = false
			}
			names.add(m.DisplayName, m.MachineID)
			v.Targets = append(v.Targets, scheduleMachine{ID: m.MachineID, Name: m.DisplayName, Selected: selected})
		}
	}
	v.Manage = v.Manage && len(v.Targets) > 0
	scheduled, err := s.operator.ScheduledCheckReports(time.Now().UTC())
	if err != nil {
		s.scheduleError(w, r, err)
		return
	}
	for _, m := range machines.Items {
		reports, e := s.operator.MachineReadReports(m.MachineID)
		if e != nil {
			s.scheduleError(w, r, e)
			return
		}
		names.add(m.DisplayName, m.MachineID)
		v.Machines = append(v.Machines, checksMachine{m.MachineID, m.DisplayName, append(scheduled[m.MachineID], reports...)})
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, "checks.html", page{TitleText: localized("checks.heading"), Nav: "checks", Checks: v, DeviceNames: names, ChecksNext: machines.NextCursor})
}
func (s *Server) checkSchedulesPreview(w http.ResponseWriter, r *http.Request) {
	if !s.scheduleAllowed(w, r, true) {
		return
	}
	if !diskOpsForm(w, r, "target") {
		s.scheduleBad(w, r)
		return
	}
	target := r.PostForm.Get("target")
	machine, err := s.store.GetMachine(target)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.scheduleError(w, r, err)
		return
	}
	if err != nil || !s.canRunChecks(target, machine.RetiredAt) {
		s.rejectScheduleForm(w, r, "/checks", localized("checks.setup.unavailable"), localized("checks.setup.choose_on_checks"))
		return
	}
	var reqs []store.ScheduleRequest
	if err := json.Unmarshal(runbooks.Phase0Schedules, &reqs); err != nil {
		s.fail(w, r, "Schedule examples", err)
		return
	}
	v := &checksPage{}
	_, v.Manage, v.Admin = scheduleAccess(r)
	locale := navigationLocaleFromRequest(r)
	for _, req := range reqs {
		reason, err := locale.text("checks.setup.reason", localized(checkNameID(req.ScriptID)))
		if err != nil {
			s.fail(w, r, "Schedule reason", err)
			return
		}
		req.Reason = reason
		req.Targets = []string{target}
		req.Enabled = false
		req.CatchUp = false
		req.TZ = "UTC"
		actor, ok := s.scheduleActor(w, r, req, false)
		if !ok {
			return
		}
		out, err := s.operator.ScheduleManage(req, "upsert", false, "", actor)
		if err != nil {
			s.scheduleError(w, r, err)
			return
		}
		key, err := operator.NewIdempotencyKey("web-check-schedule")
		if err != nil {
			s.fail(w, r, "Request key", err)
			return
		}
		raw, _ := json.Marshal(req)
		canonical, _ := json.MarshalIndent(req, "", "  ")
		v.Previews = append(v.Previews, schedulePage{Body: string(raw), Canonical: string(canonical), Digest: out.PreviewDigest, Key: key, Edit: req})
	}
	v.Target = scheduleMachine{ID: machine.MachineID, Name: machine.DisplayName}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, "check_schedules.html", page{ReturnTo: "/checks", TitleText: localized("checks.setup.heading"), Nav: "checks", Checks: v})
}

// checkResultsView is what the check_results partial renders: check reports
// in one page's language.
type checkResultsView struct {
	Locale  navigationLocaleView
	Reports []checkReportView
}

type checkReportView struct {
	Name, Badge localizedText
	Class       string
	// Summary is nil when a result has nothing to add to its badge.
	Summary  displayText
	Metrics  []checkMetricView
	Findings []localizedText
	RanAt    string
}

type checkMetricView struct {
	Label localizedText
	Value displayText
}

// verbatimText is data, such as a measured value or a failure reason a check
// returned, that reads the same in every locale.
type verbatimText string

func (t verbatimText) render(navigationLocale) (string, error) { return string(t), nil }

func init() { funcs["checkResults"] = checkResults }

func checkResults(locale navigationLocaleView, reports []operator.ReadReport) checkResultsView {
	view := checkResultsView{Locale: locale}
	for _, report := range reports {
		result, ok := checkResultTexts[report.Status]
		if !ok {
			result = checkResultTexts["not_run"]
		}
		name := localized(checkNameID(report.ScriptID))
		if report.Schedule != "" {
			name = localized("checks.name.schedule", name, report.Schedule)
		}
		row := checkReportView{Name: name, Badge: localized(result.badge), Class: result.class, RanAt: report.RanAt}
		switch {
		case report.Reason != "":
			row.Summary = verbatimText(report.Reason)
		case result.summary != "":
			row.Summary = localized(result.summary)
		}
		for _, metric := range report.Metrics {
			value := displayText(localized("checks.metric.unknown"))
			switch {
			case metric.Yes != nil && *metric.Yes:
				value = localized("checks.metric.yes")
			case metric.Yes != nil:
				value = localized("checks.metric.no")
			case metric.Value != "":
				value = verbatimText(metric.Value)
			}
			row.Metrics = append(row.Metrics, checkMetricView{Label: localized(checkMetricIDs[metric.Key]), Value: value})
		}
		for _, finding := range report.Findings {
			id, ok := checkFindingIDs[finding.Reason]
			if !ok {
				id = "checks.finding.incomplete"
			}
			text := localized(id)
			if finding.Count > 0 {
				text = localized(id, finding.Count)
			}
			row.Findings = append(row.Findings, text)
		}
		view.Reports = append(view.Reports, row)
	}
	return view
}

func checkNameID(scriptID string) string {
	if id, ok := checkNameIDs[scriptID]; ok {
		return id
	}
	return "checks.name.scheduled"
}

// checkResultTexts names each result status: its badge, badge class and the
// summary shown when the check gave no reason of its own.
var checkResultTexts = map[string]struct{ badge, class, summary string }{
	"not_run":  {"checks.result.not_run", "st dim", "checks.result.not_run_summary"},
	"awaiting": {"checks.result.awaiting", "st dim", "checks.result.awaiting_summary"},
	"error":    {"checks.result.error", "st red", "checks.result.error_summary"},
	"ok":       {"checks.result.ok", "st green", "checks.result.ok_summary"},
	"warn":     {"checks.result.warn", "st amber", "checks.result.warn_summary"},
	"urgent":   {"checks.result.urgent", "st red", "checks.result.urgent_summary"},
	"passed":   {"checks.result.passed", "st green", "checks.result.passed_summary"},
	"failed":   {"checks.result.failed", "st red", ""},
}

var checkNameIDs = map[string]string{
	"oci-cost-report-v1":        "checks.name.oci_cost",
	"network-watch-v1":          "checks.name.network",
	"bat-release-check-v1":      "checks.name.bat_release",
	"fleet-probe-v1":            "checks.name.fleet_health",
	"fleet-probe-v2":            "checks.name.fleet_health",
	"bat-sweep-report-v1":       "checks.name.bat_health",
	"disk-deep-report-v1":       "checks.name.disk_usage",
	"disk-safe-preview-v2":      "checks.name.disk_preview",
	"disk-safe-clean-v2":        "checks.name.disk_clean",
	"disk-quarantine-expire-v1": "checks.name.disk_quarantine",
}

var checkMetricIDs = map[string]string{
	"mtd_usd":                   "checks.metric.mtd_usd",
	"running_instances":         "checks.metric.running_instances",
	"online_peer_count":         "checks.metric.online_peer_count",
	"peer_count":                "checks.metric.peer_count",
	"expected_offline_count":    "checks.metric.expected_offline_count",
	"derp_only_count":           "checks.metric.derp_only_count",
	"dns_failure_count":         "checks.metric.dns_failure_count",
	"cloudflared_active":        "checks.metric.cloudflared_active",
	"listen_baseline_available": "checks.metric.listen_baseline_available",
	"listen_ports_changed":      "checks.metric.listen_ports_changed",
	"installed_version":         "checks.metric.installed_version",
	"latest_stable":             "checks.metric.latest_stable",
	"newer_available":           "checks.metric.newer_available",
}

var checkFindingIDs = map[string]string{
	"incomplete":                       "checks.finding.incomplete",
	"failed_runs":                      "checks.finding.failed_runs",
	"failed_runs_at_least":             "checks.finding.failed_runs_at_least",
	"cost_above_warn_threshold":        "checks.finding.cost_above_warn_threshold",
	"cost_above_urgent_threshold":      "checks.finding.cost_above_urgent_threshold",
	"expected_peers_offline":           "checks.finding.expected_peers_offline",
	"derp_only_peers":                  "checks.finding.derp_only_peers",
	"dns_resolution_failed":            "checks.finding.dns_resolution_failed",
	"cloudflared_inactive":             "checks.finding.cloudflared_inactive",
	"cloudflared_service_missing":      "checks.finding.cloudflared_service_missing",
	"cloudflared_status_failed":        "checks.finding.cloudflared_status_failed",
	"listen_ports_changed":             "checks.finding.listen_ports_changed",
	"listen_diff_unavailable":          "checks.finding.listen_diff_unavailable",
	"baseline_digest_mismatch":         "checks.finding.baseline_digest_mismatch",
	"security_coverage_incomplete":     "checks.finding.security_coverage_incomplete",
	"new_stable_available":             "checks.finding.new_stable_available",
	"github_rate_limited_or_forbidden": "checks.finding.github_rate_limited_or_forbidden",
	"profile_missing":                  "checks.finding.profile_missing",
	"oci_cli_missing":                  "checks.finding.oci_cli_missing",
	"oci_auth_failed":                  "checks.finding.oci_auth_failed",
	"oci_permission_denied":            "checks.finding.oci_permission_denied",
	"tailscale_not_running":            "checks.finding.tailscale_not_running",
	"tailscale_health_warning":         "checks.finding.tailscale_health_warning",
	"tailscale_config_missing":         "checks.finding.tailscale_config_missing",
	"default_route_missing":            "checks.finding.default_route_missing",
	"installed_version_missing":        "checks.finding.installed_version_missing",
	"stable_release_unavailable":       "checks.finding.stable_release_unavailable",
	"cli_missing":                      "checks.finding.cli_missing",
	"cli_unavailable":                  "checks.finding.cli_unavailable",
	"ip_cli_missing":                   "checks.finding.ip_cli_missing",
	"ss_cli_missing":                   "checks.finding.ss_cli_missing",
	"systemctl_cli_missing":            "checks.finding.systemctl_cli_missing",
	"getent_cli_missing":               "checks.finding.getent_cli_missing",
	"tailscale_cli_missing":            "checks.finding.tailscale_cli_missing",
	"curl_cli_missing":                 "checks.finding.curl_cli_missing",
	"tailscale_status_failed":          "checks.finding.tailscale_status_failed",
	"default_route_check_failed":       "checks.finding.default_route_check_failed",
	"listen_check_failed":              "checks.finding.listen_check_failed",
	"oci_rate_limited":                 "checks.finding.oci_rate_limited",
	"oci_config_invalid":               "checks.finding.oci_config_invalid",
	"oci_tenancy_unavailable":          "checks.finding.oci_tenancy_unavailable",
	"oci_request_failed":               "checks.finding.oci_request_failed",
	"oci_usage_pagination_invalid":     "checks.finding.oci_usage_pagination_invalid",
	"oci_usage_page_limit":             "checks.finding.oci_usage_page_limit",
	"oci_compartment_scope_limit":      "checks.finding.oci_compartment_scope_limit",
	"unexpected_currency":              "checks.finding.unexpected_currency",
	"invalid_cost_amount":              "checks.finding.invalid_cost_amount",
	"invalid_instance_count":           "checks.finding.invalid_instance_count",
	"bat_updater_config_missing":       "checks.finding.bat_updater_config_missing",
	"bat_install_dir_missing":          "checks.finding.bat_install_dir_missing",
	"github_request_failed":            "checks.finding.github_request_failed",
	"github_http_error":                "checks.finding.github_http_error",
	"invalid_version":                  "checks.finding.invalid_version",
	"invalid_release_date":             "checks.finding.invalid_release_date",
	"invalid_cli_response":             "checks.finding.invalid_cli_response",
	"invalid_tailscale_response":       "checks.finding.invalid_tailscale_response",
	"invalid_route_response":           "checks.finding.invalid_route_response",
	"invalid_listen_response":          "checks.finding.invalid_listen_response",
	"invalid_args":                     "checks.finding.invalid_args",
	"invalid_thresholds":               "checks.finding.invalid_thresholds",
	"root_execution_forbidden":         "checks.finding.root_execution_forbidden",
	"invalid_response_or_config":       "checks.finding.invalid_response_or_config",
	"output_limit":                     "checks.finding.output_limit",
	"cli_timeout":                      "checks.finding.cli_timeout",
	"cli_output_limit":                 "checks.finding.cli_output_limit",
}
