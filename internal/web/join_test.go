package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
)

func joinHTTPRequest(mux *http.ServeMux, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "192.0.2.10:1234"
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

// joinDecisionForm is the form an administrator's page would post for one
// waiting machine: its current preview digest and a fresh key.
func joinDecisionForm(t *testing.T, s *Server, code, name, decision string) url.Values {
	t.Helper()
	rows, err := s.operator.ListJoins()
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Code == code {
			key, err := operator.NewIdempotencyKey("test-join")
			if err != nil {
				t.Fatal(err)
			}
			return url.Values{"join_id": {code}, "display_name": {name}, "decision": {decision}, "preview_digest": {row.Digest}, "idempotency_key": {key}}
		}
	}
	t.Fatalf("join %s is not listed", code)
	return nil
}

func TestJoinPublicFlowAndHumanApproval(t *testing.T) {
	s, _, bundles := configuredAgentBundleServer(t)
	s.SetHubBase("https://hub.example.com")
	mux := http.NewServeMux()
	s.JoinPublicRoutes(mux)
	script := joinHTTPRequest(mux, "GET", "/join.sh", "")
	if script.Code != 200 || script.Header().Get("Content-Type") != "text/x-shellscript" || strings.Contains(script.Body.String(), "@@CLAWCTL_PUBLIC_URL@@") || !strings.Contains(script.Body.String(), "hub='https://hub.example.com'") {
		t.Fatal("invalid public script")
	}
	response := joinHTTPRequest(mux, "POST", "/v1/join/start", `{"hostname":"host-b","os":"linux","arch":"amd64","user":"operator"}`)
	var started operator.JoinStarted
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &started) != nil {
		t.Fatalf("start: %d", response.Code)
	}
	pending := joinHTTPRequest(mux, "POST", "/v1/join/poll", `{"device_secret":"`+started.Secret+`"}`)
	if pending.Code != 202 || pending.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("pending contract")
	}
	req := httptest.NewRequest("GET", "/v1/join/bundle/amd64", nil)
	req.Header.Set("Authorization", "Bearer "+started.Secret)
	download := httptest.NewRecorder()
	mux.ServeHTTP(download, req)
	if download.Code != 200 || download.Body.String() != string(bundles["amd64"]) {
		t.Fatal("join bundle download")
	}
	viewer := diskWebPrincipal(false, false, "")
	admin := diskWebPrincipal(true, false, "")
	view := diskWebRequest(t, s, "GET", "/machines/join", nil, viewer, false)
	if view.Code != 200 || !strings.Contains(view.Body.String(), started.Code) || strings.Contains(view.Body.String(), "<button name=\"decision\"") {
		t.Fatal("viewer join page")
	}
	for _, term := range []string{"Tailscale keys are not configured", "Host-B", "192.0.2.10"} {
		if !strings.Contains(view.Body.String(), term) {
			t.Errorf("missing UI copy %s", term)
		}
	}
	form := joinDecisionForm(t, s, started.Code, "Host-B", "approve")
	denied := diskWebRequest(t, s, "POST", "/machines/join/decide", form, viewer, false)
	if denied.Code != 403 {
		t.Fatal("viewer approved")
	}
	approved := diskWebRequest(t, s, "POST", "/machines/join/decide", form, admin, false)
	if approved.Code != 303 {
		t.Fatalf("approval status %d", approved.Code)
	}
	poll := joinHTTPRequest(mux, "POST", "/v1/join/poll", `{"device_secret":"`+started.Secret+`"}`)
	var payload operator.JoinPayload
	if poll.Code != 200 || json.Unmarshal(poll.Body.Bytes(), &payload) != nil || payload.EnrollToken == "" || payload.Bundle.SHA256 == "" || payload.Tailscale != nil {
		t.Fatal("approval payload")
	}
	replay := joinHTTPRequest(mux, "POST", "/v1/join/poll", `{"device_secret":"`+started.Secret+`"}`)
	if replay.Code != 410 || strings.Contains(replay.Body.String(), payload.EnrollToken) {
		t.Fatal("approval replay")
	}
	download = httptest.NewRecorder()
	mux.ServeHTTP(download, req)
	if download.Code != 404 {
		t.Fatal("redeemed download authorization")
	}
	list := diskWebRequest(t, s, "GET", "/v1/operator/joins", nil, viewer, false)
	if list.Code != 200 || strings.Contains(list.Body.String(), payload.EnrollToken) || strings.Contains(list.Body.String(), started.Secret) {
		t.Fatal("operator read leaked secret")
	}
}
func TestJoinStrictJSONAndPublicURL(t *testing.T) {
	s, _, _ := configuredAgentBundleServer(t)
	s.SetHubBase("https://hub.example.com")
	mux := http.NewServeMux()
	s.JoinPublicRoutes(mux)
	for _, body := range []string{`{`, `null`, `[]`, `{} {}`, `{"hostname":"a","hostname":"b"}`, `{"extra":"field"}`, `{"hostname":null}`, `{"device_secret":true}`, strings.Repeat(" ", 2049)} {
		w := joinHTTPRequest(mux, "POST", "/v1/join/start", body)
		if w.Code != 400 || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("invalid JSON status %d", w.Code)
		}
	}
	for _, base := range []string{"http://hub.example.com", "https://hub.example.com/path", "https://user@hub.example.com", "https://hub.example.com;id", "https://hub.example.com?x=y", "https://hub.example.com/#x", "https://203.0.113.1", "http://127.0.0.1:8787"} {
		s.SetHubBase(base)
		w := joinHTTPRequest(mux, "GET", "/join.sh", "")
		if w.Code != 503 {
			t.Errorf("unsafe URL accepted %q", base)
		}
	}
	s.SetHubBase("https://hub.example.com")
	html := renderWithCapabilities(t, s, "/machines/join", operatorauth.CapabilityNames{View: "view"})
	if !strings.Contains(html, "No devices are waiting.") || !strings.Contains(html, "curl -fsSL https://hub.example.com/join.sh | sudo bash") {
		t.Fatal("empty state")
	}
}

