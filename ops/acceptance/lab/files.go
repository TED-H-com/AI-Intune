//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func (l *lab) execution(mode string) {
	page := machinePath + l.machine
	path := page + "/execution-policy/"
	l.visit(page, "execution")
	l.submit(path+"preview", object{"mode": mode, "reason": reason}, "", "execution-review")
	l.submit(path+"apply", object{"confirm": true}, "", "execution-applied")
	l.at(page)
	l.fact("submitted execution policy %s", mode)
}

func (l *lab) e12() {
	previous := read(settings)
	before := l.policy().Latest.Revision
	l.execution("monitor_only")
	monitor := func(m store.AIMachineReport) bool {
		return m.Latest != nil && m.Latest.Revision != before && m.Latest.Execution == "monitor_only" &&
			m.Delivered.State == "monitor_only" && m.Applied.State == "monitor_only" && !m.InEffect
	}
	first := l.awaitPolicy("monitor_only envelope", monitor)
	before = first.Latest.Revision
	l.role()
	current := l.awaitPolicy("new monitor_only revision", monitor)
	l.wait("helper monitor_only for new issue", func() (bool, string) {
		s := status()
		return s.State == "monitor_only" && s.IssueRevision == current.Latest.Revision, fmt.Sprintf("%s issue=%d", s.State, s.IssueRevision)
	})
	l.check(bytes.Equal(previous, read(settings)), "monitor_only changed managed settings")
	l.execution("managed")
	l.baseline()
	l.projection(false)
}

func replace(data []byte, preserve bool) {
	old := info(settings)
	f, err := os.CreateTemp("/etc/claude-code", ".lab-*")
	must(err)
	tmp := f.Name()
	defer os.Remove(tmp)
	must(f.Close())
	if preserve {
		command("cp", "-p", settings, tmp)
		command("mv", tmp, settings)
	} else {
		must(os.WriteFile(tmp, data, 0600))
		must(os.Chmod(tmp, 0644))
		must(os.Rename(tmp, settings))
	}
	require(!os.SameFile(old, info(settings)) && bytes.Equal(data, read(settings)), "expected new inode with exact saved bytes")
}

func (l *lab) takeover(attention bool) {
	data := read(settings)
	command("systemctl", "start", serviceUnit)
	adopted := l.waitFile("adopted")
	l.check(file(adopted, fileID).Authority == "none", "adopted file has authority")
	l.role()
	l.waitFile("takeover_required")
	l.check(bytes.Equal(data, read(settings)), "unapproved revision changed managed settings")
	if attention {
		l.attention(takeoverCode, "Review takeover")
	} else {
		l.visit(machinePath+l.machine, "takeover")
	}
	l.check(bytes.Equal(data, read(settings)), "file changed before takeover approval")
	job := l.approveWeb("Take over")
	l.outcome(job, "takeover", "restored")
	m := l.baseline()
	l.check(file(m, fileID).Authority == "taken_over", "takeover authority=%s", file(m, fileID).Authority)
	l.projection(true)
}

func (l *lab) e13() {
	l.cleanupKey()
	replace(read(settings), true)
	l.fact("cp -p then mv: byte-identical new inode")
	l.takeover(true)
}

func (l *lab) e4() {
	l.cleanupKey()
	const dir = "/etc/claude-code"
	const moved = dir + ".lab"
	data := read(settings)
	func() {
		must(os.Rename(dir, moved))
		defer func() { must(os.Rename(moved, dir)); command("systemctl", "start", serviceUnit) }()
		must(os.Symlink(moved, dir))
		defer func() { must(os.Remove(dir)) }()
		for pass := 1; pass <= 2; pass++ {
			command("systemctl", "start", serviceUnit)
			l.helperFile("symlink")
			l.check(bytes.Equal(read(moved+"/managed-settings.json"), data), "real file changed in pass %d", pass)
			l.fact("symlink helper pass %d", pass)
		}
		l.awaitPolicy("symlink path state", func(m store.AIMachineReport) bool {
			f := file(m, fileID)
			return f.Result == "symlink" && f.PathState == "symlink"
		})
		l.visit(machinePath+l.machine, "symlink")
		next := l.browser.text(`[...document.querySelectorAll('#ai-policy-files + .table-scroll tbody tr')].find(r=>r.cells[0].innerText.includes('claude-code/managed-settings'))?.cells[4].innerText||''`)
		l.check(strings.Contains(next, "replace the link with a regular file or folder"), "machine file row missing symbolic-link next step")
		l.unsafeID = l.finding(unsafeCode, "needs-action", 0).ItemID
	}()
	l.baseline()
	l.saved = read(settings)
	l.projection(true)
}

