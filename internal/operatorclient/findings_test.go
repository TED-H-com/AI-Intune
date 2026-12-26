package operatorclient

import (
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
