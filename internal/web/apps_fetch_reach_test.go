package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/artifact"
)

func TestArtifactFetchWebPreviewNamesUnreachableSourceAndMissingVersion(t *testing.T) {
	s, _ := newServer(t)
	form := url.Values{"name": {"claude-code"}, "version": {"2.0.0"}, "reason": {"default AI CLIs"}}
	for _, tc := range []struct {
		err    error
		status int
		en, zh string
	}{
		{fmt.Errorf("%w: read Claude Code manifest: lookup downloads.claude.ai: no such host", artifact.ErrRegistryUnreachable),
			http.StatusBadGateway,
			"The Hub could not reach the package source. Check the Hub&#39;s outbound HTTPS and its HTTPS_PROXY setting, then preview again.",
			"Hub 連不到套件來源。請確認 Hub 的對外 HTTPS 連線與 HTTPS_PROXY 設定，再重新預覽。"},
		{fmt.Errorf("%w: Claude Code manifest returned HTTP 404", artifact.ErrVersionNotFound),
			http.StatusNotFound,
			"The package source has no such version. Check the exact version, then preview again.",
			"套件來源沒有這個版本。請確認完整版本，再重新預覽。"},
	} {
		s.artifactOperator = &fakeArtifactWebOperator{previewErr: tc.err}
		for tag, sentence := range map[string]string{"en": tc.en, "zh-Hant": tc.zh} {
			response := postFormInLanguage(t, s, "/apps/artifact-fetches/preview", form, tag)
			body := response.Body.String()
			if response.Code != tc.status || !strings.Contains(body, sentence) || strings.Contains(body, "intake policy") ||
				strings.Contains(body, "claude.ai:") {
				t.Fatalf("%s %v: status=%d body=%s", tag, tc.err, response.Code, body)
			}
			assertOneLanguage(t, "fetch preview refusal", body, tag)
		}
	}
}

func TestArtifactFetchPageListsWhereVersionsAre(t *testing.T) {
	s, _ := newServer(t)
	for tag, want := range map[string][]string{
		"en":      {"Where to find versions", "Only the version upstream publishes now."},
		"zh-Hant": {"到哪裡查版本", "只能取得上游目前發佈的版本。"},
	} {
		body := getInLanguage(t, s, "/apps?view=fetch", tag)
		for _, text := range append(want, `href="https://nodejs.org/dist/"`,
			`href="https://github.com/tony1223/better-agent-terminal/releases"`) {
			if !strings.Contains(body, text) {
				t.Errorf("%s fetch page lacks %q", tag, text)
			}
		}
		assertOneLanguage(t, "fetch page", body, tag)
	}
}
