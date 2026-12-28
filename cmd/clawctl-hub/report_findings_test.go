package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/expect"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestUnknownAgentRestartsInFindingsAndReport(t *testing.T) {
	f := newJobsFixture(t, "sample-device")
	h := &hub{store: f.store}
	h.operatorRoutes(f.mux)
	now := f.store.Now().UTC().Truncate(time.Second)
	for i := range 6 {
		at := now.Add(time.Duration(i-5) * 2 * time.Minute)
		c := model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: at, AgentStartedAt: at, AgentSeq: int64(i + 1)}
		if err := f.store.RecordCheckin(f.machine.id, c, at); err != nil {
			t.Fatal(err)
		}
	}
	for _, at := range []time.Time{now.Add(-6 * time.Minute), now} {
		if err := f.store.ReconcileFleet(at); err != nil {
			t.Fatal(err)
		}
	}
	base, deps := reportCLIServer(t, f)
	var out bytes.Buffer
	if err := runFindingsCommandWithDeps(t.Context(), []string{"list", "--hub-url", base}, &out, &out, deps); err != nil {
		t.Fatal(err)
	}
	report, err := h.buildReport(now, now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	const want = "The agent restarted 6 times in an hour; restart cause unknown"
	for name, text := range map[string]string{"findings list": out.String(), "daily report": report} {
		if !strings.Contains(text, want) || strings.Contains(text, "crash-loop") {
			t.Errorf("%s should show %q without a crash-loop claim", name, want)
		}
	}
}

