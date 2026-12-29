package operatorclient

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestFindingsClientRejectsUnverifiedResponses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/operator/findings":
			if r.URL.Query().Get("machine") != "sample-host-1" || r.URL.Query().Get("limit") != "5" {
				t.Error("filters lost")
			}
			_, _ = w.Write([]byte(`{"items":[],"counts":{"needs-action":0,"quiet":0,"resolved":0}}`))
		case "/v1/operator/findings/reopen-preview":
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write([]byte(`{"action":"finding-reopen","items":[],"preview_digest":"invalid","replayed":false}`))
		default:
			t.Error("unexpected path")
		}
	}))
	defer server.Close()
	client := operatorClientForServer(t, server)
	if _, err := client.Findings(t.Context(), operator.FindingQuery{Machine: "sample-host-1", Limit: 5}); err == nil {
		t.Fatal("accepted cacheable response")
	}
	if _, err := client.PreviewFindings(t.Context(), store.FindingRequest{Reopen: true, ItemIDs: []int64{1}, Reason: "review"}); err == nil {
		t.Fatal("accepted mismatched preview")
	}
}

func TestFindingsClientStaleItems(t *testing.T) {
	const item = `{"item_id":8,"machine_id":"sample-device","display_name":"Dune","code":"reachability.unreachable","current_state":"retired"}`
	const deadline = `,"until":"2026-01-02T12:00:00Z"}`
	const missing = `{"item_id":9,"machine_id":"","display_name":"","code":"","current_state":"unavailable"}`
	for _, tc := range []struct {
		name, items string
		valid       bool
	}{
		{"retired", item + "," + missing, true},
		{"deferred", strings.Replace(item, `"retired"}`, `"deferred"`+deadline, 1) + "," + missing, true},
		{"wrong order", missing + "," + item, false},
		{"missing item", item, false},
		{"wrong id", strings.Replace(item, "8", "7", 1) + "," + missing, false},
		{"wrong type", `"bad"`, false},
		{"unknown state", strings.Replace(item, "retired", "quiet", 1) + "," + missing, false},
		{"no deadline", strings.Replace(item, "retired", "acknowledged", 1) + "," + missing, false},
		{"extra deadline", strings.TrimSuffix(item, "}") + deadline + "," + missing, false},
		{"null deadline", strings.TrimSuffix(item, "}") + `,"until":null},` + missing, false},
		{"invalid deadline", strings.Replace(item, `"retired"}`, `"deferred","until":"later"}`, 1) + "," + missing, false},
		{"missing code", strings.Replace(item, `"code":"reachability.unreachable",`, "", 1) + "," + missing, false},
		{"empty device", strings.Replace(item, "sample-device", "", 1) + "," + missing, false},
		{"duplicate field", strings.TrimSuffix(item, "}") + `,"item_id":8},` + missing, false},
		{"unknown field", strings.TrimSuffix(item, "}") + `,"reason":"review"},` + missing, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"code":"FINDING_NOT_OPEN","message":"Nothing changed.","items":[` + tc.items + `]}`))
			}))
			defer server.Close()
			_, err := operatorClientForServer(t, server).PreviewFindings(t.Context(), store.FindingRequest{Reopen: true, ItemIDs: []int64{8, 9}, Reason: "review"})
			var refusal *APIError
			if err == nil || errors.As(err, &refusal) != tc.valid {
				t.Fatalf("valid=%t, error %v", tc.valid, err)
			}
			if tc.valid && (len(refusal.Items) != 2 || refusal.Items[0].ItemID != 8 || refusal.Items[1].CurrentState != "unavailable" ||
				(refusal.Items[0].Until != nil) != (tc.name == "deferred")) {
				t.Error("lost item states")
			}
		})
	}
}

func TestFindingsUnavailableActions(t *testing.T) {
	for _, tc := range []struct {
		name, status, actions string
		valid                 bool
	}{
		{"unavailable", "quiet", "[]", true}, {"contradiction", "needs-action", `["device_sync"]`, false}, {"resolved", "resolved", "[]", false}, {"null", "quiet", "null", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Cache-Control", "no-store")
				row := operator.FindingItem{FindingItem: store.FindingItem{ItemID: 1, MachineID: "sample-host-1", Code: "disk.space", Status: tc.status}, ActionsUnavailable: true}
				if err := json.Unmarshal([]byte(tc.actions), &row.ActionKinds); err != nil {
					t.Error(err)
				}
				_ = json.NewEncoder(w).Encode(operator.FindingPage{Items: []operator.FindingItem{row}})
			}))
			defer server.Close()
			page, err := operatorClientForServer(t, server).Findings(t.Context(), operator.FindingQuery{})
			if (err == nil) != tc.valid || tc.valid && (len(page.Items) != 1 || !page.Items[0].ActionsUnavailable) {
				t.Errorf("valid=%t err=%v", tc.valid, err)
			}
		})
	}
}
