package requestbudget

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type function struct {
	name, receiver string
	pos            token.Position
	writer         bool
	calls          []*ast.CallExpr
}

func packageFunctions(t *testing.T, dir string, handlers bool) []*function {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	var functions []*function
	for _, file := range files {
		if !strings.HasSuffix(file, "_test.go") {
			functions = append(functions, parseFunctions(t, file, nil, handlers)...)
		}
	}
	if len(functions) == 0 {
		t.Fatalf("no functions in %s", dir)
	}
	return functions
}

func parseFunctions(t *testing.T, path string, src any, handlers bool) []*function {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var functions []*function
	ast.Inspect(file, func(n ast.Node) bool {
		var fn function
		var typ *ast.FuncType
		var body *ast.BlockStmt
		switch node := n.(type) {
		case *ast.FuncDecl:
			fn.name, typ, body = node.Name.Name, node.Type, node.Body
			if node.Recv != nil {
				if ptr, ok := node.Recv.List[0].Type.(*ast.StarExpr); ok {
					if id, ok := ptr.X.(*ast.Ident); ok {
						fn.receiver = id.Name
					}
				}
			}
		case *ast.FuncLit:
			if !handlers {
				return false
			}
			typ, body = node.Type, node.Body
		default:
			return true
		}
		if body == nil {
			return false
		}
		fn.pos = fset.Position(n.Pos())
		for _, param := range typ.Params.List {
			if selector(param.Type, "http", "ResponseWriter") {
				fn.writer = true
			}
		}

		// Operator callbacks run as part of their method. HTTP handler literals own their deadlines.
		var allowed token.Pos
		ast.Inspect(body, func(child ast.Node) bool {
			switch x := child.(type) {
			case *ast.FuncLit:
				return !handlers
			case *ast.CallExpr:
				if handlers && selector(x.Fun, "requestbudget", "Allow") {
					if !allowed.IsValid() || x.Pos() < allowed {
						allowed = x.Pos()
					}
				}
				fn.calls = append(fn.calls, x)
			}
			return true
		})
		if allowed.IsValid() {
			fn.calls = slices.DeleteFunc(fn.calls, func(call *ast.CallExpr) bool { return call.Pos() > allowed })
		}
		functions = append(functions, &fn)
		return handlers
	})
	return functions
}

func selector(expr ast.Expr, qualifier, name string) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == qualifier
}

func callName(call *ast.CallExpr) string {
	switch callee := call.Fun.(type) {
	case *ast.Ident:
		return callee.Name
	case *ast.SelectorExpr:
		return callee.Sel.Name
	}
	return ""
}

// Follow both f() and x.f() by declaration name until no more callers join the set.
func reaching(functions []*function, direct func(*ast.CallExpr) bool) map[*function]bool {
	found := make(map[*function]bool)
	names := make(map[string]bool)
	for changed := true; changed; {
		changed = false
		for _, fn := range functions {
			if found[fn] {
				continue
			}
			for _, call := range fn.calls {
				if direct(call) || names[callName(call)] {
					found[fn] = true
					if fn.name != "" {
						names[fn.name] = true
					}
					changed = true
					break
				}
			}
		}
	}
	return found
}

func verificationMethods(t *testing.T) map[string]bool {
	functions := packageFunctions(t, "../operator", false)
	verified := reaching(functions, func(call *ast.CallExpr) bool {
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		id, ok := sel.X.(*ast.Ident)
		name := sel.Sel.Name
		return ok && id.Name == "artifact" && (name == "InspectCatalogEntry" ||
			strings.HasPrefix(name, "Validate") && strings.HasSuffix(name, "BundleTargetsContext"))
	})
	methods := make(map[string]bool)
	for fn := range verified {
		if fn.receiver == "Service" && ast.IsExported(fn.name) {
			methods[fn.name] = true
		}
	}
	if len(methods) == 0 {
		t.Fatal("no Service methods reach artifact verification")
	}
	t.Log("artifact verification:", slices.Sorted(maps.Keys(methods)))
	return methods
}

func missingBudgets(functions []*function, methods map[string]bool) []string {
	unbudgeted := reaching(functions, func(call *ast.CallExpr) bool {
		sel, ok := call.Fun.(*ast.SelectorExpr)
		return ok && methods[sel.Sel.Name]
	})
	var failures []string
	for _, fn := range functions {
		if fn.writer && unbudgeted[fn] {
			name := fn.name
			if name == "" {
				name = "function literal"
			}
			failures = append(failures, fmt.Sprintf("%s:%d %s", fn.pos.Filename, fn.pos.Line, name))
		}
	}
	return failures
}

