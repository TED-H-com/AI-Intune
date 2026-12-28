package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/web"
)

// joinsCLIServer serves the Hub's whole HTTP handler, operator API and
// console together, so the command reads the Waiting to join page's own
// route as a View operator.
func joinsCLIServer(t *testing.T, f jobsFixture, paths *[]string) (string, machineCommandDeps) {
	t.Helper()
	ui, err := web.New(f.store, "")
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newHubHTTPHandler(&hub{store: f.store, artifactsDir: f.artifactsDir}, ui, &boundaryAuthorizer{allow: true}, testOperatorAuthority)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*paths = append(*paths, r.Method+" "+r.URL.RequestURI())
		r.Host = testOperatorAuthority
		r.RemoteAddr = boundaryPrincipal(operatorauth.View).SourceAddr + ":1234"
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return machineHTTPTestDeps(t, server)
}

func TestJoinsCLIListsTheDevicesTheConsoleShows(t *testing.T) {
	f := observedOperatorFixture(t)
	now := time.Now().UTC()
	for i, j := range []store.JoinRequest{
		{Code: "AB12-CD34", Hostname: "lab-gpu-01", OS: "linux", Arch: "amd64", User: "ops", ClientIP: "100.64.0.21"},
		{Code: "EF56-GH78", Hostname: "studio-mac", OS: "darwin", Arch: "arm64", User: "ana", ClientIP: "100.64.0.22"},
	} {
		j.CreatedAt = now.Add(time.Duration(i) * time.Second)
		j.ExpiresAt = now.Add(10 * time.Minute)
		if err := f.store.StartJoin(j, []byte(strings.Repeat(string(rune('a'+i)), 32))); err != nil {
			t.Fatal(err)
		}
	}
	// An approval whose installer ticket this Hub no longer holds reads as
	// expired, on the console and here alike.
	if err := f.store.TransitionJoin("EF56-GH78", "pending", "approved", nil); err != nil {
		t.Fatal(err)
	}
	var paths []string
	base, deps := joinsCLIServer(t, f, &paths)

	var out, errOut bytes.Buffer
	if err := runJoinsCommandWithDeps(t.Context(), []string{"--hub-url", base}, &out, &errOut, deps, func() time.Time { return now.Add(time.Second) }); err != nil {
		t.Fatalf("joins: %v; stderr=%s", err, errOut.String())
	}
	text := out.String()
	// The installer that has not asked since the restart still counts: a
	// running installer asks again within seconds. The expired approval
	// stays listed without counting.
	for _, want := range []string{
		"HTTP operator API. 1 device is waiting to join.\n",
		"CODE", "NAME IF APPROVED", "LAST CONTACT", "STATE",
		`"AB12-CD34"`, `"lab-gpu-01"`, `"Lab-Gpu-01"`, `"linux/amd64"`, `"ops"`, `"100.64.0.21"`,
		"The installer has not asked since the Hub started. Run clawctl-hub joins again in a few seconds. If it still has not asked, run the join command on the device again and approve the new code.\n",
		`"EF56-GH78"`, `"Studio-Mac"`, "Approval expired. The installer has not asked since the Hub started. The registration the first approval created stays on the roster until you retire it.\n",
		"in 9 min",
		"Match the code shown on each new device before you approve it.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text output missing %q:\n%s", want, text)
		}
	}
	if strings.Index(text, `"AB12-CD34"`) > strings.Index(text, `"EF56-GH78"`) {
		t.Errorf("devices are not in the order they asked to join:\n%s", text)
	}
	if strings.Contains(text, "Approve again") || strings.Contains(text, "Waiting for approval") || strings.Count(text, "The installer has not asked since the Hub started.") != 2 || strings.Contains(text, "INSTALLER WAITING") {
		t.Error("both installers should be absent after restart, without a prompt to approve")
	}
	if len(paths) != 1 || paths[0] != "GET /v1/operator/joins" {
		t.Fatalf("requests=%v, want one GET /v1/operator/joins", paths)
	}

	out.Reset()
	if err := runJoinsCommandWithDeps(t.Context(), []string{"--hub-url", base, "--json"}, &out, &errOut, deps, time.Now); err != nil {
		t.Fatalf("joins --json: %v; stderr=%s", err, errOut.String())
	}
	var doc operator.JoinRequestsResult
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("JSON output %q: %v", out.String(), err)
	}
	if len(doc.Requests) != 2 || doc.Requests[0].Code != "AB12-CD34" || doc.Requests[1].State != "approval_expired" || doc.Requests[0].Digest == "" {
		t.Fatalf("JSON requests=%+v", doc.Requests)
	}
}

