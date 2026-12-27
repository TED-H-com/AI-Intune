package operatorclient

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
