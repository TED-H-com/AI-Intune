package store

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Check sites that introduce action values. Typed constants are checked
// against the read list by TestEveryDeclaredAuditActionIsReadable and
// against both languages by TestEveryDeclaredAuditActionHasAName.
func TestAuditWritersUseDeclaredActions(t *testing.T) {
	files := token.NewFileSet()
	declared := markerAuditActionDeclarations(t, files)
	check := func(expr ast.Expr) {
		switch v := expr.(type) {
		case *ast.BasicLit:
			if action, err := strconv.Unquote(v.Value); err == nil && !IsKnownAuditAction(AuditAction(action)) {
				t.Errorf("%s: undeclared audit action %q", files.Position(v.Pos()), action)
			}
		case *ast.BinaryExpr:
			// These two adapters forward operation names to writers
			// whose operation arguments are unrestricted strings.
			switch types.ExprString(v) {
			case `"hub-user-" + action`, `"schedule-" + op + "-" + phase`:
				return
			}
			t.Errorf("%s: use declared audit actions instead of concatenating a code", files.Position(v.Pos()))
		}
	}
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(files, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for n := range ast.Preorder(file) {
			switch v := n.(type) {
			case *ast.CompositeLit:
				if isAuditEntryType(v.Type) {
					for _, el := range v.Elts {
						if field, ok := el.(*ast.KeyValueExpr); ok && calledFunctionName(field.Key) == "Action" {
							check(field.Value)
						}
					}
				}
			case *ast.CallExpr:
				if isAuditActionType(v.Fun) && len(v.Args) == 1 {
					check(v.Args[0])
				}
			case *ast.FuncDecl:
				checkAuditAssignments(v, declared, check)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Track entries separately from other structs with Action fields (such as
// disk manifests). Check all branches that assign to a typed action.
func checkAuditAssignments(fn *ast.FuncDecl, declared map[string]AuditAction, check func(ast.Expr)) {
	entries, actions := map[string]bool{}, map[string]bool{}
	remember := func(ids []*ast.Ident, typ ast.Expr) {
		if ptr, ok := typ.(*ast.StarExpr); ok {
			typ = ptr.X
		}
		for _, id := range ids {
			if isAuditEntryType(typ) {
				entries[id.Name] = true
			}
			if isAuditActionType(typ) {
				actions[id.Name] = true
			}
		}
	}
	for node := range ast.Preorder(fn) {
		switch x := node.(type) {
		case *ast.Field:
			remember(x.Names, x.Type)
		case *ast.ValueSpec:
			remember(x.Names, x.Type)
			if isAuditActionType(x.Type) {
				for _, value := range x.Values {
					check(value)
				}
			}
		case *ast.AssignStmt:
			if len(x.Lhs) != len(x.Rhs) {
				continue
			}
			for i, lhs := range x.Lhs {
				name, rhs := markerExpressionKey(lhs), x.Rhs[i]
				if field, ok := lhs.(*ast.SelectorExpr); ok && field.Sel.Name == "Action" &&
					(entries[markerExpressionKey(field.X)] || calledFunctionName(field.X) == "Audit") {
					check(rhs)
				}
				if actions[name] {
					check(rhs)
				}
				if name == "" || name == "_" {
					continue
				}
				if _, ok := declared[calledFunctionName(rhs)]; ok {
					actions[name] = true
				}
				if ref, ok := rhs.(*ast.UnaryExpr); ok && ref.Op == token.AND {
					rhs = ref.X
				}
				switch value := rhs.(type) {
				case *ast.CompositeLit:
					entries[name] = isAuditEntryType(value.Type)
				case *ast.SelectorExpr:
					if value.Sel.Name == "Audit" {
						entries[name] = true
					}
				case *ast.CallExpr:
					if isAuditActionType(value.Fun) {
						actions[name] = true
					}
				}
			}
		}
	}
}
