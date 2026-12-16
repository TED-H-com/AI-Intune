package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestOperatorFleetHealthAnswersWithEverySection(t *testing.T) {
	f := observedOperatorFixture(t)
	if err := f.store.RecordHubEvent(store.HubStarted, "fleet health handler test", time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	rec := operatorRequest(t, f.mux, http.MethodGet, "/v1/operator/fleet-health", "", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" ||
		!strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("status=%d headers=%v body=%s", rec.Code, rec.Header(), rec.Body.String())
	}
	for _, fragment := range []string{`"dead_signals":{"available":true`, `"double_agents":{"available":true`,
		`"hub_events":{"available":true`, `"items":[]`} {
		if !strings.Contains(rec.Body.String(), fragment) {
			t.Errorf("body lacks %s: %s", fragment, rec.Body.String())
		}
	}
	var got operator.FleetHealthResult
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.SchemaVersion != operator.FleetHealthSchemaVersion || got.HubEvents.Total != 1 ||
		got.HubEvents.Items[0].Detail != "fleet health handler test" {
		t.Fatalf("got=%+v", got)
	}
}

func TestOperatorFleetHealthRefusesAQuery(t *testing.T) {
	f := observedOperatorFixture(t)
	for _, query := range []string{"?", "?window=1h", "?limit=5"} {
		rec := operatorRequest(t, f.mux, http.MethodGet, "/v1/operator/fleet-health"+query, "", "")
		assertAPIError(t, rec, http.StatusBadRequest, "BAD_REQUEST")
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: refusal can be cached: %v", query, rec.Header())
		}
	}
}

// A store that cannot be read still answers 200, with each section saying it
// could not be read, so a monitor never takes a failed read for a clean fleet.
func TestOperatorFleetHealthMarksUnreadableSections(t *testing.T) {
	f := observedOperatorFixture(t)
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	rec := operatorRequest(t, f.mux, http.MethodGet, "/v1/operator/fleet-health", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got operator.FleetHealthResult
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.DeadSignals.Available || got.DoubleAgents.Available || got.HubEvents.Available ||
		got.DeadSignals.Items == nil || got.DoubleAgents.Items == nil || got.HubEvents.Items == nil {
		t.Fatalf("unreadable store reported as read: %+v", got)
	}
}