func TestJoinsCLISaysWhenNoDeviceIsWaiting(t *testing.T) {
	f := observedOperatorFixture(t)
	var paths []string
	base, deps := joinsCLIServer(t, f, &paths)
	var out, errOut bytes.Buffer
	if err := runJoinsCommandWithDeps(t.Context(), []string{"--hub-url", base}, &out, &errOut, deps, time.Now); err != nil {
		t.Fatalf("joins: %v; stderr=%s", err, errOut.String())
	}
	if got, want := out.String(), "HTTP operator API. No devices are waiting to join.\n"; got != want {
		t.Fatalf("output=%q, want %q", got, want)
	}
	out.Reset()
	if err := runJoinsCommandWithDeps(t.Context(), []string{"--hub-url", base, "--json"}, &out, &errOut, deps, time.Now); err != nil {
		t.Fatalf("joins --json: %v; stderr=%s", err, errOut.String())
	}
	if got := strings.TrimSpace(out.String()); got != `{"requests":[]}` && !strings.Contains(got, `"requests": []`) {
		t.Fatalf("JSON output=%q, want an empty requests list", got)
	}
}

func TestJoinsCLIStatesExpiryAndHidesTerminalEscapes(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	var out bytes.Buffer
	err := writeJoins(&out, []store.JoinRequest{
		{Code: "ZZ99-YY88", Hostname: "evil\x1b]8;;x\x07host", OS: "linux", Arch: "arm64", User: "u", ClientIP: "10.0.0.9", State: "approval_expired", LastContactAt: &now, InstallerWaiting: true, ExpiresAt: now.Add(30 * time.Second)},
		{Code: "QQ11-RR22", Hostname: "old", OS: "linux", Arch: "amd64", State: "pending", ExpiresAt: now.Add(-time.Second)},
		{Code: "PP33-SS44", Hostname: "new", OS: "windows", Arch: "amd64", State: "approved", LastContactAt: &now, InstallerWaiting: true, ExpiresAt: now.Add(5 * time.Minute)},
		{Code: "TT55-UU66", Hostname: "odd", OS: "linux", Arch: "amd64", State: "rejected\x1b[2J"},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if strings.ContainsAny(text, "\x1b\x07") {
		t.Fatalf("terminal escape reached the output: %q", text)
	}
	for _, want := range []string{
		"Approval expired. Approve again to create a new registration. The registration the first approval created stays on the roster until you retire it.\n",
		"Approved. The installer has not collected the approval.",
		"in under a minute", "2026-12-17T12:00:00Z",
		"in 5 min",
		"expired",
		`\x1b`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("output missing %q:\n%s", want, text)
		}
	}
	if strings.Count(text, "2026-12-17T12:00:00Z") != 2 || strings.Contains(text, "INSTALLER WAITING") {
		t.Error("expected both recorded contact times and no waiting claim")
	}
	// The pending request that has not asked since the Hub started and the
	// expired approval whose installer is asking again count; the others stay
	// listed.
	if !strings.HasPrefix(text, "HTTP operator API. 2 devices are waiting to join.\n") {
		t.Errorf("count line: %q", text)
	}
}

// The headline counts only the requests waiting for approval: pending, with
// the installer asking or not heard from since the Hub started, and an
// expired approval whose installer is asking again. A stopped installer, an
// approval and an expired approval nobody asks for stay listed under it.
func TestJoinsCLIHeadlineCountsRequestsWaitingForApproval(t *testing.T) {
	now := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	stopped := now.Add(-time.Minute)
	row := func(code, state string, contact *time.Time, waiting bool) store.JoinRequest {
		return store.JoinRequest{Code: code, Hostname: "sample-host-1", OS: "linux", Arch: "amd64", State: state, LastContactAt: contact, InstallerWaiting: waiting, ExpiresAt: now.Add(10 * time.Minute)}
	}
	for _, tc := range []struct {
		name     string
		rows     []store.JoinRequest
		headline string
	}{
		{"dead installers", []store.JoinRequest{
			row("AAAA-0001", "pending", &stopped, false), row("AAAA-0002", "pending", &stopped, false),
			row("AAAA-0003", "pending", &stopped, false), row("AAAA-0004", "pending", &stopped, false),
			row("AAAA-0005", "approval_expired", &stopped, false),
		}, "HTTP operator API. No device is waiting for approval.\n"},
		{"mixed", []store.JoinRequest{
			row("BBBB-0001", "pending", &now, true), row("BBBB-0002", "pending", nil, false),
			row("BBBB-0003", "pending", &stopped, false), row("BBBB-0004", "approval_expired", &now, true),
			row("BBBB-0005", "approved", &now, true),
		}, "HTTP operator API. 3 devices are waiting to join.\n"},
		{"one", []store.JoinRequest{row("CCCC-0001", "pending", &now, true), row("CCCC-0002", "approved", &stopped, false)},
			"HTTP operator API. 1 device is waiting to join.\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := writeJoins(&out, tc.rows, now); err != nil {
				t.Fatal(err)
			}
			text := out.String()
			if !strings.HasPrefix(text, tc.headline) {
				t.Errorf("headline: %q, want %q", text, tc.headline)
			}
			for _, j := range tc.rows {
				if !strings.Contains(text, `"`+j.Code+`"`) {
					t.Errorf("%s is not listed:\n%s", j.Code, text)
				}
			}
		})
	}
	var out bytes.Buffer
	if err := writeJoins(&out, []store.JoinRequest{row("DDDD-0001", "pending", &stopped, false)}, now); err != nil {
		t.Fatal(err)
	}
	const want = "The installer stopped asking at 2026-01-02T15:03:05Z. Run the join command on the device again and approve the new code.\n"
	if text := out.String(); strings.Count(text, want) != 1 || strings.Contains(text, "Waiting for approval") {
		t.Errorf("stopped installer reads:\n%s", text)
	}
}

