package web

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestQueryRefusalKeepsConsole(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "sample-host-1")
	for _, c := range []struct{ target, en, zh string }{
		{"/reports/daily?days=2", "Choose a daily report period of 1, 3, 7 or 30 days.", "請選擇 1、3、7 或 30 天的每日報告期間。"},
		{"/audit?period=bad", "The period value in this link is not accepted.", "此連結的 period 值不被接受。"},
		{"/audit?limit=200", "Choose a page size from 1 to 100.", "請選擇每頁 1 到 100 筆記錄。"},
		{"/audit?limit=0", "Choose a page size from 1 to 100.", "請選擇每頁 1 到 100 筆記錄。"},
		{"/audit?outcome=ok&limit=200", "Choose a page size from 1 to 100.", "請選擇每頁 1 到 100 筆記錄。"},
		{"/audit?outcome=bad", "outcome accepts ok, failed and denials accepts sampled, all", "結果請選 ok、failed，拒絕記錄請選 sampled、all"},
		{"/audit?denials=bad&limit=10", "outcome accepts ok, failed and denials accepts sampled, all", "結果請選 ok、failed，拒絕記錄請選 sampled、all"},
		{"/audit?outcome=bad&limit=0", "The audit filters are invalid. Reset the filters.", "稽核記錄篩選條件無效，請重設篩選條件。"},
		{"/audit?cursor=bad&limit=10", "The cursor value in this link is not accepted.", "此連結的 cursor 值不被接受。"},
		{"/machines?state=bad", "Valid device states are Online, Degraded, Unreachable, NeverReported, IdentityConflict.", "裝置狀態可選 Online、Degraded、Unreachable、NeverReported、IdentityConflict。"},
		{"/machines?reporting=bad", "Reporting, Not reporting, Unknown or retired", "正在回報、未回報、未知／已退役"},
		{"/machines?limit=0", "Choose a page size from 1 to 100.", "請選擇每頁 1 到 100 台裝置。"},
		{"/machines/" + id + "/timeline?days=9999", "Choose a timeline period from 1 to 30 days.", "請選擇 1 到 30 天的時間軸範圍。"},
		{"/reports/changes?days=9999", "The days value in this link is not accepted.", "此連結的 days 值不被接受。"},
		{"/reports/changes?from=2026-01-01T00:00:00Z&to=2026-12-01T00:00:00Z", "Choose a changes period of up to 30 days using from and to.", "請選擇起訖時間在 30 天以內的變更期間。"},
		{"/reports/changes?kind=bad", "Choose a change kind (", "請選擇變更類型（"},
		// A valid filter beside the refused one is not named.
		{"/reports/changes?kind=state&limit=0", "The limit value in this link is not accepted.", "此連結的 limit 值不被接受。"},
		{"/machines?state=Online&limit=0", "Choose a page size from 1 to 100.", "請選擇每頁 1 到 100 台裝置。"},
		{"/machines?state=Online&cursor=bad", "The cursor value in this link is not accepted.", "此連結的 cursor 值不被接受。"},
		{"/machines?state=bad&limit=0", "The device list filters are invalid.", "裝置查詢無效，請重新選擇篩選條件。"},
		{"/machines?machines=managed&state=Online", "The device list filters are invalid.", "裝置查詢無效，請重新選擇篩選條件。"},
		{"/machines?%3Cb%3E=1", "The device list filters are invalid.", "裝置查詢無效，請重新選擇篩選條件。"},
		{"/tenant/approvals?state=bad", "Choose an approval state (", "請選擇核准狀態（"},
		{"/tenant/approvals?state=pending&operation=bad", "This list link is not valid. Reset the filters.", "這個清單連結無效，請重設篩選條件。"},
		{"/disk-reports/sample?category=bad", "Choose a disk category (", "請選擇磁碟類別（"},
		{"/disk-reports/sample?confidence=bad", "Choose a confidence level (", "請選擇信心程度（"},
		{"/disk-reports/sample?category=bad&limit=5", "This list link is not valid. Reset the filters.", "這個清單連結無效，請重設篩選條件。"},
		{"/disk-reports/sample?confidence=bad&limit=5", "This list link is not valid. Reset the filters.", "這個清單連結無效，請重設篩選條件。"},
		{"/checks?cursor=bad", "The checks page number is invalid.", "檢查頁碼無效。"},
		{"/audit?audit_id=bad", "The audit_id value in this link is not accepted.", "此連結的 audit_id 值不被接受。"},
		{"/attention?machine=%20x", "Invalid device filter.", "裝置篩選條件無效。"},
		{"/tenant/disk-alerts?after=bad", "The disk alerts page filter is invalid.", "磁碟警示分頁篩選條件無效。"},
		{"/tenant/disk-alerts?cursor=bad", "The disk alerts page filter is invalid.", "磁碟警示分頁篩選條件無效。"},
	} {
		for lang, want := range map[string]string{"en": c.en, "zh-Hant": c.zh} {
			rec := adminGetInLanguage(t, s, c.target, lang)
			path, query, _ := strings.Cut(c.target, "?")
			if rec.Code != 400 || !queryPageMatches(rec, path, want) {
				t.Errorf("%s %s = %d %s, want console refusal with %q", c.target, lang, rec.Code, rec.Header().Get("Content-Type"), want)
			}
			// Navigation and the language switch leave the refused filter behind.
			for _, pair := range strings.Split(query, "&") {
				if strings.Contains(html.UnescapeString(rec.Body.String()), pair) {
					t.Errorf("%s %s: the refusal page still carries %q", c.target, lang, pair)
				}
			}
		}
	}
}

