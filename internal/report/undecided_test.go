package report

import (
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/state"
)

// leadCases are devices whose judge reason has to win over an equal finding:
// two expired sign-ins, a critical disk next to a missing declared output, and
// an expiring sign-in listed after an equal OpenClaw finding the judge does not
// promote. other is a finding a decision can cover without touching the lead.
func leadCases() []struct {
	name, lead, other string
	facts             state.Facts
} {
	healthy := func() state.Facts {
		return state.Facts{
			Now: now, EverCheckedIn: true, LastCheckinReceived: now.Add(-30 * time.Second),
			CheckinInterval: state.CheckinInterval, HasObservation: true, LastObservation: now.Add(-2 * time.Minute),
			DiskFreeBytes: 500 << 30, DiskTotalBytes: 1000 << 30,
			OpenClawObserved: true, OpenClawPresent: true, OpenClawRunning: true, OpenClawProcessScan: "complete",
			HasTaskSignal: true, LastTaskEnded: now.Add(-10 * time.Minute),
		}
	}
	claudeExpired, codexExpired, soon := now.Add(-72*time.Hour), now.Add(-48*time.Hour), now.Add(3*time.Hour)
	signins := healthy()
	signins.Credentials = []state.CredFact{
		{Provider: "claude", Status: "expired", ExpiresAt: &claudeExpired, Lifetime: 8 * time.Hour},
		{Provider: "codex", Status: "expired", ExpiresAt: &codexExpired, Lifetime: 8 * time.Hour},
	}
	disk := healthy()
	disk.DiskFreeBytes, disk.DiskTotalBytes = 17<<30, 512<<30
	disk.Artifacts = []state.ArtifactFact{{Unit: "export.service", Artifact: "/var/lib/export/out.json", Why: "the nightly export", MaxAge: 26 * time.Hour, Checked: true}}
	scan := healthy()
	scan.OpenClawRunning, scan.OpenClawProcessScan, scan.OpenClawRunReason = false, "unavailable", "process scan unavailable"
	scan.Credentials = []state.CredFact{{Provider: "claude", Status: "expires_soon", ExpiresAt: &soon}}
	scan.RecentOOMKills = 1
	return []struct {
		name, lead, other string
		facts             state.Facts
	}{
		{"equal sign-ins", "credential|credential.health|claude", "credential|credential.health|codex", signins},
		{"disk and missing output", "disk|disk.space|", "workload|workload.artifact|export.service\x1f/var/lib/export/out.json", disk},
		{"lead after an equal finding", "credential|credential.health|claude", "memory|memory.oom|", scan},
	}
}

func findingByKey(t *testing.T, findings []state.Finding, key string) state.Finding {
	t.Helper()
	for _, f := range findings {
		if f.Key() == key {
			return f
		}
	}
	t.Fatalf("no finding %s in %+v", key, findings)
	return state.Finding{}
}

func lineTexts(in Input) []string {
	var texts []string
	for _, l := range collect(in) {
		texts = append(texts, l.text)
	}
	return texts
}

// TestReportCauseNamesTheJudgeLead keeps the status line's cause on the
// finding the dashboard and the device's assessment name, with and without a
// decision on another finding of the device.
func TestReportCauseNamesTheJudgeLead(t *testing.T) {
	for _, tc := range leadCases() {
		t.Run(tc.name, func(t *testing.T) {
			j := state.Derive(tc.facts)
			lead, other := findingByKey(t, j.Findings, tc.lead), findingByKey(t, j.Findings, tc.other)
			if j.Reason != lead.Message {
				t.Fatalf("reason = %q, want the lead %q", j.Reason, lead.Message)
			}
			m := Machine{ID: "alpha", DisplayName: "alpha", State: j.State, Reason: j.Reason, StateSince: now,
				Changed: true, PreviousState: state.Online, Findings: j.Findings, Facts: &tc.facts}
			for _, want := range []string{"alpha online → degraded: " + lead.Message, "alpha online → degraded: " + lead.Message + " (+1 acknowledged or deferred)"} {
				in := base()
				in.Machines = []Machine{m}
				if got := lineTexts(in); len(got) == 0 || got[0] != want {
					t.Errorf("lines = %q, want first %q", got, want)
				}
				m.Decided = map[string]bool{other.Key(): true}
			}
		})
	}
}

