package web

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"testing"
)

// TestEveryReadinessNextStepHasCatalogText reads the store's checklist source
// and finds a catalog entry for each next step it can write, so a new step
// cannot reach a Traditional Chinese device page in English.
func TestEveryReadinessNextStepHasCatalogText(t *testing.T) {
	steps := map[string]bool{}
	for _, file := range []string{"../store/host_readiness.go", "../store/readiness_classification.go"} {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				if fn, ok := n.Fun.(*ast.Ident); ok && fn.Name == "add" && len(n.Args) == 5 {
					collectReadinessStep(t, n.Args[3], steps)
				}
				if fn, ok := n.Fun.(*ast.Ident); ok && fn.Name == "auto" && len(n.Args) == 1 {
					collectReadinessStep(t, n.Args[0], steps)
				}
			case *ast.AssignStmt:
				for i, lhs := range n.Lhs {
					sel, isField := lhs.(*ast.SelectorExpr)
					ident, isVar := lhs.(*ast.Ident)
					if i < len(n.Rhs) && (isField && sel.Sel.Name == "NextAction" || isVar && ident.Name == "action") {
						collectReadinessStep(t, n.Rhs[i], steps)
					}
				}
			}
			return true
		})
	}
	if len(steps) < 20 {
		t.Fatalf("found %d next steps in the store; the parser no longer sees them", len(steps))
	}
	for step := range steps {
		if _, ok := readinessActionText(step).(verbatimText); ok {
			t.Errorf("next step %q has no catalog text", step)
		}
	}
}

func collectReadinessStep(t *testing.T, expr ast.Expr, steps map[string]bool) {
	t.Helper()
	switch e := expr.(type) {
	case *ast.BasicLit:
		text, err := strconv.Unquote(e.Value)
		if err != nil {
			t.Fatal(err)
		}
		steps[text] = true
	case *ast.BinaryExpr:
		prefix, ok := e.X.(*ast.BasicLit)
		if !ok {
			t.Fatalf("next step built from %T; read it here", e.X)
		}
		text, err := strconv.Unquote(prefix.Value)
		if err != nil {
			t.Fatal(err)
		}
		steps[text+"reason"] = true
	case *ast.Ident:
		// action and the like: a variable that holds one of the literals.
	default:
		t.Fatalf("next step built from %T; read it here", expr)
	}
}
