package web

import (
	"crypto/sha256"
	"encoding/base64"
	"html/template"
)

const reasonLimitID = "reason.limit"

// ReasonScript counts code points like the server and retains only audit reasons
// in tab-local storage. After saving a decision, mark the returned page with
// data-reason-saved to clear every draft for this path before restoring fields.
const ReasonScript = `(function(){
  var prefix = 'audit-reason:' + location.pathname + ':';
  if (document.querySelector('[data-reason-saved]')) {
    try {
      Object.keys(sessionStorage).forEach(function(key){
        if (key.startsWith(prefix)) sessionStorage.removeItem(key);
      });
    } catch(e) {}
  }
  var message = document.documentElement.lang === 'zh-Hant'
    ? '` + reasonLimitChinese + `' : '` + reasonLimitEnglish + `';
  document.querySelectorAll('input[name="reason"]:not([type="hidden"]),textarea[name="reason"]').forEach(function(input){
    var max = Number(input.getAttribute('maxlength') || 500);
    input.removeAttribute('maxlength');
    var counter = document.createElement('small');
    counter.setAttribute('aria-live','polite');
    input.after(counter);
    var key = prefix + (input.form ? input.form.action : '');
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

func init() { funcs["reasonScript"] = func() template.JS { return template.JS(ReasonScript) } }
