package main

import (
	"bytes"
	"encoding/json"
	"html"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agentlink"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/web"
)

func TestFindingsActionParity(t *testing.T) {
	for _, tc := range []struct {
		name    string
		want    []operator.MachineActionKind
		anchors []string
	}{
		{"ticket pending", []operator.MachineActionKind{"revoke_enrollment_token", "retire"}, []string{"action-enrollment", "action-lifecycle"}},
		{"ticket expired", []operator.MachineActionKind{"retire"}, []string{"action-lifecycle"}},
		{"ticket gone", []operator.MachineActionKind{"retire"}, []string{"action-lifecycle"}},
		{"assigned", []operator.MachineActionKind{"open_terminal", "device_sync"}, []string{"action-terminal", "action-device-sync"}},
		{"diagnostics", []operator.MachineActionKind{"open_terminal", "device_sync", "collect_diagnostics"}, []string{"action-terminal", "action-device-sync", "action-collect-diagnostics"}},
		{"other", []operator.MachineActionKind{"device_sync"}, []string{"action-device-sync"}},
		{"unlinked", []operator.MachineActionKind{"device_sync"}, []string{"action-device-sync"}},
		{"conflict", []operator.MachineActionKind{"identity_accept", "retire"}, []string{"action-identity", "action-lifecycle"}},
		{"connectable conflict", []operator.MachineActionKind{"identity_accept", "connect", "retire"}, []string{"action-identity", "action-connect", "action-lifecycle"}},
		{"monitor conflict", []operator.MachineActionKind{"identity_accept", "retire"}, []string{"action-identity", "action-lifecycle"}},
		{"monitor", []operator.MachineActionKind{"retire"}, []string{"action-lifecycle"}},
		{"ticket revoked", []operator.MachineActionKind{"retire"}, []string{"action-lifecycle"}},
		{"retired", nil, nil},
		{"busy", []operator.MachineActionKind{"open_terminal"}, []string{"action-terminal"}},
		{"disabled", []operator.MachineActionKind{"open_terminal"}, []string{"action-terminal"}},
		{"unknown", []operator.MachineActionKind{"open_terminal"}, []string{"action-terminal"}},
		{"legacy", []operator.MachineActionKind{"open_terminal"}, []string{"action-terminal"}},
		{"clearing", []operator.MachineActionKind{"device_sync"}, []string{"action-device-sync"}},
		{"quiet", []operator.MachineActionKind{"open_terminal", "device_sync"}, []string{"action-terminal", "action-device-sync"}},
		{"resolved", []operator.MachineActionKind{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newJobsFixture(t, "sample-host-1")
			h := &hub{store: f.store, agentLinks: agentlink.New(), artifactsDir: f.artifactsDir}
			h.operatorRoutes(f.mux)
			s, err := web.New(f.store, "")
			if err != nil {
				t.Fatal(err)
			}
			s.SetArtifactsDir(f.artifactsDir)
			s.SetTerminalLinks(h.agentLinks)
			mux := http.NewServeMux()
			s.Routes(mux)
			id := f.machine.id
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := f.store.DB().Exec(q, args...); err != nil {
					t.Fatal(err)
				}
			}
			now := f.store.Now().UTC().Truncate(time.Second).Add(-time.Second)
			if strings.HasPrefix(tc.name, "monitor") {
				exec("UPDATE machine_registry SET execution_policy='monitor_only' WHERE machine_id=?", id)
			}
			if tc.name == "ticket pending" || tc.name == "ticket expired" || tc.name == "ticket revoked" {
				id, _, err = f.store.CreateEnrollTokenFor("sample-host-2", time.Hour)
				if err != nil {
					t.Fatal(err)
				}
				switch tc.name {
				case "ticket expired":
					expireEnrollmentTicket(t, f.store, id)
				case "ticket revoked":
					if _, err := f.store.RevokeEnrollToken(id); err != nil {
						t.Fatal(err)
					}
				}
			}
			if !strings.HasPrefix(tc.name, "ticket") && tc.name != "monitor" {
				user := "42"
				if tc.name == "other" {
					user = "99"
				}
				exec("UPDATE machine_registry SET assigned_user_id=?,assigned_user_login='sample@example.com' WHERE machine_id=?", user, id)
				if tc.name != "unlinked" {
					if _, err := h.agentLinks.Attach(id, terminalOpenProbeLink{}); err != nil {
						t.Fatal(err)
					}
				}
				enabled := tc.name != "disabled"
				for _, at := range []time.Time{now.Add(-5 * time.Minute), now} {
					c := model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: at, JobsEnabled: &enabled, DiskFreeBytes: 5 << 30, DiskTotalBytes: 100 << 30}
					c.DeviceSyncV1 = tc.name != "legacy"
					c.CollectDiagnosticsV1 = slices.Contains([]string{"diagnostics", "clearing", "busy", "disabled", "unknown", "retired"}, tc.name)
					if tc.name == "unknown" {
						c.JobsEnabled = nil
					}
					if err := f.store.RecordCheckin(id, c, at); err != nil {
						t.Fatal(err)
					}
				}
				b := model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: now.Add(-6 * time.Minute), Identity: model.Identity{Hostname: "sample-host-1", MachineIDHint: "aaaaaaaaaaaa", OS: "linux", Arch: "amd64"}}
				if err := f.store.RecordObservation(id, b, b.MeasuredAt); err != nil {
					t.Fatal(err)
				}
				if strings.HasSuffix(tc.name, "conflict") {
					b.Identity.MachineIDHint = "bbbbbbbbbbbb"
					b.MeasuredAt = now.Add(-5 * time.Minute)
					if tc.name == "connectable conflict" {
						b.BAT = model.BAT{Running: true, Port: 4321, ListenAddrs: []string{"192.0.2.10"}}
					}
					if err := f.store.RecordObservation(id, b, b.MeasuredAt); err != nil {
						t.Fatal(err)
					}
				}
			}
			for _, at := range []time.Time{now.Add(-5 * time.Minute), now} {
				if err := f.store.ReconcileFleet(at); err != nil {
					t.Fatal(err)
				}
			}
			switch tc.name {
			case "retired":
				if err := f.store.RetireMachine(id, f.store.Now()); err != nil {
					t.Fatal(err)
				}
			case "busy":
				f.newJob(t, "sha256:"+strings.Repeat("1", 64))
			case "quiet":
				exec(`INSERT INTO finding_decisions(machine_id,finding_key,decision,reason,actor,decided_at,until,severity_at_decision) SELECT machine_id,finding_key,'deferred','review','sample-operator',?,?,severity FROM finding_items`, now.Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339))
			case "clearing":
				now = now.Add(time.Second)
				enabled := true
				c := model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: now, JobsEnabled: &enabled, DeviceSyncV1: true, CollectDiagnosticsV1: true, DiskFreeBytes: 60 << 30, DiskTotalBytes: 100 << 30}
				if err := f.store.RecordCheckin(id, c, now); err != nil {
					t.Fatal(err)
				}
				if err := f.store.ReconcileFleet(now); err != nil {
					t.Fatal(err)
				}
			case "resolved":
				exec("UPDATE finding_items SET resolution='cleared',resolved_at=?", now.Format(time.RFC3339))
			}
			var channelAvailable bool
			for _, grant := range []operator.MachineActionGrant{{Operate: true, Admin: true}, {Operate: true}, {}} {
				get := func(path string) string {
					t.Helper()
					w := httptest.NewRecorder()
					mux.ServeHTTP(w, grantedOperatorRequest(httptest.NewRequest("GET", path, nil), grant.Operate, grant.Admin))
					if w.Code != 200 || !strings.Contains(w.Body.String(), "</html>") {
						t.Fatalf("GET %s status %d", path, w.Code)
					}
					return w.Body.String()
				}
				api := func(path string) *httptest.ResponseRecorder {
					t.Helper()
					w := machineActionsRequest(t, f, "/v1/operator"+path, grant.Operate, grant.Admin)
					if w.Code != 200 {
						t.Fatalf("GET %s status %d", path, w.Code)
					}
					return w
				}
				catalogue := decodeMachineActions(t, api("/machines/"+id+"/actions"))
				assertRestrictedCatalogue(t, operator.New(f.store), catalogue, operator.FindingActionContext{
					Granted: grant, Now: catalogue.EvaluatedAt, OperatorTailnetUserID: "42", Links: h.agentLinks,
				})
				channelAvailable = channelAvailable || slices.ContainsFunc(catalogue.Actions, func(a operator.MachineAction) bool {
					return a.Kind == operator.MachineActionChannel && a.Available
				})
				var page operator.FindingPage
				if err := json.Unmarshal(api("/findings?machine="+id).Body.Bytes(), &page); err != nil || len(page.Items) != 1 {
					t.Fatalf("findings %d: %v", len(page.Items), err)
				}
				item := page.Items[0]
				if tc.name == "ticket expired" && grant.Admin {
					if item.Code != "reachability.never-reported" {
						t.Fatalf("unexpected finding %q", item.Code)
					}
					out := findingsRunner(t, f)("list", "--machine", id)
					want := "    Next: clawctl-hub machine lifecycle --machine " + id + " --set retired --preview\n"
					if strings.Count(out, "Next:") != 1 || !strings.Contains(out, want) {
						t.Errorf("expected only the retire preview in findings list, got %q", out)
					}
				}
				if tc.name == "clearing" && (item.EvidenceState != "clearing" || item.AbsentSince == nil || !item.AbsentSince.Equal(now) || item.ClearsAfter == nil || !item.ClearsAfter.Equal(now.Add(5*time.Minute))) {
					t.Error("API missing clearing times")
				}
				if tc.name == "resolved" && (item.EvidenceState != "" || item.AbsentSince != nil || item.ClearsAfter != nil) {
					t.Error("resolved item has live evidence")
				}
				var want []operator.MachineActionKind
				var anchors []string
				for i, kind := range tc.want {
					if !grant.Operate {
						continue
					}
					switch kind {
					case operator.MachineActionRevokeEnrollToken, operator.MachineActionIdentityAccept, operator.MachineActionRetire:
						if !grant.Admin {
							continue
						}
					}
					want = append(want, kind)
					if tc.anchors != nil {
						anchors = append(anchors, tc.anchors[i])
					}
				}
				if item.ActionKinds == nil || !slices.Equal(item.ActionKinds, want) {
					t.Errorf("%s kinds %v want %v", item.Code, item.ActionKinds, want)
				}
				for _, kind := range item.ActionKinds {
					if !slices.ContainsFunc(catalogue.Actions, func(a operator.MachineAction) bool { return a.Kind == kind && a.Available }) {
						t.Errorf("%s unavailable in catalogue", kind)
					}
				}
				body := get("/attention?machine=" + id)
				device := get("/machines/" + id + "?section=actions")
				assertDeviceActionParity(t, catalogue, grant, device)
				var got []string
				for _, m := range regexp.MustCompile(`href="(/machines/[^"]+)#(action-[a-z-]+)"`).FindAllStringSubmatch(body, -1) {
					if m[1] != "/machines/"+id+"?section=actions" || !strings.Contains(device, `id="`+m[2]+`"`) {
						t.Errorf("unreachable link %s", m[0])
					}
					got = append(got, m[2])
				}
				if !slices.Equal(got, anchors) {
					t.Errorf("anchors %v want %v", got, anchors)
				}
			}
			if channelAvailable {
				service := operator.New(f.store)
				current, err := service.MachineChannel(id)
				if err != nil {
					t.Fatal(err)
				}
				target := "stable"
				if current.Channel == target {
					target = "canary"
				}
				if _, err := service.ChangeMachineChannel(operator.MachineChannelRequest{
					MachineID: id, Channel: target, ExpectedRevision: &current.Revision,
					ConfirmDisplayName: current.DisplayName, IdempotencyKey: "channel-parity",
				}); err != nil {
					t.Errorf("available channel change refused: %v", err)
				}
			}
		})
	}
}

