package web

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/tailnet"
)

func TestDeviceNameRefusals(t *testing.T) {
	for lang, want := range map[string]string{
		"en":      "Enter a device name of up to 256 bytes without control or formatting characters or leading or trailing spaces.",
		"zh-Hant": "請輸入最多 256 位元組的裝置名稱，前後不可有空白，也不可含控制字元或格式字元。",
	} {
		for _, action := range []string{"preview", "create", "rename", "approve", "approve all"} {
			t.Run(lang+"/"+action, func(t *testing.T) {
				s, _, _ := configuredAgentBundleServer(t)
				s.SetHubBase("https://hub.example.test")
				name := strings.Repeat("機", 86)
				var path string
				var form url.Values
				switch action {
				case "preview":
					path, form = "/enrollments/preview", url.Values{"name": {name}, "monitor_only": {"false"}}
				case "create":
					path, form = "/enrollments", url.Values{"name": {name}, "monitor_only": {"false"}, "idempotency_key": {"sample-create"}, "preview_digest": {"stale"}}
				case "rename":
					id := onlineMachine(t, s.store, "sample-host-1")
					path, form = "/machines/"+id+"/display-name-preview", url.Values{"display_name": {name}, "reason": {"test"}}
				case "approve", "approve all":
					path = "/machines/join/decide"
					form = joinDecisionForm(t, s, startWebJoin(t, s).Code, name, "approve")
					if action == "approve all" {
						other := joinDecisionForm(t, s, startWebJoin(t, s).Code, "sample-host-2", "approve")
						for _, key := range []string{"join_id", "display_name", "preview_digest"} {
							form[key] = append(other[key], form[key]...)
						}
					}
				}
				r := postFormInLanguage(t, s, path, form, lang)
				if r.Code != http.StatusBadRequest || strings.Count(r.Body.String(), want) != 1 {
					t.Errorf("HTTP %d, want one localized name refusal", r.Code)
				}
				if action == "approve all" && !strings.Contains(r.Body.String(), "sample-host-2") {
					t.Error("missing earlier approval")
				}
			})
		}
	}
}

func TestDeviceNameInputs(t *testing.T) {
	s, _, _ := configuredAgentBundleServer(t)
	s.SetHubBase("https://hub.example.test")
	s.SetTailnetStatus(tailnet.Status{Available: true, Peers: []tailnet.Peer{{Hostname: "sample-host-2", StableID: "candidate", IP: "192.0.2.15"}}})
	id := onlineMachine(t, s.store, "sample-host-1")
	startWebJoin(t, s)
	input := regexp.MustCompile(`<input [^>]*name="(display_name|name)"[^>]*>`)
	for path, want := range map[string]int{"/machines/enrollment": 2, "/machines/join": 1, "/machines/" + id: 1} {
		r := adminGetInLanguage(t, s, path, "en")
		_, script, found := strings.Cut(r.Body.String(), `<script data-audit-reason>`)
		script, _, closed := strings.Cut(script, "</script>")
		hash := sha256.Sum256([]byte(script))
		if !found || !closed || "sha256-"+base64.StdEncoding.EncodeToString(hash[:]) != ReasonScriptHash() {
			t.Errorf("%s: rendered validation script must match the CSP hash", path)
		}
		fields := input.FindAllString(r.Body.String(), -1)
		if len(fields) != want {
			t.Errorf("%s: %d name inputs, want %d", path, len(fields), want)
		}
		for _, field := range fields {
			if !strings.Contains(field, `maxlength="256"`) || !strings.Contains(field, `data-byte-limit="256"`) {
				t.Errorf("%s: name input needs maxlength and byte limit 256", path)
			}
		}
	}
}

func TestDeviceNameConsoleUsesFullStoredName(t *testing.T) {
	for path, field := range map[string]string{"display-name": "display_name", "notes": "notes"} {
		t.Run(path, func(t *testing.T) {
			s, st := newServer(t)
			id := onlineMachine(t, st, "sample-host-1")
			name := strings.Repeat("機", 100)
			if _, err := st.DB().Exec("UPDATE machine_registry SET display_name=? WHERE machine_id=?", name, id); err != nil {
				t.Fatal(err)
			}
			target := "/machines/" + id + "/" + path
			apply := func(confirm string) int {
				form := url.Values{field: {"sample-host-2"}, "reason": {"test"}}
				preview := postForm(t, s, target+"-preview", form)
				if preview.Code != 200 || !strings.Contains(preview.Body.String(), name) {
					t.Fatalf("full name missing from preview, HTTP %d", preview.Code)
				}
				for _, key := range []string{"idempotency_key", "preview_digest"} {
					form.Set(key, hiddenFormValue(t, preview.Body.String(), key))
				}
				form.Set("confirm_display_name", confirm)
				return postForm(t, s, target, form).Code
			}
			if status := apply(strings.Repeat("機", 85)); status < 400 || status >= 500 {
				t.Errorf("short confirmation HTTP %d", status)
			}
			if status := apply(name); status != http.StatusSeeOther {
				t.Errorf("full confirmation HTTP %d", status)
			}
		})
	}
}

func TestDeviceNameWrapping(t *testing.T) {
	rules := consoleStylesheetRules(t)
	for _, selector := range []string{".breadcrumb", "h3"} {
		if !slices.ContainsFunc(rules, func(rule cssRule) bool {
			return rule.minWidth == 0 && rule.maxWidth == 0 && slices.Contains(rule.selectors, selector) && rule.declarations["overflow-wrap"] == "anywhere"
		}) {
			t.Errorf("%s must wrap unbroken device names at every width", selector)
		}
	}
}
