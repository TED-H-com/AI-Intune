package web

import (
	"crypto/ed25519"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func aiWebSigner(t *testing.T, st *store.Store) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	st.ConfigureAIPolicySigner(key)
}

func aiWebDraft(role string) aipolicy.Role {
	return aipolicy.Role{
		Schema: aipolicy.RoleSchema, Role: role,
		Duties: []string{"Review patches", "Run tests"},
		Tools:  []string{"claude", "codex"},
		Guidance: aipolicy.Guidance{
			Allowed:          []string{"Read project documentation"},
			Forbidden:        []string{"Rewrite shared history"},
			ApprovalRequired: []string{"Deploy to production"},
		},
		Requirements: aipolicy.Requirements{
			MCP: aipolicy.MCP{
				Allow: &[]aipolicy.MCPEntry{
					{ID: "docs", URL: "https://mcp.example.com/docs/*"},
					{ID: "lint", Command: []string{"lint-server", "--project", "client"}},
				},
				Deny: []aipolicy.MCPEntry{
					{ID: "shell", Name: "shell-exec"},
					{ID: "remote", URL: "https://example.com/remote"},
					{ID: "local", Command: []string{"local-server", "--write"}},
				},
			},
			Usage: aipolicy.Usage{ClaudeCodeMetrics: true},
		},
	}
}

func aiWebRevision(role string) aipolicy.Role {
	doc := aiWebDraft(role)
	doc.Duties[1] = "Review test coverage"
	doc.Requirements.Usage.ClaudeCodeMetrics = false
	(*doc.Requirements.MCP.Allow)[1].Command[2] = "frontend"
	return doc
}

func aiWebCheckin(t *testing.T, st *store.Store, id string, at time.Time, capable bool, report *model.AIPolicyReport) *model.AIPolicyDelivery {
	t.Helper()
	c := checkin(at)
	c.AIPolicyV1, c.AIPolicy = capable, report
	reply, err := st.RecordCheckinAnswer(id, c, at)
	if err != nil {
		t.Fatal(err)
	}
	return reply.AIPolicy
}

func aiWebDevice(t *testing.T, st *store.Store, name, channel, mode string) string {
	t.Helper()
	now := time.Now().UTC()
	id := enroll(t, st, name, now.Add(-time.Hour))
	if _, err := st.DB().Exec("UPDATE machine_registry SET channel=?, execution_policy=? WHERE machine_id=?", channel, mode, id); err != nil {
		t.Fatal(err)
	}
	aiWebCheckin(t, st, id, now, true, nil)
	return id
}

func aiWebContains(t *testing.T, body string, want ...string) {
	t.Helper()
	body = html.UnescapeString(body)
	for _, text := range want {
		if !strings.Contains(body, text) {
			t.Errorf("missing %q", text)
		}
	}
}

func aiWebExcludes(t *testing.T, body string, unwanted ...string) {
	t.Helper()
	body = html.UnescapeString(body)
	for _, text := range unwanted {
		if strings.Contains(body, text) {
			t.Errorf("unexpected %q", text)
		}
	}
}

func aiWebPage(t *testing.T, w *httptest.ResponseRecorder, status int) string {
	t.Helper()
	body := w.Body.String()
	if w.Code != status || !strings.Contains(body, "</html>") {
		t.Fatalf("expected complete page, status %d, got %d: %s", status, w.Code, tail(body, 700))
	}
	return body
}

func aiWebRedirect(t *testing.T, w *httptest.ResponseRecorder, location string, replay bool) {
	t.Helper()
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != location || (w.Header().Get("Idempotency-Replayed") == "true") != replay || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected redirect to %s (replay %t), got %d to %s: %s", location, replay, w.Code, w.Header().Get("Location"), tail(w.Body.String(), 500))
	}
}

func aiWebReviewFields(t *testing.T, w *httptest.ResponseRecorder, fields ...string) url.Values {
	t.Helper()
	body := aiWebPage(t, w, 200)
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	form := url.Values{}
	for _, field := range append(fields, "preview_digest", "idempotency_key") {
		form.Set(field, html.UnescapeString(hiddenFormValue(t, body, field)))
	}
	return form
}