// Check each kind separately. The two credential links share an anchor and
// both lifecycle forms post to the same preview endpoint.
func assertDeviceActionParity(t *testing.T, catalogue operator.MachineActionCatalogue, grant operator.MachineActionGrant, device string) {
	t.Helper()
	base := "/machines/" + catalogue.MachineID
	wantSection := grant.Operate || grant.Admin
	headingCount := 0
	if wantSection {
		headingCount = 1
	}
	if strings.Count(device, `id="actions"`) != headingCount ||
		strings.Contains(device, `href="`+base+`?section=actions#actions"`) != wantSection ||
		strings.Contains(device, `aria-current="location">Actions</a>`) != wantSection {
		t.Errorf("grant %+v: wrong Actions heading, rail or selection", grant)
	}
	_, panel, _ := strings.Cut(device, `id="actions"`)
	table, _, hasTable := strings.Cut(panel, "</table>")
	if hasTable != wantSection || strings.Count(table, `<span class="st `) != len(catalogue.Actions) {
		t.Errorf("grant %+v: expected a row for each of %d actions", grant, len(catalogue.Actions))
	}
	rows := make(map[operator.MachineActionKind]operator.MachineAction)
	for _, a := range catalogue.Actions {
		rows[a.Kind] = a
	}
	targets := map[operator.MachineActionKind]struct{ anchor, path string }{
		"connect":                 {"connect", "connect"},
		"open_terminal":           {"terminal", "terminals"},
		"diagnostic_noop":         {"diagnostic", "diagnostic-noop-preview"},
		"device_sync":             {"device-sync", "device-sync-preview"},
		"collect_diagnostics":     {"collect-diagnostics", "collect-diagnostics-preview"},
		"rename":                  {"rename", "display-name-preview"},
		"notes":                   {"notes", "notes-preview"},
		"channel":                 {"channel", "channel"},
		"revoke_enrollment_token": {"enrollment", "revoke-token/preview"},
		"retire":                  {"lifecycle", "lifecycle-preview"},
		"restore":                 {"lifecycle", "lifecycle-preview"},
		"identity_accept":         {"identity", "identity-preview"},
		"rotate_credential":       {"credential", "credential-rotation-preview"},
		"revoke_credential":       {"credential", "credential-revocation-preview"},
	}
	for _, kind := range operator.MachineActionKinds() {
		target, ok := targets[kind]
		if !ok {
			t.Fatalf("missing form expectation for %s", kind)
		}
		a, listed := rows[kind]
		label := html.EscapeString(operator.MachineActionLabel(kind))
		href := base + "?section=actions#action-" + target.anchor
		link := strings.Contains(table, `<td><a href="`+href+`">`+label+"</a></td>")
		blocked := strings.Contains(table, "<td>"+label+"</td>")
		_, rest, form := strings.Cut(device, `action="`+base+"/"+target.path+`"`)
		fields, _, _ := strings.Cut(rest, "</form>")
		switch kind {
		case operator.MachineActionRetire:
			form = form && strings.Contains(fields, `name="desired_state" value="retired"`)
		case operator.MachineActionRestore:
			form = form && strings.Contains(fields, `name="desired_state" value="active"`)
		}
		if link != a.Available || form != a.Available || blocked != (listed && !a.Available) {
			t.Errorf("grant %+v %s: listed=%t available=%t blocker=%s, link=%t form=%t blocked row=%t", grant, kind, listed, a.Available, a.Blocker, link, form, blocked)
		}
		if link && !strings.Contains(device, `id="action-`+target.anchor+`"`) {
			t.Errorf("%s missing link target", kind)
		}
	}
}

