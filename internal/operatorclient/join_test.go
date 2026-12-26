package operatorclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestJoinRequestsListSafeContract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/v1/operator/joins" {
			t.Error("wrong read route")
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Write([]byte(joinsBody(joinClientDigest)))
	}))
	defer server.Close()
	c := operatorClientForServer(t, server)
	rows, err := c.JoinRequestsList(context.Background())
	if err != nil || len(rows) != 1 || rows[0].Code != "ABCD-2345" || rows[0].Digest != joinClientDigest || !rows[0].InstallerWaiting || rows[0].LastContactAt == nil {
		t.Fatal("join metadata read", err)
	}
}

// A join row without a canonical reviewed digest could not be decided under
// the safe-write pattern, so the client refuses the whole read.
func TestJoinRequestsListRefusesRowsWithoutCanonicalDigest(t *testing.T) {
	for _, digest := range []string{"", "ABC", strings.ToUpper(joinClientDigest)} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.Write([]byte(joinsBody(digest)))
		}))
		c := operatorClientForServer(t, server)
		if _, err := c.JoinRequestsList(context.Background()); err == nil || !strings.Contains(err.Error(), "preview_digest") {
			t.Errorf("digest %q: want refusal, got %v", digest, err)
		}
		server.Close()
	}
}

const joinClientDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func joinsBody(digest string) string {
	return `{"requests":[{"join_code":"ABCD-2345","hostname":"host-b","os":"linux","arch":"amd64","user":"operator","client_ip":"192.0.2.10","created_at":"2026-10-18T00:00:00Z","expires_at":"2026-10-18T00:15:00Z","state":"pending","installer_waiting":true,"last_contact_at":"2026-10-18T00:00:05Z","preview_digest":"` + digest + `"}]}`
}
