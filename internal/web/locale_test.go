package web

import (
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func getWithNavigationLocale(t *testing.T, server *Server, path string, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	return getWithLanguage(t, server, path, cookie, "")
}

// getWithLanguage sends an optional locale cookie and Accept-Language header.
func getWithLanguage(t *testing.T, server *Server, path string, cookie *http.Cookie, acceptLanguage string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	server.Routes(mux)
	recorder := httptest.NewRecorder()
	request := verifiedWebRequest(httptest.NewRequest(http.MethodGet, path, nil), "example.com/cap/clawctl-view")
	if cookie != nil {
		request.AddCookie(cookie)
	}
	if acceptLanguage != "" {
		request.Header.Set("Accept-Language", acceptLanguage)
	}
	mux.ServeHTTP(recorder, request)
	return recorder
}

func postNavigationLocale(t *testing.T, server *Server, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	server.Routes(mux)
	recorder := httptest.NewRecorder()
	request := verifiedWebRequest(httptest.NewRequest(http.MethodPost, target, strings.NewReader(body)), "example.com/cap/clawctl-view")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	mux.ServeHTTP(recorder, request)
	return recorder
}

// formEncodeEveryByte is the longest encoding a browser can send for s.
func formEncodeEveryByte(s string) string {
	var encoded strings.Builder
	for i := 0; i < len(s); i++ {
		fmt.Fprintf(&encoded, "%%%02X", s[i])
	}
	return encoded.String()
}

func assertOneNavigationLanguageForm(t *testing.T, body, locale, returnTo string) {
	t.Helper()
	if strings.Count(body, `action="/preferences/navigation-language"`) != 1 ||
		strings.Count(body, `<form class="language-form" method="post" action="/preferences/navigation-language">`) != 1 ||
		strings.Count(body, `name="locale"`) != 1 || strings.Count(body, `name="return_to"`) != 1 ||
		!strings.Contains(body, `<input type="hidden" name="locale" value="`+locale+`">`) ||
		!strings.Contains(body, `<input type="hidden" name="return_to" value="`+returnTo+`">`) ||
		strings.Contains(body, `href="/preferences/navigation-language`) {
		t.Fatalf("navigation language form for locale=%q return_to=%q: %s", locale, returnTo, body)
	}
}

func TestAdminCenterDefaultsToEnglishAndPersistsTheLanguageSwitch(t *testing.T) {
	server, st := newServer(t)
	initial := getWithNavigationLocale(t, server, "/", nil)
	if initial.Code != http.StatusOK || initial.Header().Get("Content-Language") != "en" ||
		initial.Header().Get("Vary") != "Cookie, Accept-Language" || initial.Header().Get("Set-Cookie") != "" {
		t.Fatalf("initial language headers status=%d headers=%v", initial.Code, initial.Header())
	}
	for _, want := range []string{
		`<html lang="en">`,
		`<button class="language-switch" type="submit" title="Switch the admin center to Traditional Chinese" aria-label="Switch the admin center to Traditional Chinese"><span lang="zh-Hant">繁體中文</span></button>`,
		`aria-label="Primary navigation"`,
	} {
		if !strings.Contains(initial.Body.String(), want) {
			t.Fatalf("English shell missing %q: %s", want, initial.Body.String())
		}
	}
	assertOneNavigationLanguageForm(t, initial.Body.String(), "zh-Hant", "/")

	tables := []string{"audit_log", "operator_idempotency", "hub_events"}
	before := tableCounts(t, st, tables...)
	preference := postNavigationLocale(t, server, "/preferences/navigation-language",
		"locale=zh-Hant&return_to=%2Fmachines%3Fstate%3DDegraded")
	if preference.Code != http.StatusSeeOther || preference.Header().Get("Location") != "/machines?state=Degraded" ||
		preference.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("language preference response status=%d headers=%v body=%s",
			preference.Code, preference.Header(), preference.Body.String())
	}
	if after := tableCounts(t, st, tables...); !reflect.DeepEqual(after, before) {
		t.Fatalf("language preference wrote Hub state: before=%v after=%v", before, after)
	}
	cookies := preference.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("language preference cookies=%v", cookies)
	}
	cookie := cookies[0]
	if cookie.Name != "clawctl_navigation_locale" || cookie.Value != "zh-Hant" || cookie.Path != "/" ||
		cookie.MaxAge != 31536000 || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("language preference cookie=%+v", cookie)
	}

	chinese := getWithLanguage(t, server, "/machines?state=Degraded", cookie, "en-US")
	if chinese.Code != http.StatusOK || chinese.Header().Get("Content-Language") != "zh-Hant" {
		t.Fatalf("cookie did not override Accept-Language: status=%d headers=%v", chinese.Code, chinese.Header())
	}
	body := chinese.Body.String()
	for _, want := range []string{
		`<html lang="zh-Hant">`, `<title>裝置 · AI-Intune</title>`,
		`AI-Intune 系統管理中心`, `Tailscale 已驗證`, `aria-label="主要導覽"`,
		`<span>儀表板</span>`, `<span>裝置</span>`, `<span>應用程式</span>`,
		`<span>端點安全性</span>`, `<span>代理程式</span>`, `<span>報告</span>`,
		`<span>租用戶管理</span>`, `<span>疑難排解 &#43; 支援</span>`,
		`title="來源裝置 `,
		`aria-label="裝置子選單"`, `aria-current="page">所有裝置</a>`, `>已退役</a>`,
		`aria-label="將管理中心切換為英文"><span lang="en">English</span></button>`,
		`<main class="main-content" id="main-content" tabindex="-1" lang="zh-Hant">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Traditional Chinese admin center missing %q: %s", want, body)
		}
	}
	assertOneNavigationLanguageForm(t, body, "en", "/machines?state=Degraded")

	english := postNavigationLocale(t, server, "/preferences/navigation-language",
		"locale=en&return_to=%2Freports%3Fsection%3Daudit")
	if english.Code != http.StatusSeeOther || english.Header().Get("Location") != "/reports?section=audit" {
		t.Fatalf("English preference status=%d headers=%v body=%s",
			english.Code, english.Header(), english.Body.String())
	}
	englishCookies := english.Result().Cookies()
	if len(englishCookies) != 1 || englishCookies[0].Value != "en" {
		t.Fatalf("English preference cookies=%v", englishCookies)
	}
	explicit := getWithLanguage(t, server, "/machines", englishCookies[0], "zh-TW")
	if explicit.Header().Get("Content-Language") != "en" || !strings.Contains(explicit.Body.String(), `<html lang="en">`) {
		t.Fatalf("English cookie did not override zh-TW Accept-Language: headers=%v", explicit.Header())
	}
}

func TestAcceptLanguageSelectsTheConsoleLocale(t *testing.T) {
	for _, test := range []struct {
		headers []string
		want    navigationLocale
	}{
		{nil, navigationLocaleEnglish},
		{[]string{"en-US"}, navigationLocaleEnglish},
		{[]string{"en-US,en;q=0.9"}, navigationLocaleEnglish},
		{[]string{"zh-TW"}, navigationLocaleTraditionalChinese},
		{[]string{"zh-HK"}, navigationLocaleTraditionalChinese},
		{[]string{"zh-MO"}, navigationLocaleTraditionalChinese},
		{[]string{"zh-Hant"}, navigationLocaleTraditionalChinese},
		{[]string{"zh-Hant-TW"}, navigationLocaleTraditionalChinese},
		{[]string{"ZH-tw"}, navigationLocaleTraditionalChinese},
		{[]string{"zh-CN"}, navigationLocaleEnglish},
		{[]string{"zh-Hans-TW"}, navigationLocaleEnglish},
		{[]string{"zh"}, navigationLocaleEnglish},
		{[]string{"fr-FR,de;q=0.8"}, navigationLocaleEnglish},
		{[]string{"*"}, navigationLocaleEnglish},
		{[]string{"zh-CN,zh-TW;q=0.8,en;q=0.5"}, navigationLocaleTraditionalChinese},
		{[]string{"zh-TW;q=0.5, en-US;q=0.9"}, navigationLocaleEnglish},
		{[]string{"en;q=0.4, zh-tw;q=0.6"}, navigationLocaleTraditionalChinese},
		{[]string{"en;q=0.8, zh-TW;q=0.8"}, navigationLocaleEnglish},
		{[]string{"zh-TW;q=0"}, navigationLocaleEnglish},
		{[]string{"zh-TW;q=abc"}, navigationLocaleEnglish},
		{[]string{"zh-TW;q=1.5"}, navigationLocaleEnglish},
		{[]string{"fr", "zh-TW;q=0.3"}, navigationLocaleTraditionalChinese},
	} {
		t.Run(strings.Join(test.headers, "|"), func(t *testing.T) {
			if got := acceptLanguageLocale(test.headers); got != test.want {
				t.Fatalf("acceptLanguageLocale(%q)=%q, want %q", test.headers, got, test.want)
			}
		})
	}

	server, _ := newServer(t)
	for acceptLanguage, want := range map[string]string{"": "en", "en-US": "en", "zh-TW,zh;q=0.9": "zh-Hant", "zh-CN": "en"} {
		response := getWithLanguage(t, server, "/machines/enrollment", nil, acceptLanguage)
		if response.Code != http.StatusOK || response.Header().Get("Content-Language") != want ||
			!strings.Contains(response.Body.String(), `<html lang="`+want+`">`) {
			t.Errorf("Accept-Language %q: status=%d Content-Language=%q, want %q",
				acceptLanguage, response.Code, response.Header().Get("Content-Language"), want)
		}
	}
}

func TestNavigationLanguagePreferenceAcceptsTheLongestValidForm(t *testing.T) {
	server, _ := newServer(t)
	target := "/" + strings.Repeat("a", navigationReturnTargetMaxBytes-1)
	body := "locale=zh-Hant&return_to=" + formEncodeEveryByte(target)
	if len(body) != navigationLanguageFormMaxBytes {
		t.Fatalf("longest valid form=%d bytes, limit=%d", len(body), navigationLanguageFormMaxBytes)
	}
	response := postNavigationLocale(t, server, "/preferences/navigation-language", body)
	cookies := response.Result().Cookies()
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != target ||
		len(cookies) != 1 || cookies[0].Value != "zh-Hant" {
		t.Fatalf("longest valid form status=%d headers=%v body=%s", response.Code, response.Header(), response.Body.String())
	}
}

func TestNavigationLanguagePreferenceRejectsInvalidRequests(t *testing.T) {
	invalid := mustText(t, navigationLocaleEnglish, "errors.language_request") + "\n"
	longestValidForm := "locale=zh-Hant&return_to=" +
		formEncodeEveryByte("/"+strings.Repeat("a", navigationReturnTargetMaxBytes-1))
	for name, test := range map[string]struct {
		target string
		body   string
		want   string
	}{
		"unsupported locale":      {"/preferences/navigation-language", "locale=fr&return_to=%2F", mustText(t, navigationLocaleEnglish, "errors.language_unsupported") + "\n"},
		"missing return_to":       {"/preferences/navigation-language", "locale=en", invalid},
		"missing locale":          {"/preferences/navigation-language", "return_to=%2F", invalid},
		"absolute URL":            {"/preferences/navigation-language", "locale=en&return_to=https%3A%2F%2Fevil.example%2F", invalid},
		"//evil.example/":         {"/preferences/navigation-language", "locale=en&return_to=%2F%2Fevil.example%2F", invalid},
		"repeated return_to":      {"/preferences/navigation-language", "locale=en&return_to=%2F&return_to=%2Fmachines", invalid},
		"repeated locale":         {"/preferences/navigation-language", "locale=en&locale=zh-Hant&return_to=%2F", invalid},
		"an extra field":          {"/preferences/navigation-language", "locale=en&return_to=%2F&extra=1", invalid},
		"a URL query on the POST": {"/preferences/navigation-language?locale=en", "locale=en&return_to=%2F", invalid},
		"an empty URL query":      {"/preferences/navigation-language?", "locale=en&return_to=%2F", invalid},
		"a body over the limit":   {"/preferences/navigation-language", longestValidForm + "&", invalid},
	} {
		t.Run(name, func(t *testing.T) {
			server, _ := newServer(t)
			response := postNavigationLocale(t, server, test.target, test.body)
			if response.Code != http.StatusBadRequest || response.Body.String() != test.want ||
				response.Header().Get("Set-Cookie") != "" || response.Header().Get("Location") != "" ||
				response.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("invalid preference status=%d headers=%v body=%q",
					response.Code, response.Header(), response.Body.String())
			}
		})
	}
}

func TestNavigationLanguagePreferenceHasNoGETRoute(t *testing.T) {
	for _, test := range []struct {
		target string
		status int
	}{
		{"/preferences/navigation-language", http.StatusMethodNotAllowed},
		{"/preferences/navigation-language?locale=en&return_to=%2F", http.StatusMethodNotAllowed},
		{"/preferences/navigation-language/en", http.StatusNotFound},
		{"/preferences/navigation-language/en?return_to=%2F", http.StatusNotFound},
	} {
		t.Run(test.target, func(t *testing.T) {
			server, _ := newServer(t)
			response := getWithNavigationLocale(t, server, test.target, nil)
			if response.Code != test.status || response.Header().Get("Set-Cookie") != "" ||
				response.Header().Get("Location") != "" {
				t.Fatalf("GET %s status=%d headers=%v, want %d and no cookie",
					test.target, response.Code, response.Header(), test.status)
			}
		})
	}
}

func TestUnknownNavigationLanguageCookieFallsBackToAcceptLanguage(t *testing.T) {
	server, _ := newServer(t)
	unknown := &http.Cookie{Name: navigationLocaleCookie, Value: "future-locale"}
	for acceptLanguage, want := range map[string]string{"": "en", "zh-TW": "zh-Hant"} {
		response := getWithLanguage(t, server, "/", unknown, acceptLanguage)
		if response.Code != http.StatusOK || response.Header().Get("Content-Language") != want ||
			!strings.Contains(response.Body.String(), `<html lang="`+want+`">`) {
			t.Fatalf("unknown cookie with Accept-Language %q: status=%d headers=%v, want %s",
				acceptLanguage, response.Code, response.Header(), want)
		}
	}
}

func TestNavigationReturnTargetAcceptsOnlyBoundedLocalRequestURIs(t *testing.T) {
	for _, target := range []string{
		"/machines?state=Degraded",
		"/" + strings.Repeat("a", navigationReturnTargetMaxBytes-1),
	} {
		if valid, err := navigationReturnTarget(target); err != nil || valid.RequestURI() != target {
			t.Fatalf("valid return target=%q err=%v", valid, err)
		}
	}

	for name, target := range map[string]string{
		"empty":           "",
		"oversized":       "/" + strings.Repeat("a", navigationReturnTargetMaxBytes),
		"absolute":        "https://evil.example/",
		"http absolute":   "http://evil.example/",
		"opaque absolute": "http:evil.example",
		"relative":        "machines",
		"scheme and path": "javascript:/attention",
		"encoded slash":   "/%2Fevil.example/x y",
		"scheme relative": "//evil.example/",
		"backslash":       `/machines\evil`,
		"newline":         "/machines\n/evil",
		"carriage return": "/machines\r/evil",
		"C1 control":      "/machines\u0085",
		"format rune":     "/machines​",
		"fragment":        "/machines#secret",
	} {
		t.Run(name, func(t *testing.T) {
			if valid, err := navigationReturnTarget(target); err == nil {
				t.Fatalf("navigationReturnTarget(%q)=%q, want rejection", target, valid)
			}
		})
	}
}

func TestActionLanguageReturn(t *testing.T) {
	s, _, ids := attentionFixture(t, "sample-host")
	actor := diskWebPrincipal(true, true, "sample-operator")
	machine := "/machines/" + ids[0]
	queue := "/attention?machine=" + ids[0]
	fields := url.Values{"item_ids": {"1"}, "machine": {ids[0]}, "choice": {"acknowledged:3600"}, "reason": {"review"}}
	preview := settingsWriteRequest(t, s, "POST", "/attention/decision-preview", fields, actor, "en")
	if preview.Code != 200 {
		t.Fatalf("preview status %d", preview.Code)
	}
	apply := attentionFields(preview.Body.String())
	apply.Set("reason", "")
	for _, tc := range []struct {
		name, method, path string
		form               url.Values
		status             int
		back               string
	}{
		{"device refusal", "POST", machine + "/lifecycle-preview", url.Values{}, 400, machine},
		{"device section", "POST", machine + "/identity-preview", url.Values{}, 400, machine + "?section=actions"},
		{"apply refusal", "POST", "/attention/decisions", apply, 400, queue},
		{"scope refusal", "POST", "/attention/decision-preview", url.Values{"machine": {"unknown"}}, 404, "/attention"},
		{"queue", "GET", queue + "&receipt=unknown", nil, 200, queue + "&receipt=unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := settingsWriteRequest(t, s, tc.method, tc.path, tc.form, actor, "en")
			if w.Code != tc.status {
				t.Fatalf("status %d, want %d", w.Code, tc.status)
			}
			body := w.Body.String()
			_, field, _ := strings.Cut(body, `name="return_to" value="`)
			value, _, _ := strings.Cut(field, `"`)
			if got := html.UnescapeString(value); got != tc.back {
				t.Fatalf("return_to=%q, want %q", got, tc.back)
			}
			response := postNavigationLocale(t, s, "/preferences/navigation-language", "locale=zh-Hant&return_to="+url.QueryEscape(tc.back))
			if response.Code != 303 || response.Header().Get("Location") != tc.back {
				t.Fatalf("language redirect %d to %q", response.Code, response.Header().Get("Location"))
			}
			page := getWithNavigationLocale(t, s, tc.back, response.Result().Cookies()[0])
			if page.Code != 200 || page.Header().Get("Content-Language") != "zh-Hant" {
				t.Errorf("language switch returned %d %s", page.Code, page.Header().Get("Content-Language"))
			}
		})
	}
}
