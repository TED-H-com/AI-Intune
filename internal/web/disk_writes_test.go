package web

import (
	"html"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestDiskWritesOffHandoff(t *testing.T) {
	for lang, want := range map[string]string{
		"en":      "Disk changes are off, so start the Hub with <code>--disk-ops-v2-writes</code>, then review again.",
		"zh-Hant": "磁碟變更已關閉，請使用 <code>--disk-ops-v2-writes</code> 啟動 Hub，再重新檢閱。",
	} {
		for _, enabled := range []bool{false, true} {
			s, st := newServer(t)
			id := onlineMachine(t, st, "sample-host-1")
			createDiskWebPolicy(t, s, st)
			st.ConfigureDiskOpsV2Writes(enabled)
			path := "/machines/" + id + "/disk"
			rec := adminGetInLanguage(t, s, path, lang)
			body := rec.Body.String()
			if rec.Code != 200 || !strings.Contains(body, `value="rollback"`) || !strings.Contains(body, `value="preview"`) {
				t.Errorf("%s missing rollback or preview (%d)", lang, rec.Code)
			}
			for _, control := range []string{`value="handoff"`, `name="override"`, `value="cleanup"`} {
				if strings.Contains(body, control) != enabled {
					t.Errorf("%s writes=%t, wrong visibility for %s", lang, enabled, control)
				}
			}
			if enabled {
				if strings.Contains(body, "--disk-ops-v2-writes") {
					t.Error("unexpected flag instructions")
				}
				continue
			}
			if strings.Count(body, want) != 1 {
				t.Errorf("%s missing unique flag guidance", lang)
			}
			form := url.Values{"action": {"handoff"}, "scope": {"user"}, "reason": {"review"}, "revision": {"0"}}
			rec = adminRequestInLanguage(t, s, "POST", path+"/ownership", form, lang)
			if rec.Code != 412 || !strings.Contains(rec.Body.String(), want) || strings.Contains(rec.Body.String(), "disk_ops_v2_writes") || strings.Contains(rec.Body.String(), catalogText(t, lang, "action.refusal.preview_stale")) {
				t.Errorf("%s incorrect handoff refusal (%d)", lang, rec.Code)
			}
			form.Set("action", "rollback")
			if got := adminRequestInLanguage(t, s, "POST", path+"/ownership", form, lang); got.Code != 200 || !strings.Contains(got.Body.String(), `name="confirm_id"`) {
				t.Errorf("%s rollback refused (%d)", lang, got.Code)
			}
			_, err := st.DiskOwnershipManage(store.DiskOwnershipRequest{MachineID: id, Scope: "user", Action: "handoff", Reason: "review"}, false, "", store.AuditEntry{AuthDecision: string(operatorauth.Authorized), AuthMethod: "local-account-session", AuthCapability: "admin", AuthSubject: "local-user:sample-admin"})
			if status, code, _ := operator.HTTPError(err); status != 412 || code != "DISK_WRITES_DISABLED" {
				t.Errorf("typed handoff refusal = %d %s", status, code)
			}
		}
	}
}

var (
	diskFormPattern   = regexp.MustCompile(`(?s)<form[^>]*method="post"[^>]*action="([^"]+)"[^>]*>(.*?)</form>`)
	diskHiddenPattern = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)"`)
	diskSelectPattern = regexp.MustCompile(`(?s)<select name="([^"]+)"[^>]*>(.*?)</select>`)
	diskOptionPattern = regexp.MustCompile(`<option value="([^"]*)"`)
	diskNumberPattern = regexp.MustCompile(`<input[^>]*name="(hour|minute)"[^>]*>`)
	diskButtonPattern = regexp.MustCompile(`<button name="([^"]+)" value="([^"]+)"`)
)

// diskControl is one way an operator can submit a form of the device's disk
// page: one of its buttons with one option of its scope list.
type diskControl struct {
	name, path string
	values     url.Values
}

func diskControls(body, id string) []diskControl {
	var out []diskControl
	for _, form := range diskFormPattern.FindAllStringSubmatch(body, -1) {
		path, fields := html.UnescapeString(form[1]), form[2]
		if !strings.HasPrefix(path, "/machines/"+id+"/disk") {
			continue
		}
		values := url.Values{"reason": {"review"}}
		for _, field := range diskHiddenPattern.FindAllStringSubmatch(fields, -1) {
			values.Set(field[1], html.UnescapeString(field[2]))
		}
		scopes := []string{""}
		for _, list := range diskSelectPattern.FindAllStringSubmatch(fields, -1) {
			options := diskOptionPattern.FindAllStringSubmatch(list[2], -1)
			if list[1] == "scope" {
				scopes = nil
				for _, option := range options {
					scopes = append(scopes, option[1])
				}
			} else if len(options) != 0 {
				values.Set(list[1], html.UnescapeString(options[0][1]))
			}
		}
		for _, field := range diskNumberPattern.FindAllStringSubmatch(fields, -1) {
			values.Set(field[1], "3")
		}
		buttons := diskButtonPattern.FindAllStringSubmatch(fields, -1)
		if len(buttons) == 0 {
			buttons = [][]string{{"", "", ""}}
		}
		for _, button := range buttons {
			for _, scope := range scopes {
				sent := url.Values{}
				for key, value := range values {
					sent[key] = value
				}
				if button[1] != "" {
					sent.Set(button[1], button[2])
				}
				if scope != "" {
					sent.Set("scope", scope)
				}
				name := strings.TrimPrefix(path, "/machines/"+id) + " " + sent.Get("action") + " " + sent.Get("scope")
				out = append(out, diskControl{strings.TrimSpace(name), path, sent})
			}
		}
	}
	return out
}

