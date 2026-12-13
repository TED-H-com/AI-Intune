package main

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"go/types"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/clientip"
	"github.com/TED-H-com/AI-Intune/internal/web"
)

// writeEvidence is what the handler wiring shows about one route. It is read
// from the source the registered handler reaches, never from a declaration.
type writeEvidence struct {
	// KeyRead: the handler reads the Idempotency-Key header or the console's
	// idempotency_key form field.
	KeyRead bool
	// Ledger: the idempotency table the write reaches. operator_idempotency
	// is the shared one; legacyIdempotencyLedgers names the older ones.
	Ledger string
	// Precondition: the request carries a preview digest or an expected
	// revision into the write.
	Precondition bool
	// TxAudit: the write records its audit row inside the write transaction.
	TxAudit bool
	// Writes: the handler reaches a Store statement that changes a row, or an
	// audit row. WritePath names the calls that lead to the first one.
	Writes    bool
	WritePath string
	// Opaque: the registered handler is a wrapper whose inner handler the
	// wiring does not name, so nothing can be read from it.
	Opaque bool
}

func (e writeEvidence) safe() bool {
	return e.KeyRead && e.Ledger != "" && e.Precondition && e.TxAudit
}

func (e writeEvidence) missing() string {
	var out []string
	if !e.KeyRead || e.Ledger == "" {
		out = append(out, "idempotency")
	}
	if !e.Precondition {
		out = append(out, "precondition")
	}
	if !e.TxAudit {
		out = append(out, "transactional audit")
	}
	return strings.Join(out, ", ")
}

const safeWriteModule = "github.com/TED-H-com/AI-Intune/"

// idempotencyLedgers are the tables that keep a key's first result. The
// first is the shared ledger every new write uses; the others predate it,
// keep the same replay and conflict rules, and are kept so that keys stored
// in them before an upgrade still replay.
var idempotencyLedgers = []string{
	"operator_idempotency",
	"disk_handoff_receipts",
	"artifact_fetch_operations",
	"restore_drill_operations",
}

// safeWritePackages are the packages a handler's write passes through. The
// map value is the package's import path relative to the module.
var safeWritePackages = map[string]string{
	"main":     "cmd/clawctl-hub",
	"web":      "internal/web",
	"operator": "internal/operator",
	"store":    "internal/store",
}

// safeWriteProgram is the module's source, type-checked from the files
// alone. Imports from outside the module become empty packages: what a
// handler reaches is decided by types the module itself declares, so the
// standard library and dependencies never need to be read.
type safeWriteProgram struct {
	fset  *token.FileSet
	root  string
	info  *types.Info
	pkgs  map[string]*types.Package
	files map[string][]*ast.File
	decls map[*types.Func]safeWriteFunc
	// methods lists the concrete methods of the four packages by name, so a
	// call through an interface reaches every method that can answer it.
	methods map[string][]*types.Func
	// registered maps a pattern written as a literal at its mux.Handle or
	// mux.HandleFunc call to the handler expression of that call.
	registered map[string]safeWriteFunc
}

type safeWriteFunc struct {
	pkg  string // short name from safeWritePackages
	node ast.Node
	// captured holds, for a closure, the values of the variables it
	// captures.
	captured []ast.Node
}

func loadSafeWriteProgram(t *testing.T) *safeWriteProgram {
	t.Helper()
	p := &safeWriteProgram{
		fset: token.NewFileSet(), root: repoRoot(t),
		info: &types.Info{
			Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{},
			Types: map[ast.Expr]types.TypeAndValue{}, Selections: map[*ast.SelectorExpr]*types.Selection{},
		},
		pkgs: map[string]*types.Package{}, files: map[string][]*ast.File{},
		decls: map[*types.Func]safeWriteFunc{}, methods: map[string][]*types.Func{},
		registered: map[string]safeWriteFunc{},
	}
	if _, err := p.Import(safeWriteModule + safeWritePackages["main"]); err != nil {
		t.Fatal(err)
	}
	for short, rel := range safeWritePackages {
		for _, file := range p.files[safeWriteModule+rel] {
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				if obj, ok := p.info.Defs[fn.Name].(*types.Func); ok {
					p.decls[obj] = safeWriteFunc{pkg: short, node: fn}
					if fn.Recv != nil {
						p.methods[obj.Name()] = append(p.methods[obj.Name()], obj)
					}
				}
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) != 2 {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				lit, isLit := call.Args[0].(*ast.BasicLit)
				if ok && isLit && lit.Kind == token.STRING && (sel.Sel.Name == "Handle" || sel.Sel.Name == "HandleFunc") {
					pattern, _ := strconv.Unquote(lit.Value)
					p.registered[pattern] = safeWriteFunc{pkg: short, node: call.Args[1]}
				}
				return true
			})
		}
	}
	return p
}

