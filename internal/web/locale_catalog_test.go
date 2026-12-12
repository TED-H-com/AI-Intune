package web

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/state"
)

var (
	messageVerbRE        = regexp.MustCompile(`%[-+# 0]*[0-9]*(?:\.[0-9]+)?[a-zA-Z%]`)
	templateMessageRefRE = regexp.MustCompile(`\.T\s+"([^"]+)"`)
	goMessageRefRE       = regexp.MustCompile(`"([a-z_]+\.[a-z0-9_.]+)"`)
	templateActionRE     = regexp.MustCompile(`(?s)\{\{.*?\}\}`)
	decorativeMarkupRE   = regexp.MustCompile(`(?s)<[a-z]+\b[^>]*\baria-hidden="true"[^>]*>[^<]*</[a-z]+>`)
	markupTagRE          = regexp.MustCompile(`(?s)<[^>]*>`)
	visibleAttributeRE   = regexp.MustCompile(`\b(?:placeholder|aria-label|title|alt)="([^"]*)"`)
)

func TestMessageCatalog(t *testing.T) {
	sources := map[string]string{}
	templates, err := fs.Glob(templateFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range templates {
		raw, err := templateFS.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		sources[path] = string(raw)
		for _, match := range templateMessageRefRE.FindAllStringSubmatch(string(raw), -1) {
			if _, ok := messages[match[1]]; !ok {
				t.Errorf("%s reads message %q, which the catalog does not have", path, match[1])
			}
		}
	}
	goFiles, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range goFiles {
		if strings.HasSuffix(path, "_test.go") || path == "locale_catalog.go" {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		sources[path] = string(raw)
	}

	ids := make([]string, 0, len(messages))
	groups := map[string]bool{}
	for id := range messages {
		ids = append(ids, id)
		groups[strings.SplitN(id, ".", 2)[0]] = true
	}
	sort.Strings(ids)
	// Go code names messages for templates to render, as in localized("id")
	// or in a table of ids. A literal in a catalog group that the catalog does
	// not have would fail only when a page reached it.
	for path, source := range sources {
		if !strings.HasSuffix(path, ".go") {
			continue
		}
		for _, match := range goMessageRefRE.FindAllStringSubmatch(source, -1) {
			id := match[1]
			if !groups[strings.SplitN(id, ".", 2)[0]] || strings.HasSuffix(id, ".html") {
				continue
			}
			if _, ok := messages[id]; !ok {
				t.Errorf("%s names message %q, which the catalog does not have", path, id)
			}
		}
	}
	for _, id := range ids {
		m := messages[id]
		if strings.TrimSpace(m.en) == "" || strings.TrimSpace(m.zhHant) == "" {
			t.Errorf("message %q is missing a locale: en=%q zh-Hant=%q", id, m.en, m.zhHant)
		}
		for _, r := range m.en {
			if unicode.Is(unicode.Han, r) {
				t.Errorf("English message %q contains Chinese text: %q", id, m.en)
				break
			}
		}
		if en, zh := messageVerbRE.FindAllString(m.en, -1), messageVerbRE.FindAllString(m.zhHant, -1); !reflect.DeepEqual(en, zh) {
			t.Errorf("message %q takes %v in English and %v in Traditional Chinese", id, en, zh)
		}
		used := false
		for _, source := range sources {
			if strings.Contains(source, `"`+id+`"`) {
				used = true
				break
			}
		}
		if !used {
			t.Errorf("message %q is not read by any template or Go source", id)
		}
	}

	for _, candidate := range state.AllStates {
		id, ok := machineStateLabelIDs[candidate]
		if _, known := messages[id]; !ok || !known {
			t.Errorf("state %q has no catalog label (id %q)", candidate, id)
		}
	}
}

// localizedPartials are templates whose regions follow the request language
// inside a page that is still Traditional Chinese, so they are not in
// localizedTemplates.
var localizedPartials = []string{"machines_index.html"}

// TestLocalizedTemplatesTakeEveryWordFromTheCatalog fails for a word typed
// into the markup of the shell or of a localized page. Such a word renders in
// one language whatever the request asked for.
func TestLocalizedTemplatesTakeEveryWordFromTheCatalog(t *testing.T) {
	files := append([]string{"base.html"}, localizedPartials...)
	for page := range localizedTemplates {
		files = append(files, page)
	}
	sort.Strings(files)
	for _, file := range files {
		for _, text := range templateMarkupText(t, file) {
			if strings.IndexFunc(text, unicode.IsLetter) >= 0 {
				t.Errorf("%s types %q into its markup; read it from the message catalog", file, text)
			}
		}
	}
}

// TestEveryPageDeclaresTheLanguageItIsWrittenIn keeps the page registries in
// step with the templates: an English page left out of englishTemplates would
// tell screen readers and translators that its English text is Chinese.
func TestEveryPageDeclaresTheLanguageItIsWrittenIn(t *testing.T) {
	pages := map[string]bool{}
	files, err := fs.Glob(templateFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		raw, err := templateFS.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `{{template "head"`) {
			continue
		}
		file := strings.TrimPrefix(path, "templates/")
		pages[file] = true
		if localizedTemplates[file] {
			continue
		}
		chinese := strings.IndexFunc(strings.Join(templateMarkupText(t, file), " "), func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0
		switch {
		case englishTemplates[file] && chinese:
			t.Errorf("%s is listed as English but holds Chinese text", file)
		case !englishTemplates[file] && !chinese:
			t.Errorf("%s holds no Chinese text; list it in englishTemplates or localizedTemplates", file)
		}
	}
	for _, registry := range []map[string]bool{localizedTemplates, englishTemplates} {
		for file := range registry {
			if !pages[file] {
				t.Errorf("%s is registered but is not a page template", file)
			}
		}
	}

	s, previews := interfacePreviewServer(t)
	for name, path := range previews {
		if submatch(mainLangRE, getInLanguage(t, s, path, "zh-Hant")) == "en" {
			assertOneLanguage(t, name, getInLanguage(t, s, path, "en"), "en")
		}
	}
}

// templateMarkupText is the text a template types into its markup: text
// nodes and spoken attributes, without template actions or decorative marks.
func templateMarkupText(t *testing.T, file string) []string {
	t.Helper()
	raw, err := templateFS.ReadFile("templates/" + file)
	if err != nil {
		t.Fatal(err)
	}
	markup := decorativeMarkupRE.ReplaceAllString(templateActionRE.ReplaceAllString(string(raw), ""), "")
	var text []string
	for _, attribute := range visibleAttributeRE.FindAllStringSubmatch(markup, -1) {
		text = append(text, attribute[1])
	}
	return append(text, strings.Fields(markupTagRE.ReplaceAllString(markup, " "))...)
}