func queryPageMatches(rec *httptest.ResponseRecorder, path, want string) bool {
	body := html.UnescapeString(rec.Body.String())
	return strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") && strings.Contains(body, "<nav aria-label=") &&
		strings.Contains(body, want) &&
		(strings.Contains(body, `href="`+path+`">← Open this page without filters</a>`) || strings.Contains(body, `href="`+path+`">← 開啟未篩選的本頁</a>`)) &&
		!strings.Contains(body, "Nothing changed.") && !strings.Contains(body, "狀態未變更。")
}

// Downloads and server errors keep their exact body. The console shows the exact sentence
// as the headline or a detail of the refusal.
func refusalMatches(rec *httptest.ResponseRecorder, target, want string) bool {
	path, _, query := strings.Cut(target, "?")
	if strings.HasSuffix(path, ".csv") || rec.Code >= http.StatusInternalServerError {
		return rec.Body.String() == want+"\n"
	}
	if query {
		return queryPageMatches(rec, path, want)
	}
	return consoleRefusalMatches(rec, want)
}

// An empty sample marks an unrestricted selector. Other entries give an
// invalid value, or a repeated value when only cardinality is constrained.
var consoleQuerySamples = map[string]map[string]string{
	"GET /{$}":                       {"machines": ""},
	"GET /machines":                  {"machine_id": " ", "display_name": " ", "state": "bad", "lifecycle": "bad", "reporting": "bad", "channel": "bad", "limit": "0", "cursor": "bad", "machines": "bad", "section": "bad"},
	"GET /machines/enrollment":       {"name": ""},
	"GET /machines/host-profile":     {"saved": ""},
	"GET /machines/join":             {"rejected": ""},
	"GET /ai-policy/roles/{role}":    {"revision": "0"},
	"GET /readiness":                 {"machine": "missing"},
	"GET /machines/lifecycle":        {"cursor": "bad"},
	"GET /updates":                   {"section": "bad", "cursor": "bad"},
	"GET /machines/{id}":             {"view": ""},
	"GET /disk-reports/{id}":         {"cursor": "bad", "limit": "0", "category": "bad", "confidence": "bad"},
	"GET /machines/{id}/timeline":    {"days": "9999", "section": ""},
	"GET /apps":                      {"view": "bad"},
	"GET /deployments":               {"view": "bad", "section": "bad"},
	"GET /jobs":                      {"machine_id": " ", "state": "bad", "deployment_id": " ", "resource_kind": " ", "resource_id": "bad", "limit": "0", "cursor": "bad", "section": "bad"},
	"GET /checks":                    {"cursor": "bad", "target": ""},
	"GET /reports/changes":           {"machine_id": " ", "kind": "bad", "subject": " ", "from": "bad", "to": "bad", "limit": "0", "cursor": "bad"},
	"GET /reports/tickets":           {"days": "0", "provider_ref": " "},
	"GET /reports/usage":             {"days": "07", "machine": "m"},
	"GET /reports/errors":            {"since": "bad", "machine": "%repeat", "component": "%repeat", "cursor": "bad", "fingerprint": "bad"},
	"GET /reports/errors/records":    {"since": "bad", "machine": "%repeat", "component": "%repeat", "fingerprint": "%repeat", "cursor": "bad"},
	"GET /reports/updates":           {"ring": "bad", "held": "bad"},
	"GET /audit":                     {"machine": " ", "machine_id": " ", "action": "bad", "outcome": "bad", "principal": " ", "capability": " ", "source_kind": " ", "correlation": " ", "from": "bad", "to": "bad", "denials": "bad", "limit": "0", "cursor": "bad", "audit_id": "bad"},
	"GET /reports/daily":             {"days": "2"},
	"GET /tenant/disk-policies":      {"revision": "%repeat", "section": "%repeat"},
	"GET /tenant/disk-policies/{id}": {"revision": "bad", "section": "%repeat"},
	"GET /tenant/disk-clean":         {"edit": ""},
	"GET /tenant/approvals":          {"state": "bad", "operation": "bad", "machine_id": " ", "section": "%repeat"},
	"GET /tenant/disk-alerts":        {"after": "bad"},
	"GET /tenant/certificates":       {"edit": ""},
	"GET /attention":                 {"machine": " x", "receipt": ""},
	"GET /attention/loops":           {"machine_id": ""},
}

