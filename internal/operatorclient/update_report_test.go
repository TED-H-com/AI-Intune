package operatorclient

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

// updateReportClientFixture is written by hand, not built by the operator
// service, so a change to the service cannot quietly change what the client
// accepts.
func updateReportClientFixture(now time.Time) operator.UpdateReport {
	canary, stable := "canary", "stable"
	desired, running, ringScope := "2026.9.8", "2026.9.5", "ring"
	deploymentID, code, reason := "dep-1", "operator_paused", "holding for the fix"
	return operator.UpdateReport{
		SchemaVersion: operator.UpdateReportSchemaVersion, EvaluatedAt: now,
		Machines: 3, Held: 2, Caveat: operator.UpdateReportCaveat,
		Rows: []operator.UpdateReportRow{
			{
				MachineID: "m-paused", DisplayName: "node-b", Ring: &canary, State: state.Online, Reporting: true,
				DesiredVersion: &desired, DesiredScope: &ringScope, RunningVersion: &running, Held: true,
				LastDeployment: &operator.UpdateReportDeployment{DeploymentID: deploymentID, Ring: canary, State: "paused", CreatedAt: now.Add(-time.Hour), BatchNo: 2},
				Holds: []operator.UpdateHold{{Kind: operator.UpdateHoldDeploymentPaused, DeploymentID: &deploymentID, Code: &code, Reason: &reason,
					Sentence: "Deployment dep-1 was paused by a person before this device's batch: holding for the fix"}},
			},
			{
				MachineID: "m-loose", DisplayName: "loose-box", State: state.Online, Reporting: true, Held: true,
				Holds: []operator.UpdateHold{
					{Kind: operator.UpdateHoldNoRing, Sentence: "This device is in no ring, so no deployment reaches it."},
					{Kind: operator.UpdateHoldMonitorOnly, Sentence: "This device is monitor only."},
				},
			},
			{
				MachineID: "m-current", DisplayName: "stable-box", Ring: &stable, State: state.Online, Reporting: true,
				DesiredVersion: &desired, DesiredScope: &ringScope, RunningVersion: &desired, Holds: []operator.UpdateHold{},
			},
		},
	}
}

func updateReportClientRead(t *testing.T, body []byte, wantQuery string, request operator.UpdateReportRequest) (operator.UpdateReport, error) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/operator/update-report" || r.URL.RawQuery != wantQuery {
			t.Errorf("request=%s %s?%s, want query %q", r.Method, r.URL.Path, r.URL.RawQuery, wantQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(body)
	}))
	defer server.Close()
	return operatorClientForServer(t, server).UpdateReport(t.Context(), request)
}

func TestUpdateReportClientReadsWhatTheHubSends(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	body, err := json.Marshal(updateReportClientFixture(now))
	if err != nil {
		t.Fatal(err)
	}
	got, err := updateReportClientRead(t, body, "", operator.UpdateReportRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Rows) != 3 || !got.Rows[0].Held || got.Rows[2].Held || got.Held != 2 {
		t.Fatalf("report = %+v", got)
	}

	held := updateReportClientFixture(now)
	ring := "canary"
	held.Filter = operator.UpdateReportFilter{Ring: &ring, HeldOnly: true}
	held.Rows = held.Rows[:1]
	body, _ = json.Marshal(held)
	if _, err := updateReportClientRead(t, body, "ring=canary&held=1", operator.UpdateReportRequest{Ring: "canary", HeldOnly: true}); err != nil {
		t.Fatalf("filtered read: %v", err)
	}
}

func TestUpdateReportClientRefusesAReportThatDoesNotAddUp(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	cases := map[string]func(*operator.UpdateReport){
		"schema":           func(r *operator.UpdateReport) { r.SchemaVersion++ },
		"caveat dropped":   func(r *operator.UpdateReport) { r.Caveat = "" },
		"held miscounted":  func(r *operator.UpdateReport) { r.Held = 1 },
		"rows missing":     func(r *operator.UpdateReport) { r.Rows = r.Rows[:2] },
		"held without why": func(r *operator.UpdateReport) { r.Rows[0].Holds = []operator.UpdateHold{} },
		"nil holds":        func(r *operator.UpdateReport) { r.Rows[2].Holds = nil },
		"unknown hold": func(r *operator.UpdateReport) {
			r.Rows[0].Holds[0].Kind = "maintenance_window"
		},
		"holds out of order": func(r *operator.UpdateReport) {
			r.Rows[1].Holds[0], r.Rows[1].Holds[1] = r.Rows[1].Holds[1], r.Rows[1].Holds[0]
		},
		"held after released": func(r *operator.UpdateReport) { r.Rows[1], r.Rows[2] = r.Rows[2], r.Rows[1] },
		"repeated device":     func(r *operator.UpdateReport) { r.Rows[2].MachineID = r.Rows[0].MachineID },
		"other filter": func(r *operator.UpdateReport) {
			ring := "stable"
			r.Filter.Ring = &ring
		},
	}
	for name, mutate := range cases {
		report := updateReportClientFixture(now)
		mutate(&report)
		body, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := updateReportClientRead(t, body, "", operator.UpdateReportRequest{}); err == nil {
			t.Fatalf("%s: client accepted a report that does not add up", name)
		}
	}

	report := updateReportClientFixture(now)
	ring := "stable"
	report.Filter.Ring = &ring
	body, _ := json.Marshal(report)
	_, err := updateReportClientRead(t, body, "ring=stable", operator.UpdateReportRequest{Ring: "stable"})
	if err == nil || !strings.Contains(err.Error(), "another ring") {
		t.Fatalf("ring filter not checked row by row: %v", err)
	}
	if _, err := (&Client{}).UpdateReport(t.Context(), operator.UpdateReportRequest{Ring: "beta"}); err == nil {
		t.Fatal("client sent a ring the Hub does not know")
	}
}