func TestActionCatalogueGETsAvoidWriter(t *testing.T) {
	for _, path := range []string{"/attention", "/v1/operator/findings", "/machines/{id}", "/v1/operator/machines/{id}/actions"} {
		t.Run(path, func(t *testing.T) {
			f := newJobsFixture(t, "sample-host-1")
			f.newJob(t, "sha256:"+strings.Repeat("1", 64))
			h := &hub{store: f.store, agentLinks: agentlink.New(), artifactsDir: f.artifactsDir}
			h.operatorRoutes(f.mux)
			s, err := web.New(f.store, "")
			if err != nil {
				t.Fatal(err)
			}
			s.SetArtifactsDir(f.artifactsDir)
			mux := http.NewServeMux()
			s.Routes(mux)
			if strings.HasPrefix(path, "/v1/") {
				mux = f.mux
			}
			if _, err := f.store.DB().Exec(`INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
			VALUES(?1,'disk|disk.space|','disk','disk.space','',?2,2,?2)`, f.machine.id, f.store.Now().UTC().Format(time.RFC3339)); err != nil {
				t.Fatal(err)
			}
			writes := func() int {
				var metrics strings.Builder
				f.store.AppendDBMetrics(&metrics)
				total := 0
				for line := range strings.SplitSeq(metrics.String(), "\n") {
					if strings.HasPrefix(line, "clawctl_db_write_hold_seconds_count{") {
						_, count, _ := strings.Cut(line, "} ")
						n, err := strconv.Atoi(count)
						if err != nil {
							t.Fatal(err)
						}
						total += n
					}
				}
				if total == 0 {
					t.Fatal("missing writer counts")
				}
				return total
			}
			w := httptest.NewRecorder()
			req := grantedOperatorRequest(httptest.NewRequest("GET", strings.ReplaceAll(path, "{id}", f.machine.id), nil), true, true)
			before := writes()
			mux.ServeHTTP(w, req)
			if w.Code != 200 {
				t.Fatalf("GET %s: %d", path, w.Code)
			}
			if delta := writes() - before; delta != 0 {
				t.Errorf("GET %s opened %d write transactions", path, delta)
			}
		})
	}
}

