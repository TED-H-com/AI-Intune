package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/artifact/standardfixture"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestDefaultAICLIsPreviewAndPublishFromTheProfilesPage(t *testing.T) {
	s, st := newServer(t)
	dir := t.TempDir()
	for name, version := range map[string]string{
		"claude-code": "2.0.10", "codex": "0.155.1", "grok": "1.0.40", "antigravity": "1.2.14", "bat-server": "3.2.10",
	} {
		standardfixture.Write(t, dir, name, version)
	}
	s.SetArtifactsDir(dir)
	names, err := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	if err != nil {
		t.Fatal(err)
	}
	profilesPage := renderWithCapabilities(t, s, "/apps?view=profiles", names)
	if !strings.Contains(profilesPage, `action="/apps/profiles/default-preview"`) ||
		!strings.Contains(profilesPage, "Review Default AI CLIs") {
		t.Fatalf("profiles page has no Default AI CLIs action:\n%s", profilesPage)
	}

	preview := postFormInLanguage(t, s, "/apps/profiles/default-preview", url.Values{"reason": {"pin the default AI CLIs"}}, "zh-Hant")
	body := preview.Body.String()
	if preview.Code != http.StatusOK || !strings.Contains(body, "確認 Default AI CLIs") ||
		!strings.Contains(body, "發布 Default AI CLIs") {
		t.Fatalf("preview status=%d body=%s", preview.Code, body)
	}
	for _, want := range []string{
		"claude-code@2.0.10", "codex@0.155.1", "grok@1.0.40", "antigravity@1.2.14", "bat-server@3.2.10",
		"default-ai-clis-linux@1", "default-ai-clis-darwin@1", "default-ai-clis-windows@1", "macOS", "Windows",
		"輸入 default-ai-clis 確認",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("preview missing %q", want)
		}
	}
	form := url.Values{
		"preview_digest":      {hiddenFormValue(t, body, "preview_digest")},
		"reason":              {hiddenFormValue(t, body, "reason")},
		"idempotency_key":     {hiddenFormValue(t, body, "idempotency_key")},
		"confirm_profile_set": {"default-ai-clis-linux"},
	}
	if wrong := postForm(t, s, "/apps/profiles/default", form); wrong.Code != http.StatusPreconditionRequired {
		t.Fatalf("wrong confirmation status=%d body=%s", wrong.Code, wrong.Body.String())
	}
	if profiles, err := st.MachineProfiles(); err != nil || len(profiles) != 0 {
		t.Fatalf("wrong confirmation published profiles=%d err=%v", len(profiles), err)
	}

	form.Set("confirm_profile_set", operator.DefaultProfileSetID)
	published := postFormInLanguage(t, s, "/apps/profiles/default", form, "zh-Hant")
	result := published.Body.String()
	if published.Code != http.StatusOK || !strings.Contains(result, "Default AI CLIs 已發布") ||
		!strings.Contains(result, `href="/apps?view=assignments"`) {
		t.Fatalf("publish status=%d body=%s", published.Code, result)
	}
	for _, want := range []string{"default-ai-clis-linux@1", "default-ai-clis-darwin@1", "default-ai-clis-windows@1"} {
		if !strings.Contains(result, want) {
			t.Errorf("result missing %q", want)
		}
	}
	replay := postForm(t, s, "/apps/profiles/default", form)
	if replay.Code != http.StatusOK || replay.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("replay status=%d headers=%v", replay.Code, replay.Header())
	}
	darwin, err := st.MachineProfile("default-ai-clis-darwin", 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range darwin.Profile.Packages {
		if ref.PackageID == "bat-server" {
			t.Fatalf("macOS profile pins %s@%s", ref.PackageID, ref.Version)
		}
	}
	var sourceKind, reason string
	if err := st.DB().QueryRow(`SELECT COALESCE(source_kind,''),COALESCE(reason,'') FROM audit_log
	 WHERE action=? AND subject=? AND outcome='ok' ORDER BY audit_id LIMIT 1`,
		store.AuditMachineProfile, "default-ai-clis-linux@1").Scan(&sourceKind, &reason); err != nil {
		t.Fatal(err)
	}
	if sourceKind != operator.SourceKindWeb || reason != "pin the default AI CLIs" {
		t.Fatalf("audit source=%q reason=%q", sourceKind, reason)
	}
	listed := renderWithCapabilities(t, s, "/apps?view=profiles", names)
	if !strings.Contains(listed, "default-ai-clis-windows@1") {
		t.Fatalf("profiles page does not list the published profile")
	}
}

func TestDefaultAICLIsPreviewNamesMissingArtifactsWithoutAPublishForm(t *testing.T) {
	s, _ := newServer(t)
	dir := t.TempDir()
	standardfixture.ClaudeCode(t, dir, "2.0.10")
	s.SetArtifactsDir(dir)
	preview := postFormInLanguage(t, s, "/apps/profiles/default-preview", url.Values{"reason": {"pin the default AI CLIs"}}, "zh-Hant")
	body := preview.Body.String()
	if preview.Code != http.StatusOK || !strings.Contains(body, "Store 缺少 artifact") ||
		!strings.Contains(body, `href="/apps?view=fetch"`) {
		t.Fatalf("preview status=%d body=%s", preview.Code, body)
	}
	for _, missing := range []string{"codex", "grok", "antigravity", "bat-server"} {
		if !strings.Contains(body, `<li class="mono">`+missing+`</li>`) {
			t.Errorf("preview does not name missing %s", missing)
		}
	}
	if strings.Contains(body, `action="/apps/profiles/default"`) || strings.Contains(body, "default-ai-clis-linux") {
		t.Fatalf("preview with missing artifacts offers a publish form:\n%s", body)
	}
}
