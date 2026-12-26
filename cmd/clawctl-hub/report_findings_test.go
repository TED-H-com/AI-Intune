package main

import (
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/expect"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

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
				transition := id + " first checked in degraded: " + one + suffix + "\n"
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
				const cause = ": Workload output problem · one.service / /var/lib/sample/one — open, the device is not reporting, +2 more open" + suffix + "\n"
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
	until := now.Add(time.Hour)
	r := store.FindingRequest{ItemIDs: []int64{items[0].ItemID}, Decision: "acknowledged", Reason: "Check later", Until: &until}
	p, err := st.PreviewFindings(r)
	if err != nil {
		t.Fatal(err)
	}
	r.PreviewDigest = p.PreviewDigest
	if _, err := st.ApplyFindings(r, "first", store.AuditEntry{AuthSubject: "sample-operator"}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordObservation(id, model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: now}, now); err != nil {
		t.Fatal(err)
	}
	got, err := h.buildReport(now, first.Add(-time.Hour))
	const want = "sample-host-1 first checked in degraded: Missing or stale observation — absent now, clears after five minutes of absence (+1 acknowledged or deferred)\n"
	if err != nil || !strings.Contains(got, want) {
		t.Errorf("got %q, want %q: %v", got, want, err)
	}
}
