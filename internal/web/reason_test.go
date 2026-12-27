package web

import (
	"os/exec"
	"strings"
	"testing"
)

// The shared script carries validity messages in both languages even on English pages.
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
		"input[data-byte-limit]", "new TextEncoder().encode(value).length",
		"Shorten the device name to %d bytes.", "請將裝置名稱縮短到 %d 位元組以內。",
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
	// Exercise prefilled names and edits with the actual script and UTF-8 encoder.
	t.Run("device names", func(t *testing.T) {
		node, err := exec.LookPath("node")
		if err != nil {
			t.Skip("Node.js is required to execute the browser script")
		}
		const harness = `
const assert = require('node:assert/strict');
const location = {pathname: '/machines/join'};
for (const [lang, unit, warning] of [
  ['en', 'bytes', 'Shorten the device name to 256 bytes.'],
  ['zh-Hant', '位元組', '請將裝置名稱縮短到 256 位元組以內。']
]) {
  const input = {
    value: '機'.repeat(100),
    getAttribute: key => key === 'data-byte-limit' ? '256' : null,
    after(counter) { this.counter = counter; },
    setCustomValidity(text) { this.warning = text; },
    addEventListener(event, fn) { this[event] = fn; }
  };
  const document = {
    documentElement: {lang},
    querySelector: () => null,
    querySelectorAll: selector => selector === 'input[data-byte-limit]' ? [input] : [],
    createElement: () => ({setAttribute(key, value) { this[key] = value; }})
  };
` + ReasonScript + `
  assert.equal(input.counter['aria-live'], 'polite');
  assert.equal(input.counter.textContent, '300/256 ' + unit);
  assert.equal(input.warning, warning);
  input.value = '機'.repeat(85) + 'a';
  input.input();
  assert.equal(input.counter.textContent, '256/256 ' + unit);
  assert.equal(input.warning, '');
  input.value += 'a';
  input.input();
  assert.equal(input.warning, warning);
  input.value = '機';
  input.input();
  assert.equal(input.counter.textContent, '3/256 ' + unit);
  assert.equal(input.warning, '');
}
`
		cmd := exec.CommandContext(t.Context(), node)
		cmd.Stdin = strings.NewReader(harness)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("device name counter: %v: %s", err, output)
		}
	})
}