func (p *safeWriteProgram) Import(path string) (*types.Package, error) {
	if pkg, ok := p.pkgs[path]; ok {
		return pkg, nil
	}
	if !strings.HasPrefix(path, safeWriteModule) {
		name := filepath.Base(path)
		if regexp.MustCompile(`^v\d+$`).MatchString(name) {
			name = filepath.Base(filepath.Dir(path))
		}
		pkg := types.NewPackage(path, strings.ReplaceAll(name, "-", ""))
		pkg.MarkComplete()
		p.pkgs[path] = pkg
		return pkg, nil
	}
	dir := filepath.Join(p.root, strings.TrimPrefix(path, safeWriteModule))
	ctx := build.Default
	ctx.CgoEnabled = false
	bp, err := ctx.ImportDir(dir, 0)
	if err != nil {
		return nil, err
	}
	var files []*ast.File
	for _, name := range bp.GoFiles {
		file, err := parser.ParseFile(p.fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		files = append(files, file)
	}
	conf := types.Config{Importer: p, Error: func(error) {}}
	pkg, _ := conf.Check(path, p.fset, files, p.info)
	p.pkgs[path], p.files[path] = pkg, files
	return pkg, nil
}

var runtimeFuncName = regexp.MustCompile(`^(.+?)\.(?:\(\*?(\w+)\)\.)?(\w+)((?:\.func\d+)*)(?:-fm)?$`)

// handlerStart finds the function a registered handler runs, from its
// runtime name. A closure is found by its position among the function
// literals of the function that declares it, which is how the compiler
// numbers them. Nil means a wrapper whose inner handler the name hides.
func (p *safeWriteProgram) handlerStart(h http.Handler) (*safeWriteFunc, string) {
	v := reflect.ValueOf(h)
	if v.Kind() != reflect.Func {
		return nil, fmt.Sprintf("%T", h)
	}
	name := runtime.FuncForPC(v.Pointer()).Name()
	m := runtimeFuncName.FindStringSubmatch(name)
	if m == nil {
		return nil, name
	}
	short := ""
	for s, rel := range safeWritePackages {
		if m[1] == safeWriteModule+rel {
			short = s
		}
	}
	pkg := p.pkgs[m[1]]
	if short == "" || pkg == nil || (m[2] == "" && m[3] == "DeclareAccountLanguage") {
		return nil, name
	}
	var obj types.Object
	if m[2] == "" {
		obj = pkg.Scope().Lookup(m[3])
	} else if tn, ok := pkg.Scope().Lookup(m[2]).(*types.TypeName); ok {
		obj, _, _ = types.LookupFieldOrMethod(types.NewPointer(tn.Type()), true, pkg, m[3])
	}
	fn, ok := obj.(*types.Func)
	if !ok {
		return nil, name
	}
	start, ok := p.decls[fn]
	if !ok {
		return nil, name
	}
	outer := start.node
	for _, step := range strings.Split(strings.TrimPrefix(m[4], "."), ".") {
		if step == "" {
			continue
		}
		n, _ := strconv.Atoi(strings.TrimPrefix(step, "func"))
		lits := directFuncLits(start.node)
		if n < 1 || n > len(lits) {
			return nil, name
		}
		start.node = lits[n-1]
	}
	if start.node != outer {
		start.captured = p.capturedValues(outer, start.node)
	}
	return &start, name
}

// capturedValues lists the expressions that set the variables a closure
// captures from the function around it, so that a handler a closure only
// calls through a captured variable is still read.
func (p *safeWriteProgram) capturedValues(outer, lit ast.Node) []ast.Node {
	values := map[types.Object][]ast.Node{}
	ast.Inspect(outer, func(n ast.Node) bool {
		if n == lit {
			return false
		}
		if assign, ok := n.(*ast.AssignStmt); ok && len(assign.Lhs) == len(assign.Rhs) {
			for i, lhs := range assign.Lhs {
				if id, ok := lhs.(*ast.Ident); ok {
					obj := p.info.Defs[id]
					if obj == nil {
						obj = p.info.Uses[id]
					}
					if obj != nil {
						values[obj] = append(values[obj], assign.Rhs[i])
					}
				}
			}
		}
		return true
	})
	var out []ast.Node
	seen := map[types.Object]bool{}
	ast.Inspect(lit, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			if obj := p.info.Uses[id]; obj != nil && !seen[obj] {
				seen[obj] = true
				out = append(out, values[obj]...)
			}
		}
		return true
	})
	return out
}