// Selective runs can begin without the E2 non-role key or the E4 snapshot.
func (l *lab) cleanupKey() {
	var m object
	must(json.Unmarshal(read(settings), &m))
	if _, ok := m["cleanupPeriodDays"]; !ok {
		l.edit("cleanupPeriodDays", 30)
	}
}

func (l *lab) revoke() {
	l.assign("none")
	l.awaitPolicy("no role after revocation", func(m store.AIMachineReport) bool {
		return m.Effective.Role == "" && m.Delivered.State == "none" && m.Applied.State == "none" && !m.InEffect
	})
}

func (l *lab) e5() {
	l.cleanupKey()
	l.revoke()
	var m object
	must(json.Unmarshal(read(settings), &m))
	_, deny := m["deniedMcpServers"]
	l.check(!deny, "deny key retained after revocation")
	env, _ := m["env"].(map[string]any)
	for k := range metrics {
		_, present := env[k]
		l.check(!present, "retained %s", k)
	}
	l.check(m["cleanupPeriodDays"] == float64(30), "cleanupPeriodDays removed")
	l.check(absent(roleFile), "role file still present after revocation")
	l.fact("revoked, deny=%t cleanupPeriodDays=%v role file absent=%t", deny, m["cleanupPeriodDays"], absent(roleFile))
}

func (l *lab) e11() {
	if l.saved == nil {
		l.cleanupKey()
		l.saved = read(settings)
	}
	l.revoke()
	replace(l.saved, false)
	l.fact("administrator installed saved revision %d on new inode", l.revision)
	l.assign("role")
	l.takeover(false)
	l.role()
	m := l.baseline()
	l.check(file(m, fileID).Authority == "taken_over", "lost authority on later revision")
	l.projection(true)
}

// Recover through the same supported policy and approval surfaces. Never
// write a saved projection back as a substitute for successful application.
func (l *lab) recoverFiles() {
	m := l.policy()
	if m.Latest != nil && m.Latest.Execution == "monitor_only" {
		l.execution("managed")
	}
	if m.Effective.Role != "lab-dev" || m.Effective.Revision != int64(l.revision) {
		l.assign("role")
	}
	command("systemctl", "start", serviceUnit)
	m = l.awaitPolicy("managed baseline or actionable file", func(m store.AIMachineReport) bool {
		if m.Latest == nil || m.Latest.Execution != "managed" || m.Delivered.State != "delivered" {
			return false
		}
		result := file(m, fileID).Result
		return inEffect(m) || result == "takeover_required" || result == "drifted"
	})
	result := file(m, fileID).Result
	if result == "drifted" || result == "takeover_required" {
		f := l.helperFile(result)
		op := "restore"
		if result == "takeover_required" {
			op = "takeover"
		}
		l.outcome(l.approveAPI(op, f.Version), op, "restored")
	}
	l.baseline()
}

func (l *lab) fileScenarios(want func(string) bool) {
	blocked := ""
	for _, s := range []struct {
		id  string
		run func()
	}{
		{"E2", l.e2}, {"E3", l.e3}, {"E12", l.e12}, {"E13", l.e13}, {"E4", l.e4}, {"E5", l.e5}, {"E11", l.e11},
	} {
		if !want(s.id) {
			continue
		}
		if blocked != "" {
			r := l.results[s.id]
			r.status, r.failure = "BLOCKED", blocked
			continue
		}
		ok := l.step(s.id, func() { l.baseline(); s.run() })
		if !ok || s.id == "E5" {
			ok = l.step(s.id, l.recoverFiles)
		} else {
			ok = l.step(s.id, func() { l.baseline() })
		}
		if !ok {
			blocked = s.id + " baseline unavailable"
		}
	}
}
