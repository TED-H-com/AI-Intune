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
		"var prefix = 'audit-reason:';", "if (key.startsWith(prefix)) sessionStorage.removeItem(key)",
		"var scope = input.getAttribute('data-reason-scope') || '';",
		"var key = prefix + ((input.form && input.form.getAttribute('action')) || '') + ':' + scope;",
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
		runReasonScript(t, harness)
	})
}

func TestReasonDraftIsolation(t *testing.T) {
	runReasonScript(t, `
const assert = require('node:assert/strict');
class Storage {
  getItem(key) { return this[key] ?? null; }
  setItem(key, value) { this[key] = value; }
  removeItem(key) { delete this[key]; }
}
const sessionStorage = new Storage();
sessionStorage.setItem('other', 'keep');
const location = {pathname: '/attention'};
function render(scope, action, value = '', saved = false, shadow = false) {
  // A control named "action" replaces form.action with the control itself.
  const form = {action: shadow ? {name: 'action'} : action, getAttribute: key => key === 'action' ? action : null};
  const input = {
    value, form,
    getAttribute: key => key === 'data-reason-scope' ? scope : null,
    hasAttribute: () => false,
    removeAttribute() {}, after() {}, setCustomValidity() {}, addEventListener() {}
  };
  const document = {
    documentElement: {lang: 'en'},
    querySelector: selector => saved && selector === '[data-reason-saved]',
    querySelectorAll: selector => selector.includes('name="reason"') ? [input] : [],
    createElement: () => ({setAttribute() {}})
  };
`+ReasonScript+`
  return input.value;
}
const decide = '/attention/decision-preview', reopen = '/attention/reopen-preview';
render('Cedar', decide, 'Cedar review');
assert.equal(render('Birch', decide), '');
assert.equal(render('', decide), '');
assert.equal(render('Cedar', reopen), '');
render('Birch', decide, 'Birch review');
render('', reopen, 'Fleet review');
location.pathname = decide;
assert.equal(render('Cedar', decide), 'Cedar review');
render('', '/machines/a/disk/actions', 'Disk A', false, true);
assert.equal(render('', '/machines/b/disk/actions', '', false, true), '');
assert.equal(render('', '/disk-reports/r/actions', '', false, true), '');
assert.equal(render('', '/machines/a/disk/actions', '', false, true), 'Disk A');
sessionStorage.setItem('audit-reason:/old-path:action', 'previous draft');
assert.equal(render('Cedar', decide, '', true), '');
assert.deepEqual(Object.keys(sessionStorage), ['other']);
`)
}

func runReasonScript(t *testing.T, harness string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required to execute the browser script")
	}
	cmd := exec.CommandContext(t.Context(), node)
	cmd.Stdin = strings.NewReader(harness)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("reason script: %v: %s", err, output)
	}
}

// Forms repeated per row share an action, so each reason names its row.
func TestRowReasonDraftScopes(t *testing.T) {
	for _, tc := range []struct {
		file, action string
		forms        int
	}{
		{"machine.html", `action="/apps/packages/{{.PackageID}}/removal-preview"`, 1},
		{"machine.html", `action="/machines/{{$m.MachineID}}/lifecycle-preview"`, 2},
		{"deployment.html", `action="/deployments/preview"`, 1},
		{"tailnet.html", `action="/settings/tailnet/peer-ignore-preview"`, 2},
		{"disk_machine.html", `action="/tenant/disk-alerts/ack/preview"`, 1},
	} {
		raw, err := templateFS.ReadFile("templates/" + tc.file)
		if err != nil {
			t.Fatal(err)
		}
		forms := strings.Split(string(raw), tc.action)[1:]
		if len(forms) != tc.forms {
			t.Fatalf("%s has %d forms posting %s, want %d", tc.file, len(forms), tc.action, tc.forms)
		}
		for _, form := range forms {
			form, _, _ = strings.Cut(form, "</form>")
			_, input, _ := strings.Cut(form, `name="reason"`)
			if !strings.HasPrefix(input, ` data-reason-scope="{{`) {
				t.Errorf("%s reason input for %s has no row scope", tc.file, tc.action)
			}
		}
	}
}
