package operator

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// operatorFilesNotYetEnglish are the operator files whose sentences are still
// Chinese. The list only shrinks: convert a file, then delete its line.
var operatorFilesNotYetEnglish = map[string]bool{
	"artifact_fetch.go":             true,
	"assigned_user.go":              true,
	"audit_read.go":                 true,
	"compliance.go":                 true,
	"data_disclosure.go":            true,
	"deployment.go":                 true,
	"deployment_actions.go":         true,
	"diagnostic.go":                 true,
	"disk_clean.go":                 true,
	"enrollment_limit.go":           true,
	"http.go":                       true,
	"lifecycle.go":                  true,
	"machine_actions.go":            true,
	"machine_connect.go":            true,
	"machine_notes.go":              true,
	"machine_profile_assignment.go": true,
	"machine_rename.go":             true,
	"machine_timeline.go":           true,
	"restore_drill.go":              true,
	"retention.go":                  true,
	"service.go":                    true,
	"setting_policy.go":             true,
	"tailnet.go":                    true,
	"ticket_read.go":                true,
	"verification_assignment.go":    true,
	"verifier.go":                   true,
}

// TestOperatorSourcesHaveNoChineseText guards the sentences the operator
// package writes to JSON, the terminal and CSV exports: those readers get
// English, and the console translates through its own catalog.
func TestOperatorSourcesHaveNoChineseText(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		seen[path] = true
		if operatorFilesNotYetEnglish[path] {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			literal, ok := node.(*ast.BasicLit)
			if !ok || (literal.Kind != token.STRING && literal.Kind != token.CHAR) {
				return true
			}
			value, err := strconv.Unquote(literal.Value)
			if err != nil {
				t.Fatalf("%s: %v", fset.Position(literal.Pos()), err)
			}
			if containsChineseText(value) {
				t.Errorf("%s: literal %q has Chinese text; write it in English", fset.Position(literal.Pos()), value)
			}
			return true
		})
	}
	var stale []string
	for name := range operatorFilesNotYetEnglish {
		if !seen[name] {
			stale = append(stale, name)
		}
	}
	sort.Strings(stale)
	if len(stale) != 0 {
		t.Errorf("operatorFilesNotYetEnglish names files that no longer exist: %q", stale)
	}
}

// containsChineseText reports Han characters and the CJK and full-width
// punctuation that comes with them, such as "：" and "（".
func containsChineseText(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || (r >= 0x3000 && r <= 0x303f) || (r >= 0xff00 && r <= 0xffef) {
			return true
		}
	}
	return false
}

func TestContainsChineseText(t *testing.T) {
	for value, want := range map[string]bool{
		"Assigned and seen match":   false,
		"“Newest” means the newest": false,
		"指派的跟看到的一樣":                 true,
		"code=X；detail":             true,
		"rev 3（retired）":            true,
	} {
		if got := containsChineseText(value); got != want {
			t.Errorf("containsChineseText(%q) = %v, want %v", value, got, want)
		}
	}
}