func TestVerificationBudgets(t *testing.T) {
	methods := verificationMethods(t)
	for _, dir := range []string{"../../cmd/clawctl-hub", "../web"} {
		for _, location := range missingBudgets(packageFunctions(t, dir, true), methods) {
			t.Errorf("%s reaches artifact verification before requestbudget.Allow", location)
		}
	}
}

func TestMissingBudgets(t *testing.T) {
	const (
		handler = "func handle(w http.ResponseWriter) { "
		allow   = "requestbudget.Allow(w, requestbudget.ArtifactVerification); "
		verify  = "service.Verify(); "
		helper  = "func helper() { " + verify + "}\n"
	)
	for _, tc := range []struct {
		name, src, want string
	}{
		{"missing", handler + verify + "}", "fixture.go:2 handle"},
		{"late", handler + verify + allow + "}", "fixture.go:2 handle"},
		{"early", handler + allow + verify + "}", ""},
		{"helper", helper + handler + "helper() }", "fixture.go:3 handle"},
		{"protected helper", helper + handler + allow + "helper() }", ""},
		{"literal", handler + allow + "\n mux.HandleFunc(path, func(w http.ResponseWriter) { " + verify + "}) }", "fixture.go:3 function literal"},
		{"nested allow", handler + "func() { " + allow + "}(); " + verify + "}", "fixture.go:2 handle"},
		{"transitive helper", handler + "s.run() }\nfunc (s *Server) run() { helper() }\n" + helper, "fixture.go:2 handle"},
		{"command", "func command() { " + verify + "}", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			functions := parseFunctions(t, "fixture.go", "package fixture\n"+tc.src, true)
			got := missingBudgets(functions, map[string]bool{"Verify": true})
			if strings.Join(got, ", ") != tc.want {
				t.Fatalf("got %v, want %q", got, tc.want)
			}
		})
	}
}

func TestClientVerificationBudgets(t *testing.T) {
	clientNames := map[string]string{
		"ApplyDefaultProfiles":            "ApplyDefaultProfiles",
		"ArtifactDetail":                  "Artifact",
		"AssignMachineProfile":            "AssignMachineProfile",
		"PreviewArtifactFetch":            "PreviewArtifactFetch",
		"PreviewDefaultProfiles":          "PreviewDefaultProfiles",
		"PreviewMachineProfile":           "PreviewMachineProfile",
		"PreviewMachineProfileAssignment": "PreviewMachineProfileAssignment",
		"PreviewStandardCatalogManifest":  "PreviewStandardCatalogManifest",
		"PublishCatalogManifest":          "PublishCatalogManifest",
		"PublishMachineProfile":           "PublishMachineProfile",
		"PublishReviewedMachineProfile":   "PublishReviewedMachineProfile",
		"PublishStandardCatalogManifest":  "PublishStandardCatalogManifest",
	}
	methods := verificationMethods(t)
	want := make(map[string]bool)
	for method := range methods {
		name, ok := clientNames[method]
		if !ok {
			t.Errorf("no Client mapping for Service.%s", method)
			continue
		}
		want[name] = true
	}
	for method := range clientNames {
		if !methods[method] {
			t.Errorf("stale Client mapping for Service.%s", method)
		}
	}

	functions := packageFunctions(t, "../operatorclient", false)
	long := reaching(functions, usesVerificationClient)
	// Private send helpers inherit their callers' budgets.
	helpers := make(map[string]bool)
	for fn := range long {
		for _, call := range fn.calls {
			helpers[callName(call)] = true
		}
	}
	for _, fn := range functions {
		if fn.receiver != "Client" || !ast.IsExported(fn.name) && helpers[fn.name] {
			continue
		}
		if long[fn] != want[fn.name] {
			t.Errorf("%s:%d Client.%s uses verification client = %t, want %t",
				fn.pos.Filename, fn.pos.Line, fn.name, long[fn], want[fn.name])
		}
		delete(want, fn.name)
	}
	for name := range want {
		t.Errorf("missing Client.%s", name)
	}
}

func usesVerificationClient(call *ast.CallExpr) bool {
	isVerification := func(expr ast.Expr) bool {
		sel, ok := expr.(*ast.SelectorExpr)
		return ok && sel.Sel.Name == "verification"
	}
	switch callName(call) {
	case "sendRaw", "sendRawWithLimit":
		return len(call.Args) > 0 && isVerification(call.Args[0])
	case "sendCatalogRequest":
		return len(call.Args) > 1 && isVerification(call.Args[1])
	case "Do":
		sel, ok := call.Fun.(*ast.SelectorExpr)
		return ok && isVerification(sel.X)
	}
	return false
}
