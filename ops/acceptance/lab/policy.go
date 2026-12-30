//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const (
	machinePath = "/machines/"
	helper      = "/usr/local/libexec/clawctl/clawctl-policy-helper"
	pathUnit    = "clawctl-policy-helper.path"
	timerUnit   = "clawctl-policy-helper.timer"
	serviceUnit = "clawctl-policy-helper.service"
	settings    = "/etc/claude-code/managed-settings.json"
	roleFile    = "/etc/clawctl/ai-role.json"
	fileID      = "claude-code/managed-settings"
)

func (l *lab) policy() store.AIMachineReport {
	var report store.AIPolicyReport
	l.api("ai-policy?machine="+l.machine, nil, &report)
	require(len(report.Machines) == 1 && report.Machines[0].MachineID == l.machine, "expected policy for joined machine")
	return report.Machines[0]
}

func file(m store.AIMachineReport, id string) store.AIFileReport {
	for _, f := range m.Files {
		if f.FileID == id {
			return f
		}
	}
	return store.AIFileReport{}
}

func summary(m store.AIMachineReport) string {
	f := file(m, fileID)
	return fmt.Sprintf("role=%s/%d delivered=%s applied=%s checked=%s in_effect=%t helper=%s settings=%s/%s path=%s roleFile=%s", m.Effective.Role, m.Effective.Revision, m.Delivered.State, m.Applied.State, m.Checked.State, m.InEffect, m.Helper.State, f.Result, f.Authority, f.PathState, file(m, "clawctl/ai-role").Result)
}

func (l *lab) awaitPolicy(what string, predicate func(store.AIMachineReport) bool) store.AIMachineReport {
	var m store.AIMachineReport
	l.wait(what, func() (bool, string) {
		m = l.policy()
		return predicate(m), summary(m)
	})
	return m
}

func inEffect(m store.AIMachineReport) bool {
	return m.InEffect && m.Delivered.State == "delivered" && m.Applied.State == "applied" && m.Checked.State == "matches"
}

func (l *lab) baseline() store.AIMachineReport {
	return l.awaitPolicy(fmt.Sprintf("managed lab-dev/%d in effect", l.revision), func(m store.AIMachineReport) bool {
		return inEffect(m) && m.Latest != nil && m.Latest.Execution == "managed" && m.Effective.Role == "lab-dev" && m.Effective.Revision == int64(l.revision) && file(m, fileID).Result == "applied" && file(m, "clawctl/ai-role").Result == "applied"
	})
}

func status() model.AIHelperStatus {
	var s model.AIHelperStatus
	must(json.Unmarshal(command(helper, "status"), &s))
	return s
}

func (l *lab) install() {
	m := l.awaitPolicy("helper not_installed", func(m store.AIMachineReport) bool { return m.Helper.State == "not_installed" })
	// The machine page offers the command only once a role is in effect.
	// Signed download links expire on a one-second boundary. Read both
	// surfaces in the same second and compare the entire commands verbatim.
	var web string
	for attempt := 0; attempt < 3; attempt++ {
		var api operator.AIHelperInstall
		start := time.Now()
		l.api("ai-policy/helper-install?machine="+l.machine, nil, &api)
		l.visit(machinePath+l.machine, "helper")
		var page struct {
			Panel, HasInstall bool
			Command           string
		}
		l.browser.eval(`({
			panel: !!document.querySelector('#ai-policy + .panel'),
			hasInstall: document.body.textContent.includes('install --machine'),
			command: document.querySelector('#ai-policy + .panel pre code')?.textContent || ''
		})`, &page)
		web = page.Command
		l.fact("role=%q helper=%s policy panel=%t page contains install --machine=%t",
			m.Effective.Role, m.Helper.State, page.Panel, page.HasInstall)
		l.fact("Web command bytes=%d API command bytes=%d shell=%s", len(web), len(api.Command), api.Shell)
		require(api.MachineID == l.machine && api.Command != "" && api.Shell == "sh", "invalid helper descriptor")
		require(page.Panel, "machine page missing AI policy panel")
		require(web != "", "machine page missing helper install command")
		if web == api.Command {
			break
		}
		require(attempt < 2 && time.Now().Unix() != start.Unix(), "Web and API helper commands differ")
	}
	l.fact("Web and API helper install commands match")
	// Ubuntu's umask 002 leaves ~/.config writable by the account's private
	// group. The helper must read the inbox through it (E14).
	command("chmod", "0775", agentConfig)
	l.fact("%s %s", agentConfig, strings.TrimSpace(string(command("stat", "-c", "%U:%G %a", agentConfig))))
	command("sh", "-c", web)
	// The first pass applies the role if the agent already wrote the bundle.
	s := status()
	require(s.Enabled && s.MachineID == l.machine && (s.State == "no_bundle" || s.State == "applied"), "helper status=%s enabled=%t", s.State, s.Enabled)
	for _, unit := range []string{pathUnit, timerUnit} {
		require(strings.TrimSpace(string(command("systemctl", "is-enabled", unit))) == "enabled", "%s not enabled", unit)
		command("systemctl", "is-active", "--quiet", unit)
	}
	l.fact("installed helper status=%s path and timer enabled", s.State)
	l.awaitPolicy("installed helper reported", func(m store.AIMachineReport) bool {
		return m.Helper.State == "no_bundle" || m.Helper.State == "applied"
	})
}

