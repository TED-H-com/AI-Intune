package operator

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The list clients accept is every blocker this package declares: a reason
// the catalogue can give and the list lacks makes the CLI refuse the whole
// catalogue of that device.
func TestMachineActionBlockersListsEveryDeclaredBlocker(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var declared []string
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			spec, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			if kind, ok := spec.Type.(*ast.Ident); !ok || kind.Name != "MachineActionBlocker" {
				return true
			}
			for _, value := range spec.Values {
				lit, ok := value.(*ast.BasicLit)
				if !ok {
					t.Fatalf("%s: a blocker is not a string literal", path)
				}
				text, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				declared = append(declared, text)
			}
			return true
		})
	}
	var listed []string
	for _, blocker := range MachineActionBlockers() {
		listed = append(listed, string(blocker))
	}
	slices.Sort(declared)
	slices.Sort(listed)
	if len(declared) < 15 || !slices.Equal(declared, listed) {
		t.Fatalf("declared blockers %v, listed %v", declared, listed)
	}
}