// diskControlFleet is a device that reports the disk capability, and an
// admin whose capability has the name a sign-in gives it.
func diskControlFleet(t *testing.T, writes bool) (*Server, string, operatorauth.Principal) {
	t.Helper()
	s, st := newServer(t)
	createDiskWebPolicy(t, s, st)
	id := onlineMachine(t, st, "sample-host-1")
	now := time.Now().UTC().Truncate(time.Second).Add(time.Second)
	c := checkin(now)
	c.ScriptV1, c.DiskOpsV2 = true, true
	enabled := true
	c.JobsEnabled = &enabled
	if err := st.RecordCheckin(id, c, now); err != nil {
		t.Fatal(err)
	}
	st.ConfigureDiskOpsV2Writes(writes)
	return s, id, diskWebPrincipal(true, false, "")
}

// With disk changes off, every control the device's disk page still shows is
// submitted on a fresh fleet as a browser would submit it, and followed
// through its confirmation. A control this table does not know fails the
// test, so a new control has to state what it does while changes are off.
func TestDiskWritesOffLeavesNoRefusedControl(t *testing.T) {
	want := map[string][2]int{
		"/disk/ownership rollback user":  {200, 303},
		"/disk/ownership rollback root":  {200, 303},
		"/disk/actions preview user":     {303, 0},
		"/disk/actions deep":             {200, 303},
		"/disk/actions schedule deep":    {200, 303},
		"/disk/actions schedule compare": {200, 303},
	}
	s, id, p := diskControlFleet(t, false)
	offered := diskControls(diskWebRequest(t, s, "GET", "/machines/"+id+"/disk", nil, p, false).Body.String(), id)
	seen := map[string]bool{}
	for _, control := range offered {
		seen[control.name] = true
		expected, known := want[control.name]
		if !known {
			t.Errorf("the page offers %q while disk changes are off", control.name)
			continue
		}
		s, id, p := diskControlFleet(t, false)
		var got [2]int
		for _, fresh := range diskControls(diskWebRequest(t, s, "GET", "/machines/"+id+"/disk", nil, p, false).Body.String(), id) {
			if fresh.name != control.name {
				continue
			}
			first := diskWebRequest(t, s, "POST", fresh.path, fresh.values, p, false)
			got[0] = first.Code
			if first.Code != 200 {
				break
			}
			for _, form := range diskFormPattern.FindAllStringSubmatch(first.Body.String(), -1) {
				if !strings.Contains(form[2], `name="action" value="apply"`) {
					continue
				}
				confirm := url.Values{}
				for _, field := range diskHiddenPattern.FindAllStringSubmatch(form[2], -1) {
					confirm.Set(field[1], html.UnescapeString(field[2]))
				}
				if strings.Contains(form[2], `name="confirm_id"`) {
					confirm.Set("confirm_id", id)
				}
				got[1] = diskWebRequest(t, s, "POST", html.UnescapeString(form[1]), confirm, p, false).Code
			}
		}
		if got != expected {
			t.Errorf("%q = %v, want %v", control.name, got, expected)
		}
	}
	for name := range want {
		if !seen[name] {
			t.Errorf("the page does not offer %q", name)
		}
	}
}

// The root scope has no helper in this release, so the page offers neither
// its handoff nor a root daily schedule; the user scope keeps both.
func TestDiskPageOffersNoRootChange(t *testing.T) {
	s, id, p := diskControlFleet(t, true)
	offered := map[string]bool{}
	for _, control := range diskControls(diskWebRequest(t, s, "GET", "/machines/"+id+"/disk", nil, p, false).Body.String(), id) {
		offered[control.name] = true
	}
	for name, want := range map[string]bool{
		"/disk/ownership handoff user": true, "/disk/ownership handoff root": false,
		"/disk/ownership rollback user": true, "/disk/ownership rollback root": true,
		"/disk/actions schedule user": true, "/disk/actions schedule root": false,
		"/disk/actions cleanup user": true,
	} {
		if offered[name] != want {
			t.Errorf("%q offered = %t, want %t (offered %v)", name, offered[name], want, offered)
		}
	}
}
