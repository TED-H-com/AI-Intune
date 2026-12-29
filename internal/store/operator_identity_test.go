package store

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

func identityFixture(t *testing.T) (*Store, string, time.Time) {
	t.Helper()
	s := newTestStore(t)
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	s.nowFn = func() time.Time { return now }
	id := mustEnroll(t, s, "sample-host-1", now.Add(-time.Hour))
	recordIdentityLatchObservation(t, s, id, identityLatchA, now.Add(-2*time.Minute))
	recordIdentityLatchObservation(t, s, id, identityLatchB, now.Add(-time.Minute))
	return s, id, now
}

func identityRequest(t *testing.T, s *Store, id, keep string) OperatorMachineIdentityRequest {
	t.Helper()
	p, err := s.PreviewOperatorMachineIdentity(id, keep)
	if err != nil {
		t.Fatal(err)
	}
	return OperatorMachineIdentityRequest{MachineID: id, KeptHint: p.KeptHint, ConfirmDisplayName: p.DisplayName, PreviewDigest: p.PreviewDigest, Reason: "Rebuilt", IdempotencyKey: "sample-request", RequestDigest: digestOf(p.PreviewDigest), Audit: AuditEntry{AuthSubject: "sample-operator"}}
}

func TestIdentityAcceptanceHistory(t *testing.T) {
	s, id, now := identityFixture(t)
	if err := s.RecordCheckin(id, model.Checkin{SentAt: now.Add(-time.Hour)}, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	p, err := s.PreviewOperatorMachineIdentity(id, "")
	if err != nil || p.KeptHint != identityLatchB || !p.UnreachableAfter || len(p.Hints) != 2 || p.Hints[1].ReportCount != 1 || !p.Hints[1].FromRegistry || !p.Hints[1].Active || !p.Hints[0].Active {
		t.Fatalf("preview evidence incorrect: %+v, %v", p, err)
	}
	req := identityRequest(t, s, id, identityLatchB)
	recordIdentityLatchObservation(t, s, id, identityLatchB, now)
	before := identityLatchCounts(t, s, id)
	r, err := s.ApplyOperatorMachineIdentity(req)
	if err != nil || r.Replayed || r.KeptHint != identityLatchB {
		t.Fatalf("kept report invalidated preview: %v", err)
	}
	if after := identityLatchCounts(t, s, id); !reflect.DeepEqual(before, after) {
		t.Fatal("decision changed hint history")
	}
	m, err := s.GetMachine(id)
	if err != nil || m.MachineIDHint != identityLatchB {
		t.Fatalf("registry did not follow kept hint: %v", err)
	}
	if n := countRows(t, s, "SELECT COUNT(*) FROM audit_log WHERE action='identity-accept' AND machine_id=? AND subject=? AND reason=? AND request_digest=? AND idempotency_key=? AND outcome='ok'", id, req.KeptHint, req.Reason, req.RequestDigest, req.IdempotencyKey); n != 1 {
		t.Fatalf("matching audit entries = %d, want 1", n)
	}
	check := func(at time.Time, want bool, kept string) {
		t.Helper()
		facts, err := s.Facts(id, at)
		if err != nil || facts.Conflict != want {
			t.Fatalf("at %v conflict=%t want %t, err=%v", at, facts.Conflict, want, err)
		}
		d, err := s.Detail(id, at)
		if err != nil {
			t.Fatal(err)
		}
		if kept == "" && d.IdentityDecision != nil || kept != "" && (d.IdentityDecision == nil || d.IdentityDecision.KeptHint != kept || d.IdentityDecision.Actor != "sample-operator" || !d.IdentityDecision.DecidedAt.Equal(now)) {
			t.Fatalf("decision at %v: %+v", at, d.IdentityDecision)
		}
		for _, h := range d.IdentityHints {
			if h.Active != (want || h.Hint == kept) {
				t.Fatalf("hint at %v: %+v", at, h)
			}
		}
	}
	check(now, false, identityLatchB)
	recordIdentityLatchObservation(t, s, id, identityLatchB, now.Add(time.Second))
	check(now.Add(time.Second), false, identityLatchB)
	recordIdentityLatchObservation(t, s, id, identityLatchA, now.Add(3*time.Second))
	recordIdentityLatchObservation(t, s, id, identityLatchA, now.Add(4*time.Second))
	check(now.Add(-time.Second), true, "")
	check(now.Add(2*time.Second), false, identityLatchB)
	check(now.Add(3*time.Second), true, identityLatchB)
	if n := countRows(t, s, "SELECT COUNT(*) FROM machine_identity_reappearances WHERE machine_id=? AND hint=?", id, identityLatchA); n != 1 {
		t.Fatalf("reappearances = %d", n)
	}
	if replay, err := s.ApplyOperatorMachineIdentity(req); err != nil || !replay.Replayed {
		t.Fatalf("replay: %v", err)
	}
	check(now.Add(4*time.Second), true, identityLatchB)
	if countRows(t, s, "SELECT COUNT(*) FROM audit_log WHERE action='identity-accept'") != 1 {
		t.Fatal("duplicate audit")
	}
	// Both decisions have the same clock. Only the second one's reports count.
	second := identityRequest(t, s, id, identityLatchA)
	second.IdempotencyKey = "second"
	if _, err := s.ApplyOperatorMachineIdentity(second); err != nil {
		t.Fatal(err)
	}
	check(now.Add(4*time.Second), false, identityLatchA)
}

func TestIdentityAcceptanceWriteOrder(t *testing.T) {
	for _, tc := range []struct {
		name, hint string
		delay      time.Duration
	}{
		{"earlier", identityLatchA, -3 * time.Minute}, {"equal", identityLatchA, 0}, {"new", "cccccccccccc", time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, id, now := identityFixture(t)
			if _, err := s.ApplyOperatorMachineIdentity(identityRequest(t, s, id, identityLatchB)); err != nil {
				t.Fatal(err)
			}
			recordIdentityLatchObservation(t, s, id, tc.hint, now.Add(tc.delay))
			facts, err := s.Facts(id, now.Add(time.Minute))
			if err != nil || !facts.Conflict {
				t.Fatalf("missing conflict for report written after decision: %v", err)
			}
		})
	}
}