func TestJoinOSAndArchChooseApprovedBundle(t *testing.T) {
	for _, osName := range []string{"linux", "windows"} {
		for _, arch := range []string{"amd64", "arm64"} {
			t.Run(osName+"-"+arch, func(t *testing.T) {
				s, _, bundles := configuredWindowsAgentBundleServer(t)
				s.SetHubBase("https://hub.example.com")
				mux := http.NewServeMux()
				s.JoinPublicRoutes(mux)
				res := joinHTTPRequest(mux, "POST", "/v1/join/start", `{"hostname":"host","os":"`+osName+`","arch":"`+arch+`","user":"operator"}`)
				var started operator.JoinStarted
				if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &started) != nil {
					t.Fatal("start failed")
				}
				key := osName + "-" + arch
				contentsKey := key
				if osName == "linux" {
					contentsKey = arch
				}
				for _, downloadKey := range []string{"amd64", "arm64", "linux-amd64", "linux-arm64", "windows-amd64", "windows-arm64"} {
					req := httptest.NewRequest("GET", "/v1/join/bundle/"+downloadKey, nil)
					req.Header.Set("Authorization", "Bearer "+started.Secret)
					w := httptest.NewRecorder()
					mux.ServeHTTP(w, req)
					allowed := downloadKey == key || osName == "linux" && downloadKey == arch
					if allowed && (w.Code != 200 || w.Body.String() != string(bundles[contentsKey])) {
						t.Fatal("wrong bundle delivered")
					}
					if !allowed && w.Code != 404 {
						t.Errorf("cross-platform download allowed: %s", downloadKey)
					}
				}
				page := diskWebRequest(t, s, "GET", "/machines/join", nil, diskWebPrincipal(true, false, ""), false)
				if !strings.Contains(page.Body.String(), osName+" / "+arch) {
					t.Fatal("approval page lacks OS and arch")
				}
				form := joinDecisionForm(t, s, started.Code, "Host", "approve")
				if w := diskWebRequest(t, s, "POST", "/machines/join/decide", form, diskWebPrincipal(true, false, ""), false); w.Code != 303 {
					t.Fatal("approval failed")
				}
				poll := joinHTTPRequest(mux, "POST", "/v1/join/poll", `{"device_secret":"`+started.Secret+`"}`)
				var payload operator.JoinPayload
				if poll.Code != 200 || json.Unmarshal(poll.Body.Bytes(), &payload) != nil {
					t.Fatal("poll failed")
				}
				if payload.Bundle.URL != "https://hub.example.com/v1/join/bundle/"+key || payload.Bundle.SHA256 != s.agentBundles.items[key].SHA256 {
					t.Fatal("approval selected wrong platform digest")
				}
			})
		}
	}
}