// directFuncLits lists the function literals of a function in source order,
// without the literals nested inside them.
func directFuncLits(node ast.Node) []*ast.FuncLit {
	var lits []*ast.FuncLit
	ast.Inspect(node, func(n ast.Node) bool {
		if lit, ok := n.(*ast.FuncLit); ok && n != node {
			lits = append(lits, lit)
			return false
		}
		return true
	})
	return lits
}

var preconditionTag = regexp.MustCompile(`json:"(preview_digest|expected_revision|revision)[",]`)

var sqlWrite = regexp.MustCompile(`(?i)^\s*(INSERT|UPDATE|DELETE|REPLACE)\b`)

// evidence walks every function of the four packages the handler can reach,
// following each use of a function or method the module declares.
func (p *safeWriteProgram) evidence(start safeWriteFunc) writeEvidence {
	var ev writeEvidence
	parent := map[ast.Node]ast.Node{start.node: nil}
	path := func(n ast.Node) string {
		var names []string
		for ; n != nil; n = parent[n] {
			if fd, ok := n.(*ast.FuncDecl); ok {
				names = append([]string{fd.Name.Name}, names...)
			}
		}
		return strings.Join(names, " > ")
	}
	queue := []safeWriteFunc{start}
	for _, value := range start.captured {
		parent[value] = start.node
		queue = append(queue, safeWriteFunc{pkg: start.pkg, node: value})
	}
	for len(queue) > 0 {
		fn := queue[0]
		queue = queue[1:]
		handlerSide := fn.pkg == "main" || fn.pkg == "web"
		wrote := func() {
			if ev.WritePath == "" {
				ev.WritePath = path(fn.node)
			}
		}
		ast.Inspect(fn.node, func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.CallExpr:
				sel, ok := v.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				// recordAudit takes the transaction it writes in; given the
				// Store's own executor instead, the row is written apart.
				if callee, _ := p.info.Uses[sel.Sel].(*types.Func); callee != nil && fn.pkg == "store" &&
					callee.Name() == "recordAudit" && len(v.Args) == 2 {
					if lit, ok := v.Args[0].(*ast.CompositeLit); !ok || types.ExprString(lit.Type) != "boundExec" {
						ev.TxAudit = true
						wrote()
					}
				}
				// A request value read by name: r.Header.Get, r.PostForm.Get,
				// r.FormValue and r.PostFormValue.
				if !handlerSide || len(v.Args) != 1 {
					return true
				}
				lit, ok := v.Args[0].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				switch sel.Sel.Name {
				case "Get", "FormValue", "PostFormValue":
					name, _ := strconv.Unquote(lit.Value)
					switch name {
					case "Idempotency-Key", "idempotency_key", "key":
						ev.KeyRead = true
					case "preview_digest", "digest", "expected_revision", "revision":
						ev.Precondition = true
					}
				}
			case *ast.Field:
				// A JSON body field the handler decodes the precondition into.
				if handlerSide && v.Tag != nil && preconditionTag.MatchString(v.Tag.Value) {
					ev.Precondition = true
				}
			case *ast.BasicLit:
				if v.Kind != token.STRING {
					return true
				}
				s, _ := strconv.Unquote(v.Value)
				if fn.pkg == "store" {
					for _, table := range idempotencyLedgers {
						if strings.Contains(s, table) && (ev.Ledger == "" || table == idempotencyLedgers[0]) {
							ev.Ledger = table
						}
					}
				}
				if fn.pkg == "store" && sqlWrite.MatchString(s) {
					wrote()
				}
			case *ast.Ident:
				obj := p.info.Uses[v]
				if field, ok := obj.(*types.Var); ok && field.IsField() &&
					(field.Name() == "PreviewDigest" || field.Name() == "ExpectedRevision") {
					ev.Precondition = true
				}
				callee, ok := obj.(*types.Func)
				if !ok {
					return true
				}
				callee = callee.Origin()
				if callee.Pkg() != nil && callee.Pkg().Path() == safeWriteModule+safeWritePackages["store"] {
					switch callee.Name() {
					case "recordAuditTx":
						ev.TxAudit = true
						wrote()
					case "RecordAudit":
						wrote()
					}
				}
				for _, target := range p.targets(callee) {
					next := p.decls[target]
					if _, seen := parent[next.node]; !seen {
						parent[next.node] = fn.node
						queue = append(queue, next)
					}
				}
			}
			return true
		})
	}
	ev.Writes = ev.WritePath != ""
	return ev
}

