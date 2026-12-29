package web

import (
	"crypto/sha256"
	"encoding/base64"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

// styleAttribute matches a style attribute inside a tag. Template actions
// inside a tag never contain '<', so the tag runs from '<' to the attribute.
var styleAttribute = regexp.MustCompile(`(?i)<[a-z][^<]*?\sstyle\s*=`)

// styleElement captures the text of each <style> element.
var styleElement = regexp.MustCompile(`(?is)<style\b[^>]*>(.*?)</style>`)

// The console policy allows the embedded stylesheet by hash and nothing
// else, so a style attribute in a template would silently not apply. Put the
// declaration in styles.html under a class named for what the element is.
func TestTemplatesCarryNoStyleAttributes(t *testing.T) {
	paths, err := fs.Glob(templateFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	styled := map[string]bool{}
	for _, path := range paths {
		raw, err := templateFS.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, hit := range styleAttribute.FindAllString(string(raw), -1) {
			t.Errorf("%s: style attribute in %q; use a class in styles.html", path, hit)
		}
		if strings.Contains(string(raw), "<style") {
			styled[filepath.Base(path)] = true
		}
	}
	// styles.html is the console stylesheet; the terminal page has its own
	// policy because xterm.js writes styles at run time.
	for name := range styled {
		if name != "styles.html" && name != "terminal.html" {
			t.Errorf("%s: <style> element outside styles.html; the console policy allows only the stylesheet's hash", name)
		}
	}
}

func TestProductionGoHTMLCarriesNoStyleAttributes(t *testing.T) {
	for _, root := range []string{"../../cmd", ".."} {
		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(node ast.Node) bool {
				literal, ok := node.(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					return true
				}
				value, err := strconv.Unquote(literal.Value)
				if err != nil {
					return true
				}
				for _, hit := range styleAttribute.FindAllString(value, -1) {
					t.Errorf("%s: style attribute in Go-built HTML %q; use a class in styles.html", path, hit)
				}
				if styleElement.MatchString(value) {
					t.Errorf("%s: <style> element in Go-built HTML; embed the console stylesheet with {{template \"account-head\"}}", path)
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// Every console and account page embeds exactly the stylesheet whose hash
// the Hub sends in style-src, and no inline style.
func TestRenderedPagesEmbedOnlyTheHashedStylesheet(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "style-policy")
	pages := map[string]string{
		"dashboard":      get(t, s, "/"),
		"device (zh)":    getInLanguage(t, s, "/machines/"+id, "zh-Hant"),
		"device (en)":    getInLanguage(t, s, "/machines/"+id, "en"),
		"devices":        get(t, s, "/machines"),
		"audit":          get(t, s, "/audit"),
		"schedules":      get(t, s, "/tenant/schedules"),
		"account layout": renderAccountPage(t),
	}
	for name, page := range aiPolicyPreviewPages(t, "en") {
		pages[name] = page.Body.String()
	}
	for name, body := range pages {
		styles := styleElement.FindAllStringSubmatch(body, -1)
		if len(styles) != 1 {
			t.Errorf("%s: %d <style> elements, want the console stylesheet only", name, len(styles))
		}
		for _, style := range styles {
			sum := sha256.Sum256([]byte(style[1]))
			if got := "sha256-" + base64.StdEncoding.EncodeToString(sum[:]); got != InterfaceStyleHash() {
				t.Errorf("%s: <style> hashes to %s, policy allows %s", name, got, InterfaceStyleHash())
			}
		}
		if hit := styleAttribute.FindString(body); hit != "" {
			t.Errorf("%s: rendered style attribute %q", name, hit)
		}
	}
}

func renderAccountPage(t *testing.T) string {
	t.Helper()
	var out strings.Builder
	tmpl := NewAccountTemplate("style-policy", `{{template "account-head" "Account"}}<p class="mfa-warning" role="alert">WARNING</p>{{template "account-foot" .}}`)
	if err := tmpl.Execute(&out, nil); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// The heartbeat strip is drawn as SVG bars, because a bar's height is the
// chart's value and the console allows no style attributes. Each bar must sit
// next to the one before it, stand on the chart's baseline, and fit inside the
// chart, or a late check-in would be drawn over its neighbour or cut off.
func TestHeartbeatStripBarsStandSideBySideOnTheBaseline(t *testing.T) {
	base := time.Date(2026, 9, 7, 0, 0, 0, 0, time.UTC)
	pts := make([]operator.MachineCheckin, 91)
	pts[0].ReceivedAt = base
	for i := 1; i < len(pts); i++ {
		gap := state.CheckinInterval
		if i%7 == 0 {
			gap = 6 * state.CheckinInterval // late enough for a full-height bar
		}
		pts[i].ReceivedAt = pts[i-1].ReceivedAt.Add(gap)
	}
	blocks := machineDetailStrip(pts, state.CheckinInterval)
	width := stripWidth(blocks)
	sawFull := false
	for i, b := range blocks {
		if b.Height < 1 || b.Y < 0 || b.Y+b.Height != stripHeight {
			t.Fatalf("bar %d does not stand on the baseline: %+v", i, b)
		}
		if b.Height == stripHeight {
			sawFull = true
		}
		if i > 0 && b.X != blocks[i-1].X+stripBarWidth+stripBarGap {
			t.Fatalf("bar %d at x=%d overlaps or drifts from bar %d at x=%d", i, b.X, i-1, blocks[i-1].X)
		}
	}
	if !sawFull {
		t.Fatal("no bar reached full height; the scenario does not exercise the clamp")
	}
	if last := blocks[len(blocks)-1]; last.X+stripBarWidth != width {
		t.Fatalf("chart width %d does not end at the last bar (x=%d)", width, last.X)
	}
	if stripWidth(nil) != 0 {
		t.Fatal("an empty strip has width")
	}
}

// cssRule is one rule of the console stylesheet as the cascade reads it.
type cssRule struct {
	selectors          []string
	minWidth, maxWidth int  // 0 when the @media sets no such bound
	widthOnly          bool // false when the @media tests more than the width
	declarations       map[string]string
}

var (
	cssComment     = regexp.MustCompile(`(?s)/\*.*?\*/`)
	mediaWidth     = regexp.MustCompile(`\((min|max)-width:\s*(\d+)px\)`)
	classCompound  = regexp.MustCompile(`^([a-z]+)?((?:\.[a-z0-9-]+)+)$`)
	panelClassName = regexp.MustCompile(`\.(?:table-)?panel(?:$|[.:\[])`)
)

func consoleStylesheetRules(t *testing.T) []cssRule {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("templates", "styles.html"))
	if err != nil {
		t.Fatal(err)
	}
	m := styleElement.FindSubmatch(raw)
	if m == nil {
		t.Fatal("styles.html has no <style> element")
	}
	return stylesheetRules(string(m[1]))
}

// stylesheetRules reads a stylesheet into its rules, each with the width
// bounds of the @media it stands in.
func stylesheetRules(stylesheet string) []cssRule {
	var rules []cssRule
	var parse func(css string, scope cssRule)
	parse = func(css string, scope cssRule) {
		for {
			open := strings.IndexByte(css, '{')
			if open < 0 {
				return
			}
			prelude := strings.TrimSpace(css[:open])
			if strings.HasPrefix(prelude, "@media") {
				depth, end := 0, open
				for ; end < len(css); end++ {
					if css[end] == '{' {
						depth++
					} else if css[end] == '}' {
						if depth--; depth == 0 {
							break
						}
					}
				}
				query := strings.TrimPrefix(prelude, "@media")
				inner := cssRule{widthOnly: true}
				for _, bound := range mediaWidth.FindAllStringSubmatch(query, -1) {
					px, _ := strconv.Atoi(bound[2])
					if bound[1] == "min" {
						inner.minWidth = px
					} else {
						inner.maxWidth = px
					}
				}
				rest := strings.ReplaceAll(mediaWidth.ReplaceAllString(query, ""), "and", "")
				inner.widthOnly = strings.TrimSpace(rest) == ""
				parse(css[open+1:end], inner)
				css = css[end+1:]
				continue
			}
			end := open + strings.IndexByte(css[open:], '}')
			rule := scope
			rule.declarations = map[string]string{}
			for _, sel := range strings.Split(prelude, ",") {
				rule.selectors = append(rule.selectors, strings.Join(strings.Fields(sel), " "))
			}
			for _, decl := range strings.Split(css[open+1:end], ";") {
				if prop, value, ok := strings.Cut(decl, ":"); ok {
					rule.declarations[strings.TrimSpace(prop)] = strings.TrimSpace(value)
				}
			}
			rules = append(rules, rule)
			css = css[end+1:]
		}
	}
	parse(cssComment.ReplaceAllString(stylesheet, ""), cssRule{widthOnly: true})
	return rules
}

// cascadedPadding is the padding a bare <tag class="..."> gets at a viewport
// width: of the rules whose selector names only that tag and those classes,
// the most specific wins, and the later one wins a tie.
func cascadedPadding(t *testing.T, rules []cssRule, width int, tag string, classes ...string) string {
	t.Helper()
	has := map[string]bool{}
	for _, c := range classes {
		has[c] = true
	}
	best, value := -1, ""
	for _, rule := range rules {
		padding, setsPadding := rule.declarations["padding"]
		for prop := range rule.declarations {
			setsPadding = setsPadding || strings.HasPrefix(prop, "padding-")
		}
		if !setsPadding || !rule.widthOnly || width < rule.minWidth || (rule.maxWidth > 0 && width > rule.maxWidth) {
			continue
		}
		for _, sel := range rule.selectors {
			subject := sel[strings.LastIndexAny(sel, " >+~")+1:]
			compound := classCompound.FindStringSubmatch(subject)
			if compound == nil || subject != sel {
				if panelClassName.MatchString(subject) {
					t.Fatalf("padding rule %q styles a panel in a way this check cannot judge", sel)
				}
				continue
			}
			if compound[1] != "" && compound[1] != tag {
				continue
			}
			names := strings.Split(compound[2], ".")[1:]
			matches := true
			for _, name := range names {
				matches = matches && has[name]
			}
			if !matches {
				continue
			}
			if padding == "" || strings.Contains(padding, "!important") {
				t.Fatalf("padding rule %q sets a longhand or !important; this check reads only the shorthand", sel)
			}
			specificity := 10 * len(names)
			if compound[1] != "" {
				specificity++
			}
			if specificity >= best {
				best, value = specificity, padding
			}
		}
	}
	return value
}

// A saved receipt must also be readable when a link has no fragment, for
// example after the operator switches languages.
func TestAttentionReceiptVisibility(t *testing.T) {
	for _, rule := range consoleStylesheetRules(t) {
		if rule.declarations["display"] != "none" {
			continue
		}
		for _, selector := range rule.selectors {
			if strings.Contains(selector, ":target") && (strings.Contains(selector, "#quiet") || strings.Contains(selector, "#needs")) {
				t.Errorf("%s hides the receipt based on the URL fragment", selector)
			}
		}
	}
}

// A table panel is an edge-aligned ledger (DESIGN.md): its table runs to the
// panel's border at every width, and only its heading and footer are inset.
// The phone layout pads ordinary panels, which must not reach the ledger.
func TestTablePanelStaysEdgeAlignedAtEveryWidth(t *testing.T) {
	rules := consoleStylesheetRules(t)
	for _, width := range []int{390, 768, 1440} {
		if got := cascadedPadding(t, rules, width, "div", "panel"); got == "" || got == "0" {
			t.Fatalf("at %dpx an ordinary panel has padding %q; the check does not see the panel rules", width, got)
		}
		if got := cascadedPadding(t, rules, width, "div", "panel", "table-panel"); got != "0" {
			t.Errorf("at %dpx a table panel has padding %q, want 0", width, got)
		}
	}
}

var (
	hiddenTextSpan  = regexp.MustCompile(`<span class="sr-only">`)
	anchorClassName = regexp.MustCompile(`^<a\b[^>]*\bclass="([a-z0-9-]+)`)
	unshrinkable    = regexp.MustCompile(`(?:^|[\s,(])(?:auto|max-content|min-content|fit-content|[0-9.]+fr)(?:$|[\s,)])`)
)

// The count beside a navigation entry is drawn as a chip and read out from a
// visually hidden span. That span is absolutely positioned. On a phone the
// navigation scrolls sideways, and the span stays inside the scrolling box
// only while its own entry is its containing block: left to an ancestor
// outside the box, it widens the whole page by the width of the entries.
func TestNavigationEntriesContainTheirHiddenText(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("templates", "base.html"))
	if err != nil {
		t.Fatal(err)
	}
	page := string(raw)
	entries := map[string]bool{}
	for _, at := range hiddenTextSpan.FindAllStringIndex(page, -1) {
		open := strings.LastIndex(page[:at[0]], "<a ")
		if open < 0 || strings.Contains(page[open:at[0]], "</a>") {
			t.Fatalf("hidden text at byte %d of base.html is not inside a link; this check reads only links", at[0])
		}
		class := anchorClassName.FindStringSubmatch(page[open:at[0]])
		if class == nil {
			t.Fatalf("the link at byte %d of base.html holds hidden text and has no class to position it by", open)
		}
		entries[class[1]] = true
	}
	if !entries["nav-item"] || !entries["subnav-item"] {
		t.Fatalf("navigation entries with hidden text: %v; want the workload entry and the sub-navigation entry among them", entries)
	}
	rules := consoleStylesheetRules(t)
	for class := range entries {
		position := ""
		for _, rule := range rules {
			if rule.minWidth != 0 || rule.maxWidth != 0 || !rule.widthOnly {
				continue
			}
			for _, sel := range rule.selectors {
				if value, ok := rule.declarations["position"]; ok && sel == "."+class {
					position = value
				}
			}
		}
		if position != "relative" {
			t.Errorf(".%s has position %q at every width; its hidden text needs it to be relative", class, position)
		}
	}
}

// The install walkthrough on the public site shows command lines wider than a
// phone. Each scrolls inside its own <pre>. The list of steps is a grid, and
// a grid column is as wide as its widest item unless it is allowed to shrink
// below it: the whole page then scrolls sideways and the steps are cut off.
func TestSiteInstallStepsDoNotGrowToTheirCommandLines(t *testing.T) {
	site := filepath.Join("..", "..", "site")
	page, err := os.ReadFile(filepath.Join(site, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?s)<ol class="steps">(?:[^<]|<[^/]|</[^o])*?<pre\b`).Match(page) {
		t.Fatal("the site has no list of steps with a command line; this check no longer reads what it was written for")
	}
	stylesheet, err := os.ReadFile(filepath.Join(site, "styles.css"))
	if err != nil {
		t.Fatal(err)
	}
	grid, named := false, 0
	for _, rule := range stylesheetRules(string(stylesheet)) {
		for _, sel := range rule.selectors {
			if sel != ".steps" {
				continue
			}
			if rule.declarations["display"] == "grid" {
				grid = true
			}
			columns, ok := rule.declarations["grid-template-columns"]
			if !ok {
				continue
			}
			named++
			if !strings.Contains(columns, "minmax(0,") || unshrinkable.MatchString(regexp.MustCompile(`minmax\(0,[^()]*\)`).ReplaceAllString(columns, "")) {
				t.Errorf(".steps has columns %q; every column must be minmax(0, ...) so a command line cannot widen it", columns)
			}
		}
	}
	if !grid {
		t.Fatal(".steps is no longer a grid; this check no longer reads what it was written for")
	}
	if named == 0 {
		t.Error(".steps names no columns: its one column is as wide as the widest command line")
	}
}

// On a phone the device list and the dashboard Registry keep their columns
// wide enough to show a device name and a state in one piece: each table
// scrolls sideways inside its panel instead of squeezing its columns. The
// second line of a cell (.sub) starts on its own line in every table.
func TestDeviceTablesScrollInsideTheirPanelOnAPhone(t *testing.T) {
	rules := consoleStylesheetRules(t)
	phoneMinWidth := func(class string) string {
		value := ""
		for _, rule := range rules {
			if !rule.widthOnly || rule.maxWidth != 760 || rule.minWidth != 0 {
				continue
			}
			for _, sel := range rule.selectors {
				if v, ok := rule.declarations["min-width"]; ok && sel == "."+class {
					value = v
				}
			}
		}
		return value
	}
	for class, want := range map[string]string{"device-list-table": "1000px", "registry-table": "860px"} {
		if got := phoneMinWidth(class); got != want {
			t.Errorf(".%s has min-width %q at 760px, want %q", class, got, want)
		}
	}
	block := map[string]bool{}
	for _, rule := range rules {
		if rule.minWidth != 0 || rule.maxWidth != 0 || !rule.widthOnly || rule.declarations["display"] != "block" {
			continue
		}
		for _, sel := range rule.selectors {
			block[sel] = true
		}
	}
	if !block["td .sub"] || !block["th .sub"] {
		t.Errorf("a cell's second line is not a block at every width; block selectors: %v", block)
	}
	s, st := newServer(t)
	onlineMachine(t, st, "Example-phone")
	for path, class := range map[string]string{"/machines": "device-list-table", "/": "registry-table"} {
		if body := get(t, s, path); !strings.Contains(body, `<table class="`+class+`">`) {
			t.Errorf("%s does not draw its device table with class %s", path, class)
		}
	}
}
