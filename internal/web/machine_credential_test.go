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
	if hasHan(stripTags(english)) {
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
		!strings.Contains(panel, "Update the Agent on this machine.") ||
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
	if !strings.Contains(english, `<span class="st red">Credential revoked</span> The Agent on this machine is refused.`) {
		t.Fatalf("machine page does not show the revoked state:\n%s", agentCredentialPanel(english))
	}
	panel := agentCredentialPanel(english)
	if strings.Contains(panel, "<form") || !strings.Contains(panel, "Revoked ") ||
		!strings.Contains(panel, "Rotate Agent credential") ||
		!strings.Contains(panel, "Enroll the machine with a new enrollment ticket.") {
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