// targets is what a use of callee can run: the function itself, or for a
// method of an interface, each method of the four packages whose receiver
// satisfies that interface.
func (p *safeWriteProgram) targets(callee *types.Func) []*types.Func {
	if _, ok := p.decls[callee]; ok {
		return []*types.Func{callee}
	}
	sig, _ := callee.Type().(*types.Signature)
	if sig == nil || sig.Recv() == nil {
		return nil
	}
	iface, ok := sig.Recv().Type().Underlying().(*types.Interface)
	if !ok {
		return nil
	}
	var out []*types.Func
	for _, m := range p.methods[callee.Name()] {
		recv := m.Type().(*types.Signature).Recv().Type()
		if ptr, ok := recv.(*types.Pointer); ok {
			recv = ptr.Elem()
		}
		if types.Implements(recv, iface) || types.Implements(types.NewPointer(recv), iface) {
			out = append(out, m)
		}
	}
	return out
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

type safeWriteRoute struct {
	pattern  string
	handler  string
	evidence writeEvidence
}

func safeWriteRoutes(t *testing.T) []safeWriteRoute {
	t.Helper()
	st := boundaryStore(t)
	ui, err := web.New(st, "hub")
	if err != nil {
		t.Fatal(err)
	}
	h := &hub{store: st}
	mux := http.NewServeMux()
	registered := h.operatorRoutes(mux)
	registered = append(registered, registerSecurityRoutes(mux, st, testOperatorAuthority, clientip.Resolver{})...)
	registered = append(registered, ui.Routes(mux)...)
	registered = append(registered, registerOperatorTerminalSocket(mux, h, nil, testOperatorAuthority))
	prog := loadSafeWriteProgram(t)
	param := regexp.MustCompile(`\{[^}]+\}`)
	var out []safeWriteRoute
	for _, pattern := range registered {
		method, path, _ := strings.Cut(pattern, " ")
		path = param.ReplaceAllString(strings.ReplaceAll(path, "{$}", ""), "x")
		handler, matched := mux.Handler(httptest.NewRequest(method, path, nil))
		if matched != pattern {
			t.Fatalf("%s resolves to %q", pattern, matched)
		}
		start, name := prog.handlerStart(handler)
		if start == nil {
			if site, ok := prog.registered[pattern]; ok {
				start = &site
			}
		}
		route := safeWriteRoute{pattern: pattern, handler: strings.TrimPrefix(name, safeWriteModule)}
		if start == nil {
			route.evidence.Opaque = true
		} else {
			route.evidence = prog.evidence(*start)
		}
		out = append(out, route)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].pattern < out[j].pattern })
	return out
}

// safeWriteExemptPlanes gives, for each class of route outside the operator
// manifest, why its writes do not take the operator safe-write pattern.
var safeWriteExemptPlanes = map[nonOperatorRouteClass]string{
	nonOperatorAgent:   "Agent and verifier transport: machine credentials, job leases and job ids make retries safe",
	nonOperatorHealth:  "health and version reads",
	nonOperatorAccount: "sign-in, first-run setup and sign-out of the operator session",
	nonOperatorMetrics: "metrics read",
	nonOperatorChat:    "chat transport webhook; the channel's own message id deduplicates it",
}

