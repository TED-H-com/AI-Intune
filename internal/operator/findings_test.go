package operator

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestFindingsService(t *testing.T) {
	svc, st, id, now := machineActionsFixture(t, "sample-host-1", nil)
	now = now.Add(time.Hour)
	for _, at := range []time.Time{now.Add(-5 * time.Minute), now} {
		if err := st.ReconcileFleet(at); err != nil {
			t.Fatal(err)
		}
	}
	for _, grant := range []MachineActionGrant{{}, {Operate: true}, {Admin: true}, allGrants()} {
		page, err := svc.Findings(t.Context(), FindingQuery{Machine: id}, FindingActionContext{Granted: grant, Now: now})
		if err != nil || len(page.Items) != 1 {
			t.Fatalf("findings %+v %v", page, err)
		}
		item := page.Items[0]
		if item.Code != "reachability.unreachable" || slices.Contains(item.ActionKinds, MachineActionDeviceSync) || slices.Contains(item.ActionKinds, MachineActionRetire) != grant.Admin {
			t.Fatalf("grant %+v returned %+v", grant, item)
		}
	}
	until := now.Add(time.Hour)
	req := store.FindingRequest{ItemIDs: []int64{1}, Decision: "acknowledged", Reason: "review", Until: &until}
	preview, err := svc.PreviewFindings(req)
	if err != nil {
		t.Fatal(err)
	}
	req.PreviewDigest = preview.PreviewDigest
	if _, err := svc.ApplyFindings(req, "review", Actor{AuthSubject: "operator"}); err != nil {
		t.Fatal(err)
	}
	page, err := svc.Findings(t.Context(), FindingQuery{Status: "quiet"}, FindingActionContext{Granted: allGrants(), Now: now})
	if err != nil || len(page.Items) != 1 || page.Items[0].Decision.Actor != "operator" || page.Items[0].DeviceState != "Unreachable" {
		t.Fatalf("quiet %+v %v", page, err)
	}
}

func TestFindingActionKinds(t *testing.T) {
	for code, want := range map[string][]MachineActionKind{
		"identity.conflict":           {"identity_accept", "connect", "retire"},
		"reachability.never-reported": {"revoke_enrollment_token", "retire"},
		"reachability.unreachable":    {"connect", "device_sync", "retire"},
		"agent.restart-loop":          {"device_sync", "collect_diagnostics"},
		"machine.reboot-loop":         {"device_sync", "collect_diagnostics"},
		"agent.observation-stale":     {"device_sync", "collect_diagnostics"},
		"memory.oom":                  {"device_sync", "collect_diagnostics"},
		"disk.space":                  {"open_terminal", "device_sync", "collect_diagnostics"},
		"workload.openclaw":           {"open_terminal", "device_sync", "collect_diagnostics"},
		"workload.task-signal":        {"open_terminal", "device_sync"},
		"workload.artifact":           {"open_terminal", "device_sync"},
		"workload.events":             {"open_terminal", "device_sync"},
		"credential.health":           {"open_terminal", "device_sync"},
		"config.ai-file-unsafe":       {"open_terminal", "device_sync"},
		"config.ai-file-unreadable":   {"open_terminal", "device_sync"},
		"config.ai-file-takeover":     {"device_sync"},
		"config.ai-file-drifted":      {"device_sync"},
		"config.ai-file-secret":       {"open_terminal", "device_sync"},
		"config.ai-policy-rejected":   {"open_terminal", "device_sync", "collect_diagnostics"},
	} {
		t.Run(code, func(t *testing.T) {
			for _, grant := range []MachineActionGrant{{}, {Admin: true}, {Operate: true}, allGrants()} {
				var actions []MachineAction
				for _, kind := range MachineActionKinds() {
					if grant.holds(machineActionShapes[kind].capability) {
						actions = append(actions, MachineAction{Kind: kind, Available: true})
					}
				}
				expected := slices.DeleteFunc(slices.Clone(want), func(kind MachineActionKind) bool {
					switch kind {
					case "identity_accept", "retire", "revoke_enrollment_token":
						return !grant.Admin
					default:
						return !grant.Operate
					}
				})
				item := store.FindingItem{Code: code, Status: "needs-action"}
				if got := FindingActions(item, actions); !slices.Equal(got, expected) {
					t.Errorf("grant %+v kinds %v want %v", grant, got, expected)
				}
				for i := range actions {
					actions[i].Available = false
				}
				if got := FindingActions(item, actions); len(got) != 0 {
					t.Errorf("blocked steps %v", got)
				}
			}
		})
	}
}

