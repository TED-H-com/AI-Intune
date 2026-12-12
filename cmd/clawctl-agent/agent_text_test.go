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

// TestAgentSourcesHaveNoChineseText guards the sentences the Agent sends to
// the Hub and prints for a person: probe reasons, install and executor errors,
// job evidence and CLI output. The console shows them as they arrive, so an
// English console would show any Chinese one as is.
func TestAgentSourcesHaveNoChineseText(t *testing.T) {
	for _, dir := range []string{".", "../../internal/probe"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			t.Fatalf("no Go files in %s", dir)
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
		"scanned 12 processes; none matched": false,
		"/proc is unreadable":                false,
		".../dist/index.js":                  false,
		"讀不到 /proc":                          true,
		"HTTP 500：bad gateway":               true,
		"active/running（loaded）":             true,
	} {
		if got := containsChineseText(value); got != want {
			t.Errorf("containsChineseText(%q) = %v, want %v", value, got, want)
		}
	}
}