// safeWriteExempt names the operator routes that change something but are
// not meant to take the pattern, each with the reason. A route stays here
// only while the reason holds; the inventory does not shrink this list.
var safeWriteExempt = map[string]string{
	"POST /account/security/password":                  "own sign-in credentials; fresh MFA every time and no stored result",
	"POST /account/security/recovery-codes/regenerate": "shows new recovery codes once; a stored replay would keep them",
	"POST /account/security/totp/begin":                "shows a new TOTP secret once; a stored replay would keep it",
	"POST /account/security/totp/confirm":              "own sign-in factor; the one-time code is the precondition",
	"POST /account/security/totp/disable":              "own sign-in factor; fresh MFA every time and no stored result",
	"POST /account/service-tokens/create":              "shows a new token secret once; a stored replay would keep it",
	"POST /v1/operator/service-tokens/rotate":          "returns the caller's new token secret once; a stored replay would keep it",
	"POST /preferences/navigation-language":            "sets the caller's language cookie; no Hub state changes",
	"POST /machines/{id}/connect":                      "audits who opened a remote connection, then redirects; no Hub state changes",
	"POST /machines/{id}/keyed-installer":              "audits an installer download; no Hub state changes",
	"POST /secrets/test":                               "checks that a secret resolves and audits the check; no Hub state changes",
	"POST /signins/start":                              "step of a live AI CLI sign-in session; cross-origin guard only, the session is the state",
	"POST /signins/{session}/code":                     "step of a live AI CLI sign-in session; the code is single-use",
	"POST /signins/{session}/cancel":                   "step of a live AI CLI sign-in session; cancelling twice is harmless",
	"POST /disk-reports/{id}/actions":                  "records the reviewed manifest and shows the confirmation; POST /disk-actions/apply writes",
	"POST /machines/{id}/quarantine/restore":           "records the reviewed manifest and shows the confirmation; POST /disk-actions/apply writes",
	"GET /machines/join":                               "expires lapsed join requests while listing them",
	"GET /v1/operator/joins":                           "expires lapsed join requests while listing them",
	"GET /signins":                                     "expires lapsed sign-in sessions while listing them",
	"GET /v1/operator/signins":                         "expires lapsed sign-in sessions while listing them",
	"GET /disk-reports/{id}":                           "audits a refused request only",
	"GET /machines/{id}/quarantine":                    "audits a refused request only",
	"GET /tenant/disk-policies":                        "audits a refused request only",
	"GET /tenant/disk-policies/{id}":                   "audits a refused request only",
	"GET /tenant/approvals":                            "audits a refused request only",
	"GET /machines/{id}/terminals/{session}/socket":    "terminal transport; closing the socket records the end of the session",
	"GET /account/security":                            "account page behind the account-language wrapper; reads only",
	"GET /account/service-tokens":                      "account page behind the account-language wrapper; reads only",
	"GET /account/users":                               "account page behind the account-language wrapper; reads only",
	"GET /v1/operator/service-tokens/self":             "token self-read behind the account-language wrapper; reads only",
}

