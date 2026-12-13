package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"regexp"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/web"
)

var (
	styleElementText  = regexp.MustCompile(`(?is)<style\b[^>]*>(.*?)</style>`)
	styleAttributeTag = regexp.MustCompile(`(?i)<[a-z][^<]*?\sstyle\s*=`)
)

// styleSources returns the source list of the policy's style-src directive.
func styleSources(t *testing.T, csp string) []string {
	t.Helper()
	for _, directive := range strings.Split(csp, ";") {
		fields := strings.Fields(directive)
		if len(fields) > 0 && fields[0] == "style-src" {
			return fields[1:]
		}
	}
	t.Fatalf("no style-src in %q", csp)
	return nil
}

// assertConsoleStylePolicy checks that a console page would be styled under
// the policy the Hub sent: style-src lists the hash of every <style> element
// on the page and nothing else, and the page has no style attribute.
func assertConsoleStylePolicy(t *testing.T, name, csp, body string) {
	t.Helper()
	sources := styleSources(t, csp)
	if want := []string{"'" + web.InterfaceStyleHash() + "'"}; strings.Join(sources, " ") != strings.Join(want, " ") {
		t.Errorf("%s: style-src %q, want only the console stylesheet %q", name, sources, want)
	}
	styles := styleElementText.FindAllStringSubmatch(body, -1)
	if len(styles) == 0 {
		t.Errorf("%s: page has no stylesheet", name)
	}
	for _, style := range styles {
		sum := sha256.Sum256([]byte(style[1]))
		if got := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"; got != sources[0] {
			t.Errorf("%s: <style> hash %s is not allowed by style-src %q", name, got, sources)
		}
	}
	if hit := styleAttributeTag.FindString(body); hit != "" {
		t.Errorf("%s: style attribute %q is blocked by the policy", name, hit)
	}
}

// The account security page builds its warning in Go; it is styled by the
// console stylesheet like every other account page.
func TestAccountSecurityWarningNeedsNoInlineStyle(t *testing.T) {
	var body bytes.Buffer
	if err := securityForm.Execute(&body, map[string]any{"Warning": mfaDisabledWarning}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body.String(), `<p class="mfa-warning" role="alert">WARNING: `) {
		t.Fatalf("warning markup: %s", body.String())
	}
	assertConsoleStylePolicy(t, "account security", lockedOperatorContentSecurityPolicy, body.String())
}
