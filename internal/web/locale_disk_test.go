package web

import (
	"html"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/diskreport"
	"github.com/TED-H-com/AI-Intune/internal/maintenance"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/scriptcatalog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// diskLocalePages are the states of the machine disk page: a populated page
// with every ownership, alert, growth and schedule state, a monitor-only
// device, the review and confirmation states and an empty page.
func diskLocalePages() map[string]page {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	age, hours := int64(3600), 2.0
	user := store.DiskOwnership{MachineID: "disk-fixture", Scope: "user", State: "local-owned", Revision: 1,
		DisableCommand: store.DiskTimerCommand("user", false), EnableCommand: store.DiskTimerCommand("user", true),
		HandoffBlockers: []string{
			"Prepare a disabled Hub apply schedule with the current policy and script.",
			"Enable disk writes in Hub configuration before handoff.",
			"A fresh known local timer observation is required.",
			store.DiskCanaryIncomplete,
		},
		Observation: &model.DiskTimerObservation{Scope: "user", Known: true, Installed: true, Enabled: true, Active: true,
			ObservedAt: now, ReceivedAt: now, ReceiptSequence: 1, SummaryAgeSeconds: &age,
			WeeklyTimer: &model.DiskLocalUnitObservation{Known: true, Installed: true}}}
	root := store.DiskOwnership{MachineID: "disk-fixture", Scope: "root", State: "handoff-pending", Revision: 2,
		DisableCommand: store.DiskTimerCommand("root", false), RootHelperReady: true,
		HandoffBlockers: []string{"Admin-installed reviewed root helper unavailable; scope stays local-owned."},
		Observation:     &model.DiskTimerObservation{Scope: "root"}}
	rollback := store.DiskOwnership{MachineID: "disk-fixture", Scope: "user", State: "rollback-pending", Revision: 3}
	evidence := &store.DiskSafeEnvelope{}
	evidence.Summary.TS = "2026-10-01T12:00:00Z"
	evidence.Summary.FreedBytes, evidence.Summary.CandidateBytes = 2048, 4096
	evidence.Summary.Categories = map[string]maintenance.SummaryCategory{
		"npm": {Status: "ok", CandidateBytes: 1024}, "uv": {Status: "skipped"}, "docker": {Status: "error"}, "pip": {Status: "busy"},
	}
	cleared := now.Add(time.Hour)
	status := store.DiskOpsStatus{
		MachineID: "disk-fixture", Thresholds: store.DefaultDiskPolicy().Thresholds, IgnoredMounts: 2,
		Mounts: []store.DiskMountUsage{
			{Mount: "/", TotalBytes: 1073741824, AvailableBytes: 53687091, Percent: 95, MeasuredAt: "2026-10-01T12:00:00Z"},
			{Mount: "/data", TotalBytes: 1073741824, AvailableBytes: 128849019, Percent: 88},
			{Mount: "/srv", TotalBytes: 1073741824, AvailableBytes: 966367641, Percent: 10},
		},
		Growth: []store.DiskGrowth{
			{Mount: "/data", Known: true, GBPerHour: 12, WindowMinutes: 30, CoverageMinutes: 30, Samples: 4, TimeToFullHours: &hours},
			{Mount: "/srv", Known: true, GBPerHour: 1, WindowMinutes: 30, CoverageMinutes: 30, Samples: 4},
			{Mount: "/var"},
		},
		Alerts: []store.DiskAlert{
			{ID: "alert-root", MachineID: "disk-fixture", ConditionKey: "mount:" + scriptcatalog.Digest([]byte("/")) + ":critical", Severity: "critical", OpenedAt: now},
			{ID: "alert-data", MachineID: "disk-fixture", ConditionKey: "growth:" + scriptcatalog.Digest([]byte("/data")), Severity: "warn", OpenedAt: now},
			{ID: "alert-owner", MachineID: "disk-fixture", ConditionKey: "dual-owner:root", Severity: "warn", OpenedAt: now, ClearedAt: &cleared},
			{ID: "alert-gone", MachineID: "disk-fixture", ConditionKey: "mount:missing:warn", Severity: "warn", OpenedAt: now, ClearedAt: &cleared, ClearedReason: "mount_missing"},
		},
		OwnershipRecords: []store.DiskOwnership{user, root},
		LastSafeTier:     evidence, Preview: evidence,
		Actions: store.DiskActionMetrics{QuarantinedBytes: 1048576, FreedBytes: 2048, TTLBacklog: 1, RestoreSuccess: 2, RestoreConflicts: 1, ProtectionDenials: 3},
	}
	status.Mounts[1].Growth = &status.Growth[0]
	canary := map[string]store.DiskCanary{"user": {RequiredDays: 7, AgreedDays: 3, Days: []store.DiskCanaryDay{
		{Day: "2026-09-30", LocalCandidateBytes: 1024, HubCandidateBytes: 1024, Agreement: true},
		{Day: "2026-10-01", LocalCandidateBytes: 1024, HubCandidateBytes: 2048},
	}}}
	policies := []store.OpsPolicy{{ID: "disk-default", Revision: 2}}
	schedules := []store.Schedule{
		{ID: "safe-clean", Name: "safe-disk-user", ScriptID: "disk-safe-clean-v2", Cron: "17 3 * * *", Revision: 1, PausedReason: "machine_monitor_only"},
		{ID: "safe-compare", Name: "compare-disk-user", ScriptID: "disk-safe-preview-v2", Cron: "17 4 * * *", Revision: 1, Enabled: true, LastJobIDs: []string{"job-compare"}},
	}
	history := []operator.JobSummary{{JobID: "job-manual", State: deploy.Succeeded, CreatedAt: now}, {JobID: "job-compare", ScheduleName: "compare-disk-user", State: deploy.Failed, CreatedAt: now}}
	reports := []store.DiskReportSummary{{ID: "report-fixture", CreatedAt: "2026-10-01T12:00:00Z", ItemCount: 3, Report: diskreport.Report{Partial: true, Truncated: true}}}
	writes := status
	writes.WritesEnabled = true
	return map[string]page{
		"disk": {DiskMachine: &diskMachinePage{Status: status, Canary: canary, Policies: policies, Schedules: schedules, History: history, Reports: reports}},
		"disk-writes": {DiskMachine: &diskMachinePage{CleanupAvailable: true, Status: writes, Policies: policies, Schedules: schedules,
			Reports: []store.DiskReportSummary{{ID: "report-complete", CreatedAt: "2026-10-01T12:00:00Z", ItemCount: 1}}}},
		"disk-monitor-only": {DiskMachine: &diskMachinePage{MonitorOnly: true, Status: status, Policies: policies, Schedules: schedules}},
		"disk-rollback":     {DiskMachine: &diskMachinePage{Status: store.DiskOpsStatus{MachineID: "disk-fixture", OwnershipRecords: []store.DiskOwnership{rollback}}}},
		"disk-review": {DiskMachine: &diskMachinePage{Status: status, Review: localized("disk.op.cleanup"),
			Request: `{"script_id":"disk-safe-clean-v2"}`, Digest: "sha256:fixture", Key: "fixture-key", Operation: "script"}},
		"disk-review-apply": {DiskMachine: &diskMachinePage{Status: writes, Review: localized("disk.op.schedule"),
			Request: `{"name":"safe-disk-user"}`, Digest: "sha256:fixture", Key: "fixture-key", Operation: "upsert"}},
		"disk-handoff": {DiskMachine: &diskMachinePage{Status: store.DiskOpsStatus{MachineID: "disk-fixture", WritesEnabled: true},
			OwnershipReview: &store.DiskOwnershipResult{Ownership: root}, Operation: "handoff", Request: `{"scope":"root"}`, Digest: "sha256:fixture", Key: "fixture-key"}},
		"disk-rollback-review": {DiskMachine: &diskMachinePage{Status: store.DiskOpsStatus{MachineID: "disk-fixture"},
			OwnershipReview: &store.DiskOwnershipResult{Ownership: user}, Operation: "rollback", Request: `{"scope":"user"}`, Digest: "sha256:fixture", Key: "fixture-key"}},
		"disk-empty": {DiskMachine: &diskMachinePage{Status: store.DiskOpsStatus{MachineID: "disk-fixture"}}},
	}
}

// TestDiskMachinePageRendersInTheRequestLanguage renders every state of the
// machine disk page in each locale. Each declares the request language, the
// English page shows no Chinese, the Chinese page no English phrase, and each
// shows the catalog text of its states. Mount paths, commands, ids and
// category names are data.
func TestDiskMachinePageRendersInTheRequestLanguage(t *testing.T) {
	s, _ := newServer(t)
	measured := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC).Local().Format("2006-01-02 15:04")
	expected := map[string][]localizedText{
		"disk": {
			localized("disk.heading", "Sample-Host-1"), localized("disk.summary.usage"), localized("disk.ownership.state.local_owned"),
			localized("disk.ownership.state.handoff_pending"), localized("disk.ownership.blocker.schedule"),
			localized("disk.ownership.blocker.root_helper"), localized("disk.ownership.blocker.canary"), localized("disk.ownership.handoff_pending"),
			localized("disk.ownership.enable_command"), localized("disk.canary.incomplete", 3, 7),
			localized("disk.canary.agrees"), localized("disk.canary.differs"), localized("disk.timer.summary_age", 3600),
			localized("disk.timer.weekly"), localized("disk.timer.unknown"),
			localized("disk.alert.mount_critical", "/"), localized("disk.alert.dual_owner", localized("disk.scope.root")),
			localized("disk.alert.growth_to_full", "/data", 12.0, 30, 30.0, 4, 2.0), localized("disk.alerts.mount_missing"),
			localized("disk.alerts.cleared"), localized("disk.alerts.open"), localized("disk.alerts.ignored", 2),
			localized("disk.writes_off"), localized("disk.actions.outcomes", 2, 1, 3),
			localized("disk.growth.rate_to_full", "/data", 12.0, 30, 30.0, 4, 2.0),
			localized("disk.growth.rate_no_full", "/srv", 1.0, 30, 30.0, 4), localized("disk.growth.rate_unknown", "/var"),
			localized("disk.mounts.thresholds", 85, 93), localized("disk.level.critical"), localized("disk.level.warning"),
			localized("disk.level.healthy"), localized("disk.mounts.measured", measured),
			localized("disk.categories.status.ok"), localized("disk.categories.status.skipped"),
			localized("disk.categories.status.error"), localized("disk.categories.status.busy"),
			localized("disk.deep.report_link", measured, 3), localized("disk.deep.partial"),
			localized("disk.deep.budget"), localized("schedules.paused.monitor_only"), localized("disk.schedule.disabled"),
			localized("disk.schedule.enabled"), localized("disk.history.manual"), localized("jobs.state.succeeded"),
			localized("jobs.state.failed"), localized("disk.ownership.review_rollback"),
		},
		"disk-writes":          {localized("disk.summary.cleanup"), localized("disk.ownership.review_handoff"), localized("disk.op.cleanup"), localized("disk.deep.complete"), localized("disk.schedule.run_now")},
		"disk-monitor-only":    {localized("machine.profile.monitor_only"), localized("disk.monitor_only")},
		"disk-rollback":        {localized("disk.ownership.rollback_pending"), localized("disk.ownership.state.rollback_pending"), localized("disk.timer.observation_unknown")},
		"disk-review":          {localized("disk.op.cleanup"), localized("disk.review.summary"), localized("disk.writes_off")},
		"disk-review-apply":    {localized("disk.op.schedule"), localized("disk.review.apply"), localized("reauth.tailscale")},
		"disk-handoff":         {localized("disk.ownership.confirm_handoff"), localized("disk.ownership.type_id", "disk-fixture"), localized("disk.ownership.confirm")},
		"disk-rollback-review": {localized("disk.ownership.confirm_rollback"), localized("disk.ownership.rollback_note")},
		"disk-empty": {
			localized("disk.mounts.empty"), localized("disk.last.empty"), localized("disk.preview.empty"), localized("disk.no_policy"),
			localized("disk.schedule.empty"), localized("disk.history.empty"), localized("disk.growth.empty"), localized("disk.alerts.empty_link"),
		},
	}
	for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
		for name, data := range diskLocalePages() {
			req := httptest.NewRequest("GET", "/machines/disk-fixture/disk", nil)
			req.Header.Set("Accept-Language", string(locale))
			rec := httptest.NewRecorder()
			data.Title, data.TitleText = "Disk", localized("disk.heading", "Sample-Host-1")
			data.DiskMachine.DisplayName = "Sample-Host-1"
			s.render(rec, operatorauth.WithPrincipal(req, diskWebPrincipal(true, false, "")), "disk_machine.html", data)
			body := rec.Body.String()
			if !strings.Contains(body, "</html>") {
				t.Fatalf("%s in %s did not render: %s", name, locale, tail(body, 400))
			}
			for label, got := range map[string]string{
				"<html lang>": submatch(htmlLangRE, body), "<main lang>": submatch(mainLangRE, body),
			} {
				if got != string(locale) {
					t.Errorf("%s in %s declares %s %q", name, locale, label, got)
				}
			}
			assertOneLanguage(t, name, body, string(locale))
			text := html.UnescapeString(body)
			for _, id := range expected[name] {
				if want := mustTextOf(t, id, locale); !strings.Contains(text, want) {
					t.Errorf("%s in %s lacks %s %q", name, locale, id.ID, want)
				}
			}
		}
	}
}