// safeWritePending is the shrinking list: operator writes that should take
// the pattern and do not yet. The test fails when a route here gains the
// whole pattern, so a migration has to remove its line.
var safeWritePending = map[string]string{
	"POST /account/service-tokens/revoke":         "account administration; fresh-MFA form without key or preview",
	"POST /account/service-tokens/routes":         "account administration; fresh-MFA form without key or preview",
	"POST /account/users/create":                  "account administration; fresh-MFA form without key or preview",
	"POST /account/users/disable":                 "account administration; fresh-MFA form without key or preview",
	"POST /account/users/email":                   "account administration; fresh-MFA form without key or preview",
	"POST /account/users/enable":                  "account administration; fresh-MFA form without key or preview",
	"POST /account/users/rename":                  "account administration; fresh-MFA form without key or preview",
	"POST /attention/loops":                       "loop alert threshold; no key, no revision and no audit row",
	"POST /channels/{operation}":                  "chat allowlist; audited, but no key and no revision",
	"POST /machines/host-profile":                 "host profile; audited, but no key and no revision",
	"POST /machines/join/decide":                  "fleet membership; no key and no reviewed digest",
	"POST /machines/{id}/disks/approve":           "formats a disk; confirm box only, no key and no reviewed digest",
	"POST /machines/{id}/disks/cancel":            "cancels disk setup; no key and no revision",
	"POST /machines/{id}/terminals":               "opens a terminal session; keyed and audited, but no revision bound",
	"POST /readiness":                             "fleet readiness profile; audited, but no key and no revision",
	"POST /signins/notifications":                 "sign-in notification channel setting; no key and no revision",
	"POST /tenant/certificates":                   "certificate monitors; revision and audit, but no key",
	"POST /tenant/schedules/{id}/run-now":         "keyed and audited, but no schedule revision bound",
	"POST /v1/operator/certificates":              "certificate monitors; audited, but no Idempotency-Key",
	"PUT /v1/operator/certificates/{id}":          "certificate monitors; revision and audit, but no Idempotency-Key",
	"DELETE /v1/operator/certificates/{id}":       "certificate monitors; revision and audit, but no Idempotency-Key",
	"POST /v1/operator/certificates/{id}/probe":   "certificate monitors; revision and audit, but no Idempotency-Key",
	"POST /v1/operator/schedule-jobs/{id}/cancel": "keyed and audited, but no job revision bound",
	"POST /v1/operator/schedules/{id}/run-now":    "keyed and audited, but no schedule revision bound",
}

// safeWritePreviewWrites names the preview routes whose handler reaches a
// write, and why that write is not the change being previewed.
var safeWritePreviewWrites = map[string]string{
	"POST /checks/schedules/preview":                             "audits a refused request only",
	"POST /machines/{id}/execution-policy/preview":               "shares the apply function, which writes only when applying",
	"POST /tenant/approvals/preview":                             "audits a refused request only",
	"POST /tenant/disk-alerts/ack/preview":                       "audits a refused request only",
	"POST /tenant/disk-clean/rollouts/{id}/abandonment-preview":  "settles rollouts whose deadline passed before reading them",
	"POST /tenant/disk-clean/rollouts/{id}/continuation-preview": "settles rollouts whose deadline passed before reading them",
	"POST /tenant/disk-policies/preview":                         "audits a refused request only",
	"POST /tenant/maintenance/retention/prune-preview":           "keeps the prune report the apply is bound to",
	"POST /tenant/offline-alerts/preview":                        "audits a refused request only",
	"POST /tenant/schedules/preview":                             "audits a refused request only",
	"POST /v1/operator/disk-clean/abandonment-preview":           "settles rollouts whose deadline passed before reading them",
	"POST /v1/operator/disk-clean/continuation-preview":          "settles rollouts whose deadline passed before reading them",
	"POST /v1/operator/disk-ops/actions/preview":                 "shares the apply handler; audits a refused request",
	"POST /v1/operator/disk-ops/alerts/ack/preview":              "shares the apply handler; audits a refused request",
	"POST /v1/operator/disk-ops/approvals/{id}/decision/preview": "shares the apply handler; audits a refused request",
	"POST /v1/operator/disk-ops/ownership/preview":               "shares the apply handler; audits a refused request",
	"POST /v1/operator/disk-ops/policies/preview":                "shares the apply handler; audits a refused request",
	"POST /v1/operator/disk-ops/restores/preview":                "shares the apply handler; audits a refused request",
	"POST /v1/operator/maintenance/retention/prune-preview":      "keeps the prune report the apply is bound to",
	"POST /v1/operator/offline-alert-settings/preview":           "shares the apply handler; audits a refused request",
	"POST /v1/operator/script-runs/preview":                      "shares the apply handler; audits a refused request",
}

func safeWriteIsPreview(pattern string) bool {
	_, path, _ := strings.Cut(pattern, " ")
	return strings.Contains(path[strings.LastIndex(path, "/")+1:], "preview")
}

