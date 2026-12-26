package operatorclient

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The Sign-ins read answers with a JSON array, not an object, and the client
// decodes it with the same strict rules as every other read.
func TestSigninsReadsTheHubsArray(t *testing.T) {
	body := `[{"cli":"claude","slot":1,"hosts":[{"machine_id":"m-1","display_name":"desk","cli":"claude","slot":1,"status":"logged_out","reason":""}],"needs":1}]`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/operator/signins" || r.Method != http.MethodGet {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	c := operatorClientForServer(t, server)
	groups, err := c.Signins(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].CLI != "claude" || groups[0].Needs != 1 || len(groups[0].Hosts) != 1 ||
		groups[0].Hosts[0].MachineID != "m-1" || groups[0].Hosts[0].Status != "logged_out" {
		t.Fatalf("groups=%+v", groups)
	}
	body = `[{"cli":"agy","slot":1,"hosts":[{"machine_id":"sample-1","display_name":"sample-host-1","cli":"agy","slot":1,"status":"logged_out","reason":"","not_installed":true}],"needs":1,"saved_signin_issue":"expired"}]`
	if groups, err = c.Signins(t.Context()); err != nil || len(groups) != 1 || groups[0].SavedSigninIssue != "expired" || groups[0].Needs != 1 || len(groups[0].Hosts) != 1 || !groups[0].Hosts[0].NotInstalled {
		t.Fatalf("missing saved sign-in issue: %v", err)
	}
	body = `[]`
	if groups, err = c.Signins(t.Context()); err != nil || len(groups) != 0 {
		t.Fatalf("empty list: groups=%+v err=%v", groups, err)
	}
	for raw, want := range map[string]string{
		`{"cli":"claude"}`:                   "must be a JSON array",
		`[{"cli":"claude","CLI":"codex"}]`:   "invalid supervision response",
		`[{"cli":"claude","surprise":true}]`: "probably older than the Hub",
		`[] []`:                              "trailing JSON",
		`null`:                               "must be a JSON array",
	} {
		body = raw
		if _, err := c.Signins(t.Context()); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err=%v, want %q", raw, err, want)
		}
	}
}
