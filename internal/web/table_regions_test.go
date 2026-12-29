package web

import (
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func TestTemplateTableRegions(t *testing.T) {
	files, err := fs.Glob(templateFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	// Keep markup from every branch, including text outside named templates.
	// Mask actions so quoted translation keys cannot end HTML attributes.
	action := regexp.MustCompile(`(?s){{.*?}}`)
	for _, file := range files {
		raw, err := templateFS.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		checkTableRegions(t, file, action.ReplaceAllLiteralString(string(raw), "value"))
	}
}

func TestRenderedTableRegions(t *testing.T) {
	s := enrollmentPathServer(t)
	checkLabels := func(path, body string, locale navigationLocale, headings []string) {
		t.Helper()
		got := checkTableRegions(t, path, body)
		var want []string
		for _, key := range headings {
			label := mustText(t, locale, key)
			if locale == navigationLocaleTraditionalChinese && label == mustText(t, navigationLocaleEnglish, key) {
				t.Errorf("%s: %s has no Traditional Chinese translation", path, key)
			}
			want = append(want, label)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s (%s) table labels = %q, want %q", path, locale, got, want)
		}
	}
	for _, page := range []struct {
		path     string
		headings []string
	}{
		{"/machines/enrollment", []string{"enrollment.bundles.heading", "enrollment.tailnet.heading", "enrollment.tailnet.retired_online"}},
		{"/", []string{"dashboard.registry.heading", "dashboard.tools.heading"}},
		{"/machines", []string{"devices.heading.active", "dashboard.tools.heading"}},
		{"/machines?lifecycle=any", []string{"devices.heading", "devices.heading", "dashboard.tools.heading"}},
	} {
		for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
			body := getInLanguage(t, s, page.path, string(locale))
			checkLabels(page.path, body, locale, page.headings)
		}
	}
	for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
		pages := aiPolicyPreviewPages(t, string(locale))
		for name, headings := range map[string][]string{
			"ai-policy-populated":      {"ai_policy.roles.heading", "ai_policy.assignments.heading", "ai_policy.devices.heading"},
			"ai-role-populated":        {"ai_role.document.heading", "ai_role.files.heading", "ai_role.revisions.heading", "ai_role.assignments.heading"},
			"ai-role-review":           {"ai_role.review.changes.heading", "ai_role.document.heading", "ai_role.files.heading"},
			"ai-role-review-unchanged": {"ai_role.document.heading", "ai_role.files.heading"},
			"ai-assignment-review":     {"ai_assignment.review.assignment", "ai_assignment.review.devices"},
		} {
			checkLabels(name, pages[name].Body.String(), locale, headings)
		}
	}
}

func checkTableRegions(t *testing.T, source, markup string) []string {
	doc, err := html.Parse(strings.NewReader(markup))
	if err != nil {
		t.Fatal(err)
	}
	var labels []string
	for table := range doc.Descendants() {
		if table.Type != html.ElementNode || table.Data != "table" {
			continue
		}
		parent := table.Parent
		label := tableAttribute(parent, "aria-label")
		labels = append(labels, label)
		classes := strings.Fields(tableAttribute(parent, "class"))
		panel := slices.Contains(classes, "panel") && slices.Contains(classes, "table-panel")
		if !panel && !slices.Contains(classes, "table-scroll") {
			t.Errorf("%s table %d: parent must be .panel.table-panel or .table-scroll", source, len(labels))
		}
		for ancestor := range parent.Ancestors() {
			if slices.Contains(strings.Fields(tableAttribute(ancestor, "class")), "table-panel") {
				t.Errorf("%s table %d: table must be a direct child of .table-panel", source, len(labels))
				break
			}
		}
		role, index := tableAttribute(parent, "role"), tableAttribute(parent, "tabindex")
		if role != "region" || strings.TrimSpace(label) == "" || index != "0" {
			t.Errorf("%s table %d: expected a labelled keyboard region, got role=%q aria-label=%q tabindex=%q", source, len(labels), role, label, index)
		}
	}
	return labels
}

func tableAttribute(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}
