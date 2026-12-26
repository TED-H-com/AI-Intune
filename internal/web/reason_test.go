package web

import (
	"strings"
	"testing"
)

// The shared script carries both validity messages even on English pages.
// Exclude only that exact script from checks for untranslated page text.
func withoutReasonScript(body string) string {
	return strings.Replace(body, "<script data-audit-reason>"+ReasonScript+"</script>", "", 1)
}

func TestReasonScriptLimitsAndDrafts(t *testing.T) {
	read := strings.Index(ReasonScript, "Number(input.getAttribute('maxlength') || 500)")
	remove := strings.Index(ReasonScript, "input.removeAttribute('maxlength')")
	if read < 0 || remove <= read || strings.Contains(ReasonScript, "500 characters") {
		t.Error("read the field limit before removing maxlength and omit the fixed counter suffix")
	}
	for _, want := range []string{
		"counter.textContent = n + '/' + max", "n > max", "document.documentElement.lang",
		"Shorten the reason to %d characters.", "請將理由縮短到 %d 個字元以內。",
		"'audit-reason:' + location.pathname + ':'", "key.startsWith(prefix)",
	} {
		if !strings.Contains(ReasonScript, want) {
			t.Errorf("reason script missing %q", want)
		}
	}
	saved := strings.Index(ReasonScript, "[data-reason-saved]")
	clear := strings.Index(ReasonScript, "sessionStorage.removeItem(key)")
	restore := strings.Index(ReasonScript, "sessionStorage.getItem(key)")
	if saved < 0 || clear <= saved || restore <= clear {
		t.Error("clear saved drafts before restoring any reason")
	}
}
