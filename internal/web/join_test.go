package web

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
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
			return url.Values{"join_id": {code}, "display_name": {name}, "decision": {decision}, "monitor_only": {"false"}, "preview_digest": {row.Digest}, "idempotency_key": {key}}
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
	if started.ExpiresIn < 1 || started.ExpiresIn > 900 {
		t.Error("start did not return a valid expires_in")
	}
	listed := diskWebRequest(t, s, "GET", "/v1/operator/joins", nil, diskWebPrincipal(false, false, ""), false)
	if listed.Code != 200 || !strings.Contains(listed.Body.String(), `"installer_waiting":true`) || !strings.Contains(listed.Body.String(), `"last_contact_at":"`) {
		t.Error("operator list missing installer contact")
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

func startWebJoin(t *testing.T, s *Server) operator.JoinStarted {
	t.Helper()
	v, err := s.operator.StartJoin(operator.JoinStart{Hostname: "sample-host-1", OS: "linux", Arch: "amd64", User: "sample-agent"}, "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestJoinRejectWithoutName(t *testing.T) {
	s, _, _ := configuredAgentBundleServer(t)
	v := startWebJoin(t, s)
	form := joinDecisionForm(t, s, v.Code, "", "reject")
	form.Del("monitor_only")
	w := diskWebRequest(t, s, "POST", "/machines/join/decide", form, diskWebPrincipal(true, false, ""), false)
	if w.Code != 303 {
		t.Fatalf("empty name rejection status %d", w.Code)
	}
	if p, status, err := s.operator.PollJoin(v.Secret); err != nil || status != 410 || p.State != "rejected" {
		t.Fatalf("rejection: %d %s %v", status, p.State, err)
	}
}

// After Reject the page that follows names the rejected code and its host.
// It confirms only codes that are rejected, and Approve keeps the plain page.
func TestJoinRejectConfirmsCodeAndHost(t *testing.T) {
	for _, tc := range []struct{ lang, format string }{
		{"en", "<p role=\"status\">Rejected code %s from sample-host-1. That installer stops; run the join command on the device again to ask for a new code.</p>"},
		{"zh-Hant", "<p role=\"status\">已拒絕代碼 %s（來自 sample-host-1）。該安裝程式會停止；如需加入，請在裝置上重新執行加入指令取得新代碼。</p>"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			s, _, _ := configuredAgentBundleServer(t)
			s.SetHubBase("https://hub.example.com")
			admin := diskWebPrincipal(true, false, "")
			rejected, waiting, approved := startWebJoin(t, s), startWebJoin(t, s), startWebJoin(t, s)
			w := settingsWriteRequest(t, s, "POST", "/machines/join/decide", joinDecisionForm(t, s, rejected.Code, "", "reject"), admin, tc.lang)
			if w.Code != 303 || w.Header().Get("Location") != "/machines/join?rejected="+rejected.Code {
				t.Fatalf("reject: %d to %q", w.Code, w.Header().Get("Location"))
			}
			body := settingsWriteRequest(t, s, "GET", w.Header().Get("Location"), nil, admin, tc.lang).Body.String()
			if strings.Count(body, fmt.Sprintf(tc.format, rejected.Code)) != 1 || strings.Count(body, `<p role="status">`) != 1 {
				t.Errorf("the page after Reject must confirm %s once", rejected.Code)
			}
			// A code that is not rejected gets no confirmation.
			body = settingsWriteRequest(t, s, "GET", "/machines/join?rejected="+waiting.Code+"&rejected=ZZZZ-9999", nil, admin, tc.lang).Body.String()
			if strings.Contains(body, `<p role="status">`) {
				t.Error("confirmed a code that is not rejected")
			}
			w = settingsWriteRequest(t, s, "POST", "/machines/join/decide", joinDecisionForm(t, s, approved.Code, "Lab Printer", "approve"), admin, tc.lang)
			if w.Code != 303 || w.Header().Get("Location") != "/machines/join" {
				t.Fatalf("approve: %d to %q", w.Code, w.Header().Get("Location"))
			}
			// The approved row's own form, which takes no name, rejects it.
			_, form, _ := strings.Cut(settingsWriteRequest(t, s, "GET", "/machines/join", nil, admin, tc.lang).Body.String(), "<h2><code>"+approved.Code+"</code>")
			form, _, _ = strings.Cut(form, "</form>")
			post := url.Values{"decision": {"reject"}}
			for _, m := range regexp.MustCompile(`<input type="hidden" name="([a-z_]+)" value="([^"]*)">`).FindAllStringSubmatch(form, -1) {
				post.Add(m[1], html.UnescapeString(m[2]))
			}
			if got := strings.Join(post["display_name"], ","); got != "Lab Printer" || len(post["join_id"]) != 1 || len(post["idempotency_key"]) != 1 {
				t.Fatalf("approved row form: %v", post)
			}
			w = settingsWriteRequest(t, s, "POST", "/machines/join/decide", post, admin, tc.lang)
			if w.Code != 303 || w.Header().Get("Location") != "/machines/join?rejected="+approved.Code {
				t.Fatalf("reject the approval: %d to %q %s", w.Code, w.Header().Get("Location"), w.Body.String())
			}
			body = settingsWriteRequest(t, s, "GET", w.Header().Get("Location"), nil, admin, tc.lang).Body.String()
			if strings.Count(body, fmt.Sprintf(tc.format, approved.Code)) != 1 || strings.Contains(body, "<h2><code>"+approved.Code+"</code>") {
				t.Errorf("the rejected approval must be confirmed and leave the list")
			}
		})
	}
}

func TestJoinCommandsAndRejectButton(t *testing.T) {
	for _, tc := range []struct{ lang, root string }{
		{"en", "As root on a host without sudo, replace sample-agent with the account the agent runs as:"},
		{"zh-Hant", "在沒有 sudo 的主機上以 root 執行時，請把 sample-agent 換成 agent 使用的帳號："},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			for _, populated := range []bool{false, true} {
				s, _, _ := configuredAgentBundleServer(t)
				s.SetHubBase("https://hub.example.com")
				admin := diskWebPrincipal(true, false, "")
				if populated {
					startWebJoin(t, s)
				}
				w := settingsWriteRequest(t, s, "GET", "/machines/join", nil, admin, tc.lang)
				body := w.Body.String()
				for _, want := range []string{tc.root,
					`<pre class="copy wrap"><code>curl -fsSL https://hub.example.com/join.sh | sudo bash</code></pre>`,
					`<pre class="copy wrap"><code>curl -fsSL https://hub.example.com/join.sh | bash -s -- --user sample-agent</code></pre>`} {
					if w.Code != 200 || strings.Count(body, want) != 1 {
						t.Errorf("populated=%v missing wrapped command or guidance %q", populated, want)
					}
				}
				if populated && (!strings.Contains(body, `value="reject" formnovalidate`) || !strings.Contains(body, `maxlength="256" required`) || strings.Count(body, "formnovalidate") != 1) {
					t.Error("only Reject should bypass name validation")
				}
			}
		})
	}
}

