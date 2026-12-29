package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func agentCredentialPanel(body string) string {
	start := strings.Index(body, `id="action-credential"`)
	if start < 0 {
		return ""
	}
	return body[start:]
}

func TestTheMachinePageShowsTheAgentCredentialInBothLanguages(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "credential-page")
	english := agentCredentialPanel(getInLanguage(t, s, "/machines/"+id, "en"))
	for _, want := range []string{
		"Agent credential", `<span class="st green">Active</span>`, "Issued ", "Never rotated",
		`action="/machines/` + id + `/credential-rotation-preview"`,
		`action="/machines/` + id + `/credential-revocation-preview"`,
	} {
		if !strings.Contains(english, want) {
			t.Fatalf("English panel lacks %q:\n%s", want, english)
		}
	}
	if hasHan(stripTags(withoutReasonScript(english))) {
		t.Fatalf("English panel has Chinese text:\n%s", english)
	}
	chinese := agentCredentialPanel(getInLanguage(t, s, "/machines/"+id, "zh-Hant"))
	for _, want := range []string{"Agent 憑證", "使用中", "從未輪替", "預覽輪替", "預覽撤銷"} {
		if !strings.Contains(chinese, want) {
			t.Fatalf("zh-Hant panel lacks %q:\n%s", want, chinese)
		}
	}
}

func TestRotatingFromTheConsoleAsksTheAgentAndShowsTheWait(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "credential-rotate")
	preview := postFormInLanguage(t, s, "/machines/"+id+"/credential-rotation-preview",
		url.Values{"reason": {"quarterly rotation"}}, "en")
	body := preview.Body.String()
	if preview.Code != http.StatusOK || preview.Header().Get("Cache-Control") != "no-store" ||
		!strings.Contains(body, "Rotate the Agent credential of credential-rotate") ||
		!strings.Contains(body, "stops working 10 minutes after") ||
		!strings.Contains(body, "cannot rotate its credential") ||
		strings.Contains(body, `name="confirm_display_name"`) {
		t.Fatalf("preview=%d body=%s", preview.Code, body)
	}
	form := url.Values{
		"preview_digest":  {hiddenFormValue(t, body, "preview_digest")},
		"reason":          {"quarterly rotation"},
		"idempotency_key": {hiddenFormValue(t, body, "idempotency_key")},
	}
	apply := postForm(t, s, "/machines/"+id+"/credential-rotations", form)
	if apply.Code != http.StatusSeeOther ||
		apply.Header().Get("Location") != "/machines/"+id+"?section=actions#action-credential" {
		t.Fatalf("apply=%d headers=%v body=%s", apply.Code, apply.Header(), apply.Body.String())
	}
	status, err := st.AgentCredentialStatus(id)
	if err != nil || status.State != store.AgentCredentialRotationWaitingAgent {
		t.Fatalf("status=%+v err=%v", status, err)
	}
	panel := agentCredentialPanel(getInLanguage(t, s, "/machines/"+id, "en"))
	if !strings.Contains(panel, "Rotation waiting for an Agent update") ||
		!strings.Contains(panel, "Update the Agent on this device.") ||
		strings.Contains(panel, `/credential-rotation-preview"`) {
		t.Fatalf("panel after rotation:\n%s", panel)
	}
	again := postFormInLanguage(t, s, "/machines/"+id+"/credential-rotation-preview",
		url.Values{"reason": {"again"}}, "zh-Hant")
	if again.Code != http.StatusConflict || !strings.Contains(again.Body.String(), "已有等待中的輪替") {
		t.Fatalf("second preview=%d body=%s", again.Code, again.Body.String())
	}
	entries, err := st.Audit(id, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 || entries[0].Action != store.AuditAgentCredentialRotate || !entries[0].OK ||
		entries[0].SourceKind != "web" {
		t.Fatalf("audit=%+v", entries)
	}
}

