package web

import (
	"html/template"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/helperdist"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestAIHelperInstallPage(t *testing.T) {
	now := time.Date(2026, 12, 10, 13, 14, 15, 0, time.UTC)
	st, err := store.OpenWithClock(filepath.Join(t.TempDir(), "hub.db"), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s, err := New(st, "")
	if err != nil {
		t.Fatal(err)
	}
	s.SetArtifactsDir(t.TempDir())
	s.SetHubBase("https://hub.example")
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		if err := os.WriteFile(filepath.Join(dir, "clawctl-policy-helper-linux-"+arch), linuxAgentBinary(arch), 0644); err != nil {
			t.Fatal(err)
		}
	}
	links, err := helperdist.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.SetPolicyHelpers(links)
	aiWebSigner(t, st)
	publishAIWebFixture(t, s, aiWebDraft("client"))
	id := enroll(t, st, "helper-host", now)
	path := "/machines/" + id
	admin, err := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	if err != nil {
		t.Fatal(err)
	}
	observe := func(a model.AIPolicyApply) {
		t.Helper()
		now = now.Add(time.Minute)
		if !a.Valid() {
			t.Fatal("invalid test observation")
		}
		b := batch(now)
		b.AIPolicyApply = &a
		if err := st.RecordObservation(id, b, now); err != nil {
			t.Fatal(err)
		}
	}
	absent := func(grants operatorauth.CapabilityNames) {
		t.Helper()
		aiWebExcludes(t, renderWithCapabilities(t, s, path, grants), "Install the policy helper", "/v1/ai-policy/helper/", "Run as root:")
	}
	present := func() {
		t.Helper()
		page := renderWithCapabilities(t, s, path, admin)
		d, err := s.operator.AIHelperInstall(id, s.hubBase, links, now)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(page, "<pre><code>"+template.HTMLEscapeString(d.Command)+"</code></pre>") || strings.Contains(page, d.URL) {
			t.Error("missing or unescaped command")
		}
		aiWebContains(t, page, "Install the policy helper", "Run as root:", "The download link expires at "+d.ExpiresAt+".")
		absent(viewerNames(t))
		absent(operatorauth.CapabilityNames{View: admin.View, Operate: admin.Operate})
	}
	observe(model.AIPolicyApply{Helper: model.AIHelperNotInstalled})
	absent(admin)
	assignAIWebFixture(t, s, "machine", id, "role:client:1")
	present()
	s.SetHubBase("")
	absent(admin)
	s.SetHubBase("https://hub.example")
	s.SetPolicyHelpers(nil)
	absent(admin)
	s.SetPolicyHelpers(links)
	observe(model.AIPolicyApply{Helper: model.AIHelperConfigUnusable, StatusState: "invalid"})
	present()
	for _, code := range []string{"machine_mismatch", "key_mismatch", "signature_invalid", ""} {
		status := &model.AIHelperStatus{Schema: "ai-policy-status/v2", HelperVersion: "1.2.3", State: "rejected", Error: code, Enabled: true, CheckedAt: now.Format(time.RFC3339)}
		if code == "" {
			status.State = "applied"
		}
		observe(model.AIPolicyApply{Helper: model.AIHelperInstalled, Status: status})
		if code == "machine_mismatch" || code == "key_mismatch" {
			present()
		} else {
			absent(admin)
		}
	}
}
