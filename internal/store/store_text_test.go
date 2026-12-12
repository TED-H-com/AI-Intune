package store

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

// storeFilesNotYetEnglish are the Store files whose sentences are still
// Chinese. The list only shrinks: convert a file, then delete its line.
var storeFilesNotYetEnglish = map[string]bool{
	"agent_session.go":               true,
	"artifact_fetch.go":              true,
	"audit.go":                       true,
	"compliance_policy.go":           true,
	"deadsignal.go":                  true,
	"doubleagent.go":                 true,
	"enrollment_tickets.go":          true,
	"maintenance.go":                 true,
	"operator.go":                    true,
	"operator_assigned_user.go":      true,
	"operator_catalog.go":            true,
	"operator_deployment.go":         true,
	"operator_machine_notes.go":      true,
	"operator_machine_rename.go":     true,
	"operator_profile_assignment.go": true,
	"operator_retention.go":          true,
	"policy_idempotency.go":          true,
	"promote.go":                     true,
	"restore_drill.go":               true,
	"rollout.go":                     true,
	"setting_policy.go":              true,
	"store.go":                       true,
	"tailnet_operator.go":            true,
}

// legacyTextFile keeps the sentences the Store wrote before it wrote English,
// so replays of rows written then still match. Nothing writes them.
const legacyTextFile = "legacy_text.go"

// TestStoreSourcesHaveNoChineseText guards the sentences the Store returns to
// the API and the console, and the reasons it writes to the database: the API
// and CLI are English, and the console translates through its own catalog.
func TestStoreSourcesHaveNoChineseText(t *testing.T) {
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
		if path == legacyTextFile || storeFilesNotYetEnglish[path] {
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
	for name := range storeFilesNotYetEnglish {
		if !seen[name] {
			stale = append(stale, name)
		}
	}
	sort.Strings(stale)
	if len(stale) != 0 {
		t.Errorf("storeFilesNotYetEnglish names files that no longer exist: %q", stale)
	}
	if !seen[legacyTextFile] {
		t.Errorf("%s is gone; drop legacyTextFile from this test too", legacyTextFile)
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
		"Machine not found.":                 false,
		"machine lifecycle active→retired; ": false,
		"找不到這台機器":                            true,
		"code=X；detail":                      true,
		"verifier_id=a，kind=b":               true,
	} {
		if got := containsChineseText(value); got != want {
			t.Errorf("containsChineseText(%q) = %v, want %v", value, got, want)
		}
	}
}