func aiWebPublishForm(t *testing.T, s *Server, draft string) (string, url.Values) {
	t.Helper()
	w := postForm(t, s, "/ai-policy/role-preview", url.Values{"draft": {draft}})
	form := aiWebReviewFields(t, w, "draft", "expected_revision")
	if form.Get("draft") != draft {
		t.Fatal("review changed draft text")
	}
	return w.Body.String(), form
}

func publishAIWebFixture(t *testing.T, s *Server, doc aipolicy.Role) {
	t.Helper()
	_, form := aiWebPublishForm(t, s, aiRoleDraftText(doc))
	form.Set("confirm_role", doc.Role)
	aiWebRedirect(t, postForm(t, s, "/ai-policy/roles", form), "/ai-policy/roles/"+doc.Role, false)
}

func aiWebTarget(scope, target, choice string) url.Values {
	return url.Values{"scope": {scope}, "target": {target}, "choice": {choice}}
}

func aiWebAssignmentForm(t *testing.T, s *Server, scope, target, choice string) (string, url.Values) {
	t.Helper()
	w := postForm(t, s, "/ai-policy/assignment-preview", aiWebTarget(scope, target, choice))
	form := aiWebReviewFields(t, w, "scope", "scope_id", "choice", "expected_assignment_revision")
	if form.Get("scope") != scope || form.Get("choice") != choice {
		t.Fatal("assignment review changed scope or choice")
	}
	return w.Body.String(), form
}

func assignAIWebFixture(t *testing.T, s *Server, scope, target, choice string) {
	t.Helper()
	_, form := aiWebAssignmentForm(t, s, scope, target, choice)
	form.Set("confirm_scope_id", form.Get("scope_id"))
	aiWebRedirect(t, postForm(t, s, "/ai-policy/assignments", form), "/ai-policy#devices", false)
}

func TestAIPolicyWithoutSigning(t *testing.T) {
	s, st := newServer(t)
	viewer := renderWithCapabilities(t, s, "/ai-policy", viewerNames(t))
	aiWebContains(t, viewer, messages["ai_policy.roles.empty"].en, messages["ai_policy.signing.missing"].en,
		`id="signing" class="section-anchor" tabindex="-1">`+messages["ai_policy.signing.heading"].en+"</h2>")
	aiWebExcludes(t, viewer, messages["ai_policy.signing.create"].en, messages["ai_policy.signing.restart"].en, `action="/ai-policy/`)
	admin := get(t, s, "/ai-policy")
	aiWebContains(t, admin, aiRoleSkeleton, `action="/ai-policy/role-preview"`,
		messages["ai_policy.signing.create"].en+" <code>"+aiPolicyKeygenCommand+"</code>",
		messages["ai_policy.signing.restart"].en+" <code>"+aiPolicyServeCommand+"</code>")
	aiWebExcludes(t, admin, `action="/ai-policy/assignment-preview"`)
	zh := getInLanguage(t, s, "/ai-policy", "zh-Hant")
	aiWebContains(t, zh, messages["ai_policy.signing.heading"].zhHant+"</h2>",
		messages["ai_policy.signing.missing"].zhHant, messages["ai_policy.signing.restart"].zhHant)
	refused := postForm(t, s, "/ai-policy/assignment-preview", aiWebTarget("channel", "stable", "none"))
	aiWebContains(t, aiWebPage(t, refused, 409), messages["ai_policy.refusal.signing"].en)
	publishAIWebFixture(t, s, aiWebDraft("client"))
	aiWebExcludes(t, get(t, s, "/ai-policy/roles/client"), `action="/ai-policy/assignment-preview"`)
	aiWebSigner(t, st)
	aiWebExcludes(t, renderWithCapabilities(t, s, "/ai-policy/roles/client", viewerNames(t)), `action="/ai-policy/`)
	list, err := s.operator.AIRoles()
	if err != nil {
		t.Fatal(err)
	}
	for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
		body := getInLanguage(t, s, "/ai-policy", string(locale))
		aiWebContains(t, body, mustText(t, locale, "ai_policy.signing.configured", `<span class="mono">`+list.Signing.KeyID+`</span>`))
		aiWebExcludes(t, body, aiPolicyKeygenCommand, aiPolicyServeCommand)
	}
}