const agentConfig = "/home/sample-agent/.config"

// The device page's reason and next step for helper inbox_unsafe.
const inboxUnsafeStep = "The policy helper cannot read the AI policy folder safely: make the agent account or administrators the only owners and writers of that folder and each folder above it, with no links"

// E14: a second member of the agent's group makes the group-writable
// .config unsafe. The helper reports inbox_unsafe and writes nothing until
// the member leaves.
func (l *lab) e14() {
	l.baseline()
	managed := []string{settings, roleFile}
	before := make([][]byte, len(managed))
	for i, name := range managed {
		b, err := os.ReadFile(name)
		must(err)
		before[i] = b
	}
	command("gpasswd", "-a", "lab-user", "sample-agent")
	m := l.awaitPolicy("helper inbox_unsafe", func(m store.AIMachineReport) bool {
		return m.Helper.State == "rejected" && m.Helper.Error == "inbox_unsafe" &&
			m.Applied.State == "rejected" && m.Applied.Error == "inbox_unsafe"
	})
	l.fact("operator ai_policy %s", summary(m))
	l.visit(machinePath+l.machine, "inbox")
	applied := l.browser.text(`[...document.querySelectorAll('#ai-policy + .panel tr')].find(r=>r.cells[0].innerText==='Applied')?.cells[1].innerText.trim()||''`)
	l.fact("machine Applied cell=%q", applied)
	l.check(strings.Contains(applied, inboxUnsafeStep), "Applied cell=%q", applied)
	for i, name := range managed {
		after, err := os.ReadFile(name)
		must(err)
		l.check(bytes.Equal(before[i], after), "%s changed while the inbox was unsafe", name)
	}
	command("gpasswd", "-d", "lab-user", "sample-agent")
	m = l.baseline()
	l.fact("operator ai_policy %s", summary(m))
}

func denyName(n int) string {
	if n == 1 {
		return "lab-canary"
	}
	return fmt.Sprintf("lab-canary-%d", n)
}

func (l *lab) assign(mode string) {
	body := object{"scope_type": "machine", "scope_id": l.machine, "mode": mode}
	if mode == "role" {
		body["role"] = "lab-dev"
		body["role_revision"] = l.revision
	}
	p := l.preview("ai-role-assignments", body)
	body["expected_assignment_revision"] = p.Assignment
	l.login()
	l.api("ai-role-assignments", body, nil)
	l.fact("assigned mode=%s revision=%d", mode, l.revision)
}

func (l *lab) role() {
	revision := l.revision + 1
	var deny []object
	for i := 1; i <= revision; i++ {
		deny = append(deny, object{"name": denyName(i), "id": denyName(i)})
	}
	body := object{"draft": object{"schema": "ai-role/v1", "role": "lab-dev", "requirements": object{
		"mcp": object{"deny": deny}, "usage": object{"claude_code_metrics": true},
	}}}
	p := l.preview("ai-roles", body)
	require(p.Revision == revision, "role preview revision %d want %d", p.Revision, revision)
	body["expected_revision"] = p.Current
	l.login()
	l.api("ai-roles", body, nil)
	l.revision = revision
	l.fact("published lab-dev revision %d", revision)
	l.assign("role")
}

func (l *lab) claude(args ...string) string {
	l.fact("claude %s deadline=60s", strings.Join(args, " "))
	return strings.TrimSpace(string(command("runuser", append([]string{"-u", "lab-user", "--", "env", "HOME=/home/lab-user", "DISABLE_AUTOUPDATER=1", "/opt/lab-claude/node_modules/.bin/claude"}, args...)...)))
}

