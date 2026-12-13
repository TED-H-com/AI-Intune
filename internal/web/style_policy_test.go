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