func TestRevokingFromTheConsoleNeedsTheNameAndShowsTheTypedState(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "credential-revoke")
	preview := postFormInLanguage(t, s, "/machines/"+id+"/credential-revocation-preview",
		url.Values{"reason": {"lost laptop"}}, "en")
	body := preview.Body.String()
	if preview.Code != http.StatusOK || !strings.Contains(body, `name="confirm_display_name"`) ||
		!strings.Contains(body, "The Agent is refused from now on") {
		t.Fatalf("preview=%d body=%s", preview.Code, body)
	}
	form := url.Values{
		"preview_digest":       {hiddenFormValue(t, body, "preview_digest")},
		"reason":               {"lost laptop"},
		"idempotency_key":      {hiddenFormValue(t, body, "idempotency_key")},
		"confirm_display_name": {"wrong-name"},
	}
	wrong := postFormInLanguage(t, s, "/machines/"+id+"/credential-revocations", form, "en")
	if wrong.Code != http.StatusPreconditionRequired {
		t.Fatalf("wrong name=%d body=%s", wrong.Code, wrong.Body.String())
	}
	if status, _ := st.AgentCredentialStatus(id); status.State != store.AgentCredentialActive {
		t.Fatalf("a wrong name revoked the credential: %+v", status)
	}
	form.Set("confirm_display_name", "credential-revoke")
	form.Set("idempotency_key", form.Get("idempotency_key")+"-2")
	apply := postForm(t, s, "/machines/"+id+"/credential-revocations", form)
	if apply.Code != http.StatusSeeOther {
		t.Fatalf("apply=%d body=%s", apply.Code, apply.Body.String())
	}
	english := getInLanguage(t, s, "/machines/"+id, "en")
	if !strings.Contains(english, `<span class="st red">Credential revoked</span> The Agent on this device is refused.`) {
		t.Fatalf("machine page does not show the revoked state:\n%s", agentCredentialPanel(english))
	}
	panel := agentCredentialPanel(english)
	if strings.Contains(panel, "<form") || !strings.Contains(panel, "Revoked ") ||
		!strings.Contains(panel, "Rotate Agent credential") ||
		!strings.Contains(panel, "Enroll the device with a new enrollment ticket.") {
		t.Fatalf("panel after revocation:\n%s", panel)
	}
	if chinese := getInLanguage(t, s, "/machines/"+id, "zh-Hant"); !strings.Contains(chinese, "憑證已撤銷") {
		t.Fatalf("zh-Hant page does not show the revoked state")
	}
}

func TestCredentialWritesRefuseGet(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "credential-get")
	for _, suffix := range []string{
		"/credential-rotation-preview", "/credential-rotations",
		"/credential-revocation-preview", "/credential-revocations",
	} {
		if rec := doGet(t, s, "/machines/"+id+suffix); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET %s = %d", suffix, rec.Code)
		}
	}
}

