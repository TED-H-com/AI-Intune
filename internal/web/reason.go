package web

import (
	"crypto/sha256"
	"encoding/base64"
	"html/template"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

const (
	reasonLimitID   = "reason.limit"
	nameByteUnitID  = "device_name.byte_unit"
	nameByteLimitID = "device_name.byte_limit"
)

// ReasonScript counts UTF-8 bytes for device names and code points for reasons.
// Only reasons are kept in tab-local storage. After saving a decision, mark
// the page with data-reason-saved to clear drafts before restoring fields.
const ReasonScript = `(function(){
  var prefix = 'audit-reason:';
  if (document.querySelector('[data-reason-saved]')) {
    try {
      Object.keys(sessionStorage).forEach(function(key){
        if (key.startsWith(prefix)) sessionStorage.removeItem(key);
      });
    } catch(e) {}
  }
  var chinese = document.documentElement.lang === 'zh-Hant';
  function counterFor(input){
    var counter = document.createElement('small');
    counter.setAttribute('aria-live','polite');
    input.after(counter);
    return counter;
  }
  document.querySelectorAll('input[data-byte-limit]').forEach(function(input){
    var max = Number(input.getAttribute('data-byte-limit'));
    var counter = counterFor(input);
    var unit = chinese ? '` + nameByteUnitChinese + `' : '` + nameByteUnitEnglish + `';
    var message = chinese ? '` + nameByteLimitChinese + `' : '` + nameByteLimitEnglish + `';
    function update(){
      var value = input.value;
      var n = new TextEncoder().encode(value).length;
      counter.textContent = n + '/' + max + ' ' + unit;
      input.setCustomValidity(n > max ? message.replace('%d', max) : '');
    }
    input.addEventListener('input', update);
    update();
  });
  var message = chinese ? '` + reasonLimitChinese + `' : '` + reasonLimitEnglish + `';
  document.querySelectorAll('input[name="reason"]:not([type="hidden"]),textarea[name="reason"]').forEach(function(input){
    var max = Number(input.getAttribute('maxlength') || 500);
    input.removeAttribute('maxlength');
    var counter = counterFor(input);
    var scope = input.getAttribute('data-reason-scope') || '';
    // A control named "action" shadows form.action; the attribute is the URL.
    var key = prefix + ((input.form && input.form.getAttribute('action')) || '') + ':' + scope;
    try {
      if (!input.value) input.value = sessionStorage.getItem(key) || '';
    } catch(e) {}
    function update(){
      var n = Array.from(input.hasAttribute('data-trim-reason') ? input.value.trim() : input.value).length;
      counter.textContent = n + '/' + max;
      input.setCustomValidity(n > max ? message.replace('%d', max) : '');
      try {
        if (input.value) sessionStorage.setItem(key, input.value);
        else sessionStorage.removeItem(key);
      } catch(e) {}
    }
    input.addEventListener('input', update);
    update();
  });
})();`

func ReasonScriptHash() string {
	sum := sha256.Sum256([]byte(ReasonScript))
	return "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
}

func init() {
	funcs["reasonScript"] = func() template.JS { return template.JS(ReasonScript) }
	funcs["deviceNameMaxBytes"] = func() int { return store.OperatorMachineDisplayNameMaxBytes }
}
