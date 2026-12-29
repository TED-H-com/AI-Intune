package web

import (
	"html"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestDiskWritesOffHandoff(t *testing.T) {
	for lang, want := range map[string]string{
		"en":      "<p>Disk changes are off on this Hub.</p>",
		"zh-Hant": "<p>這個 Hub 的磁碟變更已關閉。</p>",
	} {
		for _, enabled := range []bool{false, true} {
			s, st := newServer(t)
			id := onlineMachine(t, st, "sample-host-1")
			reportDiskOps(t, st, id)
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
			if strings.Contains(body, "--disk-ops-v2-writes") {
				t.Errorf("%s writes=%t names the start-up flag", lang, enabled)
			}
			if enabled {
				if strings.Contains(body, want) {
					t.Errorf("%s says disk changes are off while they are on", lang)
				}
				continue
			}
			if strings.Count(body, want) != 1 {
				t.Errorf("%s does not say once that disk changes are off", lang)
			}
			form := url.Values{"action": {"handoff"}, "scope": {"user"}, "reason": {"review"}, "revision": {"0"}}
			rec = adminRequestInLanguage(t, s, "POST", path+"/ownership", form, lang)
			if rec.Code != 412 || !strings.Contains(rec.Body.String(), want) || strings.Contains(rec.Body.String(), "disk_ops_v2_writes") || strings.Contains(rec.Body.String(), "--disk-ops-v2-writes") || strings.Contains(rec.Body.String(), catalogText(t, lang, "action.refusal.preview_stale")) {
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
	reportDiskOps(t, st, id)
	st.ConfigureDiskOpsV2Writes(writes)
	return s, id, diskWebPrincipal(true, false, "")
}

// reportDiskOps records a check-in in which the device advertises the script
// and disk capabilities with jobs enabled.
func reportDiskOps(t *testing.T, st *store.Store, id string) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second).Add(time.Second)
	c := checkin(now)
	c.ScriptV1, c.DiskOpsV2 = true, true
	if err := st.RecordCheckin(id, c, now); err != nil {
		t.Fatal(err)
	}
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

// The device page leads to safe cleanup only when this operator can start one
// on the device: disk changes on, a human admin, and a managed device whose
// latest check-in advertises the disk capability. Otherwise the link reads
// Disk usage, the next step names the mount, device and sizes to free space
// on, and the disk page sums itself up without safe cleanup.
func TestDeviceDiskStepFollowsSafeCleanup(t *testing.T) {
	const free, total = 180250214, 196503142 // 171.9 MiB free of 187.4 MiB
	admin, viewer := diskWebPrincipal(true, false, ""), diskWebPrincipal(false, false, "")
	for _, test := range []struct {
		name                     string
		writes, reports, monitor bool
		principal                operatorauth.Principal
		cleanup                  bool
	}{
		{"admin, disk changes on, device reports disk work", true, true, false, admin, true},
		{"disk changes off", false, true, false, admin, false},
		{"device does not report disk work", true, false, false, admin, false},
		{"monitor-only device", true, true, true, admin, false},
		{"viewer", true, true, false, viewer, false},
	} {
		s, st := newServer(t)
		createDiskWebPolicy(t, s, st)
		id := onlineMachine(t, st, "sample-host-1")
		if test.monitor {
			if _, err := st.DB().Exec(`UPDATE machine_registry SET execution_policy='monitor_only' WHERE machine_id=?`, id); err != nil {
				t.Fatal(err)
			}
		}
		now := time.Now().UTC()
		c := checkin(now)
		c.DiskFreeBytes, c.DiskTotalBytes = free, total
		c.ScriptV1, c.DiskOpsV2 = test.reports, test.reports
		if err := st.RecordCheckin(id, c, now); err != nil {
			t.Fatal(err)
		}
		st.ConfigureDiskOpsV2Writes(test.writes)
		for lang, want := range map[string]struct{ link, review, step, summary, absent string }{
			"en": {
				link:    map[bool]string{true: "Disk usage and safe cleanup →", false: "Disk usage →"}[test.cleanup],
				review:  map[bool]string{true: "<p>Review the findings below and their observation times before acting. Check the affected service logs for agent or workload findings; use Disk usage and safe cleanup for disk findings. For sign-in issues, check the credential status below. After repair, wait for a fresh observation and confirm the reason clears.</p>", false: "<p>Review the findings below and their observation times before acting. Check the affected service logs for agent or workload findings. For sign-in issues, check the credential status below. After repair, wait for a fresh observation and confirm the reason clears.</p>"}[test.cleanup],
				step:    "<p>Free space on / on sample-host-1: 171.9 MiB free of 187.4 MiB.</p>",
				summary: map[bool]string{true: "<p>Safe cleanup, usage and schedules.</p>", false: "<p>Disk usage and schedules.</p>"}[test.cleanup],
				absent:  "safe cleanup",
			},
			"zh-Hant": {
				link:    map[bool]string{true: "磁碟用量與安全清理 →", false: "磁碟用量 →"}[test.cleanup],
				review:  map[bool]string{true: "<p>動手前先看下方的發現與各自的觀測時間。Agent 或工作負載的發現，查受影響服務的日誌；磁碟的發現，用「磁碟用量與安全清理」。如有登入問題，請查看下方的憑證狀態。修好後，等一次新的觀測，確認理由消失。</p>", false: "<p>動手前先看下方的發現與各自的觀測時間。Agent 或工作負載的發現，查受影響服務的日誌。如有登入問題，請查看下方的憑證狀態。修好後，等一次新的觀測，確認理由消失。</p>"}[test.cleanup],
				step:    "<p>釋出 / 的空間（裝置 sample-host-1）：剩 171.9 MiB 可用，共 187.4 MiB。</p>",
				summary: map[bool]string{true: "<p>安全清理、用量與排程。</p>", false: "<p>磁碟用量與排程。</p>"}[test.cleanup],
				absent:  "安全清理",
			},
		} {
			device := principalRequestInLanguage(t, s, "GET", "/machines/"+id, nil, test.principal, lang)
			body := device.Body.String()
			if device.Code != 200 {
				t.Fatalf("%s in %s: device page %d", test.name, lang, device.Code)
			}
			if link := `<a href="/machines/` + id + `/disk">` + want.link + `</a>`; !strings.Contains(body, link) {
				t.Errorf("%s in %s: device page lacks %s", test.name, lang, link)
			}
			if !strings.Contains(body, want.review) {
				t.Errorf("%s in %s: device page lacks the next step %s", test.name, lang, want.review)
			}
			if strings.Contains(body, want.step) == test.cleanup {
				t.Errorf("%s in %s: free-space step shown = %t, want %t", test.name, lang, test.cleanup, !test.cleanup)
			}
			if !test.cleanup && strings.Contains(strings.ToLower(body), strings.ToLower(want.absent)) {
				t.Errorf("%s in %s: device page names safe cleanup", test.name, lang)
			}
			disk := principalRequestInLanguage(t, s, "GET", "/machines/"+id+"/disk", nil, test.principal, lang)
			if disk.Code != 200 || !strings.Contains(disk.Body.String(), want.summary) {
				t.Errorf("%s in %s: disk page (%d) lacks %s", test.name, lang, disk.Code, want.summary)
			}
			if strings.Contains(disk.Body.String(), `value="cleanup"`) != test.cleanup {
				t.Errorf("%s in %s: disk page cleanup offered = %t, want %t", test.name, lang, !test.cleanup, test.cleanup)
			}
		}
	}
}

// With disk changes off, the approvals and disk policies pages show the
// ledger and the revisions with their times, state once that disk changes are
// off, and offer no decision or policy change.
func TestDiskWritesOffPagesOfferNoChange(t *testing.T) {
	s, st := newServer(t)
	policy := createDiskWebPolicy(t, s, st)
	approval := createDiskWebApproval(t, s, st, "approval-example")
	admin, viewer := diskWebPrincipal(true, false, ""), diskWebPrincipal(false, false, "")
	deadline := "<strong>Deadline:</strong> " + approval.Deadline.Local().Format("2006-01-02 15:04")
	created := "<td>" + policy.CreatedAt.Local().Format("2006-01-02 15:04") + "</td>"
	for _, writes := range []bool{false, true} {
		st.ConfigureDiskOpsV2Writes(writes)
		for lang, off := range map[string]string{"en": "<p>Disk changes are off on this Hub.</p>", "zh-Hant": "<p>這個 Hub 的磁碟變更已關閉。</p>"} {
			approvals := principalRequestInLanguage(t, s, "GET", "/tenant/approvals", nil, admin, lang).Body.String()
			policies := principalRequestInLanguage(t, s, "GET", "/tenant/disk-policies", nil, admin, lang).Body.String()
			for page, body := range map[string]string{"approvals": approvals, "disk policies": policies} {
				if strings.Count(body, off) != map[bool]int{false: 1, true: 0}[writes] {
					t.Errorf("writes=%t %s in %s: says disk changes are off %d times", writes, page, lang, strings.Count(body, off))
				}
				if strings.Contains(body, "--disk-ops-v2-writes") {
					t.Errorf("writes=%t %s in %s names the start-up flag", writes, page, lang)
				}
			}
			if !strings.Contains(approvals, "approval-example") || !strings.Contains(policies, `href="/tenant/disk-policies/disk-default?revision=1"`) {
				t.Errorf("writes=%t in %s: the ledger or the revisions are missing", writes, lang)
			}
			if strings.Contains(approvals, `action="/tenant/approvals/preview"`) != writes {
				t.Errorf("writes=%t in %s: approval decision offered = %t", writes, lang, !writes)
			}
			if strings.Contains(policies, `action="/tenant/disk-policies/preview"`) != writes {
				t.Errorf("writes=%t in %s: policy change offered = %t", writes, lang, !writes)
			}
			if lang == "en" && (!strings.Contains(approvals, deadline) || !strings.Contains(policies, created) || strings.Contains(approvals+policies, " UTC")) {
				t.Errorf("writes=%t: times are not shown as %q and %q", writes, deadline, created)
			}
		}
		viewed := principalRequestInLanguage(t, s, "GET", "/tenant/approvals", nil, viewer, "en").Body.String()
		if strings.Contains(viewed, "Only a human administrator can approve or reject pending requests.") != writes {
			t.Errorf("writes=%t: viewer told who can decide = %t", writes, !writes)
		}
	}
}

// The disk page counts the undeclared mounts whose readings it ignored, says
// nothing when there are none, and reads the store's cap as that many or more.
func TestDiskIgnoredMountsSayHowMany(t *testing.T) {
	s, _ := newServer(t)
	for _, test := range []struct {
		count  int
		en, zh string
	}{
		{0, "", ""},
		{1, "<p>Readings from 1 undeclared mount were ignored.</p>", "<p>已忽略 1 個未宣告掛載點的讀數。</p>"},
		{2, "<p>Readings from 2 undeclared mounts were ignored.</p>", "<p>已忽略 2 個未宣告掛載點的讀數。</p>"},
		{31, "<p>Readings from 31 undeclared mounts were ignored.</p>", "<p>已忽略 31 個未宣告掛載點的讀數。</p>"},
		{store.DiskIgnoredMountsCap, "<p>Readings from 32 or more undeclared mounts were ignored.</p>", "<p>已忽略 32 個以上未宣告掛載點的讀數。</p>"},
	} {
		for lang, want := range map[string]string{"en": test.en, "zh-Hant": test.zh} {
			req := httptest.NewRequest("GET", "/machines/disk-fixture/disk", nil)
			req.Header.Set("Accept-Language", lang)
			rec := httptest.NewRecorder()
			s.render(rec, operatorauth.WithPrincipal(req, diskWebPrincipal(true, false, "")), "disk_machine.html", page{Title: "Disk",
				DiskMachine: &diskMachinePage{Status: store.DiskOpsStatus{MachineID: "disk-fixture", IgnoredMounts: test.count}}})
			body := rec.Body.String()
			if want == "" {
				if strings.Contains(body, "undeclared mount") || strings.Contains(body, "未宣告掛載點") {
					t.Errorf("%d in %s mentions ignored mounts", test.count, lang)
				}
				continue
			}
			if !strings.Contains(body, want) {
				t.Errorf("%d in %s lacks %s", test.count, lang, want)
			}
		}
	}
}

// Every time on the disk page reads as the console shows times, never as Go
// prints a time or as the stored RFC 3339 text, and the canary blocker says
// what to do.
func TestDiskPageShowsConsoleTimes(t *testing.T) {
	s, _ := newServer(t)
	at := time.Date(2026, 12, 27, 16, 57, 48, 720846823, time.UTC)
	later := at.Add(time.Hour)
	shown := func(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }
	data := diskLocalePages()["disk"]
	m := *data.DiskMachine
	m.Status.OwnershipRecords = append([]store.DiskOwnership(nil), m.Status.OwnershipRecords...)
	observation := *m.Status.OwnershipRecords[0].Observation
	observation.ObservedAt, observation.ReceivedAt = at, later
	m.Status.OwnershipRecords[0].Observation = &observation
	m.Status.Mounts = []store.DiskMountUsage{{Mount: "/", TotalBytes: 1 << 30, AvailableBytes: 1 << 29, Percent: 50, MeasuredAt: at.Format(time.RFC3339Nano)}}
	evidence := *m.Status.LastSafeTier
	evidence.Summary.TS = later.Format(time.RFC3339)
	m.Status.LastSafeTier, m.Status.Preview = &evidence, &evidence
	m.Status.Alerts = []store.DiskAlert{{ID: "alert-root", MachineID: "disk-fixture", ConditionKey: "dual-owner:root", Severity: "warn", OpenedAt: at, ClearedAt: &later}}
	m.History = []operator.JobSummary{{JobID: "job-manual", State: deploy.Succeeded, CreatedAt: at}}
	m.Reports = []store.DiskReportSummary{{ID: "report-fixture", CreatedAt: later.Format(time.RFC3339Nano), ItemCount: 3}}
	data.DiskMachine = &m
	for lang, want := range map[string][]string{
		"en": {"agent measured " + shown(at), "Hub received " + shown(later), "Measured " + shown(at),
			"<p>" + shown(later) + " · Freed", "<td>" + shown(at) + "</td>", "Cleared " + shown(later),
			shown(later) + " · 3 ranked items", "<td>" + shown(at) + "</td></tr>",
			"<p>The canary comparison has not finished. Give a reason to proceed without it.</p>"},
		"zh-Hant": {"代理程式量測於 " + shown(at), "Hub 收到於 " + shown(later), "量測於 " + shown(at),
			"<p>金絲雀比對尚未完成。如要不等比對繼續，請填寫理由。</p>"},
	} {
		req := httptest.NewRequest("GET", "/machines/disk-fixture/disk", nil)
		req.Header.Set("Accept-Language", lang)
		rec := httptest.NewRecorder()
		data.Title = "Disk"
		s.render(rec, operatorauth.WithPrincipal(req, diskWebPrincipal(true, false, "")), "disk_machine.html", data)
		body := html.UnescapeString(rec.Body.String())
		for _, text := range want {
			if !strings.Contains(body, text) {
				t.Errorf("%s lacks %q", lang, text)
			}
		}
		for _, pattern := range []*regexp.Regexp{regexp.MustCompile(`\+0000 UTC`), regexp.MustCompile(`\d\d:\d\d:\d\d\.\d`), regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d`), regexp.MustCompile(`\d\d:\d\d UTC`)} {
			if found := pattern.FindString(body); found != "" {
				t.Errorf("%s shows a raw time %q", lang, found)
			}
		}
	}
}