// revokeAgentCredential revokes one machine's credential through the store.
func revokeAgentCredential(t *testing.T, st *store.Store, id string) {
	t.Helper()
	preview, err := st.PreviewAgentCredentialRevocation(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyAgentCredentialRevocation(store.OperatorAgentCredentialRequest{
		MachineID: id, ConfirmDisplayName: preview.Credential.DisplayName, PreviewDigest: preview.PreviewDigest,
		Reason: "lost device", IdempotencyKey: "revoke-" + id, RequestDigest: "sha256:revoke-" + id,
	}); err != nil {
		t.Fatal(err)
	}
}

// tableRowFor is the <tr> that links to one machine.
func tableRowFor(t *testing.T, body, id string) string {
	t.Helper()
	link := strings.Index(body, `href="/machines/`+id+`"`)
	if link < 0 {
		t.Fatalf("no row links to %s", id)
	}
	start := strings.LastIndex(body[:link], "<tr")
	end := strings.Index(body[link:], "</tr>")
	if start < 0 || end < 0 {
		t.Fatalf("the link to %s is not in a table row", id)
	}
	return body[start : link+end]
}

func TestEveryDeviceListRowShowsARevokedCredential(t *testing.T) {
	s, st := newServer(t)
	revoked := onlineMachine(t, st, "list-revoked")
	active := onlineMachine(t, st, "list-active")
	revokeAgentCredential(t, st, revoked)
	for _, path := range []string{"/machines", "/", "/machines/diagnostics"} {
		for lang, want := range map[string]string{"en": "Credential revoked", "zh-Hant": "憑證已撤銷"} {
			body := getInLanguage(t, s, path, lang)
			if row := tableRowFor(t, body, revoked); !strings.Contains(row, want) {
				t.Errorf("%s (%s): the revoked device's row lacks %q:\n%s", path, lang, want, row)
			}
			if row := tableRowFor(t, body, active); strings.Contains(row, want) {
				t.Errorf("%s (%s): a device with a working credential shows %q:\n%s", path, lang, want, row)
			}
		}
	}
}

// The monitor-only credential panel offers revocation and explains why
// rotation is blocked.
func TestMonitorOnlyCredentialPanelOffersRevokeButNotRotate(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "credential-monitor")
	if _, err := st.DB().Exec(`UPDATE machine_registry SET execution_policy='monitor_only' WHERE machine_id=?`, id); err != nil {
		t.Fatal(err)
	}
	for lang, want := range map[string][]string{
		"en":      {"Agent credential", "Active", "Never rotated", "This device is monitor only.", "Change its machine profile to Managed."},
		"zh-Hant": {"Agent 憑證", "使用中", "從未輪替", "這台是只監控。", "把管理模式改成可管理。"},
	} {
		panel := agentCredentialPanel(getInLanguage(t, s, "/machines/"+id, lang))
		for _, text := range want {
			if !strings.Contains(panel, text) {
				t.Errorf("%s panel lacks %q:\n%s", lang, text, panel)
			}
		}
		if strings.Contains(panel, "/credential-rotation-preview") {
			t.Errorf("%s monitor-only panel offers rotation:\n%s", lang, panel)
		}
		if !strings.Contains(panel, "/credential-revocation-preview") {
			t.Errorf("%s monitor-only panel does not offer revocation:\n%s", lang, panel)
		}
	}
	viewer := agentCredentialPanel(diskWebRequest(t, s, "GET", "/machines/"+id, nil, diskWebPrincipal(false, false, ""), false).Body.String())
	if !strings.Contains(viewer, "Active") || strings.Contains(viewer, "monitor only") || strings.Contains(viewer, "<form") {
		t.Fatalf("a viewer is told about actions they cannot run:\n%s", viewer)
	}
	// Once revoked, neither action comes back.
	revokeAgentCredential(t, st, id)
	revoked := agentCredentialPanel(getInLanguage(t, s, "/machines/"+id, "en"))
	if !strings.Contains(revoked, "Credential revoked") || strings.Contains(revoked, "<form") {
		t.Fatalf("revoked monitor-only panel:\n%s", revoked)
	}
}

func TestCredentialActionLinksAndScrolling(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "sample-host-1")
	base := "/machines/" + id
	const target = "?section=actions#action-credential"
	for _, path := range []string{"/credential-rotation-preview", "/credential-revocation-preview"} {
		review := postFormInLanguage(t, s, base+path, url.Values{"reason": {"review credential"}}, "en")
		if review.Code != http.StatusOK || !strings.Contains(review.Body.String(), `href="`+base+target+`">Cancel</a>`) {
			t.Errorf("cancel from %s must return to the credential action", path)
		}
	}
	refusal := postFormInLanguage(t, s, base+"/credential-rotation-preview", url.Values{}, "en")
	if refusal.Code != http.StatusBadRequest || !strings.Contains(refusal.Body.String(), `href="`+base+target+`"`) {
		t.Error("refusal must return to the credential action")
	}
	revokeAgentCredential(t, st, id)
	body := get(t, s, base)
	if !strings.Contains(body, `href="`+target+`"`) {
		t.Error("revoked credential banner must select Actions")
	}
	if strings.Contains(body, "scroll-behavior:smooth") || strings.Contains(body, "html{scroll-behavior:auto}") {
		t.Error("device anchor scrolling should use the browser default")
	}
}
