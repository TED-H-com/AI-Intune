package operator

import (
	"encoding/json"
	"fmt"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"math"
	"regexp"
	"slices"
	"time"
)

// CheckMetric is one reviewed measurement. Value holds a measured amount,
// count or version and Yes a measured answer; neither is set when the report
// did not measure it.
type CheckMetric struct {
	Key   string
	Value string
	Yes   *bool
}

// CheckFinding is a reviewed finding reason. Count is the run streak of a
// failed_runs or failed_runs_at_least finding.
type CheckFinding struct {
	Reason string
	Count  int
}

// ReadReport is a check's latest result as codes that the console names in
// the page's language. Status is not_run, awaiting, error, ok, warn or urgent
// for a read report, and not_run, passed or failed for a scheduled check.
// Schedule and Reason are a scheduled check's scrubbed name and failure reason.
type ReadReport struct {
	ScriptID, Status, RanAt string
	Schedule, Reason        string
	Metrics                 []CheckMetric
	Findings                []CheckFinding
}

// MachineReadReports excludes all free text, identities and unreviewed metrics.
func (s *Service) MachineReadReports(machine string) ([]ReadReport, error) {
	receipts, err := s.store.LatestReadReports(machine)
	if err != nil {
		return nil, err
	}
	out := []ReadReport{}
	for _, v := range receipts {
		out = append(out, projectReadReport(v))
	}
	return out, nil
}

var checkVersion = regexp.MustCompile(`^v?[0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9}$`)

func projectReadReport(v store.ReadReportReceipt) ReadReport {
	out := ReadReport{ScriptID: v.ScriptID, Status: "not_run"}
	if v.JobID == "" {
		return out
	}
	if at, err := time.Parse(time.RFC3339Nano, v.RanAt); err == nil {
		out.RanAt = at.UTC().Format(time.RFC3339)
	}
	if v.Output == "" && (v.State == "not_started" || v.State == "claimed" || v.State == "running" || v.State == "verifying") {
		out.Status = "awaiting"
		return out
	}
	out.Status = "error"
	var raw struct {
		Schema   int                        `json:"schema_version"`
		Status   string                     `json:"status"`
		Metrics  map[string]json.RawMessage `json:"metrics"`
		Findings []struct {
			Reason string `json:"reason"`
		} `json:"findings"`
	}
	if v.ProcessFailed || len(v.Output) > 65536 || json.Unmarshal([]byte(v.Output), &raw) != nil || raw.Schema != 1 || len(raw.Findings) > 128 {
		return out
	}
	switch raw.Status {
	case "ok", "warn", "urgent", "error":
	default:
		return out
	}
	out.Status = raw.Status
	add := func(key, kind string) {
		metric := CheckMetric{Key: key}
		b, ok := raw.Metrics[key]
		if ok && string(b) != "null" {
			switch kind {
			case "number", "count":
				var n float64
				if json.Unmarshal(b, &n) == nil && !math.IsNaN(n) && !math.IsInf(n, 0) && n >= 0 && n <= 1e12 && (kind != "count" || math.Trunc(n) == n) {
					if kind == "number" {
						metric.Value = fmt.Sprintf("USD %.2f", n)
					} else {
						metric.Value = fmt.Sprintf("%.0f", n)
					}
				}
			case "bool":
				var yes bool
				if json.Unmarshal(b, &yes) == nil {
					metric.Yes = &yes
				}
			case "version":
				var text string
				if json.Unmarshal(b, &text) == nil && checkVersion.MatchString(text) {
					metric.Value = text
				}
			}
		}
		out.Metrics = append(out.Metrics, metric)
	}
	switch v.ScriptID {
	case "oci-cost-report-v1":
		add("mtd_usd", "number")
		add("running_instances", "count")
	case "network-watch-v1":
		add("online_peer_count", "count")
		add("peer_count", "count")
		add("expected_offline_count", "count")
		add("derp_only_count", "count")
		add("dns_failure_count", "count")
		add("cloudflared_active", "bool")
		add("listen_baseline_available", "bool")
		add("listen_ports_changed", "bool")
	case "bat-release-check-v1":
		add("installed_version", "version")
		add("latest_stable", "version")
		add("newer_available", "bool")
	}
	seen := map[string]bool{}
	for _, f := range raw.Findings {
		reason := f.Reason
		if !checkFindingReasons[reason] {
			reason = "incomplete"
		}
		if !seen[reason] {
			out.Findings = append(out.Findings, CheckFinding{Reason: reason})
			seen[reason] = true
		}
	}
	return out
}

// CheckFindingReasons lists every finding reason a check report can carry:
// the reviewed reasons, incomplete for any other reason a report gave, and
// the scheduled-check run streaks.
func CheckFindingReasons() []string {
	reasons := []string{"incomplete", "failed_runs", "failed_runs_at_least"}
	for reason := range checkFindingReasons {
		reasons = append(reasons, reason)
	}
	slices.Sort(reasons)
	return reasons
}

// checkFindingReasons are the finding reasons the reviewed read reports emit.
var checkFindingReasons = map[string]bool{
	"cost_above_warn_threshold":        true,
	"cost_above_urgent_threshold":      true,
	"expected_peers_offline":           true,
	"derp_only_peers":                  true,
	"dns_resolution_failed":            true,
	"cloudflared_inactive":             true,
	"cloudflared_service_missing":      true,
	"cloudflared_status_failed":        true,
	"listen_ports_changed":             true,
	"listen_diff_unavailable":          true,
	"baseline_digest_mismatch":         true,
	"security_coverage_incomplete":     true,
	"new_stable_available":             true,
	"github_rate_limited_or_forbidden": true,
	"profile_missing":                  true,
	"oci_cli_missing":                  true,
	"oci_auth_failed":                  true,
	"oci_permission_denied":            true,
	"tailscale_not_running":            true,
	"tailscale_health_warning":         true,
	"tailscale_config_missing":         true,
	"default_route_missing":            true,
	"installed_version_missing":        true,
	"stable_release_unavailable":       true,
	"cli_missing":                      true,
	"cli_unavailable":                  true,
	"ip_cli_missing":                   true,
	"ss_cli_missing":                   true,
	"systemctl_cli_missing":            true,
	"getent_cli_missing":               true,
	"tailscale_cli_missing":            true,
	"curl_cli_missing":                 true,
	"tailscale_status_failed":          true,
	"default_route_check_failed":       true,
	"listen_check_failed":              true,
	"oci_rate_limited":                 true,
	"oci_config_invalid":               true,
	"oci_tenancy_unavailable":          true,
	"oci_request_failed":               true,
	"oci_usage_pagination_invalid":     true,
	"oci_usage_page_limit":             true,
	"oci_compartment_scope_limit":      true,
	"unexpected_currency":              true,
	"invalid_cost_amount":              true,
	"invalid_instance_count":           true,
	"bat_updater_config_missing":       true,
	"bat_install_dir_missing":          true,
	"github_request_failed":            true,
	"github_http_error":                true,
	"invalid_version":                  true,
	"invalid_release_date":             true,
	"invalid_cli_response":             true,
	"invalid_tailscale_response":       true,
	"invalid_route_response":           true,
	"invalid_listen_response":          true,
	"invalid_args":                     true,
	"invalid_thresholds":               true,
	"root_execution_forbidden":         true,
	"invalid_response_or_config":       true,
	"output_limit":                     true,
	"cli_timeout":                      true,
	"cli_output_limit":                 true,
}
