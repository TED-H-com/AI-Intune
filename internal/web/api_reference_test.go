package web

import (
	"encoding/json"
	"html"
	"net/http"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/docs/openapi"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
)

// The page lists every operation of the embedded document once, in the group
// of its first tag, and its totals count the same operations.
func TestAPIReferenceListsEveryDocumentOperation(t *testing.T) {
	view, err := buildAPIReference(openapi.OperatorV1)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Info  struct{ Version string }
		Tags  []struct{ Name string }
		Paths map[string]map[string]struct {
			Tags         []string `json:"tags"`
			ServiceToken string   `json:"x-clawctl-service-token"`
		}
	}
	if err := json.Unmarshal(openapi.OperatorV1, &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	writes, open := 0, 0
	for path, methods := range doc.Paths {
		for method, op := range methods {
			want[strings.ToUpper(method)+" "+path] = op.Tags[0]
			if method != "get" {
				writes++
			}
			if op.ServiceToken != "not-allowed" {
				open++
			}
		}
	}
	if view.Operations != len(want) || view.Writes != writes || view.TokenOpen != open {
		t.Fatalf("totals = %d operations, %d writes, %d open; want %d, %d, %d", view.Operations, view.Writes, view.TokenOpen, len(want), writes, open)
	}
	if view.Version != doc.Info.Version || view.DocumentPath != apiDocumentPath {
		t.Errorf("version %q document %q", view.Version, view.DocumentPath)
	}
	seen := map[string]bool{}
	tagOrder := map[string]int{}
	for i, tag := range doc.Tags {
		tagOrder[tag.Name] = i
	}
	last := -1
	for _, group := range view.Groups {
		if tagOrder[group.Tag] <= last {
			t.Errorf("group %s is out of the document's tag order", group.Tag)
		}
		last = tagOrder[group.Tag]
		if group.Anchor != "api-"+group.Tag {
			t.Errorf("group %s anchor %q", group.Tag, group.Anchor)
		}
		for i, op := range group.Operations {
			key := op.Method + " " + op.Path
			if want[key] != group.Tag {
				t.Errorf("%s is in group %s, want %s", key, group.Tag, want[key])
			}
			if seen[key] {
				t.Errorf("%s is listed twice", key)
			}
			seen[key] = true
			if i > 0 && group.Operations[i-1].Path > op.Path {
				t.Errorf("group %s is not sorted by path at %s", group.Tag, key)
			}
			for _, id := range []string{op.Permission, op.ServiceToken} {
				if _, ok := messages[id]; !ok {
					t.Errorf("%s: catalog has no message %q", key, id)
				}
			}
		}
	}
	if len(seen) != len(want) {
		t.Errorf("page lists %d operations, document has %d", len(seen), len(want))
	}
}

// A document the page cannot state in words is a broken build, not a page
// with a blank cell.
func TestAPIReferenceRefusesADocumentItCannotState(t *testing.T) {
	op := func(method, fields string) string {
		return `{"paths":{"/v1/operator/x":{"` + method + `":{` + fields + `}}}}`
	}
	ok := `"summary":"Read x.","tags":["x"],"x-clawctl-permission":"view","x-clawctl-service-token":"allowed"`
	if _, err := buildAPIReference([]byte(op("get", ok))); err != nil {
		t.Fatalf("well-formed document: %v", err)
	}
	for name, document := range map[string]string{
		"unknown permission": op("get", `"summary":"Read x.","tags":["x"],"x-clawctl-permission":"root","x-clawctl-service-token":"allowed"`),
		"unknown token rule": op("get", `"summary":"Read x.","tags":["x"],"x-clawctl-permission":"view","x-clawctl-service-token":"sometimes"`),
		"no tag":             op("get", `"summary":"Read x.","x-clawctl-permission":"view","x-clawctl-service-token":"allowed"`),
		"no summary":         op("get", `"tags":["x"],"x-clawctl-permission":"view","x-clawctl-service-token":"allowed"`),
		"unknown method":     op("trace", ok),
		"no operations":      `{"paths":{}}`,
		"not JSON":           `{`,
	} {
		if _, err := buildAPIReference([]byte(document)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestAPIReferencePageInBothLanguages(t *testing.T) {
	s, _ := newServer(t)
	s.SetHubBase("https://hub.example.test/")
	view, err := loadAPIReference()
	if err != nil {
		t.Fatal(err)
	}
	en := getWithLanguage(t, s, apiReferencePath, nil, "en")
	if en.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", en.Code, en.Body.String())
	}
	if got := en.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	body := html.UnescapeString(en.Body.String())
	for _, want := range []string{
		"<h1>API reference</h1>", "How to call it", "https://hub.example.test/v1/operator/",
		`href="/v1/operator/openapi.json" download="operator-v1.json"`,
		`href="#api-machines"`, `id="api-machines"`, "GET", "/v1/operator/machines", "Read-only catalog scripts only",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("English page is missing %q", want)
		}
	}
	for _, group := range view.Groups {
		for _, op := range group.Operations {
			if !strings.Contains(body, html.UnescapeString(html.EscapeString(op.Summary))) {
				t.Errorf("English page is missing the summary of %s %s", op.Method, op.Path)
			}
		}
	}
	// The language switch names Traditional Chinese in Chinese on purpose.
	if hasHan(strings.ReplaceAll(withoutReasonScript(body), `<span lang="zh-Hant">繁體中文</span>`, "")) {
		t.Errorf("English page shows Chinese text")
	}
	zh := html.UnescapeString(getWithLanguage(t, s, apiReferencePath, nil, "zh-Hant").Body.String())
	for _, want := range []string{"<h1>API 參考</h1>", "怎麼呼叫", "服務權杖可用", "只限唯讀的目錄腳本", "每一列的說明沿用 API 文件的英文原文。"} {
		if !strings.Contains(zh, want) {
			t.Errorf("Chinese page is missing %q", want)
		}
	}
}

// Without a public address the page says which address to use instead of
// printing a guess.
func TestAPIReferenceWithoutAPublicAddress(t *testing.T) {
	s, _ := newServer(t)
	body := html.UnescapeString(getWithLanguage(t, s, apiReferencePath, nil, "en").Body.String())
	if !strings.Contains(body, "This Hub has no public address set.") {
		t.Errorf("page does not explain the missing address")
	}
}

// Making a service token is an admin step, so only an admin sees the link.
func TestAPIReferenceShowsTheServiceTokenLinkToAdminsOnly(t *testing.T) {
	s, _ := newServer(t)
	names, err := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	if err != nil {
		t.Fatal(err)
	}
	if body := renderWithCapabilities(t, s, apiReferencePath, names); !strings.Contains(body, `href="/account/service-tokens"`) {
		t.Error("an admin does not see the link to make a service token")
	}
	if body := renderWithCapabilities(t, s, apiReferencePath, viewerNames(t)); strings.Contains(body, `href="/account/service-tokens"`) {
		t.Error("a viewer sees the link to make a service token")
	}
}

func TestAPIReferenceRefusesAQuery(t *testing.T) {
	s, _ := newServer(t)
	rec := getWithLanguage(t, s, apiReferencePath+"?tag=machines", nil, "en")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "takes no query parameters") {
		t.Errorf("refusal does not say why: %s", rec.Body.String())
	}
}