func TestIdentityAcceptanceRefusals(t *testing.T) {
	for _, tc := range []struct{ name, code string }{
		{"empty", OperatorCodeIdentityHintInvalid}, {"unknown", OperatorCodeIdentityHintInvalid}, {"no conflict", OperatorCodeIdentityNoConflict}, {"retired", OperatorCodeMachineRetired}, {"stale count", OperatorCodePreviewStale}, {"stale hint", OperatorCodePreviewStale}, {"registry", OperatorCodePreviewStale}, {"confirmation", OperatorCodeConfirmationMismatch}, {"reason", OperatorCodeReasonRequired}, {"digest", OperatorCodePreviewRequired}, {"key", OperatorCodeIdempotencyKeyRequired}, {"audit failure", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, id, now := identityFixture(t)
			req := identityRequest(t, s, id, identityLatchB)
			switch tc.name {
			case "empty":
				req.KeptHint = ""
			case "unknown":
				req.KeptHint = "cccccccccccc"
			case "no conflict":
				if _, err := s.ApplyOperatorMachineIdentity(req); err != nil {
					t.Fatal(err)
				}
				req.IdempotencyKey = "another"
			case "retired":
				if err := s.RetireMachine(id, now); err != nil {
					t.Fatal(err)
				}
			case "stale count":
				recordIdentityLatchObservation(t, s, id, identityLatchA, now.Add(-2*time.Minute))
			case "stale hint":
				recordIdentityLatchObservation(t, s, id, "cccccccccccc", now)
			case "registry":
				if _, err := s.DB().Exec("UPDATE machine_registry SET machine_id_hint=? WHERE machine_id=?", identityLatchB, id); err != nil {
					t.Fatal(err)
				}
			case "confirmation":
				req.ConfirmDisplayName = "sample-host-2"
			case "reason":
				req.Reason = " "
			case "digest":
				req.PreviewDigest = ""
			case "key":
				req.IdempotencyKey = ""
			case "audit failure":
				if _, err := s.DB().Exec("CREATE TRIGGER refuse_audit BEFORE INSERT ON audit_log BEGIN SELECT RAISE(ABORT,'audit failed'); END"); err != nil {
					t.Fatal(err)
				}
			}
			snapshot := func() []string {
				t.Helper()
				var out []string
				for _, query := range []string{
					"SELECT machine_id_hint FROM machine_registry",
					"SELECT hint||first_seen_at||last_seen_at||observation_count FROM machine_identity_hints ORDER BY hint",
					"SELECT decision_id||kept_hint||decided_at||actor||reason FROM machine_identity_decisions",
					"SELECT decision_id||hint||seen_at FROM machine_identity_reappearances",
					"SELECT action||subject||outcome FROM audit_log",
					"SELECT operation||request_digest||outcome FROM operator_idempotency",
					"SELECT scope||revision FROM reconcile_evidence_revision ORDER BY scope",
				} {
					rows, err := s.DB().Query(query)
					if err != nil {
						t.Fatal(err)
					}
					for rows.Next() {
						var v string
						if err := rows.Scan(&v); err != nil {
							t.Fatal(err)
						}
						out = append(out, v)
					}
					if err := rows.Err(); err != nil {
						t.Fatal(err)
					}
					rows.Close()
				}
				return out
			}
			before := snapshot()
			_, err := s.ApplyOperatorMachineIdentity(req)
			var rejection *OperatorRequestError
			if err == nil || tc.code != "" && (!errors.As(err, &rejection) || rejection.Code != tc.code) {
				t.Fatalf("want refusal %s, got %v", tc.code, err)
			}
			if !reflect.DeepEqual(snapshot(), before) {
				t.Fatal("refusal changed stored evidence, receipt or audit")
			}
		})
	}
}