func TestPublicPowerShellBootstrap(t *testing.T) {
	s, _, _ := configuredAgentBundleServer(t)
	s.SetHubBase("https://hub.example.com")
	mux := http.NewServeMux()
	s.JoinPublicRoutes(mux)
	res := joinHTTPRequest(mux, "GET", "/join.ps1", "")
	script := res.Body.String()
	if res.Code != 200 || res.Header().Get("Cache-Control") != "no-store" || strings.Contains(script, "@@CLAWCTL_PUBLIC_URL@@") || !strings.Contains(script, "$Hub = 'https://hub.example.com'") {
		t.Fatal("public script not templated")
	}
	for _, term := range []string{
		"[switch]$JobsEnabled", "$jobs = 'false'", "--token-file $TokenFile", "--jobs-enabled $Jobs",
		"Join code:", "/machines/join", "expires_at", "Get-FileHash", "SHA256", "Expand-JoinBundle",
		"Unsafe agent archive member.", "Remove-Item -LiteralPath $work", "WindowsBuiltInRole]::Administrator",
		"function Protect-JoinInstallerOutput", "$Text.Replace($secret,", `(?:token|secret)`, `\bbearer`,
		"Invoke-JoinInstaller (Join-Path $stage 'install-agent-windows.ps1')",
		"@($approved.enroll_token, $started.device_secret)", "*>&1", "$LASTEXITCODE -ne 0",
		"$line = Protect-JoinInstallerOutput ([string]$_) $Secrets",
		"Add-Content -LiteralPath $LogFile -Value $line", "Last redacted output lines:",
	} {
		if !strings.Contains(script, term) {
			t.Errorf("bootstrap missing %q", term)
		}
	}
	if strings.Contains(script, "operator_token") || strings.Contains(script, "Write-Host $started") || strings.Contains(script, "Write-Host $approved") {
		t.Fatal("bootstrap exposes credentials")
	}
	if strings.Contains(script, "*> $null") {
		t.Fatal("bootstrap discards installer diagnostics")
	}
	s.SetHubBase("http://hub.example.com")
	if w := joinHTTPRequest(mux, "GET", "/join.ps1", ""); w.Code != 503 {
		t.Fatal("script served without HTTPS hub")
	}
}

func TestJoinRejectsUnknownOSAndMissingWindowsRelease(t *testing.T) {
	s, _, _ := configuredAgentBundleServer(t)
	s.SetHubBase("https://hub.example.com")
	mux := http.NewServeMux()
	s.JoinPublicRoutes(mux)
	if w := joinHTTPRequest(mux, "POST", "/v1/join/start", `{"hostname":"host","os":"plan9","arch":"amd64","user":"operator"}`); w.Code != 400 {
		t.Fatal("unknown OS accepted")
	}
	w := joinHTTPRequest(mux, "POST", "/v1/join/start", `{"hostname":"host","os":"windows","arch":"amd64","user":"Administrator"}`)
	var started operator.JoinStarted
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &started) != nil {
		t.Fatal("Administrator join rejected")
	}
	form := joinDecisionForm(t, s, started.Code, "Host", "approve")
	if approved := diskWebRequest(t, s, "POST", "/machines/join/decide", form, diskWebPrincipal(true, false, ""), false); approved.Code != 409 {
		t.Fatal("missing Windows release fell back to Linux")
	}
}