func assertRestrictedCatalogue(t *testing.T, service *operator.Service, full operator.MachineActionCatalogue, ctx operator.FindingActionContext) {
	t.Helper()
	for _, kinds := range [][]operator.MachineActionKind{
		{},
		{"identity_accept", "open_terminal", "connect", "device_sync", "collect_diagnostics", "retire", "revoke_enrollment_token"},
		{"restore", "notes", "rotate_credential", "diagnostic_noop", "channel"},
		{"revoke_credential", "rename", "device_sync"},
		{"collect_diagnostics"},
	} {
		want := full
		want.Available, want.Blocked = 0, 0
		want.Actions = []operator.MachineAction{}
		for _, action := range full.Actions {
			if slices.Contains(kinds, action.Kind) {
				want.Actions = append(want.Actions, action)
				if action.Available {
					want.Available++
				} else {
					want.Blocked++
				}
			}
		}
		got, err := service.FindingCatalogue(t.Context(), full.MachineID, ctx, kinds)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("subset %v with grants %+v differs from filtered catalogue: %v", kinds, ctx.Granted, err)
		}
	}
}

func findingsOperatorClient(t *testing.T, api http.Handler) *operatorclient.Client {
	t.Helper()
	client, _ := operatorClientForMuxWithoutListener(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.ServeHTTP(w, grantedOperatorRequest(r, true, true))
	}), "http://"+testOperatorAuthority)
	return client
}

