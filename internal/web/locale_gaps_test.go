package web

import (
	"go/ast"
	"go/parser"
	"go/token"
	"html"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

// TestPlainErrorsOfReportsAppsAndDeploymentsFollowTheRequestLanguage covers
// the plain-text answers that the Apps, Deployments, Updates and report pages
// give a link they cannot take: the body is in the request language and the
// status code stays the same.
func TestPlainErrorsOfReportsAppsAndDeploymentsFollowTheRequestLanguage(t *testing.T) {
	s, _ := newServer(t)
	inconsistent, st := newServer(t)
	id := onlineMachine(t, st, "reported-without-redeem")
	if _, err := st.DB().Exec(`UPDATE machine_registry SET enrolled_at=NULL WHERE machine_id=?`, id); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		server *Server
		path   string
		status int
		id     string
	}{
		{s, "/apps?unexpected=1", http.StatusBadRequest, "link.views.apps"},
		{s, "/apps?view=bogus", http.StatusBadRequest, "link.views.apps"},
		{s, "/apps/artifacts/missing?unexpected=1", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/apps/artifact-fetches/missing?unexpected=1", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/deployments?unexpected=1", http.StatusBadRequest, "link.views.deployments"},
		{s, "/deployments?view=bogus", http.StatusBadRequest, "link.views.deployments"},
		{s, "/deployments/missing-deployment", http.StatusNotFound, "deployment.refusal.not_found"},
		{s, "/updates?unexpected=1", http.StatusBadRequest, "link.sections.updates"},
		{s, "/updates?cursor=not-a-cursor", http.StatusBadRequest, "gaps.updates_cursor"},
		{s, "/reports?unexpected=1", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/reports/enrollment?unexpected=1", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/reports/enrollment.csv?unexpected=1", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/reports/install?unexpected=1", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/reports/updates?unexpected=1", http.StatusBadRequest, "link.rings"},
		{s, "/reports/updates.csv?ring=", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/reports/profile?unexpected=1", http.StatusBadRequest, "gaps.link_invalid"},
		{s, "/reports/software?unexpected=1", http.StatusBadRequest, "gaps.link_invalid"},
		{inconsistent, "/reports/enrollment", http.StatusBadRequest, "gaps.report_unavailable"},
	} {
		for _, tag := range []string{"en", "zh-Hant"} {
			rec := getWithLanguage(t, test.server, test.path, nil, tag)
			want := mustTextOf(t, queryFilterText(test.id), navigationLocale(tag))
			if rec.Code != test.status || rec.Header().Get("Content-Language") != tag ||
				!refusalMatches(rec, test.path, want) {
				t.Errorf("%s %s: status=%d Content-Language=%q body=%q, want %d %q", tag, test.path, rec.Code,
					rec.Header().Get("Content-Language"), rec.Body.String(), test.status, want)
			}
		}
	}
}

// declaredAuditActions is every `X AuditAction = "..."` constant in the store
// package's source, in every file: an action declared next to its feature
// rather than in audit.go still reaches the audit log.
func declaredAuditActions(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "store", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	fileSet := token.NewFileSet()
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fileSet, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			spec, ok := node.(*ast.ValueSpec)
			if !ok || spec.Type == nil {
				return true
			}
			if typ, ok := spec.Type.(*ast.Ident); !ok || typ.Name != "AuditAction" {
				return true
			}
			for _, value := range spec.Values {
				if literal, ok := value.(*ast.BasicLit); ok && literal.Kind == token.STRING {
					action, err := strconv.Unquote(literal.Value)
					if err != nil {
						t.Fatalf("%s: %v", path, err)
					}
					actions = append(actions, action)
				}
			}
			return true
		})
	}
	return actions
}

// TestEveryDeclaredAuditActionHasAName keeps the audit log's action names in
// step with the store: every action the Hub can write has a name in both
// languages, and no name is left for an action the Hub no longer writes.
func TestEveryDeclaredAuditActionHasAName(t *testing.T) {
	declared := declaredAuditActions(t)
	if len(declared) < store.AuditActionCount() {
		t.Fatalf("found %d declared audit actions, fewer than the %d the store reads", len(declared), store.AuditActionCount())
	}
	known := map[string]bool{}
	for _, action := range declared {
		known[action] = true
		id, ok := auditActionIDs[action]
		if !ok {
			t.Errorf("audit action %q has no name; add it to auditActionIDs and the catalog", action)
			continue
		}
		if entry, ok := messages[id]; !ok || entry.en == "" || entry.zhHant == "" {
			t.Errorf("audit action %q names %s, which the catalog lacks in a language", action, id)
		}
	}
	for action := range auditActionIDs {
		if !known[action] {
			t.Errorf("auditActionIDs names %q, which the store does not declare", action)
		}
	}
}

// TestAuditLogNamesEachActionInTheRequestLanguage reads the audit log in each
// language: a row and its filter show the action's name, the stored code stays
// the filter value, and a code this Hub has no name for shows as stored.
func TestAuditLogNamesEachActionInTheRequestLanguage(t *testing.T) {
	s, st := newServer(t)
	if err := st.RecordAudit(store.AuditEntry{Action: store.AuditRetire, Subject: "named-row", OK: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO audit_log (at,action,subject,reason,source_addr,outcome,detail) VALUES (?,?,?,?,?,?,?)`,
		"2026-12-01T00:00:00Z", "future-action", "raw-row", "", "", "ok", ""); err != nil {
		t.Fatal(err)
	}
	for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
		rec := getWithLanguage(t, s, "/audit?denials=all", nil, string(locale))
		if rec.Code != http.StatusOK {
			t.Fatalf("/audit in %s = %d", locale, rec.Code)
		}
		body := rec.Body.String()
		text := html.UnescapeString(body)
		for _, want := range []string{
			`<span title="retire">` + html.EscapeString(mustText(t, locale, "history.audit.action.retire")) + `</span>`,
			`value="connect" > ` + html.EscapeString(mustText(t, locale, "history.audit.action.connect")) + `</label>`,
			`<span title="future-action">future-action</span>`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("/audit in %s lacks %q", locale, want)
			}
		}
		if locale == navigationLocaleEnglish {
			assertOneLanguage(t, "/audit", body, string(locale))
		}
		if strings.Contains(text, ">retire<") {
			t.Errorf("/audit in %s still shows the raw retire code", locale)
		}
	}
}

// TestChangeCountsNameEachKind reads the count header of the changes report:
// each kind shows its name, not its stored code.
func TestChangeCountsNameEachKind(t *testing.T) {
	s, st := newServer(t)
	onlineMachine(t, st, "counted-device")
	for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
		body := getWithLanguage(t, s, "/reports/changes?limit=100", nil, string(locale)).Body.String()
		want := `<th scope="col" title="registry">` + html.EscapeString(mustText(t, locale, "history.changes.kind.registry")) + `</th>`
		if !strings.Contains(body, want) {
			t.Errorf("/reports/changes in %s lacks %q", locale, want)
		}
	}
}