func TestIdentityAcceptanceWorkloadRecovery(t *testing.T) {
	for _, hint := range []string{identityLatchA, identityLatchB} {
		t.Run(hint, func(t *testing.T) {
			s := rolloutStore(t)
			const id = "sample-device"
			const name = "sample-host-1"
			addRolloutMachine(t, s, id, name, false)
			base := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
			s.nowFn = func() time.Time { return base.Add(2 * time.Minute) }
			for i, h := range []string{identityLatchA, identityLatchB, hint} {
				at := base.Add(time.Duration(i) * time.Minute)
				if err := s.RecordCheckin(id, model.Checkin{SentAt: at, AgentStartedAt: base}, at); err != nil {
					t.Fatal(err)
				}
				if i == 2 {
					p, err := s.PreviewOperatorMachineIdentity(id, "")
					if err != nil || p.UnreachableAfter {
						t.Fatalf("online preview: %v", err)
					}
					if _, err := s.ApplyOperatorMachineIdentity(identityRequest(t, s, id, identityLatchB)); err != nil {
						t.Fatal(err)
					}
				}
				b := healthyBatch(at)
				b.Identity.MachineIDHint = h
				if i == 0 {
					b.OpenClaw.Install.MainPID = 0
				}
				stampCurrentWorkloadPolicy(t, s, name, &b)
				if err := s.RecordObservation(id, b, at); err != nil {
					t.Fatal(err)
				}
				var open bool
				if err := s.DB().QueryRow("SELECT open FROM canary_silent_failures WHERE machine_id=?", id).Scan(&open); err != nil {
					t.Fatal(err)
				}
				if open != (i < 2 || hint == identityLatchA) {
					t.Fatalf("observation %d: failure open=%v", i, open)
				}
			}
		})
	}
}