func (l *lab) control() {
	l.fact("claude --version %s", l.claude("--version"))
	l.claude("mcp", "add", "--scope", "user", "lab-canary", "--", "/bin/true")
	listed := strings.Contains(l.claude("mcp", "list"), "lab-canary")
	l.fact("control listed=%t", listed)
	l.check(listed, "control missing lab-canary")
}

func (l *lab) canary() {
	l.baseline()
	listed := strings.Contains(l.claude("mcp", "list"), "lab-canary")
	l.fact("deny listed=%t", listed)
	l.check(!listed, "denied lab-canary still listed")
}

var metrics = map[string]string{
	"CLAUDE_CODE_ENABLE_TELEMETRY":                      "1",
	"OTEL_METRICS_EXPORTER":                             "otlp",
	"OTEL_EXPORTER_OTLP_METRICS_PROTOCOL":               "http/json",
	"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT":               "http://127.0.0.1:19877/v1/metrics",
	"OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE": "delta",
	"OTEL_METRICS_INCLUDE_ACCOUNT_UUID":                 "false",
	"OTEL_METRICS_INCLUDE_REPOSITORY":                   "false",
}

func (l *lab) projection(cleanup bool) {
	var got struct {
		DeniedMcpServers  []struct{ ServerName string }
		Env               map[string]string
		CleanupPeriodDays int
	}
	must(json.Unmarshal(read(settings), &got))
	l.check(len(got.DeniedMcpServers) == l.revision, "deny entries=%d want %d", len(got.DeniedMcpServers), l.revision)
	for i, d := range got.DeniedMcpServers {
		l.check(d.ServerName == denyName(i+1), "deny entry %d want %s", i, denyName(i+1))
	}
	for k, v := range metrics {
		l.check(got.Env[k] == v, "managed env %s want %s", k, v)
	}
	if cleanup {
		l.check(got.CleanupPeriodDays == 30, "cleanupPeriodDays=%d want 30", got.CleanupPeriodDays)
	}
	l.fact("managed settings deny entries=%d metrics keys checked=%d cleanupPeriodDays=%d", len(got.DeniedMcpServers), len(metrics), got.CleanupPeriodDays)
}

func (l *lab) e1() {
	l.baseline()
	var report store.AIPolicyReport
	l.cli("ai_policy", &report)
	require(len(report.Machines) == 1, "operator expected one machine")
	m := report.Machines[0]
	l.fact("operator ai_policy %s", summary(m))
	l.check(m.MachineID == l.machine && inEffect(m), "operator receipts %s", summary(m))
	l.visit("/ai-policy", "policy")
	l.visit("/ai-policy/roles/lab-dev", "role")
	l.visit(machinePath+l.machine, "applied")
	state := l.browser.text(`[...document.querySelectorAll('#ai-policy + .panel tr')].find(r=>r.cells[0].innerText==='In effect')?.cells[1].innerText.trim()||''`)
	l.check(state == "In effect", "machine In effect cell=%q", state)
	for _, path := range []string{settings, roleFile} {
		mode := strings.TrimSpace(string(command("stat", "-c", "%u %a %F", path)))
		l.fact("%s %s", path, mode)
		l.check(mode == "0 644 regular file", "%s want root 0644 regular file", path)
	}
	l.projection(false)
	l.publishPolicy("compliance", "lab-ai", object{"rules": []object{{"kind": "ai_policy_in_effect"}, {"kind": "ai_policy_delivered"}}})
	l.assignPolicy("compliance", "lab-ai")
	var board struct {
		Machines []operator.ComplianceBoardMachine
	}
	l.api("compliance", nil, &board)
	require(len(board.Machines) == 1 && board.Machines[0].MachineID == l.machine, "missing compliance machine")
	c := board.Machines[0]
	results := map[string]string{}
	for _, r := range c.Results {
		results[string(r.Kind)] = string(r.Outcome)
	}
	l.fact("verdict=%s rules=%v", c.Verdict, results)
	l.check(c.PolicyID == "lab-ai" && c.Verdict == "compliant" && results["ai_policy_in_effect"] == "pass" && results["ai_policy_delivered"] == "pass", "lab-ai want compliant and both rules passing")
	l.visit("/machines/compliance", "compliance")
}