func TestFindingNextStepsAIFileRestore(t *testing.T) {
	svc, st, id, now := machineActionsFixture(t, "restore-host", enabledCheckin())
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	st.ConfigureAIPolicySigner(key)
	admin := Actor{AuthSubject: "admin"}
	role := store.AIRoleRequest{Draft: json.RawMessage(`{"schema":"ai-role/v1","role":"client","tools":["claude"]}`)}
	publish, err := svc.PreviewAIRole(role)
	if err != nil {
		t.Fatal(err)
	}
	role.ExpectedRevision, role.PreviewDigest = &publish.CurrentRevision, publish.PreviewDigest
	if _, err := svc.PublishAIRole(admin, "publish", role); err != nil {
		t.Fatal(err)
	}
	assignment := store.AIAssignmentRequest{ScopeType: "machine", ScopeID: id, Mode: "role", Role: "client", RoleRevision: 1}
	assign, err := svc.PreviewAIAssignment(assignment)
	if err != nil {
		t.Fatal(err)
	}
	assignment.ExpectedAssignmentRevision, assignment.PreviewDigest = &assign.CurrentRevision, assign.PreviewDigest
	if _, err := svc.AssignAIRole(admin, "assign", assignment); err != nil {
		t.Fatal(err)
	}
	answer, err := st.RecordCheckinAnswer(id, model.Checkin{SentAt: now, JobsEnabled: enabledCheckin(),
		DeviceSyncV1: true, AIPolicyV1: true, AIFileRestoreV1: true}, now)
	if err != nil || answer.AIPolicy == nil {
		t.Fatal("missing AI policy", err)
	}
	const version = "ver:0123456789abcdef0123456789abcdef"
	status := &model.AIHelperStatus{Schema: "ai-policy-status/v2", HelperVersion: "1.2.3", State: "partial", Enabled: true,
		IssueRevision: now.UnixMilli(), EnvelopeDigest: answer.AIPolicy.Digest, CheckedAt: aipolicy.FormatTime(now),
		Files: []model.AIHelperFile{
			{FileID: string(aipolicy.FileClaudeSettings), Result: "drifted", Authority: "created", Version: version},
			{FileID: string(aipolicy.FileRole), Result: "takeover_required", Authority: "none", Version: version},
		}}
	observe := func() {
		t.Helper()
		now = now.Add(time.Second)
		batch := model.ObservationBatch{MeasuredAt: now, AIPolicyApply: &model.AIPolicyApply{Helper: model.AIHelperInstalled, Status: status}}
		if err := st.RecordObservation(id, batch, now); err != nil {
			t.Fatal(err)
		}
	}
	observe()
	items := []store.FindingItem{
		{MachineID: id, Code: "config.ai-file-drifted", Subject: status.Files[0].FileID, Status: "needs-action"},
		{MachineID: id, Code: "config.ai-file-unsafe", Subject: status.Files[0].FileID, Status: "needs-action"},
		{MachineID: id, Code: "config.ai-file-takeover", Subject: status.Files[1].FileID, Status: "quiet"},
		{MachineID: id, Code: "config.ai-file-takeover", Subject: status.Files[1].FileID, Status: "resolved"},
	}
	steps := func(grant MachineActionGrant) []FindingItem {
		t.Helper()
		rows, err := svc.FindingNextSteps(t.Context(), items, FindingActionContext{Now: now, Granted: grant})
		if err != nil || len(rows) != len(items) {
			t.Fatalf("next steps: %d items, %v", len(rows), err)
		}
		return rows
	}
	check := func(grant MachineActionGrant, drift, takeover string) {
		t.Helper()
		rows := steps(grant)
		for i, want := range []string{drift, "", takeover, ""} {
			row := rows[i]
			wantSync := grant.Operate && items[i].Status != "resolved"
			if row.AIFileRestore != want || row.ActionsUnavailable || slices.Contains(row.ActionKinds, MachineActionDeviceSync) != wantSync {
				t.Errorf("grant %+v row %d: restore %q, unavailable %t, actions %v, want restore %q", grant, i, row.AIFileRestore, row.ActionsUnavailable, row.ActionKinds, want)
			}
			data, err := json.Marshal(row)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]any
			if err := json.Unmarshal(data, &fields); err != nil {
				t.Fatal("invalid finding JSON", err)
			}
			if op, present := fields["ai_file_restore"]; present != (want != "") || present && op != want {
				t.Errorf("row %d: ai_file_restore = %v, want %q", i, op, want)
			}
		}
	}
	check(MachineActionGrant{Admin: true}, "restore", "takeover")
	check(MachineActionGrant{Operate: true}, "", "")
	// A device whose actions cannot be read (here: no evaluation time) gets
	// no restore step either, although its preview would succeed.
	unreadable, err := svc.FindingNextSteps(t.Context(), items, FindingActionContext{Granted: MachineActionGrant{Admin: true}})
	if err != nil {
		t.Fatal(err)
	}
	for i, row := range unreadable {
		if row.AIFileRestore != "" || row.ActionsUnavailable != (items[i].Status != "resolved") {
			t.Errorf("row %d with unreadable actions: restore %q, unavailable %t", i, row.AIFileRestore, row.ActionsUnavailable)
		}
	}
	status.Files[0].Version = aipolicy.VersionAbsent
	observe()
	check(allGrants(), "recreate", "takeover")

	status.Files[0].Result, status.Files[0].Version = "applied", version
	observe()
	_, err = svc.PreviewAIFileRestore(store.AIFileRestoreRequest{MachineID: id, FileID: aipolicy.FileClaudeSettings})
	var refusal *store.OperatorRequestError
	if !errors.As(err, &refusal) || refusal.Code != "nothing_to_restore" {
		t.Fatalf("expected a real nothing_to_restore refusal, got %v", err)
	}
	check(allGrants(), "", "takeover")

	// Only the open takeover needs to read the restore ledger.
	if _, err := st.DB().Exec("ALTER TABLE ai_file_restores RENAME TO unavailable_restores"); err != nil {
		t.Fatal(err)
	}
	for i, row := range steps(allGrants()) {
		if row.ActionsUnavailable != (i == 2) || row.AIFileRestore != "" || (i == 2 && len(row.ActionKinds) != 0) {
			t.Errorf("row %d: unexpected preview error state %+v", i, row)
		}
	}
	check(MachineActionGrant{Operate: true}, "", "")
}