func TestAIRoleDraftText(t *testing.T) {
	for _, managed := range []bool{true, false} {
		doc := aiWebDraft("client")
		doc.Revision = 19
		if !managed {
			doc.Requirements.MCP.Allow = nil
		}
		draft, err := aipolicy.DecodeDraft([]byte(aiRoleDraftText(doc)))
		if err != nil || draft.Revision != 0 || doc.Revision != 19 || !aipolicy.SameContent(draft, doc) {
			t.Fatalf("draft round-trip managed=%t: %v", managed, err)
		}
	}
}

func TestAIRolePublish(t *testing.T) {
	s, st := newServer(t)
	aiWebSigner(t, st)
	doc := aiWebDraft("client")
	draft := "  " + aiRoleDraftText(doc) + "\n"
	review, form := aiWebPublishForm(t, s, draft)
	aiWebContains(t, review, messages["ai_role.review.first"].en, `action="/ai-policy/roles"`,
		`href="/ai-policy#publish"`, mustText(t, navigationLocaleEnglish, "ai_policy.review.confirm", doc.Role))
	if form.Get("expected_revision") != "0" || !strings.HasPrefix(form.Get("idempotency_key"), "web-ai-role-") {
		t.Fatal("first review must carry revision zero and a publish key")
	}

	form.Set("confirm_role", "client ")
	refused := postForm(t, s, "/ai-policy/roles", form)
	aiWebContains(t, aiWebPage(t, refused, 400), messages["ai_policy.refusal.confirm"].en)
	if list, err := s.operator.AIRoles(); err != nil || len(list.Roles) != 0 {
		t.Fatalf("roles after mismatched confirmation: %d, error: %v", len(list.Roles), err)
	}
	form.Set("confirm_role", doc.Role)
	const path = "/ai-policy/roles/client"
	aiWebRedirect(t, postForm(t, s, "/ai-policy/roles", form), path, false)
	aiWebRedirect(t, postForm(t, s, "/ai-policy/roles", form), path, true)
	role := get(t, s, path)
	aiWebContains(t, role, mustText(t, navigationLocaleEnglish, "ai_role.shown.latest", 1),
		`href="?revision=1"`, `name="choice" value="role:client:1"`, aiRoleDraftText(doc))

	detail, err := s.operator.AIRole(doc.Role, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{review, role} {
		// Only inspect rendered evidence. The textarea and hidden draft repeat the input.
		document := sectionOf(t, body, `id="document"`, `id="files"`)
		aiWebContains(t, document, "Review patches", "Run tests", `class="mono">claude<`, `class="mono">codex<`,
			"Read project documentation", "Rewrite shared history", "Deploy to production",
			">docs<", "https://mcp.example.com/docs/*", ">lint<", "lint-server --project client",
			">shell<", "shell-exec", ">remote<", "https://example.com/remote", ">local<", "local-server --write",
			"<td>"+messages["ai_role.metrics.on"].en+"</td>", detail.Revisions[0].Digest)
		files := sectionOf(t, body, `id="files"`, "</table>")
		for _, key := range []string{"ai_role.file.claude_settings", "ai_role.file.codex_requirements", "ai_role.file.role_file",
			"ai_role.mode.owned_keys", "ai_role.mode.verify_only", "ai_role.mode.owned_file",
			"ai_role.enforced.claude_code", "ai_role.enforced.codex", "ai_role.enforced.none"} {
			aiWebContains(t, files, messages[key].en)
		}
		for _, target := range aipolicy.Targets() {
			for _, system := range []string{"linux", "darwin", "windows"} {
				aiWebContains(t, files, target.DisplayPath(system))
			}
		}
	}

	same := postForm(t, s, "/ai-policy/role-preview", url.Values{"draft": {draft}})
	unchanged := aiWebPage(t, same, 200)
	aiWebContains(t, unchanged, mustText(t, navigationLocaleEnglish, "ai_role.review.unchanged", 1),
		`href="/ai-policy/roles/client"`, messages["flows.back.ai_role"].en, `id="document"`, `id="files"`)
	aiWebExcludes(t, unchanged, `action="/ai-policy/roles"`, `name="confirm_role"`)
	changed, _ := aiWebPublishForm(t, s, aiRoleDraftText(aiWebRevision(doc.Role)))
	aiWebContains(t, changed, `href="/ai-policy/roles/client#publish"`,
		mustText(t, navigationLocaleEnglish, "ai_role.diff.added", "Review test coverage"),
		mustText(t, navigationLocaleEnglish, "ai_role.diff.removed", "Run tests"),
		mustText(t, navigationLocaleEnglish, "ai_role.diff.metrics", messages["ai_role.metrics.off"].en),
		mustText(t, navigationLocaleEnglish, "ai_role.diff.added", "lint lint-server --project frontend"),
		mustText(t, navigationLocaleEnglish, "ai_role.diff.removed", "lint lint-server --project client"))
	aiWebExcludes(t, sectionOf(t, changed, `id="changes"`, `id="document"`), `{"id"`)
	doc.Duties[0], doc.Duties[1] = doc.Duties[1], doc.Duties[0]
	reordered, _ := aiWebPublishForm(t, s, aiRoleDraftText(doc))
	aiWebContains(t, reordered, messages["ai_role.diff.order_only"].en)
}

func TestAIRoleRefusals(t *testing.T) {
	s, _ := newServer(t)
	invalid := aiWebDraft("client")
	invalid.Duties[1] = ""
	for _, tc := range []struct {
		draft  string
		status int
		detail string
	}{
		{"{", 400, messages["ai_role.refusal.document"].en},
		{aiRoleDraftText(invalid), 400, mustText(t, navigationLocaleEnglish, "ai_role.refusal.field", "duties[1]")},
		{strings.Repeat("a", (1<<20)+1), 413, messages["ai_role.refusal.too_large"].en},
	} {
		for path, headline := range map[string]string{
			"/ai-policy/role-preview": "flows.ai_role.preview_failed",
			"/ai-policy/roles":        "flows.ai_role.publish_failed",
		} {
			response := postForm(t, s, path, url.Values{"draft": {tc.draft}, "expected_revision": {"0"}})
			aiWebContains(t, aiWebPage(t, response, tc.status), messages[headline].en, tc.detail)
		}
	}
	// Send the complete reviewed form so only the revision is wrong.
	_, negative := aiWebPublishForm(t, s, aiRoleDraftText(aiWebDraft("client")))
	negative.Set("expected_revision", "-1")
	negative.Set("confirm_role", "client")
	aiWebContains(t, aiWebPage(t, postForm(t, s, "/ai-policy/roles", negative), 400), messages["action.refusal.incomplete"].en)
	publishAIWebFixture(t, s, aiWebDraft("client"))
	_, form := aiWebPublishForm(t, s, aiRoleDraftText(aiWebRevision("client")))
	form.Set("confirm_role", "client")
	other := aiWebDraft("client")
	other.Duties[0] = "Review releases"
	publishAIWebFixture(t, s, other)
	stale := postForm(t, s, "/ai-policy/roles", form)
	aiWebContains(t, aiWebPage(t, stale, 409), messages["action.refusal.preview_stale"].en,
		`href="/ai-policy/roles/client"`, messages["flows.back.ai_role"].en)
}

// A revision selects a specific document. The refusal returns to AI policy
// so neither the back link nor the language switch opens a different revision.
func checkAIRoleQueryRefusal(t *testing.T, rec *httptest.ResponseRecorder, query string) {
	t.Helper()
	body := aiWebPage(t, rec, http.StatusBadRequest)
	if !consoleRefusalMatches(rec, messages["ai_role.refusal.link"].en) || languageSwitchForm(t, body).Get("return_to") != "/ai-policy" {
		t.Errorf("expected a console refusal returning to AI policy for %s", query)
	}
	aiWebContains(t, body, "<h1>"+messages["ai_role.refusal.link"].en+"</h1>",
		`<p class="status-detail">`+messages["ai_role.refusal.revision"].en+"</p>",
		`<a href="/ai-policy">`+"\u2190 "+messages["flows.back.ai_policy"].en+"</a>")
	aiWebExcludes(t, body, query)
}

func TestAIRoleRevisions(t *testing.T) {
	s, st := newServer(t)
	aiWebSigner(t, st)
	first := aiWebDraft("client")
	first.Requirements.MCP.Allow = nil
	first.Requirements.MCP.Deny = nil
	publishAIWebFixture(t, s, first)
	assignAIWebFixture(t, s, "channel", "stable", "role:client:1")
	second := aiWebRevision("client")
	second.Requirements.MCP.Allow = &[]aipolicy.MCPEntry{}
	review, _ := aiWebPublishForm(t, s, aiRoleDraftText(second))
	aiWebContains(t, review, messages["ai_role.diff.allowlist_managed"].en, mustText(t, navigationLocaleEnglish, "ai_role.review.older", 1))
	publishAIWebFixture(t, s, second)
	const path = "/ai-policy/roles/client"
	older := get(t, s, path+"?revision=1")
	aiWebContains(t, older, mustText(t, navigationLocaleEnglish, "ai_role.shown.older", 1, 2),
		`name="choice" value="role:client:1"`, messages["ai_role.mcp.unmanaged"].en, messages["ai_role.list.empty"].en,
		`href="?revision=2"`, `href="/ai-policy/roles/client?revision=1"`)
	aiWebContains(t, get(t, s, path), messages["ai_role.mcp.none_allowed"].en, `name="choice" value="role:client:2"`)
	assignAIWebFixture(t, s, "channel", "canary", "role:client:2")
	board := get(t, s, "/ai-policy")
	aiWebContains(t, board, mustText(t, navigationLocaleEnglish, "ai_policy.roles.older", 1), `value="role:client:2"`)
	aiWebExcludes(t, board, `value="role:client:1"`)
	// Moving a device to a newer revision of the same role changes its role.
	aiWebDevice(t, st, "stable-host", "stable", "managed")
	upgrade, _ := aiWebAssignmentForm(t, s, "channel", "stable", "role:client:2")
	aiWebContains(t, upgrade, mustText(t, navigationLocaleEnglish, "ai_assignment.review.changes", 1))
	for _, query := range []string{"revision=0", "revision=x", "revision=01", "revision=-1", "revision=%2B1",
		"revision=1&extra=x", "revision=1&revision=2", "revision=1&", "revision=", "extra=x"} {
		bad := getWithLanguage(t, s, path+"?"+query, nil, "en")
		checkAIRoleQueryRefusal(t, bad, query)
	}
	for _, missing := range []string{"/ai-policy/roles/missing", path + "?revision=3"} {
		bad := getWithLanguage(t, s, missing, nil, "en")
		aiWebContains(t, aiWebPage(t, bad, 404), messages["ai_role.refusal.not_found"].en)
	}
}

func TestAIAssignment(t *testing.T) {
	s, st := newServer(t)
	aiWebSigner(t, st)
	publishAIWebFixture(t, s, aiWebDraft("client"))
	const choice = "role:client:1"
	const link = `href="/ai-policy/roles/client?revision=1">client</a> revision 1`
	id := aiWebDevice(t, st, "build-host", "stable", "managed")
	review, form := aiWebAssignmentForm(t, s, "machine", " build-host ", choice)
	if form.Get("scope_id") != id || form.Get("expected_assignment_revision") != "0" ||
		!strings.HasPrefix(form.Get("idempotency_key"), "web-ai-assign-") {
		t.Fatal("review must target the resolved ID and carry revision zero and an assignment key")
	}
	aiWebContains(t, review, mustText(t, navigationLocaleEnglish, "ai_assignment.review.heading", "build-host"),
		mustText(t, navigationLocaleEnglish, "ai_policy.review.confirm", id), `action="/ai-policy/assignments"`)
	devices := sectionOf(t, review, `id="devices"`, "</table>")
	aiWebContains(t, devices, "build-host", id, messages["ai_assignment.review.before"].en, messages["ai_assignment.review.after"].en,
		messages["ai_policy.no_role"].en, messages["ai_policy.source.none"].en, link, messages["ai_policy.source.machine"].en,
		messages["ai_assignment.eligibility.managed"].en)

	form.Set("confirm_scope_id", "build-host")
	wrong := postForm(t, s, "/ai-policy/assignments", form)
	aiWebContains(t, aiWebPage(t, wrong, 400), messages["ai_policy.refusal.confirm"].en)
	if list, err := s.operator.AIRoles(); err != nil || len(list.Assignments) != 0 {
		t.Fatalf("assignments after mismatched confirmation: %d, error: %v", len(list.Assignments), err)
	}
	form.Set("confirm_scope_id", id)
	aiWebRedirect(t, postForm(t, s, "/ai-policy/assignments", form), "/ai-policy#devices", false)
	aiWebRedirect(t, postForm(t, s, "/ai-policy/assignments", form), "/ai-policy#devices", true)
	board := get(t, s, "/ai-policy")
	aiWebContains(t, tableRowFor(t, board, id+"#ai-policy"), "build-host", link, messages["ai_policy.source.machine"].en)
	aiWebContains(t, tableRowFor(t, board, id), "build-host", link)

	canary := aiWebDevice(t, st, "canary-host", "canary", "managed")
	monitor := aiWebDevice(t, st, "monitor-host", "canary", "monitor_only")
	channel, apply := aiWebAssignmentForm(t, s, "channel", "canary", choice)
	aiWebContains(t, channel, mustText(t, navigationLocaleEnglish, "ai_assignment.review.changes", 2))
	for _, tc := range []struct{ name, id, eligibility string }{
		{"canary-host", canary, "managed"}, {"monitor-host", monitor, "monitor_only"},
	} {
		row := sectionOf(t, channel, tc.name+`<span class="sub mono">`, "</tr>")
		aiWebContains(t, row, tc.id, link, messages["ai_assignment.eligibility."+tc.eligibility].en)
	}
	apply.Set("confirm_scope_id", "canary")
	aiWebRedirect(t, postForm(t, s, "/ai-policy/assignments", apply), "/ai-policy#devices", false)
	source := mustText(t, navigationLocaleEnglish, "ai_policy.source.channel", "canary")
	board = get(t, s, "/ai-policy")
	aiWebContains(t, tableRowFor(t, board, canary+"#ai-policy"), source, link)
	aiWebContains(t, tableRowFor(t, board, monitor+"#ai-policy"), source, messages["ai_policy.delivered.monitor_only"].en)

	assignAIWebFixture(t, s, "machine", canary, "none")
	row := tableRowFor(t, get(t, s, "/ai-policy"), canary+"#ai-policy")
	aiWebContains(t, row, messages["ai_policy.no_role"].en, messages["ai_policy.source.machine"].en)
	aiWebExcludes(t, row, link)
	assignAIWebFixture(t, s, "machine", canary, "inherit")
	aiWebContains(t, tableRowFor(t, get(t, s, "/ai-policy"), canary+"#ai-policy"), source, link)
}

func TestAIAssignmentRefusals(t *testing.T) {
	s, st := newServer(t)
	aiWebSigner(t, st)
	for _, tc := range []struct {
		target, choice string
		status         int
		detail         string
	}{
		{"canary", "inherit", 400, "ai_policy.refusal.channel_inherit"},
		{"unknown", "none", 404, "ai_policy.refusal.scope_not_found"},
		{"canary", "role:missing:1", 404, "ai_policy.refusal.role_not_found"},
		{"  ", "none", 400, "action.refusal.incomplete"},
		{"canary", "role:client:01", 400, "action.refusal.incomplete"},
		{"canary", "role:client:+1", 400, "action.refusal.incomplete"},
		{"canary", "role:client:0", 400, "action.refusal.incomplete"},
		{"canary", "role::1", 400, "action.refusal.incomplete"},
		{"canary", "other:client:1", 400, "action.refusal.incomplete"},
	} {
		w := postForm(t, s, "/ai-policy/assignment-preview", aiWebTarget("channel", tc.target, tc.choice))
		aiWebContains(t, aiWebPage(t, w, tc.status), messages[tc.detail].en)
	}
	group := postForm(t, s, "/ai-policy/assignment-preview", aiWebTarget("group", "canary", "none"))
	aiWebContains(t, aiWebPage(t, group, 400), messages["action.refusal.incomplete"].en)
	empty, form := aiWebAssignmentForm(t, s, "channel", "stable", "none")
	aiWebContains(t, empty, messages["ai_assignment.review.no_devices"].en)
	form.Set("confirm_scope_id", "stable")
	form.Set("expected_assignment_revision", "-1")
	w := postForm(t, s, "/ai-policy/assignments", form)
	aiWebContains(t, aiWebPage(t, w, 400), messages["action.refusal.incomplete"].en)
}

func TestAIDeliveredView(t *testing.T) {
	type example struct{ state, code, tone, label, detail string }
	cases := []example{
		{"delivered", "", "green", "delivered", ""},
		{"pending", "", "grey", "pending", "ai_policy.delivered.pending.detail"},
		{"rejected", "unknown", "red", "rejected", ""},
		{"agent_update_required", "", "amber", "agent_update_required", "ai_policy.delivered.agent_update_required.detail"},
		{"monitor_only", "", "grey", "monitor_only", "ai_policy.delivered.monitor_only.detail"},
		{"none", "", "grey", "none", ""},
		{"other", "", "grey", "unknown", ""},
	}
	for _, code := range model.AIPolicyRejectCodes {
		cases = append(cases, example{"rejected", code, "red", "rejected", "judge.ai_agent_rejected_" + code})
	}
	for _, tc := range cases {
		t.Run(tc.state+"/"+tc.code, func(t *testing.T) {
			cell := aiDeliveredView(store.AIReceipt{State: tc.state, Error: tc.code})
			label := "ai_policy.delivered." + tc.label
			if cell.Tone != tc.tone || cell.Label.ID != label || (cell.Detail == nil) != (tc.detail == "") {
				t.Fatalf("unexpected delivery cell: %+v", cell)
			}
			for key, value := range map[string]displayText{label: cell.Label, tc.detail: cell.Detail} {
				if key == "" {
					continue
				}
				msg := messages[key]
				if msg.en == "" || msg.zhHant == "" || msg.en == msg.zhHant ||
					mustTextOf(t, value, navigationLocaleEnglish) != msg.en ||
					mustTextOf(t, value, navigationLocaleTraditionalChinese) != msg.zhHant {
					t.Errorf("missing or incorrect translation for %s", key)
				}
			}
		})
	}
}

func TestAIPolicyCheckinDelivery(t *testing.T) {
	s, st := newServer(t)
	aiWebSigner(t, st)
	publishAIWebFixture(t, s, aiWebDraft("client"))
	now := time.Now().UTC().Add(-time.Minute)
	id := enroll(t, st, "delivery-host", now.Add(-time.Hour))
	assignAIWebFixture(t, s, "machine", id, "role:client:1")
	check := func(state, tone, detail string, issued bool) {
		t.Helper()
		board := get(t, s, "/ai-policy")
		device := sectionOf(t, get(t, s, "/machines/"+id), `id="ai-policy"`, "</table>")
		label := messages["ai_policy.delivered."+state].en
		badge := `<span class="st ` + tone + `"><span class="dot ` + tone + `" aria-hidden="true"></span>` + label + `</span>`
		if detail != "" {
			badge += `<span class="sub">` + messages[detail].en + "</span>"
		}
		aiWebContains(t, tableRowFor(t, board, id+"#ai-policy"), badge)
		aiWebContains(t, device, badge)
		card := sectionOf(t, board, `<div class="metric-label">`+label+"</div>", `<div class="metric-note`)
		aiWebContains(t, card, `class="metric-value">1</div>`)
		if issued {
			aiWebContains(t, device, messages["machine.ai_policy.issued"].en, messages["machine.ai_policy.expires"].en,
				messages["machine.ai_policy.execution.managed"].en)
		} else {
			aiWebExcludes(t, device, messages["machine.ai_policy.issued"].en, messages["machine.ai_policy.expires"].en)
		}
	}
	aiWebCheckin(t, st, id, now, false, nil)
	check("agent_update_required", "amber", "ai_policy.delivered.agent_update_required.detail", false)
	issue := aiWebCheckin(t, st, id, now.Add(time.Second), true, nil)
	if issue == nil || issue.Digest == "" {
		t.Fatal("capable device received no issue")
	}
	check("pending", "grey", "ai_policy.delivered.pending.detail", true)
	aiWebCheckin(t, st, id, now.Add(2*time.Second), true, &model.AIPolicyReport{State: model.AIPolicyStateActive, Digest: issue.Digest})
	check("delivered", "green", "", true)
	aiWebCheckin(t, st, id, now.Add(3*time.Second), true, &model.AIPolicyReport{
		State: model.AIPolicyStateRejected, RejectedDigest: issue.Digest, Error: "key_mismatch",
	})
	check("rejected", "red", "judge.ai_agent_rejected_key_mismatch", true)
}

func TestAIPolicyDeviceSection(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "device-policy")
	path := "/machines/" + id
	const section = `<h2 id="ai-policy" class="section-anchor" tabindex="-1">`
	const action = `action="/ai-policy/assignment-preview"`
	unsigned := get(t, s, path)
	aiWebContains(t, unsigned, section)
	aiWebExcludes(t, unsigned, action)
	aiWebSigner(t, st)
	publishAIWebFixture(t, s, aiWebDraft("client"))
	viewer := renderWithCapabilities(t, s, path, viewerNames(t))
	aiWebContains(t, viewer, section, messages["ai_policy.delivered.none"].en)
	aiWebExcludes(t, viewer, action)
	admin := get(t, s, path)
	aiWebContains(t, admin, section, action, `name="scope" value="machine"`, `name="target" value="`+id+`"`)
	choices := sectionOf(t, admin, action, "</form>")
	aiWebContains(t, choices, `value="role:client:1"`, `value="inherit"`, `value="none"`)
	if err := st.RetireMachine(id, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	aiWebExcludes(t, get(t, s, path), section, action)
}

func TestAIMCPTarget(t *testing.T) {
	for _, tc := range []struct {
		entry aipolicy.MCPEntry
		want  string
	}{
		{aipolicy.MCPEntry{ID: "a", URL: "https://example.com/*"}, "https://example.com/*"},
		{aipolicy.MCPEntry{ID: "a", Name: "fs"}, "fs"},
		{aipolicy.MCPEntry{ID: "a", Command: []string{"lint-server", "--project", "client"}}, "lint-server --project client"},
		{aipolicy.MCPEntry{ID: "a", Command: []string{"run", "--project client"}}, `run "--project client"`},
		{aipolicy.MCPEntry{ID: "a", Command: []string{"run", "", `a"b`, `c\d`, "e'f", "g\th"}}, `run "" "a\"b" "c\\d" "e'f" "g\th"`},
	} {
		if got := aiMCPTarget(tc.entry); got != tc.want {
			t.Errorf("aiMCPTarget(%+v) = %q, want %q", tc.entry, got, tc.want)
		}
	}
	diff := aiMCPDiff(aipolicy.ListDiff{Added: []string{`{"id":"x","command":["a b"]}`}, Removed: []string{`{"id":"y","url":"https://example.com/"}`}})
	if len(diff.Added) != 1 || diff.Added[0] != `x "a b"` || len(diff.Removed) != 1 || diff.Removed[0] != "y https://example.com/" {
		t.Fatalf("aiMCPDiff = %+v", diff)
	}
}