func TestFindingFixedActionFailures(t *testing.T) {
	both := []operator.MachineActionKind{operator.MachineActionDeviceSync, operator.MachineActionCollectDiagnostics}
	for _, tc := range []struct {
		name, damage string
		omit         []operator.MachineActionKind
	}{
		{"receipt history", `UPDATE machine_checkins SET received_at=replace(received_at,'Z','+00:00')
			WHERE received_at=(SELECT MIN(received_at) FROM machine_checkins)`, both},
		{"sync revision", `INSERT INTO revision_counters(resource_scope,current_revision) VALUES ('device:sync',-1)`,
			[]operator.MachineActionKind{operator.MachineActionDeviceSync}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newJobsFixture(t, "sample-host-1")
			(&hub{store: f.store, agentLinks: agentlink.New()}).operatorRoutes(f.mux)
			client := findingsOperatorClient(t, f.mux)
			id := f.machine.id
			now := f.store.Now().UTC().Truncate(time.Second)
			enabled := true
			// Low disk space and no observation give two open findings on the same device.
			for _, at := range []time.Time{now.Add(-5 * time.Minute), now} {
				c := model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: at, JobsEnabled: &enabled,
					DeviceSyncV1: true, CollectDiagnosticsV1: true, DiskFreeBytes: 5 << 30, DiskTotalBytes: 100 << 30}
				if err := f.store.RecordCheckin(id, c, at); err != nil {
					t.Fatal(err)
				}
				if err := f.store.ReconcileFleet(at); err != nil {
					t.Fatal(err)
				}
			}
			items, _, _, err := f.store.ListFindings(now, store.FindingFilter{Machine: id})
			if err != nil || len(items) != 2 {
				t.Fatalf("got %d findings, want two: %v", len(items), err)
			}
			before, err := client.MachineActions(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range items {
				if got := operator.FindingActions(item, before.Actions); !slices.Equal(got, both) {
					t.Fatalf("%s initial actions %v, want %v", item.Code, got, both)
				}
			}
			if _, err := f.store.DB().Exec(tc.damage); err != nil {
				t.Fatal(err)
			}
			after, err := client.MachineActions(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			want := slices.DeleteFunc(before.Actions, func(a operator.MachineAction) bool {
				return slices.Contains(tc.omit, a.Kind)
			})
			if !slices.Equal(after.Actions, want) {
				t.Errorf("device catalogue should omit only %v, got %d rows, want %d", tc.omit, len(after.Actions), len(want))
			}
			grant := operator.MachineActionGrant{Operate: true, Admin: true}
			s, err := web.New(f.store, "")
			if err != nil {
				t.Fatal(err)
			}
			console := http.NewServeMux()
			s.Routes(console)
			w := httptest.NewRecorder()
			req := httptest.NewRequest("GET", "/machines/"+id+"?section=actions", nil)
			console.ServeHTTP(w, grantedOperatorRequest(req, grant.Operate, grant.Admin))
			if w.Code != http.StatusOK {
				t.Fatalf("device page status %d", w.Code)
			}
			assertDeviceActionParity(t, after, grant, w.Body.String())

			check := func(source string, rows []operator.FindingItem) {
				t.Helper()
				if len(rows) != len(items) {
					t.Fatalf("%s returned %d findings, want %d", source, len(rows), len(items))
				}
				for i, row := range rows {
					if row.ItemID != items[i].ItemID || row.Status != "needs-action" || !row.ActionsUnavailable || row.ActionKinds == nil || len(row.ActionKinds) != 0 {
						t.Errorf("%s %s: item %d, unavailable=%t, kinds=%#v", source, row.Code, row.ItemID, row.ActionsUnavailable, row.ActionKinds)
					}
				}
			}
			rows, err := operator.New(f.store).FindingNextSteps(t.Context(), items, operator.FindingActionContext{Now: now, Granted: grant})
			if err != nil {
				t.Fatal(err)
			}
			check("FindingNextSteps", rows)
			page, err := client.Findings(t.Context(), operator.FindingQuery{Machine: id})
			if err != nil {
				t.Fatal(err)
			}
			check("API", page.Items)
		})
	}
}