// TestDiskPartialsKeepTheirIncludingPagesLanguage renders the other pages that
// include the disk page's partials. The fleet disk alerts page follows the
// request language, so its alert table does too; the device page's growth
// panel keeps the device page's language.
func TestDiskPartialsKeepTheirIncludingPagesLanguage(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "disk-partial-device")
	alerts := diskLocalePages()["disk"].DiskMachine.Status.Alerts
	for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
		req := httptest.NewRequest("GET", "/tenant/disk-alerts", nil)
		req.Header.Set("Accept-Language", string(locale))
		rec := httptest.NewRecorder()
		s.render(rec, operatorauth.WithPrincipal(req, diskWebPrincipal(true, false, "")), "disk_alerts.html",
			page{Title: "Disk alerts", Nav: "tenant-disk-alerts", DiskAlerts: &diskAlertsPage{Items: alerts}})
		body := rec.Body.String()
		if got := submatch(mainLangRE, body); got != string(locale) {
			t.Errorf("disk alerts in %s declares <main lang=%q>", locale, got)
		}
		table := body[strings.Index(body, "<table>"):strings.Index(body, "</table>")]
		assertOneLanguage(t, "disk alerts table", table, string(locale))
		for _, want := range []string{
			"<th>" + mustText(t, locale, "disk.alerts.condition") + "</th>",
			mustTextOf(t, localized("disk.alert.mount_critical", "/"), locale),
			mustTextOf(t, localized("disk.alert.mount_warning", localized("disk.alert.mount_unnamed")), locale),
			mustTextOf(t, localized("disk.alert.dual_owner", localized("disk.scope.root")), locale),
			mustText(t, locale, "disk.alerts.mount_missing"),
			mustText(t, locale, "disk.alerts.ack_review"),
		} {
			if !strings.Contains(html.UnescapeString(body), want) {
				t.Errorf("disk alerts in %s lacks %q", locale, want)
			}
		}

		device := getWithLanguage(t, s, "/machines/"+id, nil, string(locale)).Body.String()
		heading := `<div class="panel"><h2>` + mustText(t, locale, "disk.growth.heading") + `</h2>`
		if !strings.Contains(device, heading) || !strings.Contains(device, mustText(t, locale, "disk.growth.empty")) {
			t.Errorf("device page in %s lost its disk growth panel or shows it in another language", locale)
		}
	}
}