func TestConsoleQueryCoverage(t *testing.T) {
	s, paths := navigationWalkServer(t)
	mux := http.NewServeMux()
	s.Routes(mux)
	readers := queryReaders(t)
	for pattern := range consoleQuerySamples {
		if _, ok := consolePlaces[pattern]; !ok {
			t.Errorf("unknown page %s", pattern)
		}
	}
	for pattern := range consolePlaces {
		path := paths[pattern]
		if path == "" {
			path = strings.TrimSuffix(strings.TrimPrefix(pattern, "GET "), "{$}")
		}
		u, err := url.Parse(path)
		if err != nil {
			t.Fatal(err)
		}
		handler, _ := mux.Handler(httptest.NewRequest("GET", path, nil))
		name := runtime.FuncForPC(reflect.ValueOf(handler).Pointer()).Name()
		name = strings.TrimSuffix(name[strings.LastIndex(name, ".")+1:], "-fm")
		samples := consoleQuerySamples[pattern]
		for key := range readers(name) {
			// The dashboard and device list share a handler. Only the latter parses filters.
			if pattern == "GET /{$}" && key != "machines" {
				continue
			}
			if _, ok := samples[key]; !ok {
				t.Errorf("%s reads undeclared query key %q", pattern, key)
			}
		}
		check := func(key, value string) {
			q := u.Query()
			q.Set(key, value)
			if value == "%repeat" {
				q.Add(key, value)
			}
			rec := httptest.NewRecorder()
			req := verifiedWebRequest(httptest.NewRequest("GET", u.Path+"?"+q.Encode(), nil), "example.com/cap/clawctl-admin")
			mux.ServeHTTP(rec, req)
			if pattern == "GET /ai-policy/roles/{role}" {
				checkAIRoleQueryRefusal(t, rec, q.Encode())
			} else if rec.Code >= 400 && rec.Code < 500 {
				if u.Path == errorRecordsPath {
					if key == "cursor" {
						checkErrorRecordRefusal(t, rec, path, "Open the first page", "")
					} else {
						checkErrorRecordRefusal(t, rec, "/reports/errors", "Back to error records", "")
					}
				} else if !queryPageMatches(rec, u.Path, "") {
					t.Errorf("%s %s = %d %s without query refusal", pattern, key, rec.Code, rec.Header().Get("Content-Type"))
				}
			} else if key != "unexpected" {
				t.Errorf("%s %s = %d, invalid sample needs a refusal", pattern, key, rec.Code)
			}
		}
		check("unexpected", "bad")
		for key, value := range samples {
			if value != "" {
				check(key, value)
			}
		}
	}
}

