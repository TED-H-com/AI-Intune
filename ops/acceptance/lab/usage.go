//go:build linux

package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func notifyLog() string {
	b, err := os.ReadFile("out/notify.log")
	if os.IsNotExist(err) {
		return ""
	}
	must(err)
	return string(b)
}

func (l *lab) usage(cli bool) (store.UsageMachine, string) {
	var report store.UsageReport
	var raw []byte
	if cli {
		raw = l.cli("usage", &report)
	} else {
		raw = l.api("usage?machine="+l.machine, nil, &report)
	}
	require(len(report.Machines) == 1 && report.Machines[0].MachineID == l.machine, "missing machine in usage report")
	return report.Machines[0], string(raw)
}

func (l *lab) e7() {
	l.wait("usage receiver listening", func() (bool, string) {
		m, _ := l.usage(false)
		if m.Receiver == nil {
			return false, "not reported"
		}
		return m.Receiver.State == "listening", m.Receiver.State
	})
	threshold := int64(1000)
	values := store.UsageAlertValues{DayZone: "UTC", Rate15mTokens: &threshold, StallRuns: 3, StallFailures: 3, StallHours: 6}
	var plan store.UsageAlertSettingsPreview
	l.api("usage-alerts/preview", values, &plan)
	l.login()
	l.api("usage-alerts", store.UsageAlertSettingsRequest{UsageAlertValues: values, ExpectedRevision: &plan.Current.Revision, PreviewDigest: plan.PreviewDigest, Reason: reason, Confirm: "USAGE ALERTS"}, nil)
	l.visit("/tenant/usage-alerts", "alerts")
	l.fact("rate_15m_tokens=1000 exporting 16 delta points every 15s")
	client := http.Client{Timeout: 10 * time.Second}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for n := 1; n <= 16; n++ {
		select {
		case <-ticker.C:
		case <-time.After(20 * time.Second):
			require(false, "OTLP tick timeout after %d posts", n-1)
		}
		at := time.Now()
		resp, err := client.Post("http://127.0.0.1:19877/v1/metrics", "application/json", bytes.NewReader(otlp(at)))
		must(err)
		resp.Body.Close()
		require(resp.StatusCode == 200, "OTLP post %d HTTP %d", n, resp.StatusCode)
		l.lastPost = at
		l.fact("OTLP post=%d input=100 HTTP 200", n)
	}
	l.wait("high rate and notification", func() (bool, string) {
		m, _ := l.usage(false)
		raises := notifications(notifyLog(), rateRaise)
		return m.Lights.Rate.State == "high" && len(raises) > 0, fmt.Sprintf("rate=%s tokens=%d raises=%d", m.Lights.Rate.State, m.Lights.Rate.Tokens15m, len(raises))
	})
	for _, cli := range []bool{false, true} {
		m, raw := l.usage(cli)
		if m.Claude.Counts != nil {
			l.fact("usage CLI=%t sessions=%d input=%d", cli, m.Claude.Counts.Sessions, m.Claude.Counts.InputUncached)
		}
		l.fact("usage CLI=%t state=%s rate=%s raw UUID=%t", cli, m.Claude.State, m.Lights.Rate.State, strings.Contains(raw, sessionID))
		l.check(!strings.Contains(raw, sessionID), "raw UUID in usage report")
		l.check(m.Lights.Rate.State == "high" && m.Claude.Counts != nil && m.Claude.Counts.InputUncached >= 1000 && m.Claude.Counts.Sessions == 1,
			"usage missing high rate, input tokens or one session")
	}
	// The session is counted by its keyed reference. The raw ID is stored
	// neither by the Hub nor in the agent's usage queue and upload state
	// (<cache>/usage, see docs/AI-POLICY.md).
	for _, dir := range []string{"/acceptance/state", "/home/sample-agent/.cache/clawctl/usage"} {
		hits := stored(dir, sessionID)
		l.fact("files under %s with the raw UUID: %d", dir, len(hits))
		l.check(len(hits) == 0, "raw UUID stored in %s", strings.Join(hits, ", "))
	}
	l.visit("/reports/usage", "usage-rate")
}

// stored lists the regular files under root that contain value.
func stored(root, value string) []string {
	var hits []string
	must(filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path)
		if err == nil && bytes.Contains(data, []byte(value)) {
			hits = append(hits, path)
		}
		return err
	}))
	return hits
}

func (l *lab) recoverRate() {
	deadline := l.lastPost.Add(55 * time.Minute)
	require(l.poll("rate recovery", deadline, 10*time.Second, func() (bool, string) {
		m, _ := l.usage(false)
		n := len(notifications(notifyLog(), rateRecovery))
		return n > 0 && m.Lights.Rate.State != "high", fmt.Sprintf("rate=%s tokens=%d recoveries=%d", m.Lights.Rate.State, m.Lights.Rate.Tokens15m, n)
	}), "rate recovery timeout")
	n := len(notifications(notifyLog(), rateRaise))
	l.check(n == 1, "rate raises=%d want one", n)
}

func runs(state string) {
	command("runuser", "-u", "sample-agent", "--", "python3", "-c", `
import pathlib, sqlite3, sys, time
root = pathlib.Path.home()/".openclaw"/"state"
root.mkdir(parents=True, exist_ok=True)
db = sqlite3.connect(root/"openclaw.sqlite")
status, job = sys.argv[1:]
with db:
    if status == "error":
        db.execute("CREATE TABLE cron_run_logs(job_id TEXT, ts INTEGER, status TEXT, summary TEXT, provider TEXT, model TEXT, total_tokens INTEGER)")
    now = int(time.time()*1000)
    for age in ([3, 2, 1] if status == "error" else [0]):
        db.execute("INSERT INTO cron_run_logs VALUES (?,?,?,?,?,?,?)",
            (job, now-age*60000, status, "lab", "anthropic", "claude-sonnet-5", 10))
db.close()
`, state, nightly)
}

func (l *lab) e8() {
	ref := jobRef(l.machine, nightly)
	runs("error")
	l.fact("three error runs expected reference=%s", ref)
	for _, recovery := range []bool{false, true} {
		what, pattern, suffix := "stall suspected and raise", stallRaise, ":"
		if recovery {
			runs("ok")
			what, pattern, suffix = "stall recovery", stallRecovery, " "
		}
		var messages []string
		l.wait(what, func() (bool, string) {
			m, _ := l.usage(false)
			messages = notifications(notifyLog(), pattern)
			stall := m.Lights.Stall
			return (stall.State == "suspected") != recovery && len(messages) > 0, fmt.Sprintf("stall=%s jobs=%d notifications=%d", stall.State, len(stall.Jobs), len(messages))
		})
		for _, cli := range []bool{false, true} {
			m, raw := l.usage(cli)
			jobs := m.Lights.Stall.Jobs
			l.fact("usage CLI=%t reference=%t raw job ID=%t", cli, slices.Contains(jobs, ref), strings.Contains(raw, nightly))
			if !recovery {
				l.check(slices.Contains(jobs, ref), "stall jobs missing %s", ref)
			}
			l.check(!strings.Contains(raw, nightly), "raw job ID in usage report")
		}
		for _, msg := range messages {
			l.check(strings.Contains(msg, "OpenClaw job "+ref+suffix), "%s missing %s", what, ref)
		}
		l.check(!strings.Contains(notifyLog(), nightly), "raw job ID in notify.log")
		l.visit("/reports/usage", "usage-stall")
		l.check(!strings.Contains(l.browser.text("document.body.innerText"), nightly), "raw job ID in Web usage report")
	}
}