func TestJoinDecisionFormsTakeTheSafeWritePattern(t *testing.T) {
	s, _, _ := configuredAgentBundleServer(t)
	s.SetHubBase("https://hub.example.com")
	mux := http.NewServeMux()
	s.JoinPublicRoutes(mux)
	start := func(host string) operator.JoinStarted {
		t.Helper()
		w := joinHTTPRequest(mux, "POST", "/v1/join/start", `{"hostname":"`+host+`","os":"linux","arch":"amd64","user":"operator"}`)
		var started operator.JoinStarted
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &started) != nil {
			t.Fatalf("start %s: %d", host, w.Code)
		}
		return started
	}
	tickets := func() int {
		t.Helper()
		pending, err := s.store.PendingEnrollmentTickets(time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return len(pending)
	}
	a, b := start("host-a"), start("host-b")
	admin := diskWebPrincipal(true, true, "fixture")
	admin.MFAVerifiedAt = time.Now()
	viewer := diskWebPrincipal(false, false, "")

	if w := settingsWriteRequest(t, s, "GET", "/machines/join", nil, viewer, "en"); w.Code != 200 || strings.Contains(w.Body.String(), "idempotency_key") {
		t.Fatalf("viewer page: status %d, carries a key: %v", w.Code, strings.Contains(w.Body.String(), "idempotency_key"))
	}
	page := settingsWriteRequest(t, s, "GET", "/machines/join", nil, admin, "en").Body.String()
	keys, _ := formFields(t, page)
	rows, err := s.operator.ListJoins()
	if err != nil || len(rows) != 2 {
		t.Fatalf("list: %d %v", len(rows), err)
	}
	// One key for each machine's own form and one for Approve all; every
	// form carries the digest of the request the administrator is looking at.
	if len(keys) != 3 || keys[0] == "" || keys[0] == keys[1] || keys[1] == keys[2] {
		t.Fatalf("page keys %q", keys)
	}
	for _, row := range rows {
		if row.Digest == "" || strings.Count(page, `name="preview_digest" value="`+row.Digest+`"`) != 2 {
			t.Fatalf("page does not carry the digest of %s twice", row.Code)
		}
	}
	formFor := func(code, name, decision, key string) url.Values {
		for _, row := range rows {
			if row.Code == code {
				return url.Values{"join_id": {code}, "display_name": {name}, "decision": {decision}, "preview_digest": {row.Digest}, "idempotency_key": {key}}
			}
		}
		t.Fatalf("no row %s", code)
		return nil
	}
	rowKey := map[string]string{rows[0].Code: keys[0], rows[1].Code: keys[1]}

	// Approving A twice from the same page approves it once.
	approveA := formFor(a.Code, "Host-A", "approve", rowKey[a.Code])
	for i := 0; i < 2; i++ {
		if w := settingsWriteRequest(t, s, "POST", "/machines/join/decide", approveA, admin, "en"); w.Code != 303 {
			t.Fatalf("approve A, submit %d: %d %s", i+1, w.Code, w.Body.String())
		}
	}
	if n := tickets(); n != 1 {
		t.Fatalf("a repeated approve made %d tickets, want 1", n)
	}

	// A reject made from the page opened before the approval is refused in
	// both languages, and the approval stays.
	for _, tc := range []struct{ lang, heading, detail string }{
		{"en", "Device not rejected", "changed after you opened the page"},
		{"zh-Hant", "沒有拒絕這台機器", "你開啟頁面之後"},
	} {
		key, _ := operator.NewIdempotencyKey("test-join")
		w := settingsWriteRequest(t, s, "POST", "/machines/join/decide", formFor(a.Code, "Host-A", "reject", key), admin, tc.lang)
		if body := w.Body.String(); w.Code != 409 || !strings.Contains(body, tc.heading) || !strings.Contains(body, tc.detail) {
			t.Fatalf("%s stale reject: %d %s", tc.lang, w.Code, body)
		}
	}
	if n := tickets(); n != 1 {
		t.Fatalf("a stale reject changed the approval: %d tickets", n)
	}

	// A fresh approve of the approved machine says it is not waiting.
	fresh := joinDecisionForm(t, s, a.Code, "Host-A", "approve")
	if w := settingsWriteRequest(t, s, "POST", "/machines/join/decide", fresh, admin, "zh-Hant"); w.Code != 409 || !strings.Contains(w.Body.String(), "已不在等待決定") {
		t.Fatalf("approve of an approved machine: %d %s", w.Code, w.Body.String())
	}

	// A form without a key or a digest changes nothing.
	noKey := formFor(b.Code, "Host-B", "approve", "")
	noDigest := formFor(b.Code, "Host-B", "approve", rowKey[b.Code])
	noDigest.Del("preview_digest")
	for _, tc := range []struct {
		name   string
		form   url.Values
		status int
	}{{"no key", noKey, http.StatusBadRequest}, {"no digest", noDigest, http.StatusPreconditionRequired}} {
		if w := settingsWriteRequest(t, s, "POST", "/machines/join/decide", tc.form, admin, "en"); w.Code != tc.status || !strings.Contains(w.Body.String(), "Nothing changed") {
			t.Fatalf("%s: %d %s", tc.name, w.Code, w.Body.String())
		}
	}

	// With only B left to approve, the page draws no Approve all form.
	page = settingsWriteRequest(t, s, "GET", "/machines/join", nil, admin, "en").Body.String()
	if keys, _ = formFields(t, page); len(keys) != 2 || strings.Contains(page, "Approve all") {
		t.Fatalf("one machine left to approve, page keys %q, draws Approve all: %v", keys, strings.Contains(page, "Approve all"))
	}

	// Approve all that stops partway names what it already approved: B is
	// current, A was approved after the form was drawn.
	current, _ := s.operator.ListJoins()
	partway := url.Values{"decision": {"approve"}, "monitor_only": {"false"}, "idempotency_key": {keys[0] + "-all"}}
	for _, code := range []string{b.Code, a.Code} {
		digest := formFor(code, "", "", "").Get("preview_digest")
		if code == b.Code {
			for _, row := range current {
				if row.Code == code {
					digest = row.Digest
				}
			}
		}
		partway.Add("join_id", code)
		partway.Add("display_name", map[string]string{a.Code: "Host-A", b.Code: "Host-B"}[code])
		partway.Add("preview_digest", digest)
	}
	for _, tc := range []struct{ lang, detail, earlier string }{
		{"en", "changed after you opened the page", "Devices earlier in the same form were approved and stay approved: Host-B."},
		{"zh-Hant", "你開啟頁面之後", "同一張表單裡排在前面的裝置已核准，且維持核准：Host-B。"},
	} {
		w := settingsWriteRequest(t, s, "POST", "/machines/join/decide", partway, admin, tc.lang)
		if body := w.Body.String(); w.Code != 409 || !strings.Contains(body, "<b>Host-A</b>") || !strings.Contains(body, tc.detail) || !strings.Contains(body, tc.earlier) ||
			strings.Contains(body, "Nothing changed") || strings.Contains(body, "狀態未變更") {
			t.Fatalf("%s partway approve all: %d %s", tc.lang, w.Code, body)
		}
	}
	if n := tickets(); n != 2 {
		t.Fatalf("partway approve all made %d tickets in all, want 2", n)
	}

	// Approve all from a fresh page approves C and D; submitting it again
	// replays both.
	c, d := start("host-c"), start("host-d")
	page = settingsWriteRequest(t, s, "GET", "/machines/join", nil, admin, "en").Body.String()
	keys, _ = formFields(t, page)
	if len(keys) != 5 {
		t.Fatalf("fresh page keys %q", keys)
	}
	rows, _ = s.operator.ListJoins()
	all := url.Values{"decision": {"approve"}, "monitor_only": {"false"}, "idempotency_key": {keys[4]}}
	for _, row := range rows {
		if row.State != "approved" {
			all.Add("join_id", row.Code)
			all.Add("display_name", operator.JoinDisplayName(row.Hostname))
			all.Add("preview_digest", row.Digest)
		}
	}
	if got := strings.Join(all["join_id"], " "); got != c.Code+" "+d.Code && got != d.Code+" "+c.Code {
		t.Fatalf("approve all lists %q", all["join_id"])
	}
	for i := 0; i < 2; i++ {
		if w := settingsWriteRequest(t, s, "POST", "/machines/join/decide", all, admin, "en"); w.Code != 303 {
			t.Fatalf("approve all, submit %d: %d %s", i+1, w.Code, w.Body.String())
		}
	}
	if n := tickets(); n != 4 {
		t.Fatalf("approve all made %d tickets in all, want 4", n)
	}
}