// Follow the registered handler into request parsers, including the three
// operator parsers. Match direct lookups, allowlists and key switches.
func queryReaders(t *testing.T) func(string) map[string]bool {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	bodies := map[string]string{}
	for _, file := range append(files, "../operator/error_report.go", "../operator/update_report.go", "../operator/stale_machines.go") {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		tree, err := parser.ParseFile(token.NewFileSet(), file, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range tree.Decls {
			if f, ok := decl.(*ast.FuncDecl); ok && f.Body != nil {
				body := string(src[f.Body.Pos()-1 : f.Body.End()-1])
				if strings.Contains(body, "URL.Query()") || strings.Contains(body, "ParseQuery(") || strings.Contains(string(src[f.Pos()-1:f.Body.Pos()-1]), "*http.Request") {
					bodies[f.Name.Name] = body
				}
			}
		}
	}
	lookup := regexp.MustCompile(`(?:\.Query\(\)|\b(?:values|q|query|v))(?:\.(?:Get|Has)\(|\[)"([^"]+)"|\b(?:key|k) != "([^"]+)"|"([a-z_]+)":\s*true\b|case "([a-z_]+)":`)
	calls := regexp.MustCompile(`\b(\w+)\((?:w, )?r(?:[,.\)])|\boperator\.(Parse\w+Query)\(`)
	return func(name string) map[string]bool {
		keys, seen := map[string]bool{}, map[string]bool{}
		var visit func(string)
		visit = func(fn string) {
			if seen[fn] || fn == "render" {
				return
			}
			seen[fn] = true
			body := bodies[fn]
			if strings.Contains(body, "URL.Query()") || strings.Contains(body, "ParseQuery(") {
				for _, m := range lookup.FindAllStringSubmatch(body, -1) {
					if strings.HasPrefix(m[0], "values[") && !strings.Contains(body, "ParseQuery(") {
						continue
					}
					if m[4] != "" && !strings.HasPrefix(fn, "Parse") || m[3] != "" && !strings.Contains(body, "allowed :=") {
						continue
					}
					keys[strings.Join(m[1:], "")] = true
				}
			}
			for _, call := range calls.FindAllStringSubmatch(body, -1) {
				visit(call[1] + call[2])
			}
		}
		visit(name)
		return keys
	}
}

// A link names a refused key only when one removal can fix it, and the trials
// stop at maxRefusalTrialKeys: past it, no key is named and the validator is
// never run, however many keys the link carries.
func TestRefusedQueryKeysBoundsTrials(t *testing.T) {
	link := func(n int) *http.Request {
		q := url.Values{}
		for i := 0; i < n; i++ {
			q.Set(fmt.Sprintf("k%04d", i), "1")
		}
		return httptest.NewRequest("GET", "/machines?"+q.Encode(), nil)
	}
	for _, c := range []struct {
		keys, calls int
		want        []string
	}{
		{maxRefusalTrialKeys, maxRefusalTrialKeys, []string{"k0000"}},
		{maxRefusalTrialKeys + 1, 0, nil},
		{5000, 0, nil},
	} {
		calls := 0
		got := refusedQueryKeys(link(c.keys), func(trial *http.Request) bool {
			calls++
			return !trial.URL.Query().Has("k0000")
		})
		if calls != c.calls || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%d keys: validator ran %d times and named %q, want %d and %q", c.keys, calls, got, c.calls, c.want)
		}
	}
}

// A refused link with thousands of keys gets the page's general refusal.
func TestQueryRefusalWithManyKeysKeepsGeneralSentence(t *testing.T) {
	s, _ := newServer(t)
	q := url.Values{}
	for i := 0; i < 2000; i++ {
		q.Set(fmt.Sprintf("k%04d", i), "1")
	}
	for path, want := range map[string]string{
		"/machines":        "The device list filters are invalid.",
		"/reports/changes": "The changes filters are invalid.",
	} {
		rec := adminGetInLanguage(t, s, path+"?"+q.Encode(), "en")
		if rec.Code != 400 || !queryPageMatches(rec, path, want) {
			t.Errorf("%s with 2000 keys = %d, want the console refusal %q", path, rec.Code, want)
		}
	}
}