func TestSystemdRestartCountInDailyReport(t *testing.T) {
	f := newJobsFixture(t, "sample-device")
	h := &hub{store: f.store}
	now := f.store.Now().UTC().Truncate(time.Second)
	for i := range 3 {
		at := now.Add(time.Duration(i-2) * time.Minute)
		c := model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: at, AgentStartedAt: at, AgentSeq: 1}
		if err := f.store.RecordCheckin(f.machine.id, c, at); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		count int
		want  string
	}{
		{1, "The agent restarted 3 times in an hour; crash-loop (systemd restarted it once)"},
		{2, "The agent restarted 3 times in an hour; crash-loop (systemd restarted it 2 times)"},
	} {
		at := now.Add(time.Duration(tt.count-2) * time.Minute)
		if err := f.store.RecordObservation(f.machine.id, model.ObservationBatch{
			SchemaVersion: model.SchemaVersion, MeasuredAt: at,
			Systemd: []model.Unit{{Name: "clawctl-agent.service", Present: true, Measured: true, NRestarts: tt.count}},
		}, at); err != nil {
			t.Fatal(err)
		}
		report, err := h.buildReport(now, now.Add(-time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(report, tt.want) {
			t.Errorf("daily report missing %q", tt.want)
		}
	}
}

func TestBuildReportFindings(t *testing.T) {
	for _, kind := range []string{"workload", "credential", "unreachable"} {
		t.Run(kind, func(t *testing.T) {
			h := newHub(t, "")
			st := h.store
			now := st.Now().UTC().Truncate(time.Second)
			const id = "sample-host-1"
			const other = "sample-host-2"
			if kind == "unreachable" {
				now = now.Add(-12 * time.Minute)
			}
			first := now.Add(-6 * time.Minute)
			for _, name := range []string{id, other} {
				if err := st.UpsertMachine(store.Machine{MachineID: name, DisplayName: name, CreatedAt: first.Add(-time.Hour)}); err != nil {
					t.Fatal(err)
				}
			}
			rules := &expect.Set{Configured: true}
			for _, name := range []string{"one", "two", "three"} {
				rules.Rules = append(rules.Rules, model.Expectation{Machine: id, Unit: name + ".service", Artifact: "/var/lib/sample/" + name, Why: "Check output", MaxAgeSeconds: 600})
				if kind == "credential" {
					break
				}
			}
			st.SetExpectations(rules)
			if err := st.PublishExpectationsPolicy(first.Add(-time.Hour)); err != nil {
				t.Fatal(err)
			}
			policy, err := st.CurrentWorkloadPolicyToken(id)
			if err != nil {
				t.Fatal(err)
			}
			b := model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: first, WorkloadPolicyToken: policy}
			for i, rule := range rules.Rules {
				a := model.ArtifactCheck{Unit: rule.Unit, Artifact: rule.Artifact}
				if kind == "workload" && i != 2 {
					a.Err = "unreadable"
				}
				b.Artifacts = append(b.Artifacts, a)
			}
			if kind == "credential" {
				past := first.Add(-48 * time.Hour)
				b.Credentials = []model.Credential{{Provider: "codex", Status: model.CredExpired, ExpiresAt: &past}}
			}
			if err := st.RecordObservation(id, b, first); err != nil {
				t.Fatal(err)
			}
			for _, at := range []time.Time{first, now} {
				for _, name := range []string{id, other} {
					if err := st.RecordCheckin(name, model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: at, DiskFreeBytes: 50 << 30, DiskTotalBytes: 100 << 30}, at); err != nil {
						t.Fatal(err)
					}
				}
				if err := st.ReconcileFleet(at); err != nil {
					t.Fatal(err)
				}
			}
			if kind == "unreachable" {
				for _, at := range []time.Time{now.Add(6 * time.Minute), now.Add(12 * time.Minute)} {
					if err := st.RecordCheckin(other, model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: at}, at); err != nil {
						t.Fatal(err)
					}
					if err := st.ReconcileFleet(at); err != nil {
						t.Fatal(err)
					}
				}
				now = now.Add(12 * time.Minute)
			}
			report := func(changed bool) string {
				t.Helper()
				since := now
				if changed {
					since = first.Add(-time.Hour)
				}
				text, err := h.buildReport(now, since)
				if err != nil {
					t.Fatal(err)
				}
				return text
			}
			before := report(false)
			items, _, _, err := st.ListFindings(now, store.FindingFilter{Machine: id})
			if err != nil {
				t.Fatal(err)
			}
			decide := func(key, decision string, ids ...int64) {
				t.Helper()
				until := now.Add(time.Hour)
				req := store.FindingRequest{Reason: "Check later", Decision: decision, ItemIDs: ids, Until: &until}
				preview, err := st.PreviewFindings(req)
				if err != nil {
					t.Fatal(err)
				}
				req.PreviewDigest = preview.PreviewDigest
				if _, err := st.ApplyFindings(req, key, store.AuditEntry{AuthSubject: "sample-operator"}); err != nil {
					t.Fatal(err)
				}
			}
			var selected int64
			var rest []int64
			decision := "deferred"
			messages := make(map[string]string)
			for _, item := range items {
				unit, _, _ := strings.Cut(item.Subject, "\x1f")
				messages[unit] = item.Message
				switch {
				case kind == "workload" && unit == "three.service",
					kind == "credential" && item.Code == "credential.health",
					kind == "unreachable" && item.Code == "reachability.unreachable":
					selected = item.ItemID
				default:
					rest = append(rest, item.ItemID)
				}
			}
			if kind == "unreachable" {
				decision = "acknowledged"
			}
			if selected == 0 || len(rest) == 0 {
				t.Fatalf("selected %d, remaining %d", selected, len(rest))
			}
			decide("first", decision, selected)
			changed, steady := report(true), report(false)
			const suffix = " (+1 acknowledged or deferred)"
			switch kind {
			case "workload":
				one, two := messages["one.service"], messages["two.service"]
				transition := id + " started reporting, now degraded: " + one + suffix + "\n"
				lines := id + " — " + one + suffix + "\n" + id + " — " + two + "\n"
				if one == "" || two == "" || !strings.Contains(changed, transition) || strings.Contains(changed, "three.service") ||
					!strings.Contains(steady, lines) || strings.Contains(steady, "three.service") || strings.Count(steady, suffix) != 1 {
					t.Errorf("changed %q steady %q", changed, steady)
				}
			case "credential":
				if !strings.Contains(before, "codex sign-in expired") || strings.Contains(steady, "codex") || !strings.Contains(steady, "one.service") || !strings.Contains(steady, suffix) {
					t.Errorf("before %q steady %q", before, steady)
				}
			case "unreachable":
				const cause = " (1 acknowledged or deferred); Workload output problem · one.service / /var/lib/sample/one — open, the device is not reporting, +2 more open\n"
				if !strings.Contains(steady, id+" unreachable"+cause) || !strings.Contains(changed, id+" degraded → unreachable"+cause) {
					t.Errorf("changed %q steady %q", changed, steady)
				}
			}
			ov, err := st.Overview(now)
			if err != nil {
				t.Fatal(err)
			}
			var neighborLine string
			for _, m := range ov.Machines {
				if m.MachineID == other && m.State == state.Degraded {
					neighborLine = other + " degraded: " + m.Reason + "\n"
				}
			}
			if neighborLine == "" || !strings.Contains(before, neighborLine) || !strings.Contains(steady, neighborLine) {
				t.Errorf("undecided neighbor changed: %q %q", before, steady)
			}
			decide("remaining", "deferred", rest...)
			if folded := report(false); !strings.Contains(folded, "Acknowledged or deferred: "+id+"\n") {
				t.Errorf("missing fold %q", folded)
			}
		})
	}
}

