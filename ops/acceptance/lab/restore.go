//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const (
	driftCode    = "config.ai-file-drifted"
	takeoverCode = "config.ai-file-takeover"
	unsafeCode   = "config.ai-file-unsafe"
	inbox        = "/home/sample-agent/.config/clawctl/ai-policy/"
)

func info(path string) os.FileInfo {
	fi, err := os.Stat(path)
	must(err)
	return fi
}

func absent(path string) bool {
	_, err := os.Lstat(path)
	return os.IsNotExist(err)
}

func (l *lab) edit(key string, value any) []byte {
	before := info(settings)
	var m object
	must(json.Unmarshal(read(settings), &m))
	m[key] = value
	data := encode(m)
	must(os.WriteFile(settings, data, 0644))
	require(os.SameFile(before, info(settings)), "in-place edit changed inode")
	l.fact("edited %s in place, same inode", key)
	return data
}

func (l *lab) helperFile(result string) model.AIHelperFile {
	var f model.AIHelperFile
	l.wait("helper status "+result, func() (bool, string) {
		s := status()
		for _, entry := range s.Files {
			if entry.FileID == fileID {
				f = entry
				return f.Result == result, fmt.Sprintf("%s %s authority=%s", s.State, f.Result, f.Authority)
			}
		}
		return false, s.State + " no settings result"
	})
	return f
}

func (l *lab) waitFile(result string) store.AIMachineReport {
	l.helperFile(result)
	return l.awaitPolicy("reported "+result, func(m store.AIMachineReport) bool {
		return file(m, fileID).Result == result && m.Effective.Revision == int64(l.revision)
	})
}

// The new version must reach the Hub before a subsequent restore preview.
// A prior drifted result alone cannot distinguish two in-place edits.
func (l *lab) drift(name string) model.AIHelperFile {
	l.edit("deniedMcpServers", []object{{"serverName": name}})
	command("systemctl", "start", serviceUnit)
	f := l.helperFile("drifted")
	l.awaitPolicy("drifted settings", func(m store.AIMachineReport) bool { return file(m, fileID).Result == "drifted" })
	return f
}

func (l *lab) finding(code, state string, id int64) store.FindingItem {
	var page struct{ Items []store.FindingItem }
	l.api("findings?machine="+l.machine+"&code="+code+"&status="+state, nil, &page)
	for _, f := range page.Items {
		if f.MachineID == l.machine && f.Code == code && f.Subject == fileID && f.Status == state && (id == 0 || f.ItemID == id) {
			return f
		}
	}
	return store.FindingItem{}
}

// The finding and link are independent checks. If either is missing the
// machine page still has to complete the real Web approval.
func (l *lab) attention(code, label string) int64 {
	var id int64
	found := l.poll("Attention "+code, time.Now().Add(8*time.Minute), 5*time.Second, func() (bool, string) {
		f := l.finding(code, "needs-action", 0)
		id = f.ItemID
		return id != 0, fmt.Sprintf("item=%d status=%s subject=%s", id, f.Status, f.Subject)
	})
	l.check(found, "Attention missing %s for %s", code, fileID)
	l.visit("/attention", "attention")
	target := machinePath + l.machine + "#ai-policy-files"
	expr := fmt.Sprintf(`[...document.querySelectorAll('tr[data-item="%d"] a')].find(a=>a.innerText.trim()===%q && a.getAttribute("href")===%q)`, id, label, target)
	if l.browser.text(expr+`?.getAttribute('href')||''`) == target {
		l.load("review-link", false, func() { l.browser.eval(expr+".click() || true", new(bool)) })
		l.at(machinePath + l.machine)
		l.check(l.browser.text("location.hash") == "#ai-policy-files", "%s wrong fragment", label)
	} else {
		l.check(false, "Attention missing %s link to %s", label, target)
		l.visit(machinePath+l.machine, "machine-restore")
	}
	return id
}

func (l *lab) cleared(code string, id int64) {
	if id == 0 && code == unsafeCode {
		id = l.finding(code, "needs-action", 0).ItemID
		if id == 0 {
			id = l.finding(code, "resolved", 0).ItemID
		}
		if id == 0 {
			l.fact("%s did not open", code)
			return
		}
	}
	if id == 0 {
		l.check(false, "%s has no item to verify cleared", code)
		return
	}
	l.wait(code+" cleared", func() (bool, string) {
		f := l.finding(code, "resolved", id)
		return f.Resolution == "cleared", fmt.Sprintf("item=%d status=%s resolution=%s", id, f.Status, f.Resolution)
	})
}

func (l *lab) approveWeb(label string) string {
	path := machinePath + l.machine + "/ai-files/" + url.PathEscape(fileID) + "/restore"
	l.submit(path+"/preview", nil, label, "restore-review")
	l.submit(path, object{"confirm_machine_id": l.machine}, label, "restore-job")
	page := l.browser.text("location.pathname")
	job, ok := strings.CutPrefix(page, "/jobs/")
	require(ok && job != "", "restore confirmation ended on %s", page)
	l.fact("%s confirmed job=%s", label, job)
	return job
}