// TestEveryUndecidedFindingIsNamedOnce: the daily report states each undecided
// finding of a reporting device once — as the cause of its status line, as a
// sign-in or silent-failure line, or as its own "name — message" line — and
// never a decided or advisory one.
func TestEveryUndecidedFindingIsNamedOnce(t *testing.T) {
	stale := state.Finding{Kind: "agent", Code: "agent.observation-stale", Severity: 2, Message: "observations stopped 40 min ago"}
	disk := state.Finding{Kind: "disk", Code: "disk.space", Severity: 3, Message: "Only 3% of disk free"}
	lowDisk := state.Finding{Kind: "disk", Code: "disk.space", Severity: 2, Message: "Only 11% of disk free"}
	output := state.Finding{Kind: "workload", Code: "workload.artifact", Subject: "export", Severity: 3, Message: "export output is missing"}
	scan := state.Finding{Kind: "workload", Code: "workload.openclaw", Severity: 2, Message: "OpenClaw is not running; the process scan is unavailable"}
	expired := state.Finding{Kind: "credential", Code: "credential.health", Subject: "claude", Severity: 3, Message: "claude sign-in expired 3d ago"}
	failed := state.Finding{Kind: "credential", Code: "credential.health", Subject: "codex", Severity: 3, Message: "codex sign-in failed"}
	oom := state.Finding{Kind: "memory", Code: "memory.oom", Severity: 2, Message: "processes were killed for lack of memory"}
	note := state.Finding{Kind: "clock", Code: "clock.skew", Severity: 2, Advisory: true, Message: "clock is 3 min ahead"}
	twin := state.Finding{Kind: "machine", Code: "machine.reboot-loop", Severity: 2, Message: oom.Message}
	claudeExpired := time.Date(2026, 8, 31, 0, 0, 0, 0, time.UTC)
	signins := &state.Facts{Credentials: []state.CredFact{
		{Provider: "claude", Status: "expired", ExpiresAt: &claudeExpired, Lifetime: 8 * time.Hour},
		{Provider: "codex", Status: "failed"},
	}}
	degraded := func(reason string, findings ...state.Finding) Machine {
		return Machine{ID: "alpha", DisplayName: "alpha", State: state.Degraded, Reason: reason, StateSince: now.Add(-time.Hour), Findings: findings}
	}
	changed := func(m Machine, previous state.State) Machine {
		m.Changed, m.PreviousState = true, previous
		return m
	}
	decided := func(m Machine, findings ...state.Finding) Machine {
		m.Decided = map[string]bool{}
		for _, f := range findings {
			m.Decided[f.Key()] = true
		}
		return m
	}
	online := Machine{ID: "alpha", DisplayName: "alpha", State: state.Online, Reason: "checked in 30s ago", StateSince: now.Add(-time.Hour), Findings: []state.Finding{scan, note}}
	withSignins := degraded(expired.Message, stale, lowDisk, expired, failed, oom, note)
	withSignins.Facts = signins
	conflict := state.Derive(state.Facts{Conflict: true})
	for _, tc := range []struct {
		name string
		m    Machine
		want []string
	}{
		{"changed to degraded", changed(degraded(disk.Message, stale, disk, oom, note), state.Online), []string{
			"alpha online → degraded: Only 3% of disk free", "alpha — observations stopped 40 min ago", "alpha — processes were killed for lack of memory"}},
		{"changed to degraded with a decision", decided(changed(degraded(disk.Message, stale, disk, oom, note), state.Online), oom), []string{
			"alpha online → degraded: Only 3% of disk free (+1 acknowledged or deferred)", "alpha — observations stopped 40 min ago"}},
		{"changed with the lead decided", decided(changed(degraded(disk.Message, stale, disk, oom, note), state.Online), disk), []string{
			"alpha online → degraded: observations stopped 40 min ago (+1 acknowledged or deferred)", "alpha — processes were killed for lack of memory"}},
		{"recovered", changed(online, state.Unreachable), []string{
			"alpha recovered (was unreachable)", "alpha — OpenClaw is not running; the process scan is unavailable"}},
		{"first check-in", changed(online, ""), []string{
			"alpha checked in for the first time", "alpha — OpenClaw is not running; the process scan is unavailable"}},
		{"recovered with the finding decided", decided(changed(online, state.Unreachable), scan), []string{
			"alpha recovered (was unreachable)"}},
		{"unchanged with sign-in lines", withSignins, []string{
			"alpha claude sign-in expired (since Aug 31)", "alpha — observations stopped 40 min ago", "alpha — Only 11% of disk free",
			"alpha — codex sign-in failed", "alpha — processes were killed for lack of memory"}},
		{"unchanged with sign-in lines and decisions", decided(withSignins, lowDisk, failed), []string{
			"alpha claude sign-in expired (since Aug 31) (+2 acknowledged or deferred)", "alpha — observations stopped 40 min ago",
			"alpha — processes were killed for lack of memory"}},
		{"unchanged with a silent failure and the lead", degraded(disk.Message, disk, output), []string{
			"alpha — export output is missing", "alpha — Only 3% of disk free"}},
		{"unchanged without sign-in or silent-failure lines", degraded(disk.Message, stale, disk, oom, note), []string{
			"alpha degraded: Only 3% of disk free", "alpha — observations stopped 40 min ago", "alpha — processes were killed for lack of memory"}},
		{"unchanged with every other finding decided", decided(degraded(disk.Message, stale, disk, oom, note), stale, oom), []string{
			"alpha degraded: Only 3% of disk free (+2 acknowledged or deferred)"}},
		{"one line per message", changed(degraded(disk.Message, disk, oom, twin), state.Online), []string{
			"alpha online → degraded: Only 3% of disk free", "alpha — processes were killed for lack of memory"}},
		{"identity conflict", Machine{ID: "alpha", DisplayName: "alpha", State: conflict.State, Reason: conflict.Reason, StateSince: now.Add(-time.Hour), Findings: conflict.Findings}, []string{
			"alpha: " + conflict.Reason}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := base()
			in.Machines = []Machine{tc.m}
			if got := lineTexts(in); !slices.Equal(got, tc.want) {
				t.Errorf("got %q\nwant %q", got, tc.want)
			}
		})
	}
}

