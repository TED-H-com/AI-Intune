package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// TestHubSourcesHaveNoChineseText guards the sentences the Hub writes itself:
// API error messages, Prometheus HELP text, subcommand output, log lines and
// Hub journal entries. They are English only; the console gets its words in
// both languages from the internal/web catalog.
func TestHubSourcesHaveNoChineseText(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no Go files in the Hub package")
	}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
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
}

// containsChineseText reports Han characters and the CJK and full-width
// punctuation that comes with them, such as "；" and "（".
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
		"job list limit must be between 1 and %d":                      false,
		"loop_stall=%s; interval=%s":                                   false,
		"rejection_code is not a rejection code that SPEC §5.2 allows": false,
		"找不到這台機器":                                                      true,
		"loop_stall=%s；interval=%s":                                    true,
		"Hub process（unix）":                                            true,
	} {
		if got := containsChineseText(value); got != want {
			t.Errorf("containsChineseText(%q) = %v, want %v", value, got, want)
		}
	}
}