func (l *lab) approveAPI(operation, version string) string {
	var plan preview
	body := object{"machine_id": l.machine, "file_id": fileID}
	l.wait("restore preview for current file version", func() (bool, string) {
		l.api("ai-file-restores/preview", body, &plan)
		return plan.Precondition == version && version != "", fmt.Sprintf("operation=%s current=%t", plan.Operation, plan.Precondition == version)
	})
	require(plan.Operation == operation && plan.Digest != "", "restore preview operation=%s want %s", plan.Operation, operation)
	body["preview_digest"], body["confirm_machine_id"] = plan.Digest, l.machine
	l.login()
	var result store.AIFileRestoreResult
	l.api("ai-file-restores", body, &result)
	require(result.JobID != "", "missing restore job")
	l.fact("approved %s job=%s", operation, result.JobID)
	return result.JobID
}

func (l *lab) outcome(job, operation, want string) {
	var result store.AIFileRestore
	l.wait("restore outcome "+job, func() (bool, string) {
		var history store.AIFileRestoreList
		l.api("ai-file-restores?machine="+l.machine, nil, &history)
		for _, r := range history.Restores {
			if r.JobID == job {
				result = r
				return r.Outcome != "", fmt.Sprintf("operation=%s state=%s outcome=%s", r.Operation, r.JobState, r.Outcome)
			}
		}
		return false, "missing"
	})
	state := "succeeded"
	if want == "precondition_changed" {
		state = "failed"
	}
	l.check(result.Operation == operation && result.Outcome == want && string(result.JobState) == state, "job %s expected %s %s %s", job, operation, state, want)
}

func (l *lab) audit(job string) {
	var events operator.AuditListResult
	l.api("audit-events?machine_id="+l.machine+"&action=ai-file-restore&outcome=ok", nil, &events)
	for _, event := range events.Items {
		if event.MachineID != nil && *event.MachineID == l.machine && event.Action == "ai-file-restore" && event.Subject == fileID && event.Detail != nil && strings.Contains(*event.Detail, "job_id="+job) {
			l.fact("audit ai-file-restore machine=%s job=%s", l.machine, job)
			return
		}
	}
	l.check(false, "missing ai-file-restore audit for %s job=%s", l.machine, job)
}

func (l *lab) e2() {
	before := l.policy().Helper.ObservedAt
	l.edit("cleanupPeriodDays", 30)
	command("systemctl", "start", serviceUnit)
	m := l.awaitPolicy("fresh observation after cleanupPeriodDays", func(m store.AIMachineReport) bool { return m.Helper.ObservedAt != before })
	l.check(m.Checked.State == "matches", "cleanupPeriodDays checked=%s want matches", m.Checked.State)
	l.drift("lab-edited")
	changed := info(settings)
	l.driftID = l.attention(driftCode, "Review restore")
	job := l.approveWeb("Restore")
	l.outcome(job, "restore", "restored")
	l.visit("/jobs/"+job, "verification")
	var passed bool
	l.browser.eval(`document.querySelector('#job-overview > .st.green')?.innerText.trim()==='All saved verifications passed' &&
 [...document.querySelectorAll('#job-verifications ~ .record-panel')].some(p=>
 p.querySelector('span.st.green')?.innerText.trim()==='\u2713 ai_file_restore' && p.querySelector('pre')?.innerText==='restored')`, &passed)
	l.check(passed, "job page missing successful ai_file_restore verification with restored")
	l.check(!os.SameFile(changed, info(settings)), "restore did not replace inode")
	l.projection(true)
	l.audit(job)
}

func (l *lab) e3() {
	f := l.drift("lab-first")
	command("systemctl", "stop", pathUnit, timerUnit)
	stopped := true
	defer func() {
		if stopped {
			command("systemctl", "start", pathUnit, timerUnit)
		}
	}()
	l.wait("helper service inactive", func() (bool, string) {
		state := strings.TrimSpace(string(command("systemctl", "show", "-p", "ActiveState", "--value", serviceUnit)))
		return state == "inactive", state
	})
	job := l.approveAPI("restore", f.Version)
	l.wait("restore-grant.json for "+job, func() (bool, string) {
		b, err := os.ReadFile(inbox + "restore-grant.json")
		if os.IsNotExist(err) {
			return false, "absent"
		}
		must(err)
		var signed struct{ Payload []byte }
		var grant struct {
			JobID string `json:"job_id"`
		}
		must(json.Unmarshal(b, &signed))
		must(json.Unmarshal(signed.Payload, &grant))
		return grant.JobID == job, grant.JobID
	})
	second := l.edit("deniedMcpServers", []object{{"serverName": "lab-second"}})
	command("systemctl", "start", pathUnit, timerUnit)
	stopped = false
	l.outcome(job, "restore", "precondition_changed")
	l.check(bytes.Equal(read(settings), second), "second edit changed after stale approval")
	l.audit(job)
	f = l.helperFile("drifted")
	require(f.Version != "" && bytes.Equal(read(settings), second), "second edit unavailable")
	l.outcome(l.approveAPI("restore", f.Version), "restore", "restored")
}
