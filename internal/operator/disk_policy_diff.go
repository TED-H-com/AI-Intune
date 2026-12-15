package operator

import (
	"encoding/json"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"reflect"
)

// DiskPolicyChange is one setting that differs between two revisions. Key
// names the setting for the console's catalog; Field is its English label.
// Before and After are the typed values; New marks a first revision, which
// has no Before.
type DiskPolicyChange struct {
	Key, Field    string
	Before, After any
	New           bool
}

// DiskPolicyChanges compares canonical typed policy fields for human review.
func DiskPolicyChanges(before, after json.RawMessage) []DiskPolicyChange {
	old := store.DefaultDiskPolicy()
	next := old
	json.Unmarshal(before, &old)
	json.Unmarshal(after, &next)
	labels := []string{"Observed data mounts", "Canary days", "Growth policy (GB/hour, window minutes)", "Schema version", "User temporary files: minimum days", "System temporary files: minimum days", "Docker: minimum hours", "Docker cleanup mode", "Journal size cap (MiB)", "Cargo: minimum days", "uv mode", "npm mode", "Tool cache mode", "Additional protected paths", "Warning usage (%)", "Critical usage (%)", "Deep report above (%)", "Quarantine retention (days)", "Scan item limit", "Scan entry limit", "Scan time limit (seconds)"}
	keys := []string{"data_mounts", "canary_days", "growth", "schema_version", "user_tmp_min_days", "var_tmp_min_days", "docker_min_hours", "docker_mode", "journald_max_mib", "cargo_min_days", "uv_mode", "npm_mode", "tool_cache_mode", "protect_paths", "warn_percent", "critical_percent", "deep_report_above_percent", "quarantine_ttl_days", "max_items", "max_entries", "max_seconds"}
	fields := func(p store.DiskPolicy) []any {
		return []any{p.DataMounts, p.CanaryDays, p.Growth, p.SchemaVersion, p.SafeTier.UserTmpMinDays, p.SafeTier.VarTmpMinDays, p.SafeTier.DockerMinHours, p.SafeTier.DockerMode, p.SafeTier.JournaldMaxMiB, p.SafeTier.CargoMinDays, p.SafeTier.UVMode, p.SafeTier.NPMMode, p.SafeTier.ToolCacheMode, p.ProtectPaths, p.Thresholds.WarnPercent, p.Thresholds.CriticalPercent, p.Thresholds.DeepReportAbovePercent, p.QuarantineTTLDays, p.ScanBudgets.MaxItems, p.ScanBudgets.MaxEntries, p.ScanBudgets.MaxSeconds}
	}
	a, b := fields(old), fields(next)
	out := []DiskPolicyChange{}
	for i := range a {
		if len(before) == 0 || !reflect.DeepEqual(a[i], b[i]) {
			change := DiskPolicyChange{Key: keys[i], Field: labels[i], Before: a[i], After: b[i], New: len(before) == 0}
			if change.New {
				change.Before = nil
			}
			out = append(out, change)
		}
	}
	return out
}
