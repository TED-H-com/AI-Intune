package operatorclient

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

func fleetHealthFixture(now time.Time) operator.FleetHealthResult {
	return operator.FleetHealthResult{
		SchemaVersion: operator.FleetHealthSchemaVersion,
		EvaluatedAt:   now,
		DeadSignals: operator.FleetDeadSignalSection{
			Available: true, WindowSeconds: 21600, MinRows: 10,
			Items: []operator.FleetDeadSignal{{
				MachineID: "m-1", DisplayName: "Studio Mac", Table: "observations",
				Column: "observation_age_seconds", Rows: 24, Reason: "observation_age_seconds is empty",
			}},
		},
		DoubleAgents: operator.FleetDoubleAgentSection{
			Available: true, WindowSeconds: 21600, MinOverlapSeconds: 300,
			Items: []operator.FleetDoubleAgent{{
				MachineID: "m-2", DisplayName: "Lab PC", Peak: 2,
				From: now.Add(-2 * time.Hour), Until: now.Add(-time.Hour), OverlapSeconds: 3600,
				Reason: "Lab PC: up to 2 agents reported at the same time",
				Runs: []operator.FleetAgentRun{
					{StartedAt: now.Add(-3 * time.Hour), First: now.Add(-3 * time.Hour), Last: now.Add(-time.Hour), Checkins: 12},
					{StartedAt: now.Add(-2 * time.Hour), First: now.Add(-2 * time.Hour), Last: now.Add(-time.Hour), Checkins: 12},
				},
			}},
		},
		HubEvents: operator.FleetHubEventSection{
			Available: true, From: now.Add(-24 * time.Hour), To: now, Total: 1,
			Items: []operator.FleetHubEvent{{At: now.Add(-time.Minute), Kind: "start", Detail: "Hub started"}},
		},
	}
}

func fleetHealthClientRead(t *testing.T, body []byte, cacheControl string) (operator.FleetHealthResult, error) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/operator/fleet-health" || r.URL.RawQuery != "" {
			t.Errorf("request=%s %s?%s", r.Method, r.URL.Path, r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		if cacheControl != "" {
			w.Header().Set("Cache-Control", cacheControl)
		}
		_, _ = w.Write(body)
	}))
	defer server.Close()
	return operatorClientForServer(t, server).FleetHealth(t.Context())
}

func TestFleetHealthClientReadsWhatTheHubSends(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	want := fleetHealthFixture(now)
	body, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := fleetHealthClientRead(t, body, "no-store")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.DeadSignals.Items) != 1 || got.DeadSignals.Items[0].Column != "observation_age_seconds" ||
		len(got.DoubleAgents.Items) != 1 || got.DoubleAgents.Items[0].Peak != 2 ||
		len(got.HubEvents.Items) != 1 || !got.EvaluatedAt.Equal(now) {
		t.Fatalf("got=%+v", got)
	}
}

func TestFleetHealthClientRefusesAnAnswerItCannotTrust(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	cases := map[string]func(*operator.FleetHealthResult){
		"another schema":                      func(r *operator.FleetHealthResult) { r.SchemaVersion = 2 },
		"unavailable section with items":      func(r *operator.FleetHealthResult) { r.DeadSignals.Available = false },
		"null double agent list":              func(r *operator.FleetHealthResult) { r.DoubleAgents.Items = nil },
		"one agent called a double agent":     func(r *operator.FleetHealthResult) { r.DoubleAgents.Items[0].Peak = 1 },
		"cut Hub log not marked as cut":       func(r *operator.FleetHealthResult) { r.HubEvents.Total = 5 },
		"Hub log marked cut but whole":        func(r *operator.FleetHealthResult) { r.HubEvents.Truncated = true },
		"Hub log window not ending now":       func(r *operator.FleetHealthResult) { r.HubEvents.To = now.Add(-time.Hour) },
		"evaluation time outside UTC":         func(r *operator.FleetHealthResult) { r.EvaluatedAt = now.In(time.FixedZone("x", 3600)) },
		"dead signal with too few rows":       func(r *operator.FleetHealthResult) { r.DeadSignals.Items[0].Rows = 3 },
		"unavailable Hub log that has events": func(r *operator.FleetHealthResult) { r.HubEvents.Available = false },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			result := fleetHealthFixture(now)
			mutate(&result)
			body, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := fleetHealthClientRead(t, body, "no-store"); err == nil {
				t.Fatal("the client accepted an answer that contradicts itself")
			}
		})
	}
	body, _ := json.Marshal(fleetHealthFixture(now))
	if _, err := fleetHealthClientRead(t, body, ""); err == nil {
		t.Fatal("the client accepted a fleet health answer that a cache may keep")
	}
	extra := strings.Replace(string(body), `"schema_version":1`, `"schema_version":1,"surprise":true`, 1)
	if _, err := fleetHealthClientRead(t, []byte(extra), "no-store"); err == nil ||
		!strings.Contains(err.Error(), "older than the Hub") {
		t.Fatalf("unknown field err=%v", err)
	}
}