func TestFindingRetireLifecycle(t *testing.T) {
	for _, via := range []string{"service", "store"} {
		t.Run(via, func(t *testing.T) {
			svc, st, id, now := machineActionsFixture(t, "sample-host-1", nil)
			other, _, err := st.CreateEnrollTokenFor("sample-host-2", time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			past := now.Add(-time.Minute)
			stamp := now.Add(-time.Hour).Format(time.RFC3339)
			for _, machine := range []string{id, other} {
				for _, key := range []string{"open", "active", "lapsed", "cleared"} {
					if key != "cleared" {
						if _, err := st.DB().Exec(`INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at) VALUES(?,?,'workload','workload.artifact',?,?,2,?)`, machine, key, key, stamp, stamp); err != nil {
							t.Fatal(err)
						}
					}
					if key == "open" {
						continue
					}
					until := now.Add(time.Hour)
					if key == "lapsed" {
						until = past
					}
					if _, err := st.DB().Exec(`INSERT INTO finding_decisions(machine_id,finding_key,decision,reason,actor,decided_at,until,severity_at_decision) VALUES(?,?,'deferred','review','sample-operator',?,?,2)`, machine, key, stamp, until.Format(time.RFC3339)); err != nil {
						t.Fatal(err)
					}
				}
			}
			change := func(desired MachineLifecycleState) time.Time {
				t.Helper()
				if via == "store" {
					at := st.Now().UTC().Truncate(time.Second)
					if desired == MachineLifecycleStateRetired {
						err = st.RetireMachine(id, at)
					} else {
						err = st.UnretireMachine(id, at)
					}
					if err != nil {
						t.Fatal(err)
					}
					return at
				}
				l, err := svc.MachineLifecycle(id)
				if err != nil {
					t.Fatal(err)
				}
				p, err := svc.PreviewMachineLifecycle(MachineLifecyclePreviewRequest{MachineID: id, DesiredState: desired, ExpectedRevision: &l.LifecycleRevision})
				if err != nil {
					t.Fatal(err)
				}
				receipt, err := svc.ChangeMachineLifecycle(MachineLifecycleRequest{MachineID: id, DesiredState: desired, ExpectedRevision: &l.LifecycleRevision, ConfirmDisplayName: p.DisplayName, Reason: "Replace device", PreviewDigest: p.PreviewDigest, IdempotencyKey: string(desired), Actor: Actor{SourceKind: SourceKindOperatorAPI, SourceAddr: "local-test"}})
				if err != nil || !receipt.Changed {
					t.Fatalf("change: %v", err)
				}
				return receipt.AppliedAt
			}
			retired := change(MachineLifecycleStateRetired)
			want := store.FindingPageCounts{
				FindingCounts: store.FindingCounts{Resolved: 3},
				Fleet:         store.FindingCounts{NeedsAction: 2, Quiet: 1, Resolved: 3},
			}
			check := func() {
				t.Helper()
				items, c, _, err := st.ListFindings(retired, store.FindingFilter{Machine: id})
				if err != nil || len(items) != 3 || !reflect.DeepEqual(c, want) {
					t.Fatalf("retirement counts %+v items %d err %v", c, len(items), err)
				}
				n, _, err := st.OpenFindingSummary(retired, "")
				if err != nil || n != c.Fleet.NeedsAction {
					t.Fatalf("dashboard %d, fleet %d: %v", n, c.Fleet.NeedsAction, err)
				}
				for _, item := range items {
					if item.Status != "resolved" || item.Resolution != "retired" || item.ResolvedAt == nil || !item.ResolvedAt.Equal(retired) || !item.ChangedAt.Equal(retired) || item.Decision != nil {
						t.Fatalf("item %d resolution %s at %v changed %v", item.ItemID, item.Resolution, item.ResolvedAt, item.ChangedAt)
					}
					if item.Subject != "open" && (item.LastDecision == nil || item.LastDecision.EndedAt == nil) {
						t.Error("missing ended decision", item.Subject)
					}
				}
				var ended int
				if err := st.DB().QueryRow(`SELECT count(*) FROM finding_decisions WHERE machine_id=? AND ((finding_key='lapsed' AND end_reason='expired' AND ended_at=until AND until=?) OR (finding_key IN ('active','cleared') AND end_reason='retired' AND ended_at=?))`, id, past.Format(time.RFC3339), retired.Format(time.RFC3339)).Scan(&ended); err != nil || ended != 3 {
					t.Fatalf("ended %d decisions: %v", ended, err)
				}
			}
			check()
			if err := st.ReconcileFleet(retired); err != nil {
				t.Fatal(err)
			}
			// The other registration has never reported.
			otherDue := retired.UTC().Truncate(time.Second).Add(5 * time.Minute)
			want.Fleet.Confirming, want.Fleet.ConfirmingAt = 1, &otherDue
			check()
			restored := change(MachineLifecycleStateActive)
			check()
			if err := st.ReconcileFleet(restored); err != nil {
				t.Fatal(err)
			}
			// The restored device has a check-in but no observation.
			restoredDue := restored.UTC().Truncate(time.Second).Add(5 * time.Minute)
			want.Confirming, want.ConfirmingAt = 1, &restoredDue
			want.Fleet.Confirming = 2
			check()
		})
	}
}

func TestFindingsCancellationAndListFailure(t *testing.T) {
	svc, st, _, now := machineActionsFixture(t, "sample-host-1", enabledCheckin())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	read := FindingActionContext{Now: now, Granted: allGrants()}
	if _, err := svc.Findings(ctx, FindingQuery{}, read); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled request: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Findings(t.Context(), FindingQuery{}, read); err == nil {
		t.Error("list read error returned a page")
	}
}