// TestEveryOperatorMutationUsesTheSafeWritePattern walks the real route
// tables. Every operator route that changes something must read an
// idempotency key that reaches a ledger, carry a preview digest or an
// expected revision, and write its audit row inside the write transaction,
// unless it is exempt or still on the pending list.
func TestEveryOperatorMutationUsesTheSafeWritePattern(t *testing.T) {
	routes := safeWriteRoutes(t)
	seen := map[string]bool{}
	writeHandlers := map[string]bool{}
	for _, r := range routes {
		seen[r.pattern] = true
		if method, _, _ := strings.Cut(r.pattern, " "); method != http.MethodGet && method != http.MethodHead {
			writeHandlers[r.handler] = true
		}
	}
	for pattern := range operatorRoutePolicies {
		if !seen[pattern] {
			t.Errorf("%s is in the operator manifest but the inventory did not walk it", pattern)
		}
	}
	if len(routes) != len(operatorRoutePolicies) {
		t.Errorf("inventory walked %d routes, operator manifest has %d", len(routes), len(operatorRoutePolicies))
	}
	for pattern, policy := range nonOperatorRoutePolicies {
		if safeWriteExemptPlanes[policy.Class] == "" {
			t.Errorf("%s: class %d has no safe-write exemption reason", pattern, policy.Class)
		}
	}
	for name, list := range map[string]map[string]string{"exempt": safeWriteExempt, "pending": safeWritePending, "preview": safeWritePreviewWrites} {
		for pattern, reason := range list {
			if !seen[pattern] {
				t.Errorf("%s list names %s, which is not a registered operator route", name, pattern)
			}
			if reason == "" || strings.ContainsAny(reason, "\n\r") || len(reason) > 120 {
				t.Errorf("%s list: %s needs a one-line reason of at most 120 bytes", name, pattern)
			}
		}
	}

	var safe, pending, exempt, previews int
	for _, r := range routes {
		method, _, _ := strings.Cut(r.pattern, " ")
		ev := r.evidence
		_, isExempt := safeWriteExempt[r.pattern]
		_, isPending := safeWritePending[r.pattern]
		_, previewWrites := safeWritePreviewWrites[r.pattern]
		if isExempt && isPending {
			t.Errorf("%s is both exempt and pending", r.pattern)
		}
		read := method == http.MethodGet || method == http.MethodHead
		switch {
		case read && !ev.Opaque:
			mutating := ev.Writes && !writeHandlers[r.handler]
			switch {
			case isPending || previewWrites:
				t.Errorf("%s is a read; only the exempt list may name it", r.pattern)
			case mutating && !isExempt:
				t.Errorf("%s is a read that writes (%s); give it the pattern on a write route or add it to safeWriteExempt with the reason", r.pattern, ev.WritePath)
			case !mutating && isExempt:
				t.Errorf("%s no longer writes; remove it from safeWriteExempt", r.pattern)
			case isExempt:
				exempt++
			}
		case safeWriteIsPreview(r.pattern):
			previews++
			switch {
			case isExempt || isPending:
				t.Errorf("%s is a preview; only safeWritePreviewWrites may name it", r.pattern)
			case ev.Writes && !previewWrites:
				t.Errorf("preview %s writes (%s); a preview must not change what it previews. If the write is a refusal audit or housekeeping, add it to safeWritePreviewWrites with the reason", r.pattern, ev.WritePath)
			case !ev.Writes && previewWrites:
				t.Errorf("preview %s no longer writes; remove it from safeWritePreviewWrites", r.pattern)
			}
		case previewWrites:
			t.Errorf("%s is not a preview; remove it from safeWritePreviewWrites", r.pattern)
		case isExempt:
			exempt++
		case isPending:
			pending++
			if ev.safe() {
				t.Errorf("%s now has the whole safe-write pattern; remove it from safeWritePending", r.pattern)
			}
		case ev.Opaque:
			t.Errorf("%s: the inventory cannot read its handler (%s); register it so the handler is visible, or list it with the reason", r.pattern, r.handler)
		case !ev.safe():
			t.Errorf("%s changes state without %s (handler %s); use the shared pattern (Idempotency-Key or idempotency_key with the operator_idempotency ledger, preview_digest or expected_revision, audit in the write transaction) or add it to safeWritePending with the reason", r.pattern, ev.missing(), r.handler)
		default:
			safe++
		}
	}
	t.Logf("safe-write inventory: %d with the pattern, %d pending, %d exempt, %d previews", safe, pending, exempt, previews)
}