func TestJoinsCLIRejectsArguments(t *testing.T) {
	var out, errOut bytes.Buffer
	err := runJoinsCommandWithDeps(t.Context(), []string{"approve"}, &out, &errOut, machineCommandDeps{}, time.Now)
	if err == nil || !strings.Contains(err.Error(), "positional arguments are not accepted") {
		t.Fatalf("err=%v", err)
	}
}

func TestJoinsCLILastRequestAndDecision(t *testing.T) {
	now := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		state  string
		recent bool
		want   string
	}{
		{"pending", true, "Waiting for approval.\n"},
		{"pending", false, "The installer stopped asking at 2026-01-02T15:03:05Z. Run the join command on the device again and approve the new code.\n"},
		{"approved", true, "Approved. The installer has not collected the approval.\n"},
		{"approved", false, "Approved. The installer has not collected the approval. Run the join command on the device again and approve the new code. The registration this approval created stays on the roster until you retire it.\n"},
	} {
		at := now
		if !tc.recent {
			at = now.Add(-time.Minute)
		}
		var out bytes.Buffer
		row := store.JoinRequest{State: tc.state, InstallerWaiting: tc.recent, LastContactAt: &at}
		if err := writeJoins(&out, []store.JoinRequest{row}, now); err != nil {
			t.Fatal(err)
		}
		text := out.String()
		if strings.Contains(text, "INSTALLER WAITING") || strings.Count(text, tc.want) != 1 || !strings.Contains(text, at.Format(time.RFC3339)+"  ") {
			t.Errorf("%s recent=%v: want state %q and the contact time:\n%s", tc.state, tc.recent, tc.want, text)
		}
	}
}

func TestJoinsCLIQueueFull(t *testing.T) {
	now := time.Date(2026, 1, 1, 9, 0, 0, 0, time.FixedZone("east", 3600))
	rows := make([]store.JoinRequest, store.JoinQueueCapacity)
	for i := range rows {
		rows[i].ExpiresAt = now.Add(10 * time.Minute)
	}
	rows[4].ExpiresAt = now.Add(3 * time.Minute)
	const notice = "All 20 join slots are taken. Approve or reject a waiting device below, or wait until 08:03 UTC, when the oldest request expires."
	for _, n := range []int{19, 20} {
		var out bytes.Buffer
		if err := writeJoins(&out, rows[:n], now); err != nil {
			t.Fatal(err)
		}
		text := out.String()
		if n == 19 && strings.Contains(text, "join slots") || n == 20 && strings.Index(text, notice) <= strings.LastIndex(text, "in 10 min") {
			t.Errorf("wrong queue notice for %d requests", n)
		}
	}
}

// The time left on a join code is never rounded up, the same as on the page.
func TestJoinExpiresTextNeverRoundsUp(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	for left, want := range map[time.Duration]string{
		0:                              "expired",
		time.Second:                    "in under a minute",
		59 * time.Second:               "in under a minute",
		time.Minute:                    "in 1 min",
		2*time.Minute + time.Second:    "in 2 min",
		9*time.Minute + 59*time.Second: "in 9 min",
	} {
		if got := joinExpiresText(now.Add(left), now); got != want {
			t.Errorf("%v left = %q, want %q", left, got, want)
		}
	}
}

// An approved request shows the name it was approved with, as the console
// does; a pending one shows the name it would get.
func TestJoinsCLINamesTheApproval(t *testing.T) {
	now := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	rows := []store.JoinRequest{
		{Code: "AAAA-0001", Hostname: "sample-host-1", OS: "linux", Arch: "amd64", State: "approved", ApprovedName: "Lab Printer", LastContactAt: &now, InstallerWaiting: true, ExpiresAt: now.Add(10 * time.Minute)},
		{Code: "AAAA-0002", Hostname: "sample-host-2", OS: "linux", Arch: "amd64", State: "pending", LastContactAt: &now, InstallerWaiting: true, ExpiresAt: now.Add(10 * time.Minute)},
	}
	var out bytes.Buffer
	if err := writeJoins(&out, rows, now); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out.String(), "\n")
	if len(lines) < 4 || !strings.Contains(lines[2], `"Lab Printer"`) || strings.Contains(lines[2], `"Sample-Host-1"`) || !strings.Contains(lines[3], `"Sample-Host-2"`) {
		t.Fatalf("approved and pending names:\n%s", out.String())
	}
}
