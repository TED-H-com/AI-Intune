package web

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// demoRawElements are elements that show identifiers, commands, stored
// evidence or a document an admin edits on purpose. Their text is data, not
// interface copy.
var demoRawElements = regexp.MustCompile(`(?s)<(code|pre|script|style|samp|kbd|textarea)\b[^>]*>.*?</(?:code|pre|script|style|samp|kbd|textarea)>`)

// demoReadAttributes are attributes a reader meets as text: a screen reader
// speaks aria-label, and an empty field shows its placeholder. A title is a
// pointer hint and may name the stored code on purpose.
var demoReadAttributes = regexp.MustCompile(`\s(?:aria-label|placeholder)="([^"]*)"`)

// demoRawCode is a snake_case word such as not_started or received_at: a
// state, column or field name that leaked into the interface.
var demoRawCode = regexp.MustCompile(`\b[a-z][a-z0-9]*(?:_[a-z0-9]+)+\b`)

// demoSpaceBeforeFullWidth is a half-width space between Chinese text and a
// full-width bracket or punctuation mark, which already carries its own space.
var demoSpaceBeforeFullWidth = regexp.MustCompile(`\p{Han} [（「『【]|[）」』】] \p{Han}`)

// demoReadableText is what a reader of page sees or hears: element text
// outside code and evidence elements, plus the attributes in
// demoReadAttributes.
func demoReadableText(page string) []string {
	var lines []string
	for _, m := range demoReadAttributes.FindAllStringSubmatch(page, -1) {
		lines = append(lines, htmlUnescape(m[1]))
	}
	body := demoRawElements.ReplaceAllString(page, "")
	for _, line := range strings.Split(stripTags(body), "\n") {
		if line = strings.TrimSpace(htmlUnescape(line)); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// demoBlockTags are elements a browser lays out on their own line.
var demoBlockTags = regexp.MustCompile(`(?i)</?(?:p|div|td|th|tr|li|ul|ol|dl|dt|dd|h[1-6]|br|table|thead|tbody|caption|section|header|footer|nav|main|form|fieldset|legend|details|summary|label|select|option|button|hr|article|aside|figure)\b[^>]*>`)

// demoInlineText is the page's text the way a browser lays it out: block
// elements start a new line, inline tags vanish, and every run of white
// space, a line break in the markup included, shows as one space. A space
// typed between a word and an inline element stays next to both.
func demoInlineText(page string) []string {
	body := demoRawElements.ReplaceAllString(page, "")
	body = demoBlockTags.ReplaceAllString(body, "\x00")
	body = regexp.MustCompile(`<[^>]*>`).ReplaceAllString(body, "")
	var lines []string
	for _, line := range strings.Split(htmlUnescape(body), "\x00") {
		if line = strings.TrimSpace(strings.Join(strings.Fields(line), " ")); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func htmlUnescape(s string) string {
	return strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&#34;", `"`, "&#39;", "'", "&quot;", `"`).Replace(s)
}

// Some pages quote protocol fields outside code elements. Match each value
// only on its own evidence line or in the instruction that names the field.
// The same string in a label, status or other sentence still fails.
func (f *demoFleet) protocolFields(route, lang string) map[string][]string {
	fields := map[string][]string{}
	switch route {
	case apiReferencePath:
		fields[catalogText(f.t, lang, "api_reference.writes")] = []string{"preview_digest"}
		ref, err := loadAPIReference()
		if err != nil {
			f.t.Fatal(err)
		}
		for _, group := range ref.Groups {
			for _, op := range group.Operations {
				if strings.Contains(op.Path, "{machine_id}") {
					fields[op.Path] = []string{"machine_id"}
				}
			}
		}
	case networkRequirementsPath:
		fields[catalogText(f.t, lang, "network.proxy")] = []string{"proxy_url"}
	case "/reports/tickets":
		fields["hub_received_at [from,to]"] = []string{"hub_received_at"}
		fields[operator.TicketReadConsistency] = []string{operator.TicketReadConsistency}
	}
	if id, ok := strings.CutPrefix(route, "/jobs/"); ok {
		evidence, err := f.s.operator.JobEvidence(operator.JobEvidenceRequest{JobID: id}, f.st.Now())
		if err != nil {
			f.t.Fatal(err)
		}
		for _, v := range evidence.Verifications.Items {
			mark := "✗ "
			if v.Passed {
				mark = "✓ "
			}
			fields[mark+v.RuleID.Text] = []string{v.RuleID.Text}
			p := v.Producer
			line := catalogText(f.t, lang, "jobs.verification.producer", p.Kind, p.ProducerID,
				p.EvidenceRole, p.Authority, catalogText(f.t, lang, "jobs.recorded_inline"))
			fields[line] = []string{p.Kind, p.Authority}
		}
	}
	return fields
}

// TestDemoFleetPagesShowNoRawCodes renders every public demo page of the
// sample fleet in both languages and fails on interface text that shows a
// state, field or column code instead of words, and on Chinese text that puts
// a half-width space next to a full-width bracket.
func TestDemoFleetPagesShowNoRawCodes(t *testing.T) {
	f := newDemoFleet(t)
	found := map[string]map[string]bool{}
	add := func(page, lang, finding string) {
		key := page + " (" + lang + ")"
		if found[key] == nil {
			found[key] = map[string]bool{}
		}
		found[key][finding] = true
	}
	f.walkPages(f.pages(), func(p demoPage, bodies map[string]string) {
		for lang, body := range bodies {
			fields := f.protocolFields(p.Route, lang)
			for _, line := range demoReadableText(body) {
				for _, code := range demoRawCode.FindAllString(line, -1) {
					if !slices.Contains(fields[line], code) {
						add(p.Name, lang, fmt.Sprintf("%s in %q", code, clip(line, 120)))
					}
				}
			}
			for _, line := range demoInlineText(body) {
				if gap := demoSpaceBeforeFullWidth.FindString(line); gap != "" {
					add(p.Name, lang, fmt.Sprintf("space in %q in %q", gap, clip(line, 120)))
				}
			}
		}
	})
	if len(found) == 0 {
		return
	}
	var keys []string
	for key := range found {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		var items []string
		for item := range found[key] {
			items = append(items, item)
		}
		sort.Strings(items)
		for _, item := range items {
			t.Errorf("%s: %s", key, item)
		}
	}
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// TestDemoHeaderNamesPermissionsInWords checks the operator chip in the page
// header: it names each permission and the sign-in place in the page's
// language instead of the comma-separated capability codes.
func TestDemoHeaderNamesPermissionsInWords(t *testing.T) {
	f := newDemoFleet(t)
	for _, lang := range []struct{ tag, want string }{
		{"en", "View, Operate, Admin · This browser"},
		{"zh-Hant", "檢視、操作、管理 · 此瀏覽器"},
	} {
		page := f.page("/", lang.tag)
		if !strings.Contains(page, `<span class="operator-detail">`+lang.want+`</span>`) {
			t.Errorf("%s header does not read %q", lang.tag, lang.want)
		}
		if strings.Contains(page, "view,operate,admin") {
			t.Errorf("%s header still shows the capability codes", lang.tag)
		}
	}
}
