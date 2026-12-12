// Package textguard keeps the sentences a package writes in English. The API,
// the CLI, logs and stored reasons are English; the console renders its own
// words in both languages from the internal/web catalog. Each package's test
// calls Check, so only tests import this package.
package textguard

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

// Check fails t for every string or rune literal with Chinese text in the
// non-test Go files of the current directory. legacy lists exact sentences a
// package keeps on purpose, such as text that older Agents still send.
func Check(t *testing.T, legacy ...string) {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	kept := map[string]bool{}
	for _, sentence := range legacy {
		kept[sentence] = false
	}
	checked := 0
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		checked++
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
			if _, ok := kept[value]; ok {
				kept[value] = true
				return true
			}
			if HasChinese(value) {
				t.Errorf("%s: literal %q has Chinese text; write it in English", fset.Position(literal.Pos()), value)
			}
			return true
		})
	}
	if checked == 0 {
		t.Fatal("no Go files to check")
	}
	for sentence, seen := range kept {
		if !seen {
			t.Errorf("legacy sentence %q is gone; drop it from the test too", sentence)
		}
	}
}

// HasChinese reports Han characters and the CJK and full-width punctuation
// that comes with them, such as "；" and "（".
func HasChinese(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || (r >= 0x3000 && r <= 0x303f) || (r >= 0xff00 && r <= 0xffef) {
			return true
		}
	}
	return false
}