func TestFindingDeviceFailureIsLocal(t *testing.T) {
	// Only the later registration is ahead of the lifecycle reader's clock.
	at := time.Now().UTC().Truncate(time.Second)
	clock := at.Add(-time.Hour)
	st, err := store.OpenWithClock(filepath.Join(t.TempDir(), "hub.db"), func() time.Time { return clock })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	const bad = "sample-device-2"
	const good = "sample-device-1"
	for _, id := range []string{good, bad} {
		if id == bad {
			clock = at
		}
		if err := st.UpsertMachine(store.Machine{MachineID: id, DisplayName: "sample-label-" + id, Expected: true}); err != nil {
			t.Fatal(err)
		}
		enabled := true
		if err := st.RecordCheckin(id, model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: at, JobsEnabled: &enabled, DeviceSyncV1: true}, at); err != nil {
			t.Fatal(err)
		}
		if id == bad {
			// Descending item IDs put this row after the open items have failed to load actions.
			if _, err := st.DB().Exec(`INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at,resolved_at,resolution)
				VALUES(?1,'machine|machine.reboot-loop|','machine','machine.reboot-loop','',?2,3,?2,?2,'cleared')`, id, at.Add(-time.Minute).Format(time.RFC3339)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := st.DB().Exec(`INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
			VALUES(?1,'disk|disk.space|','disk','disk.space','',?2,2,?2),
			(?1,'agent|agent.restart-loop|','agent','agent.restart-loop','',?2,2,?2)`, id, at.Format(time.RFC3339)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DB().Exec(`INSERT INTO finding_decisions(machine_id,finding_key,decision,reason,actor,decided_at,until,severity_at_decision)
		SELECT machine_id,finding_key,'deferred','review','sample-operator',?,?,severity FROM finding_items WHERE code='disk.space'`, at.Format(time.RFC3339), at.Add(time.Hour).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	clock = at.Add(-time.Second)
	api := http.NewServeMux()
	(&hub{store: st, agentLinks: agentlink.New()}).operatorRoutes(api)
	s, err := web.New(st, "")
	if err != nil {
		t.Fatal(err)
	}
	console := http.NewServeMux()
	s.Routes(console)
	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(old)
	get := func(mux *http.ServeMux, path, lang string) string {
		t.Helper()
		logs.Reset()
		w := httptest.NewRecorder()
		req := grantedOperatorRequest(httptest.NewRequest("GET", path, nil), true, true)
		req.Header.Set("Accept-Language", lang)
		mux.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Errorf("%s status %d", path, w.Code)
			return ""
		}
		if strings.Count(logs.String(), bad) != 1 || strings.Contains(logs.String(), "sample-label-") || !strings.Contains(logs.String(), "error=") {
			t.Errorf("%s expected one safe catalogue error", path)
		}
		return w.Body.String()
	}
	body := get(api, "/v1/operator/findings", "en")
	var page operator.FindingPage
	if err := json.Unmarshal([]byte(body), &page); err != nil || len(page.Items) != 5 {
		t.Errorf("API retained %d items, want five: %v", len(page.Items), err)
	}
	if n := strings.Count(body, `"actions_unavailable"`); n != 2 {
		t.Errorf("API returned %d actions_unavailable fields, want two", n)
	}
	resolved := 0
	for _, item := range page.Items {
		if item.Status == "resolved" {
			resolved++
			if item.MachineID != bad || item.ActionsUnavailable || item.ActionKinds == nil || len(item.ActionKinds) != 0 {
				t.Error("resolved finding must have an empty action list and no unavailable flag on the failed device")
			}
		} else if item.MachineID == bad {
			if item.ActionKinds == nil || len(item.ActionKinds) != 0 || !item.ActionsUnavailable {
				t.Error("failed device retained actions or lost state")
			}
		} else if item.ActionsUnavailable || !slices.Equal(item.ActionKinds, []operator.MachineActionKind{operator.MachineActionDeviceSync}) {
			t.Error("other device lost actions")
		}
	}
	if resolved != 1 {
		t.Errorf("got %d resolved findings, want one", resolved)
	}
	client := findingsOperatorClient(t, api)
	if got, err := client.Findings(t.Context(), operator.FindingQuery{}); err != nil || !reflect.DeepEqual(got, page) {
		t.Errorf("CLI did not accept the same findings page: %v", err)
	}
	for _, tc := range []struct{ lang, text string }{{"en", "Next steps unavailable"}, {"zh-Hant", "無法取得後續步驟"}} {
		body := get(console, "/attention", tc.lang)
		if strings.Count(body, `href="/machines/`+bad+`">`+tc.text+"</a>") != 2 || strings.Contains(body, "/machines/"+bad+"?section=actions") ||
			strings.Count(body, web.FindingActionPath(good, operator.MachineActionDeviceSync)) != 2 || !strings.Contains(body, "</html>") {
			t.Errorf("%s expected two unavailable rows and two unaffected rows", tc.lang)
		}
	}
}