func TestBuildReportClearingCause(t *testing.T) {
	h := newHub(t, "")
	st := h.store
	now := st.Now().UTC().Truncate(time.Second)
	const id = "sample-host-1"
	first := now.Add(-6 * time.Minute)
	if err := st.UpsertMachine(store.Machine{MachineID: id, DisplayName: id, CreatedAt: first.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Time{first, now} {
		c := model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: at, DiskFreeBytes: 10 << 30, DiskTotalBytes: 100 << 30}
		if err := st.RecordCheckin(id, c, at); err != nil {
			t.Fatal(err)
		}
		if err := st.ReconcileFleet(at); err != nil {
			t.Fatal(err)
		}
	}
	items, _, _, err := st.ListFindings(now, store.FindingFilter{Code: "disk.space"})
	if err != nil || len(items) != 1 {
		t.Fatal("disk item", err)
	}
	acknowledgeReportItems(t, st, items)
	if err := st.RecordObservation(id, model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: now}, now); err != nil {
		t.Fatal(err)
	}
	got, err := h.buildReport(now, first.Add(-time.Hour))
	const want = "sample-host-1 started reporting, now degraded (1 acknowledged or deferred); Missing or stale observation — absent now, clears after five minutes of absence\n"
	if err != nil || !strings.Contains(got, want) {
		t.Errorf("got %q, want %q: %v", got, want, err)
	}
	// Once a pass has timed the absence, the line says when the item clears,
	// as Attention does.
	if err := st.ReconcileFleet(now); err != nil {
		t.Fatal(err)
	}
	items, _, _, err = st.ListFindings(now, store.FindingFilter{Status: "needs-action"})
	if err != nil || len(items) != 1 || items[0].ClearsAfter == nil {
		t.Fatalf("clearing item %+v: %v", items, err)
	}
	got, err = h.buildReport(now, first.Add(-time.Hour))
	timed := "sample-host-1 started reporting, now degraded (1 acknowledged or deferred); Missing or stale observation — absent now, clears after " +
		items[0].ClearsAfter.UTC().Format("15:04 MST") + " if it stays absent\n"
	if err != nil || !strings.Contains(got, timed) || !items[0].ClearsAfter.Equal(now.Add(5*time.Minute)) {
		t.Errorf("got %q, want %q (clears after %v): %v", got, timed, items[0].ClearsAfter, err)
	}
}

func acknowledgeReportItems(t *testing.T, st *store.Store, items []store.FindingItem) {
	t.Helper()
	until := st.Now().Add(time.Hour)
	r := store.FindingRequest{Decision: "acknowledged", Reason: "Check later", Until: &until}
	for _, item := range items {
		r.ItemIDs = append(r.ItemIDs, item.ItemID)
	}
	p, err := st.PreviewFindings(r)
	if err != nil {
		t.Fatal(err)
	}
	r.PreviewDigest = p.PreviewDigest
	if _, err := st.ApplyFindings(r, "first", store.AuditEntry{AuthSubject: "sample-operator"}); err != nil {
		t.Fatal(err)
	}
}

func TestBuildReportConfirmingAndClearing(t *testing.T) {
	h := newHub(t, "")
	st := h.store
	const id = "sample-host-1"
	now := st.Now().UTC().Truncate(time.Second)
	first := now.Add(-6 * time.Minute)
	if err := st.UpsertMachine(store.Machine{MachineID: id, DisplayName: id, CreatedAt: first.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	creds := []model.Credential{
		{Provider: "claude", Status: model.CredExpired},
		{Provider: "codex", Status: model.CredExpired},
		{Provider: "gemini", Status: model.CredExpired},
		{Provider: "grok", Status: model.CredExpired},
	}
	tick := func(at time.Time, free int64) {
		t.Helper()
		c := model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: at, DiskFreeBytes: free << 30, DiskTotalBytes: 100 << 30}
		if err := st.RecordCheckin(id, c, at); err != nil {
			t.Fatal(err)
		}
		b := model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: at, Credentials: creds}
		if err := st.RecordObservation(id, b, at); err != nil {
			t.Fatal(err)
		}
		if err := st.ReconcileFleet(at); err != nil {
			t.Fatal(err)
		}
	}
	tick(first, 50)
	tick(now, 50)
	items, _, _, err := st.ListFindings(now, store.FindingFilter{})
	if err != nil || len(items) != 4 {
		t.Fatalf("open items=%d: %v", len(items), err)
	}
	acknowledgeReportItems(t, st, items)

	// Two sign-ins recover as a new low disk finding enters confirmation.
	creds[0].Status, creds[1].Status = model.CredConfigured, model.CredConfigured
	at := now.Add(time.Minute)
	tick(at, 10)
	items, counts, _, err := st.ListFindings(at, store.FindingFilter{})
	if err != nil {
		t.Fatal(err)
	}
	clearing := 0
	for _, item := range items {
		if item.EvidenceState == "clearing" {
			clearing++
		}
	}
	if counts.Quiet != 4 || counts.Confirming != 1 || counts.NeedsAction != 0 || clearing != 2 {
		t.Fatalf("counts=%+v clearing=%d", counts, clearing)
	}
	got, err := h.buildReport(at, first.Add(-time.Hour))
	const want = "1/1 reporting · degraded 1 · acknowledged or deferred 1\n" +
		"sample-host-1 started reporting, now degraded: Only 10% of disk free (+4 acknowledged or deferred)\n" +
		"Acknowledged or deferred: sample-host-1\n"
	if err != nil || got != want {
		t.Errorf("got %q, want %q: %v", got, want, err)
	}
}