func TestIdentityAcceptanceReconcile(t *testing.T) {
	s, id, now := identityFixture(t)
	if err := s.RecordCheckin(id, model.Checkin{SentAt: now.Add(-time.Hour)}, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	check := func(at time.Time, want state.State) {
		t.Helper()
		if err := s.ReconcileFleet(at); err != nil {
			t.Fatal(err)
		}
		var got state.State
		if err := s.DB().QueryRow("SELECT state FROM machine_state_history WHERE machine_id=? AND left_at IS NULL", id).Scan(&got); err != nil || got != want {
			t.Fatalf("reconciled %s, want %s: %v", got, want, err)
		}
	}
	check(now.Add(-time.Second), state.IdentityConflict)
	before, err := s.reconcileRevisions()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyOperatorMachineIdentity(identityRequest(t, s, id, identityLatchA)); err != nil {
		t.Fatal(err)
	}
	after, err := s.reconcileRevisions()
	if err != nil || after[""] <= before[""] {
		t.Fatal("accepting the registered identity must update the registry")
	}
	check(now, state.Unreachable)
}

// A device that never checked in stays Never reported after acceptance, so
// the preview must not promise Unreachable or an offline alert.
func TestIdentityAcceptanceNeverCheckedIn(t *testing.T) {
	s, id, now := identityFixture(t)
	p, err := s.PreviewOperatorMachineIdentity(id, "")
	if err != nil || p.UnreachableAfter {
		t.Fatalf("preview of a device without check-ins: unreachable_after=%t, %v", p.UnreachableAfter, err)
	}
	if _, err := s.ApplyOperatorMachineIdentity(identityRequest(t, s, id, identityLatchB)); err != nil {
		t.Fatal(err)
	}
	if err := s.ReconcileFleet(now); err != nil {
		t.Fatal(err)
	}
	var got state.State
	if err := s.DB().QueryRow("SELECT state FROM machine_state_history WHERE machine_id=? AND left_at IS NULL", id).Scan(&got); err != nil || got != state.NeverReported {
		t.Fatalf("reconciled %s, want %s: %v", got, state.NeverReported, err)
	}
}

func TestIdentityAcceptanceHistoricalRegistry(t *testing.T) {
	s, id, now := identityFixture(t)
	if _, err := s.ApplyOperatorMachineIdentity(identityRequest(t, s, id, identityLatchB)); err != nil {
		t.Fatal(err)
	}
	before, err := s.Detail(id, now.Add(-90*time.Second))
	if err != nil || before.Facts.Conflict || len(before.IdentityHints) != 1 || before.IdentityHints[0].Hint != identityLatchA {
		t.Errorf("a later decision exposed a future identity: %v", err)
	}
	recordIdentityLatchObservation(t, s, id, identityLatchA, now.Add(2*time.Second))
	s.nowFn = func() time.Time { return now.Add(3 * time.Second) }
	second := identityRequest(t, s, id, identityLatchA)
	second.IdempotencyKey = "second"
	if _, err := s.ApplyOperatorMachineIdentity(second); err != nil {
		t.Fatal(err)
	}
	between, err := s.Detail(id, now.Add(time.Second))
	if err != nil || between.Facts.Conflict || between.IdentityDecision == nil || between.IdentityDecision.KeptHint != identityLatchB {
		t.Errorf("a later declaration changed the first decision: %v", err)
	}
}

func TestIdentityAcceptanceLatestWithinSecond(t *testing.T) {
	s, id, now := identityFixture(t)
	for _, hint := range []string{identityLatchA, identityLatchB, identityLatchA} {
		recordIdentityLatchObservation(t, s, id, hint, now)
		p, err := s.PreviewOperatorMachineIdentity(id, "")
		if err != nil || p.KeptHint != hint {
			t.Fatalf("same-second default = %q, want last report %q: %v", p.KeptHint, hint, err)
		}
	}
}

func TestIdentityReceiptAccountLookup(t *testing.T) {
	s, id, now := identityFixture(t)
	req := identityRequest(t, s, id, identityLatchB)
	req.Audit.AuthSubject = "local-user:sample-id"
	if _, err := s.DB().Exec("INSERT INTO hub_accounts(account_id,username,password_hash,created_at) VALUES('sample-id','sample-operator','',?)", fmtTime(now)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyOperatorMachineIdentity(req); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		d, err := s.Detail(id, now)
		if err != nil || d.IdentityDecision == nil || d.IdentityDecision.ActorName != want || d.IdentityDecision.Actor != req.Audit.AuthSubject {
			t.Errorf("identity receipt missing actor or display name %q: %v", want, err)
		}
	}
	check("sample-operator")
	if _, err := s.DB().Exec("UPDATE hub_accounts SET username='sample-renamed',disabled_at=? WHERE account_id='sample-id'", fmtTime(now)); err != nil {
		t.Fatal(err)
	}
	check("sample-renamed")
	if _, err := s.DB().Exec("DELETE FROM hub_accounts WHERE account_id='sample-id'"); err != nil {
		t.Fatal(err)
	}
	check(req.Audit.AuthSubject)
	if countRows(t, s, "SELECT COUNT(*) FROM audit_log WHERE machine_id=? AND action='identity-accept' AND auth_subject=?", id, req.Audit.AuthSubject) != 1 {
		t.Fatal("missing stable audit principal")
	}
}

func TestIdentityAcceptanceAuditEvidence(t *testing.T) {
	s, id, now := identityFixture(t)
	first := identityRequest(t, s, id, identityLatchB)
	recordIdentityLatchObservation(t, s, id, identityLatchB, now.Add(-time.Second))
	result, err := s.ApplyOperatorMachineIdentity(first)
	if err != nil {
		t.Fatal(err)
	}
	const originalReports = "bbbbbbbbbbbb 10-01 11:59:00–11:59:59 UTC (2 reports, kept); aaaaaaaaaaaa 10-01 11:58:00 UTC (1 report)"
	const initial = "Identities reported: " + originalReports
	check := func(want ...string) {
		t.Helper()
		rows, err := s.Audit(id, 10)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, row := range rows {
			if row.Action == AuditIdentityAccept && row.OK {
				got = append(got, row.Detail)
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("audit details = %q, want %q", got, want)
		}
		if n := countRows(t, s, "SELECT COUNT(*) FROM machine_identity_decisions WHERE machine_id=?", id); n != len(want) {
			t.Fatalf("got %d decisions, want %d", n, len(want))
		}
	}
	check(initial)
	recordIdentityLatchObservation(t, s, id, "cccccccccccc", now.Add(3*time.Second))
	s.nowFn = func() time.Time { return now.Add(6 * time.Second) }
	replay, err := s.ApplyOperatorMachineIdentity(first)
	result.Replayed = true
	if err != nil || replay != result {
		t.Fatalf("replay changed the receipt: %v", err)
	}
	check(initial)
	second := identityRequest(t, s, id, identityLatchB)
	second.IdempotencyKey = "second"
	if _, err := s.ApplyOperatorMachineIdentity(second); err != nil {
		t.Fatal(err)
	}
	check("Identities reported: cccccccccccc 10-01 12:00:03 UTC (1 report); "+originalReports, initial)
}

func TestIdentityAcceptanceReportTimes(t *testing.T) {
	first := time.Date(2026, 1, 1, 7, 59, 59, 0, time.FixedZone("UTC+8", 8*60*60))
	last := first.Add(time.Second)
	got := identityAcceptanceDetail(OperatorMachineIdentityPreviewResult{
		PreviewedAt: last.UTC(), KeptHint: identityLatchA,
		Hints: []IdentityPreviewHint{
			{Hint: "sample\nidentity", FirstSeen: &first, LastSeen: &last, ReportCount: 2},
			{Hint: identityLatchA, FromRegistry: true},
		},
	})
	const want = `Identities reported: "sample\nidentity" 2025-12-31 23:59:59–2026-01-01 00:00:00 UTC (2 reports); aaaaaaaaaaaa (0 reports, kept)`
	if got != want {
		t.Fatalf("audit detail = %q, want %q", got, want)
	}
}

func TestIdentityAcceptanceAuditDetailIsBounded(t *testing.T) {
	s := newTestStore(t)
	long := strings.Repeat("界", auditMaxIdentityEvidence+100)
	for _, tc := range []struct {
		ok   bool
		keep int
	}{{true, auditMaxIdentityEvidence}, {false, auditMaxReason}} {
		key := fmt.Sprintf("bounded-%t", tc.ok)
		if err := s.RecordAudit(AuditEntry{Action: AuditIdentityAccept, Subject: "sample", SourceAddr: "local-test",
			IdempotencyKey: key, OK: tc.ok, Detail: long}); err != nil {
			t.Fatal(err)
		}
		var detail string
		if err := s.db.QueryRow(`SELECT detail FROM audit_log WHERE idempotency_key=?`, key).Scan(&detail); err != nil {
			t.Fatal(err)
		}
		if want := strings.Repeat("界", tc.keep) + auditTruncationMarker; detail != want {
			t.Errorf("ok=%t: stored %d runes, want %d plus the marker", tc.ok, len([]rune(detail)), tc.keep)
		}
	}
}
