package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agentlink"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/web"
)

func TestFindingsActionParity(t *testing.T) {
	for _, tc := range []struct {
		name    string
		want    []operator.MachineActionKind
		anchors []string
	}{
		{"ticket pending", []operator.MachineActionKind{"revoke_enrollment_token", "retire"}, []string{"action-enrollment", "action-lifecycle"}},
		{"ticket gone", []operator.MachineActionKind{"retire"}, []string{"action-lifecycle"}},
		{"assigned", []operator.MachineActionKind{"open_terminal", "device_sync"}, []string{"action-terminal", "action-device-sync"}},
		{"diagnostics", []operator.MachineActionKind{"open_terminal", "device_sync", "collect_diagnostics"}, []string{"action-terminal", "action-device-sync", "action-collect-diagnostics"}},
		{"other", []operator.MachineActionKind{"device_sync"}, []string{"action-device-sync"}},
		{"unlinked", []operator.MachineActionKind{"device_sync"}, []string{"action-device-sync"}},
		{"conflict", []operator.MachineActionKind{"identity_accept", "retire"}, []string{"action-identity", "action-lifecycle"}},
		{"monitor conflict", []operator.MachineActionKind{"identity_accept", "retire"}, []string{"action-identity"}},
		{"monitor", []operator.MachineActionKind{"retire"}, nil},
		{"clearing", []operator.MachineActionKind{"device_sync"}, []string{"action-device-sync"}},
		{"quiet", []operator.MachineActionKind{"open_terminal", "device_sync"}, nil},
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
			if tc.name == "ticket pending" {
				id, _, err = f.store.CreateEnrollTokenFor("sample-host-2", time.Hour)
				if err != nil {
					t.Fatal(err)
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
				enabled := true
				for _, at := range []time.Time{now.Add(-5 * time.Minute), now} {
					c := model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: at, JobsEnabled: &enabled, DeviceSyncV1: true, DiskFreeBytes: 5 << 30, DiskTotalBytes: 100 << 30}
					c.CollectDiagnosticsV1 = tc.name == "diagnostics" || tc.name == "clearing"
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
			for _, granted := range []bool{true, false} {
				get := func(path string) string {
					t.Helper()
					w := httptest.NewRecorder()
					mux.ServeHTTP(w, grantedOperatorRequest(httptest.NewRequest("GET", path, nil), granted, granted))
					if w.Code != 200 || !strings.Contains(w.Body.String(), "</html>") {
						t.Fatalf("GET %s status %d", path, w.Code)
					}
					return w.Body.String()
				}
				api := func(path string) *httptest.ResponseRecorder {
					t.Helper()
					w := machineActionsRequest(t, f, "/v1/operator"+path, granted, granted)
					if w.Code != 200 {
						t.Fatalf("GET %s status %d", path, w.Code)
					}
					return w
				}
				catalogue := decodeMachineActions(t, api("/machines/"+id+"/actions"))
				var page operator.FindingPage
				if err := json.Unmarshal(api("/findings?machine="+id).Body.Bytes(), &page); err != nil || len(page.Items) != 1 {
					t.Fatalf("findings %d: %v", len(page.Items), err)
				}
				item := page.Items[0]
				if tc.name == "clearing" && (item.EvidenceState != "clearing" || item.AbsentSince == nil || !item.AbsentSince.Equal(now) || item.ClearsAfter == nil || !item.ClearsAfter.Equal(now.Add(5*time.Minute))) {
					t.Error("API missing clearing times")
				}
				if tc.name == "resolved" && (item.EvidenceState != "" || item.AbsentSince != nil || item.ClearsAfter != nil) {
					t.Error("resolved item has live evidence")
				}
				want, anchors := tc.want, tc.anchors
				if !granted {
					want, anchors = nil, nil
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
		})
	}
}