func TestJoinRestartRefusalAndApproveAll(t *testing.T) {
	for _, tc := range []struct{ lang, detail string }{
		{"en", "The installer on this device has not asked the Hub in the last 30 seconds. The list shows whether it is asking again; if it is not, run the join command on the device again and approve the new code."},
		{"zh-Hant", "這台裝置上的安裝程式已經 30 秒沒有詢問 Hub。清單會顯示它是否恢復詢問；如果沒有，請在裝置上重新執行加入指令，再核准新的代碼。"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			s, _, _ := configuredAgentBundleServer(t)
			s.SetHubBase("https://hub.example.com")
			admin := diskWebPrincipal(true, false, "")
			stopped := startWebJoin(t, s)
			form := joinDecisionForm(t, s, stopped.Code, "Sample-Host-1", "approve")
			s.operator = operator.New(s.store)
			list := diskWebRequest(t, s, "GET", "/v1/operator/joins", nil, admin, false)
			if list.Code != 200 || strings.Contains(list.Body.String(), "last_contact_at") || !strings.Contains(list.Body.String(), `"installer_waiting":false`) {
				t.Error("restart list must omit last contact and report installer_waiting=false")
			}
			w := settingsWriteRequest(t, s, "POST", "/machines/join/decide", form, admin, tc.lang)
			if w.Code != 409 || !strings.Contains(w.Body.String(), tc.detail) {
				t.Errorf("%s missing installer refusal, status %d", tc.lang, w.Code)
			}
			a := startWebJoin(t, s)
			page := func() string {
				return settingsWriteRequest(t, s, "GET", "/machines/join", nil, admin, tc.lang).Body.String()
			}
			if strings.Contains(page(), `<form class="panel" method="post" action="/machines/join/decide">`) {
				t.Error("Approve all counted an absent installer")
			}
			b := startWebJoin(t, s)
			_, all, ok := strings.Cut(page(), `<form class="panel" method="post" action="/machines/join/decide">`)
			if !ok || strings.Contains(all, stopped.Code) || strings.Count(all, `name="join_id"`) != 2 || !strings.Contains(all, a.Code) || !strings.Contains(all, b.Code) {
				t.Error("Approve all must include just the two waiting installers")
			}
		})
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
				return url.Values{"join_id": {code}, "display_name": {name}, "decision": {decision}, "monitor_only": {"false"}, "preview_digest": {row.Digest}, "idempotency_key": {key}}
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

	// A fresh approve of the approved machine names the approval in both
	// languages; submitting the same form again repeats the first answer.
	var approvedAt string
	if err := s.store.DB().QueryRow(`SELECT at FROM audit_log WHERE action='join_approve' AND subject=? AND machine_id IS NOT NULL`, a.Code).Scan(&approvedAt); err != nil {
		t.Fatal(err)
	}
	at := consoleTimeText(approvedAt)
	var fresh url.Values
	for _, tc := range []struct{ lang, detail string }{
		{"en", "Already approved as Host-A at " + at + ". The installer collects the approval the next time it asks the Hub."},
		{"zh-Hant", "這台裝置已核准為 Host-A，核准時間：" + at + "。安裝程式下次詢問 Hub 時會領取核准。"},
	} {
		fresh = joinDecisionForm(t, s, a.Code, "Host-A2", "approve")
		w := settingsWriteRequest(t, s, "POST", "/machines/join/decide", fresh, admin, tc.lang)
		if body := html.UnescapeString(w.Body.String()); w.Code != 409 || !strings.Contains(body, "<b>Host-A2</b>") || !strings.Contains(body, tc.detail) {
			t.Fatalf("%s approve of an approved machine: %d %s", tc.lang, w.Code, body)
		}
	}
	if w := settingsWriteRequest(t, s, "POST", "/machines/join/decide", fresh, admin, "zh-Hant"); w.Code != 409 ||
		!strings.Contains(w.Body.String(), "這個確認先前已送出") || !strings.Contains(w.Body.String(), "已不在等待決定") {
		t.Fatalf("repeated refusal: %d %s", w.Code, w.Body.String())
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

func TestJoinStandingTextNamesTheState(t *testing.T) {
	at := time.Date(2026, 12, 27, 21, 12, 30, 0, time.UTC)
	when := consoleTime(at)
	for _, tc := range []struct {
		standing store.JoinStanding
		en, zh   string
	}{
		{store.JoinStanding{State: store.JoinStandingApproved, Name: "Tmp-F-B", At: at, InstallerWaiting: true},
			"Already approved as Tmp-F-B at " + when + ". The installer collects the approval the next time it asks the Hub.",
			"這台裝置已核准為 Tmp-F-B，核准時間：" + when + "。安裝程式下次詢問 Hub 時會領取核准。"},
		{store.JoinStanding{State: store.JoinStandingApproved, Name: "Tmp-F-B", At: at},
			"Already approved as Tmp-F-B at " + when + ". The installer stopped asking: run the join command on the device again and approve the new code.",
			"這台裝置已核准為 Tmp-F-B，核准時間：" + when + "。安裝程式已停止詢問：請在裝置上重新執行加入指令，再核准新的代碼。"},
		{store.JoinStanding{State: store.JoinStandingCollected, Name: "Tmp-F-B", At: at},
			"Approved as Tmp-F-B at " + when + ". The device collected the approval.",
			"這台裝置已核准為 Tmp-F-B，核准時間：" + when + "。裝置已領取核准。"},
		{store.JoinStanding{State: store.JoinStandingRejected, At: at},
			"Rejected at " + when + ". Run the join command on the device again to ask for a new code.",
			"這個請求已於 " + when + " 拒絕。如需加入，請在裝置上重新執行加入指令取得新代碼。"},
		{store.JoinStanding{State: store.JoinStandingExpired, At: at},
			"This request expired at " + when + ". Run the join command on the device again and approve the new code.",
			"這個請求已於 " + when + " 到期。請在裝置上重新執行加入指令，再核准新的代碼。"},
		{store.JoinStanding{State: store.JoinStandingMissing},
			"The Hub has no join request with this code. Run the join command on the device again and approve the new code.",
			"Hub 沒有這個代碼的加入請求。請在裝置上重新執行加入指令，再核准新的代碼。"},
		{store.JoinStanding{}, mustText(t, navigationLocaleEnglish, "flows.join.refusal.not_waiting"),
			mustText(t, navigationLocaleTraditionalChinese, "flows.join.refusal.not_waiting")},
	} {
		text := joinStandingText(tc.standing)
		if got := mustTextOf(t, text, navigationLocaleEnglish); got != tc.en {
			t.Errorf("%+v en = %q, want %q", tc.standing, got, tc.en)
		}
		if got := mustTextOf(t, text, navigationLocaleTraditionalChinese); got != tc.zh {
			t.Errorf("%+v zh = %q, want %q", tc.standing, got, tc.zh)
		}
	}
}

func TestJoinInstallerRows(t *testing.T) {
	const unseen = "The installer has not asked since the Hub started. Reload this page in a few seconds. If it still has not asked, run the join command on the device again and approve the new code."
	const unseenZH = "Hub 啟動後還沒有收到安裝程式的詢問。請過幾秒重新載入這一頁；如果仍然沒有，請在裝置上重新執行加入指令，再核准新的代碼。"
	const roster = " The registration this approval created stays on the roster until you retire it."
	const rosterZH = "這次核准建立的註冊會留在名冊上，直到你把它退役。"
	const first = " The registration the first approval created stays on the roster until you retire it."
	const firstZH = "第一次核准建立的註冊會留在名冊上，直到你把它退役。"
	// A row names the device in a hidden field when its form takes no name:
	// the approved name once approved, otherwise the suggested name.
	const suggested, approvedAs = "Host-B", "Lab Printer"
	one := map[string]string{"en": "<h2>1 device is waiting to join.</h2>", "zh-Hant": "<h2>1 台裝置正在等待加入。</h2>"}
	none := map[string]string{"en": "<h2>No device is waiting for approval.</h2>", "zh-Hant": "<h2>沒有等待核准的裝置。</h2>"}
	for _, tc := range []struct {
		state, contact string
		approve        bool
		hidden         string
		headline       map[string]string
		en, zh         string
	}{
		{"pending", "waiting", true, "", one, "Waiting for approval. Last request from the installer: 2026-01-02 15:04:05.", "等待核准。上次收到安裝程式的請求：2026-01-02 15:04:05。"},
		{"pending", "stale", false, suggested, none, "The installer stopped asking at 2026-01-02 15:04:05. Run the join command on the device again and approve the new code.", "安裝程式已於 2026-01-02 15:04:05 停止詢問。請在裝置上重新執行加入指令，再核准新的代碼。"},
		{"pending", "unseen", false, suggested, one, unseen, unseenZH},
		{"approved", "waiting", false, approvedAs, none, "Approved as Lab Printer. The installer has not collected the approval. Last request from the installer: 2026-01-02 15:04:05.", "已核准為 Lab Printer。安裝程式尚未領取核准。上次收到安裝程式的請求：2026-01-02 15:04:05。"},
		{"approved", "stale", false, approvedAs, none, "Approved as Lab Printer. The installer has not collected the approval. Last request from the installer: 2026-01-02 15:04:05. Run the join command on the device again and approve the new code." + roster, "已核准為 Lab Printer。安裝程式尚未領取核准。上次收到安裝程式的請求：2026-01-02 15:04:05。請在裝置上重新執行加入指令，再核准新的代碼。" + rosterZH},
		{"approved", "unseen", false, approvedAs, none, unseen + roster, unseenZH + rosterZH},
		{"approval_expired", "waiting", true, "", one, "The approval expired before the installer collected it. Last request from the installer: 2026-01-02 15:04:05. Approve again to create a new registration." + first, "核准在安裝程式領取前已過期。上次收到安裝程式的請求：2026-01-02 15:04:05。重新核准會新增一筆註冊。" + firstZH},
		{"approval_expired", "stale", false, suggested, none, "The approval expired. Last request from the installer: 2026-01-02 15:04:05. Run the join command on the device again and approve the new code." + first, "核准已過期。上次收到安裝程式的請求：2026-01-02 15:04:05。請在裝置上重新執行加入指令，再核准新的代碼。" + firstZH},
		{"approval_expired", "unseen", false, suggested, none, unseen + first, unseenZH + firstZH},
	} {
		for lang, want := range map[string]string{"en": tc.en, "zh-Hant": tc.zh} {
			t.Run(tc.state+"/"+tc.contact+"/"+lang, func(t *testing.T) {
				s, _ := newServer(t)
				r := httptest.NewRequest("GET", "/machines/join", nil)
				r.Header.Set("Accept-Language", lang)
				r = operatorauth.WithPrincipal(r, diskWebPrincipal(true, false, ""))
				w := httptest.NewRecorder()
				row := store.JoinRequest{Code: "ABCD-2345", State: tc.state, InstallerWaiting: tc.contact == "waiting"}
				if tc.state == "approved" {
					row.ApprovedName = approvedAs
				}
				if tc.contact != "unseen" {
					at := time.Date(2026, 1, 2, 15, 4, 5, 0, time.Local).In(time.FixedZone("sample", 7*3600))
					row.LastContactAt = &at
				}
				s.render(w, r, "join.html", page{TitleText: localized("flows.join.page"), Nav: "machines-join", Join: &joinView{Rows: []joinRow{{JoinRequest: row, DisplayName: suggested, Expires: joinExpires(5 * time.Minute)}}}})
				body := w.Body.String()
				if w.Code != 200 || strings.Count(body, want) != 1 {
					t.Errorf("missing installer message %q", want)
				}
				if strings.Count(body, tc.headline[lang]) != 1 {
					t.Errorf("missing headline %q", tc.headline[lang])
				}
				for _, control := range []string{`name="decision" value="approve"`, `name="monitor_only"`} {
					if strings.Contains(body, control) != tc.approve {
						t.Errorf("wrong availability of %s", control)
					}
				}
				field := `<input name="display_name" value="Host-B" data-byte-limit="256" maxlength="256" required>`
				hidden := `<input type="hidden" name="display_name" value="` + tc.hidden + `">`
				if tc.hidden == "" {
					if strings.Count(body, field) != 1 || strings.Contains(body, `type="hidden" name="display_name"`) {
						t.Error("want the Display name field")
					}
				} else if strings.Contains(body, `<input name="display_name"`) || strings.Count(body, hidden) != 1 {
					t.Errorf("want only %s", hidden)
				}
				if strings.Count(body, `<button class="secondary" name="decision" value="reject" formnovalidate>`) != 1 {
					t.Error("missing Reject without validation")
				}
				if expires := map[string]string{"en": "Expires in 5 min", "zh-Hant": "5 分鐘後到期"}[lang]; !strings.Contains(body, expires) {
					t.Errorf("missing time left %q", expires)
				}
				// The row offers the suggested name and says nothing about
				// how the Hub derived it.
				if line := map[string]string{"en": "<p>Suggested name: Host-B</p>", "zh-Hant": "<p>建議名稱：Host-B</p>"}[lang]; strings.Count(body, line) != 1 {
					t.Errorf("missing %q", line)
				}
				for _, rule := range []string{"dash-separated", "capitalize", "以連字號分隔", "首字母大寫"} {
					if strings.Contains(body, rule) {
						t.Errorf("the page explains name suggestions with %q", rule)
					}
				}
			})
		}
	}
}

// The headline counts only the requests waiting for approval: pending, with
// the installer asking or not heard from since the Hub started, and an
// expired approval whose installer is asking again. Every other request stays
// listed under it.
func TestJoinHeadlineCountsRequestsWaitingForApproval(t *testing.T) {
	at := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	row := func(code, state, contact string) joinRow {
		j := store.JoinRequest{Code: code, Hostname: "sample-host-1", State: state, InstallerWaiting: contact == "waiting"}
		if contact != "unseen" {
			j.LastContactAt = &at
		}
		if state == "approved" {
			j.ApprovedName = "Sample-Host-1"
		}
		return joinRow{JoinRequest: j, DisplayName: "Sample-Host-1", Expires: joinExpires(5 * time.Minute)}
	}
	for _, tc := range []struct {
		name   string
		rows   []joinRow
		en, zh string
	}{
		{"empty", nil, "<h2>No devices are waiting.</h2>", "<h2>沒有等待加入的裝置。</h2>"},
		{"dead installers", []joinRow{row("AAAA-0001", "pending", "stale"), row("AAAA-0002", "pending", "stale"), row("AAAA-0003", "pending", "stale"),
			row("AAAA-0004", "pending", "stale"), row("AAAA-0005", "approval_expired", "stale")},
			"<h2>No device is waiting for approval.</h2>", "<h2>沒有等待核准的裝置。</h2>"},
		{"mixed", []joinRow{row("BBBB-0001", "pending", "waiting"), row("BBBB-0002", "pending", "unseen"), row("BBBB-0003", "pending", "stale"),
			row("BBBB-0004", "approval_expired", "waiting"), row("BBBB-0005", "approved", "waiting")},
			"<h2>3 devices are waiting to join.</h2>", "<h2>3 台裝置正在等待加入。</h2>"},
	} {
		for lang, want := range map[string]string{"en": tc.en, "zh-Hant": tc.zh} {
			t.Run(tc.name+"/"+lang, func(t *testing.T) {
				s, _ := newServer(t)
				r := httptest.NewRequest("GET", "/machines/join", nil)
				r.Header.Set("Accept-Language", lang)
				r = operatorauth.WithPrincipal(r, diskWebPrincipal(true, false, ""))
				w := httptest.NewRecorder()
				s.render(w, r, "join.html", page{TitleText: localized("flows.join.page"), Nav: "machines-join", Join: &joinView{Rows: tc.rows}})
				body := w.Body.String()
				if w.Code != 200 || strings.Count(body, "<h2>") != 1+len(tc.rows) || strings.Count(body, want) != 1 {
					t.Fatalf("want the one headline %q", want)
				}
				for _, row := range tc.rows {
					if !strings.Contains(body[strings.Index(body, want):], "<h2><code>"+row.Code+"</code>") {
						t.Errorf("%s must stay listed under the headline", row.Code)
					}
				}
			})
		}
	}
}

// On the page itself, an approval names the device and drops its name field,
// and the headline stops counting it.
func TestJoinPageNamesTheApproval(t *testing.T) {
	s, _, _ := configuredAgentBundleServer(t)
	s.SetHubBase("https://hub.example.com")
	admin := diskWebPrincipal(true, false, "")
	a, b := startWebJoin(t, s), startWebJoin(t, s)
	page := func(lang string) string {
		return settingsWriteRequest(t, s, "GET", "/machines/join", nil, admin, lang).Body.String()
	}
	if body := page("en"); strings.Count(body, "<h2>2 devices are waiting to join.</h2>") != 1 || strings.Count(body, `<input name="display_name"`) != 2 {
		t.Fatal("two waiting installers: want the count and two name fields")
	}
	if w := settingsWriteRequest(t, s, "POST", "/machines/join/decide", joinDecisionForm(t, s, a.Code, "Lab Printer", "approve"), admin, "en"); w.Code != 303 {
		t.Fatalf("approve: %d %s", w.Code, w.Body.String())
	}
	_, approved, _ := strings.Cut(page("en"), "<h2><code>"+a.Code+"</code>")
	approved, _, _ = strings.Cut(approved, "</form>")
	for lang, want := range map[string]string{
		"en":      "Approved as Lab Printer. The installer has not collected the approval. Last request from the installer: ",
		"zh-Hant": "已核准為 Lab Printer。安裝程式尚未領取核准。上次收到安裝程式的請求：",
	} {
		if body := page(lang); !strings.Contains(body, want) {
			t.Errorf("%s: missing %q", lang, want)
		}
	}
	if !strings.Contains(approved, `<input type="hidden" name="display_name" value="Lab Printer">`) || strings.Contains(approved, `<input name="display_name"`) || strings.Contains(approved, `name="monitor_only"`) || !strings.Contains(approved, `value="reject" formnovalidate`) {
		t.Error("an approved row takes no name and no profile, and keeps Reject")
	}
	if body := page("zh-Hant"); strings.Count(body, "<h2>1 台裝置正在等待加入。</h2>") != 1 {
		t.Error("the approved device must leave the count")
	}
	if w := settingsWriteRequest(t, s, "POST", "/machines/join/decide", joinDecisionForm(t, s, b.Code, "", "reject"), admin, "en"); w.Code != 303 {
		t.Fatalf("reject: %d %s", w.Code, w.Body.String())
	}
	if body := page("en"); strings.Count(body, "<h2>No device is waiting for approval.</h2>") != 1 || !strings.Contains(body, "<h2><code>"+a.Code+"</code>") {
		t.Error("with only the approval left, the headline counts none and the row stays")
	}
}

// The approval form stacks like the enrollment forms: each field is a label
// over its own control, so the byte counter the script puts after the name
// input stays under that field, and the form is one column at 760px.
func TestJoinApprovalFormStacks(t *testing.T) {
	const open = `<form class="enrollment-form" method="post" action="/machines/join/decide">`
	for _, tc := range []struct{ lang, name, profile, note string }{
		{"en", "Display name", "Profile", "A monitor-only device reports observations and does not install the host changes service."},
		{"zh-Hant", "顯示名稱", "設定檔", "只監控的裝置只回報觀測資料，不安裝主機變更服務。"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			s, _, _ := configuredAgentBundleServer(t)
			s.SetHubBase("https://hub.example.com")
			startWebJoin(t, s)
			body := settingsWriteRequest(t, s, "GET", "/machines/join", nil, diskWebPrincipal(true, false, ""), tc.lang).Body.String()
			_, form, ok := strings.Cut(body, open)
			form, after, closed := strings.Cut(form, "</form>")
			if !ok || !closed || strings.Count(body, open) != 1 {
				t.Fatal("missing the stacking approval form")
			}
			for _, want := range []string{
				`<label><span class="field-label">` + tc.name + `</span><input name="display_name" value="Sample-Host-1" data-byte-limit="256" maxlength="256" required></label>`,
				`<label><span class="field-label">` + tc.profile + `</span><select name="monitor_only">`,
			} {
				if strings.Count(form, want) != 1 {
					t.Errorf("form missing %s", want)
				}
			}
			if !strings.HasPrefix(after, "\n"+`<p class="small dim">`+tc.note+`</p>`) || strings.Contains(form, "<p") {
				t.Error("the monitor-only note belongs under the form")
			}
			if strings.Contains(body, " style=") {
				t.Error("the join page must not carry style attributes")
			}
		})
	}
	var counter, field, stack bool
	for _, rule := range consoleStylesheetRules(t) {
		for _, selector := range rule.selectors {
			switch {
			case selector == ".enrollment-form small" && rule.maxWidth == 0 && rule.declarations["display"] == "block":
				counter = true
			case selector == ".enrollment-form label" && rule.maxWidth == 0 && rule.declarations["flex"] == "1 1 220px":
				field = true
			case selector == ".enrollment-form" && rule.maxWidth == 760 && rule.declarations["display"] == "grid" && rule.declarations["grid-template-columns"] == "1fr":
				stack = true
			}
		}
	}
	if !counter || !field || !stack {
		t.Errorf("enrollment-form rules: counter under field %v, field width %v, one column at 760px %v", counter, field, stack)
	}
}

func TestJoinCommandsSelectOnTap(t *testing.T) {
	for _, property := range []string{"user-select", "-webkit-user-select"} {
		found := false
		for _, rule := range consoleStylesheetRules(t) {
			for _, selector := range rule.selectors {
				if selector == "pre.copy code" && rule.declarations[property] == "all" && rule.minWidth == 0 && rule.maxWidth == 0 {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("pre.copy code needs %s: all", property)
		}
	}
	for lang, hint := range map[string]string{"en": "Tap a command to select all of it.", "zh-Hant": "輕點指令即可選取整段指令。"} {
		s, _, _ := configuredAgentBundleServer(t)
		s.SetHubBase("https://hub.example.test")
		body := getInLanguage(t, s, "/machines/join", lang)
		if strings.Count(body, hint) != 1 || strings.Index(body, hint) > strings.Index(body, `<pre class="copy wrap">`) {
			t.Errorf("%s: missing selection hint before commands", lang)
		}
	}
}

func TestJoinStartRefusals(t *testing.T) {
	for _, tc := range []struct {
		name  string
		count int
		code  string
	}{
		{"address", 5, "Too Many Requests"},
		{"queue", store.JoinQueueCapacity, "JOIN_QUEUE_FULL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, _ := configuredAgentBundleServer(t)
			s.SetHubBase("https://hub.example.com")
			mux := http.NewServeMux()
			s.JoinPublicRoutes(mux)
			const body = `{"hostname":"sample-host-1","os":"linux","arch":"amd64","user":"sample-agent"}`
			for i := range tc.count {
				r := httptest.NewRequest("POST", "/v1/join/start", strings.NewReader(body))
				r.Header.Set("Content-Type", "application/json")
				r.RemoteAddr = "192.0.2.10:1234"
				if tc.name == "queue" {
					r.RemoteAddr = fmt.Sprintf("192.0.2.%d:1234", 20+i)
				}
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, r)
				if w.Code != 200 {
					t.Fatalf("start %d returned %d", i+1, w.Code)
				}
			}
			rows, err := s.operator.ListJoins()
			if err != nil || len(rows) != tc.count {
				t.Fatal("waiting requests", len(rows), err)
			}
			before := time.Now().Unix()
			w := joinHTTPRequest(mux, "POST", "/v1/join/start", body)
			after := time.Now().Unix()
			var refusal map[string]string
			if w.Code != 429 || json.Unmarshal(w.Body.Bytes(), &refusal) != nil || len(refusal) != 1 || refusal["error"] != tc.code {
				t.Errorf("expected 429 with %q, got status %d and matching code %t", tc.code, w.Code, refusal["error"] == tc.code)
			}
			low, high := int64(60), int64(60)
			if tc.name == "queue" {
				low, high = rows[0].ExpiresAt.Unix()-after, rows[0].ExpiresAt.Unix()-before
			}
			wait, err := strconv.ParseInt(w.Header().Get("Retry-After"), 10, 64)
			if err != nil || wait < low || wait > high {
				t.Errorf("Retry-After = %d, want %d..%d", wait, low, high)
			}
			if rows, err = s.operator.ListJoins(); err != nil || len(rows) != tc.count {
				t.Fatal("refusal changed queue", len(rows), err)
			}
		})
	}
}

func TestJoinQueueCommandsAndExpiry(t *testing.T) {
	s, st := newServer(t)
	s.SetHubBase("https://hub.example.com")
	now := time.Now().UTC()
	first := now.Add(4 * time.Minute)
	for i := range store.JoinQueueCapacity {
		j := store.JoinRequest{Code: fmt.Sprintf("ABCD-%04d", i), CreatedAt: now, ExpiresAt: now.Add(12 * time.Minute)}
		if i == 3 {
			j.ExpiresAt = first
		}
		if err := st.StartJoin(j, []byte(strings.Repeat(string(rune('a'+i)), 32))); err != nil {
			t.Fatal(err)
		}
		if i+1 < store.JoinQueueCapacity-1 {
			continue
		}
		for lang, format := range map[string]string{
			"en":      "All 20 join slots are taken. Approve or reject a waiting device below, or wait until %s UTC, when the oldest request expires.",
			"zh-Hant": "全部 20 個加入名額都已用完。請在下方核准或拒絕一台等待加入的裝置，或等到 %s UTC，最早的請求就會到期。",
		} {
			w := settingsWriteRequest(t, s, "GET", "/machines/join", nil, diskWebPrincipal(true, false, ""), lang)
			body := w.Body.String()
			commands := strings.Count(body, `<pre class="copy wrap">`)
			notice := strings.Contains(body, fmt.Sprintf(format, first.Format("15:04")))
			full := i+1 == store.JoinQueueCapacity
			wantCommands := 2
			if full {
				wantCommands = 0
			}
			if w.Code != 200 || commands != wantCommands || notice != full || strings.Count(body, "/join.sh") != wantCommands {
				t.Errorf("%s, %d requests: HTTP %d, %d commands, full notice %t", lang, i+1, w.Code, commands, notice)
			}
		}
	}
}

// The time left on a join code is never rounded up: in its last minute the
// page says so, so the operator knows whether there is time to approve.
func TestJoinExpiresNeverRoundsUp(t *testing.T) {
	for _, tc := range []struct {
		left   time.Duration
		en, zh string
	}{
		{time.Second, "in under a minute", "1 分鐘內"},
		{59 * time.Second, "in under a minute", "1 分鐘內"},
		{time.Minute, "in 1 min", "1 分鐘後"},
		{2*time.Minute + time.Second, "in 2 min", "2 分鐘後"},
		{5 * time.Minute, "in 5 min", "5 分鐘後"},
	} {
		text := joinExpires(tc.left)
		for locale, want := range map[navigationLocale]string{navigationLocaleEnglish: tc.en, navigationLocaleTraditionalChinese: tc.zh} {
			got, err := text.render(locale)
			if err != nil || got != want {
				t.Errorf("%v left in %v = %q, %v; want %q", tc.left, locale, got, err, want)
			}
		}
	}
}