// TestUndecidedLinesFollowTheDeviceLine keeps a device's own lines after the
// line that names its state, and lists them when the Hub blinked and the
// recovery line is left out.
func TestUndecidedLinesFollowTheDeviceLine(t *testing.T) {
	stale := state.Finding{Kind: "agent", Code: "agent.observation-stale", Severity: 2, Message: "observations stopped 40 min ago"}
	disk := state.Finding{Kind: "disk", Code: "disk.space", Severity: 3, Message: "Only 3% of disk free"}
	scan := state.Finding{Kind: "workload", Code: "workload.openclaw", Severity: 2, Message: "OpenClaw is not running; the process scan is unavailable"}
	in := base()
	in.Machines = []Machine{
		{ID: "alpha", DisplayName: "alpha", State: state.Degraded, Reason: disk.Message, StateSince: now.Add(-time.Hour), Findings: []state.Finding{stale, disk}},
		{ID: "bravo", DisplayName: "bravo", State: state.Online, Reason: "checked in 30s ago", StateSince: now.Add(-time.Hour), Changed: true, PreviousState: state.Degraded, Findings: []state.Finding{scan}},
	}
	const want = "5/5 reporting\n" +
		"alpha degraded: Only 3% of disk free\n" +
		"alpha — observations stopped 40 min ago\n" +
		"bravo recovered (was degraded)\n" +
		"bravo — OpenClaw is not running; the process scan is unavailable\n"
	if got := Render(in); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}

	in.Machines = []Machine{
		{ID: "bravo", DisplayName: "bravo", State: state.Online, Reason: "checked in 30s ago", StateSince: now, Changed: true, PreviousState: state.Unreachable,
			Findings: []state.Finding{scan}, Outages: []Outage{{EnteredAt: now.Add(-time.Hour)}}},
		{ID: "charlie", DisplayName: "charlie", State: state.Online, Reason: "checked in 30s ago", StateSince: now.Add(-48 * time.Hour),
			Outages: []Outage{{EnteredAt: now.Add(-time.Hour)}}},
	}
	got := lineTexts(in)
	if len(got) != 2 || !strings.Contains(got[0], "the Hub marked them unreachable") || got[1] != "bravo — OpenClaw is not running; the process scan is unavailable" {
		t.Errorf("after a Hub blink: %q", got)
	}
}

// A device's own words stay on the device's line: a credential note with
// control, format and line-separator characters, as the judge's lead and as an
// undecided finding next to a disk lead, adds no line and no such character.
func TestDeviceTextStaysOnItsReportLine(t *testing.T) {
	note := "invalid token\u202eshape\x1b[2J\u2028alpha recovered\nbravo\a"
	healthy := state.Facts{
		Now: now, EverCheckedIn: true, LastCheckinReceived: now.Add(-30 * time.Second),
		CheckinInterval: state.CheckinInterval, HasObservation: true, LastObservation: now.Add(-2 * time.Minute),
		DiskFreeBytes: 500 << 30, DiskTotalBytes: 1000 << 30,
		OpenClawObserved: true, OpenClawPresent: true, OpenClawRunning: true, OpenClawProcessScan: "complete",
		HasTaskSignal: true, LastTaskEnded: now.Add(-10 * time.Minute),
		Credentials: []state.CredFact{{Provider: "claude", Source: "claude-automation", Status: "failed", Note: note}},
	}
	lowDisk := healthy
	lowDisk.DiskFreeBytes = 100 << 20
	for _, tc := range []struct {
		name  string
		facts state.Facts
		lines int
	}{{"lead", healthy, 2}, {"undecided", lowDisk, 3}} {
		j := state.Derive(tc.facts)
		in := base()
		in.Machines = []Machine{{ID: "alpha", DisplayName: "alpha", State: j.State, Reason: j.Reason, StateSince: now.Add(-time.Hour), Findings: j.Findings}}
		got := Render(in)
		if n := strings.Count(got, "\n"); n != tc.lines || !strings.Contains(got, "invalid token\uFFFDshape\uFFFD[2J\uFFFDalpha recovered\uFFFDbravo\uFFFD") {
			t.Errorf("%s: %d lines, want %d:\n%q", tc.name, n, tc.lines, got)
		}
		for _, r := range got {
			if r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029') {
				t.Errorf("%s: report carries %U:\n%q", tc.name, r, got)
			}
		}
	}
}
