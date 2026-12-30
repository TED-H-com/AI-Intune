package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/docs/openapi"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/artifact/standardfixture"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/errlog"
	"github.com/TED-H-com/AI-Intune/internal/expect"
	"github.com/TED-H-com/AI-Intune/internal/localauth"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/report"
	"github.com/TED-H-com/AI-Intune/internal/rollout"
	"github.com/TED-H-com/AI-Intune/internal/settingpolicy"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/tailnet"
	"github.com/TED-H-com/AI-Intune/internal/totp"
	nethtml "golang.org/x/net/html"
)

// The public console demo (ops/pages/build-demo.py) is built from the pages
// exportDemoFleet writes. Every fact on them comes from a sample fleet seeded
// through the calls the Hub itself makes: agents enroll, check in and report
// through the Store calls of the agent API, and two local admin accounts sign
// in and make their changes through the console's own forms.

// demoAdmin is a local Hub account that signs in to the console.
type demoAdmin struct{ username, email string }

var demoAdmins = []demoAdmin{{"alex", "alex@example.com"}, {"jordan", "jordan@example.com"}}

const demoPassword = "sample fleet password 2026"

// demoDevice is one machine of the sample fleet as its agent reports it.
type demoDevice struct {
	name, os, arch string
	enrolled       time.Duration     // how long ago the agent enrolled
	lastSeen       time.Duration     // age of the last check-in; 0 means it never reported
	observationLag time.Duration     // how far observations and sign-in checks trail check-ins
	diskFreeGiB    int64             // of a 512 GiB disk
	channel        string            // set by an admin after enrollment
	tools          map[string]string // AI CLI name to the version the agent reads
	openclaw       string            // OpenClaw gateway version; empty when not installed
	hermes         bool              // runs the Hermes gateway
	signins        map[string]string // AI CLI name to sign-in status
}

var demoDevices = []demoDevice{
	{name: "build-runner-01", os: "linux", arch: "amd64", enrolled: 41 * 24 * time.Hour, lastSeen: time.Minute, diskFreeGiB: 212, channel: "canary",
		tools: map[string]string{"claude": "2.0.10", "codex": "0.155.1"}, openclaw: "2026.8.20", hermes: true,
		signins: map[string]string{"claude": "ok", "codex": "ok"}},
	{name: "build-runner-02", os: "linux", arch: "amd64", enrolled: 41 * 24 * time.Hour, lastSeen: 2 * time.Minute, diskFreeGiB: 188, channel: "canary",
		tools: map[string]string{"claude": "2.0.10", "codex": "0.155.1"}, openclaw: "2026.8.20",
		signins: map[string]string{"claude": "ok", "codex": "ok"}},
	{name: "build-runner-03", os: "linux", arch: "arm64", enrolled: 19 * 24 * time.Hour, lastSeen: time.Minute, diskFreeGiB: 296, channel: "canary",
		tools: map[string]string{"claude": "2.0.8", "codex": "0.155.1"}, openclaw: "2026.8.20",
		signins: map[string]string{"claude": "ok", "codex": "logged_out"}},
	{name: "research-mac-01", os: "darwin", arch: "arm64", enrolled: 33 * 24 * time.Hour, lastSeen: time.Minute, diskFreeGiB: 301, channel: "stable",
		tools:   map[string]string{"claude": "2.0.10", "codex": "0.155.1", "grok": "1.0.40", "agy": "1.2.14"},
		signins: map[string]string{"claude": "ok", "codex": "ok", "grok": "ok"}},
	{name: "research-mac-02", os: "darwin", arch: "arm64", enrolled: 12 * 24 * time.Hour, lastSeen: 3 * time.Minute, diskFreeGiB: 244, observationLag: 40 * time.Minute, channel: "stable",
		tools:   map[string]string{"claude": "2.0.10", "grok": "1.0.38", "agy": "1.2.14"},
		signins: map[string]string{"claude": "logged_out", "grok": "ok"}},
	{name: "design-mac-01", os: "darwin", arch: "amd64", enrolled: 27 * 24 * time.Hour, lastSeen: 2 * time.Minute, observationLag: 40 * time.Minute, diskFreeGiB: 140, channel: "stable",
		tools:   map[string]string{"claude": "2.0.10", "agy": "1.2.12"},
		signins: map[string]string{"claude": "ok"}},
	{name: "support-win-01", os: "windows", arch: "amd64", enrolled: 22 * 24 * time.Hour, lastSeen: time.Minute, diskFreeGiB: 158, channel: "stable",
		tools:   map[string]string{"claude": "2.0.10", "codex": "0.154.0"},
		signins: map[string]string{"claude": "ok", "codex": "ok"}},
	{name: "support-win-02", os: "windows", arch: "arm64", enrolled: 9 * 24 * time.Hour, lastSeen: 2 * time.Minute, diskFreeGiB: 121, channel: "stable",
		tools:   map[string]string{"claude": "2.0.10", "codex": "0.155.1"},
		signins: map[string]string{"claude": "ok", "codex": "logged_out"}},
	{name: "data-linux-01", os: "linux", arch: "amd64", enrolled: 38 * 24 * time.Hour, lastSeen: time.Minute, diskFreeGiB: 46, channel: "stable",
		tools: map[string]string{"claude": "2.0.10", "codex": "0.155.1"}, openclaw: "2026.8.20", hermes: true,
		signins: map[string]string{"claude": "ok", "codex": "ok"}},
	{name: "eval-linux-02", os: "linux", arch: "arm64", enrolled: 30 * 24 * time.Hour, lastSeen: 5 * time.Hour, diskFreeGiB: 46, channel: "stable",
		tools:   map[string]string{"claude": "2.0.8", "codex": "0.155.1"},
		signins: map[string]string{"claude": "ok"}},
	{name: "lab-mac-03", os: "darwin", arch: "arm64", enrolled: 2 * 24 * time.Hour},
	{name: "build-runner-legacy", os: "linux", arch: "amd64", enrolled: 90 * 24 * time.Hour, lastSeen: 6 * 24 * time.Hour, diskFreeGiB: 140,
		tools: map[string]string{"claude": "1.0.98"}},
}

// demoFleet is a console Server over a Store holding the sample fleet.
type demoFleet struct {
	t           *testing.T
	s           *Server
	st          *store.Store
	now         time.Time
	auth        *localauth.Authorizer
	credentials []string
	artifacts   string                        // the Hub's artifacts directory
	sessions    map[string]string             // admin username to session token
	machines    map[string]string             // display name to machine ID
	seq         map[string]int64              // display name to the agent's heartbeat sequence
	policies    map[string]*aipolicy.Verified // signed policy held by each agent
}

func newDemoFleet(t *testing.T) *demoFleet {
	t.Helper()
	// The Hub opens its database and seals TOTP secrets with the key file next
	// to it before it serves anything; do the same.
	dbPath := filepath.Join(t.TempDir(), "hub.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.ConfigureTOTPKey(dbPath); err != nil {
		t.Fatal(err)
	}
	s, err := New(st, "")
	if err != nil {
		t.Fatal(err)
	}
	artifacts := t.TempDir()
	s.SetArtifactsDir(artifacts)
	auth, err := localauth.New(st, false, "")
	if err != nil {
		t.Fatal(err)
	}
	f := &demoFleet{t: t, s: s, st: st, now: time.Now().UTC().Truncate(time.Second), auth: auth,
		artifacts: artifacts, sessions: map[string]string{}, machines: map[string]string{}, seq: map[string]int64{},
		policies: map[string]*aipolicy.Verified{}}
	// Give discovery a snapshot of the sample fleet, independent of the build
	// host. lab-mac-03 is online in the tailnet but its agent never reported.
	status := tailnet.Status{Available: true, ObservedAt: f.now}
	for i, d := range demoDevices {
		status.Peers = append(status.Peers, tailnet.Peer{Hostname: d.name, OS: d.os,
			IP: fmt.Sprintf("100.64.0.%d", i+1), Online: d.lastSeen < 10*time.Minute})
	}
	s.SetTailnetStatus(status)
	s.SetHubBase("https://hub.example.com")
	// The Hub loads its expectations and publishes the evidence policy at
	// startup, long before these devices enrolled.
	st.SetExpectations(expect.Load(""))
	if err := st.PublishExpectationsPolicy(f.now.Add(-120 * 24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.signInAdmins()
	// Open the disk finding while this device still reports.
	offline := f.device("eval-linux-02")
	f.enroll(offline)
	last := f.now.Add(-offline.lastSeen)
	for _, at := range []time.Time{last.Add(-6 * time.Minute), last} {
		if err := st.ReconcileFleet(at); err != nil {
			t.Fatal(err)
		}
	}
	for _, device := range demoDevices {
		if device.name != offline.name {
			f.enroll(device)
		}
	}
	f.seed()
	s.SetDailyReport(f.dailyReport, "08:00", true)
	return f
}

func (f *demoFleet) dailyReport(now time.Time, window time.Duration) (operator.DailyReportResult, error) {
	ov, err := f.st.Overview(now)
	if err != nil {
		return operator.DailyReportResult{}, err
	}
	quiet, decided, _, err := f.st.QuietDevices(now, ov.Machines)
	if err != nil {
		return operator.DailyReportResult{}, err
	}
	input := report.Input{
		Now: now, Since: now.Add(-window), FleetCounts: ov.DenominatorCounts(),
		Expected: ov.Expected, ReportingKnown: true, Reporting: ov.ReportingCount(),
	}
	for _, row := range ov.Machines {
		if !row.InDenominator() {
			continue
		}
		_, folded := quiet[row.MachineID]
		m := report.Machine{ID: row.MachineID, DisplayName: row.DisplayName, State: row.State,
			Reason: row.Reason, Findings: row.Findings, Quiet: folded, Decided: decided[row.MachineID]}
		if row.StateSince != nil {
			m.StateSince = *row.StateSince
		}
		input.Machines = append(input.Machines, m)
	}
	return operator.DailyReportResult{
		SchemaVersion: operator.DailyReportSchemaVersion, EvaluatedAt: now,
		Since: input.Since, WindowSeconds: int64(window / time.Second), Body: report.Render(input),
	}, nil
}

// signInAdmins creates the first admin as Hub setup does, adds the second
// one from the first one's account, enrolls both in TOTP and opens a session
// for each with a verified second factor.
func (f *demoFleet) signInAdmins() {
	t := f.t
	f.credentials = append(f.credentials, demoPassword)
	first, err := f.st.CreateFirstAdmin(demoAdmins[0].username, demoPassword)
	if err != nil {
		t.Fatal(err)
	}
	for i, admin := range demoAdmins {
		if i > 0 {
			if err := f.st.MutateHubUser("created", admin.username, admin.email, demoPassword, first.AccountID); err != nil {
				t.Fatal(err)
			}
		} else if err := f.st.MutateHubUser("email-changed", admin.username, admin.email, "", first.AccountID); err != nil {
			t.Fatal(err)
		}
		account, err := f.st.VerifyPassword(admin.username, demoPassword, "192.0.2.10")
		if err != nil {
			t.Fatal(err)
		}
		secret, err := f.st.BeginTOTPEnrollment(account.AccountID)
		if err != nil {
			t.Fatal(err)
		}
		f.credentials = append(f.credentials, secret)
		code, err := totp.Code(secret, time.Now().Unix()/30)
		if err != nil {
			t.Fatal(err)
		}
		recovery, err := f.st.ConfirmTOTP(account.AccountID, code)
		if err != nil {
			t.Fatal(err)
		}
		f.credentials = append(f.credentials, recovery...)
		if account, err = f.st.VerifyPassword(admin.username, demoPassword, "192.0.2.10"); err != nil {
			t.Fatal(err)
		}
		token, err := f.st.CreateSession(account, "192.0.2.10", "Mozilla/5.0", true)
		if err != nil {
			t.Fatal(err)
		}
		f.credentials = append(f.credentials, token)
		f.sessions[admin.username] = token
	}
}

// enroll redeems a one-time ticket the way an installed agent does, then
// sends the observation, check-ins and sign-in checks its agent would have
// sent by now.
func (f *demoFleet) enroll(d demoDevice) {
	t := f.t
	token, err := f.st.CreateEnrollToken(d.name, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	f.credentials = append(f.credentials, token)
	enrolledAt := f.now.Add(-d.enrolled)
	id, credential, err := f.st.RedeemEnrollToken(token, model.EnrollRequest{
		SchemaVersion: model.SchemaVersion, EnrollToken: token, Hostname: d.name,
		OS: d.os, Arch: d.arch, UnixUser: demoUser(d), AgentVersion: "0.1.0",
		MonitorOnlySupported: true, ExecutionPolicyV1: true,
	}, enrolledAt)
	if err != nil {
		t.Fatalf("enroll %s: %v", d.name, err)
	}
	f.credentials = append(f.credentials, credential)
	f.machines[d.name] = id
	if d.lastSeen == 0 {
		return
	}
	last := f.now.Add(-d.lastSeen)
	observed := last.Add(-d.observationLag)
	f.observe(d, d.openclaw, observed.Add(-time.Minute))
	for i := 5; i >= 0; i-- {
		f.checkin(d, last.Add(-time.Duration(i)*2*time.Minute))
	}
	var health []model.AuthHealth
	for _, cli := range slices.Sorted(maps.Keys(d.signins)) {
		health = append(health, model.AuthHealth{CLI: cli, Slot: 1, Account: d.name + "@example.com", Status: d.signins[cli]})
	}
	if len(health) > 0 {
		if err := f.st.RecordSigninHealth(id, health, observed); err != nil {
			t.Fatal(err)
		}
	}
}

// checkin records one heartbeat from d's agent. The agent echoes the digest
// of the settings the Hub handed it on its previous heartbeat, which is the
// digest of the settings the Hub resolves for it now.
func (f *demoFleet) checkin(d demoDevice, at time.Time) {
	f.t.Helper()
	id := f.machines[d.name]
	f.seq[d.name]++
	c := checkin(at)
	c.DeviceSyncV1 = true
	c.AIPolicyV1, c.AIFileRestoreV1 = true, true
	if policy := f.policies[d.name]; policy != nil {
		c.AIPolicy = &model.AIPolicyReport{State: model.AIPolicyStateActive, Digest: policy.Digest}
	}
	c.BootID = "boot-" + d.name
	c.AgentSeq = f.seq[d.name]
	c.DiskFreeBytes, c.DiskTotalBytes = d.diskFreeGiB<<30, 512<<30
	c.AgentStartedAt = f.now.Add(-d.enrolled)
	effective, err := f.st.ResolveMachineSettings(id)
	if err != nil {
		f.t.Fatal(err)
	}
	c.SettingsDigest = effective.Digest
	if c.SettingsDigest == "" {
		c.SettingsDigest = settingpolicy.MustDigest(effective.Settings)
	}
	answer, err := f.st.RecordCheckinAnswer(id, c, at)
	if err != nil {
		f.t.Fatalf("check-in %s: %v", d.name, err)
	}
	if answer.AIPolicy != nil {
		f.acceptAIPolicy(d, answer.AIPolicy, at)
	}
}

func demoUser(d demoDevice) string {
	switch d.os {
	case "darwin":
		return "researcher"
	case "windows":
		return "support"
	}
	return "builder"
}

// observe records one observation batch for d as its agent measures it, with
// the OpenClaw gateway at openclawVersion.
func (f *demoFleet) observe(d demoDevice, openclawVersion string, at time.Time) {
	f.t.Helper()
	user := demoUser(d)
	b := model.ObservationBatch{
		SchemaVersion: model.SchemaVersion, MeasuredAt: at,
		Identity: model.Identity{
			Hostname: d.name, OS: d.os, Arch: d.arch, UnixUser: user,
			MachineIDHint: demoHint(d.name), BootID: "boot-" + d.name,
		},
		Resources: model.Resources{
			DiskFreeBytes: d.diskFreeGiB << 30, DiskTotalBytes: 512 << 30,
			MemTotalBytes: 32 << 30, MemAvailableBytes: 19 << 30, CPUCount: 10,
		},
		Credentials: []model.Credential{},
		CLITools:    []model.CLITool{},
	}
	// The agent reports every AI CLI it watches, installed or not.
	for _, name := range []string{"claude", "codex", "grok", "gemini", "agy"} {
		tool := model.CLITool{Name: name, ProcessScan: model.ProcessScanComplete}
		if version, ok := d.tools[name]; ok {
			tool.Present, tool.OnPath, tool.Path = true, true, demoToolPath(d.os, user, name)
			tool.RealPath, tool.VersionReported = tool.Path, version
		}
		b.CLITools = append(b.CLITools, tool)
	}
	if openclawVersion == "" {
		b.CLITools = append(b.CLITools, model.CLITool{Name: "openclaw", ProcessScan: model.ProcessScanComplete})
	} else {
		home := "/home/" + user
		releases := home + "/.local/share/clawctl/openclaw/releases"
		running, matches := releases+"/"+openclawVersion, true
		started := at.Add(-26 * time.Hour)
		lastTask := at.Add(-9 * time.Minute)
		b.CLITools = append(b.CLITools, model.CLITool{
			Name: "openclaw", Present: true, OnPath: true, Path: home + "/.local/bin/openclaw",
			RealPath: running + "/dist/index.js", VersionReported: openclawVersion, ProcessScan: model.ProcessScanComplete, RunningPID: 2417,
			RunningExe: home + "/.local/share/clawctl/node/bin/node", RunningScript: running + "/dist/index.js",
		})
		b.OpenClaw = model.OpenClaw{
			Present: true, CLIVersion: openclawVersion, GatewayVersion: openclawVersion,
			Install: &model.OpenClawInstall{
				UnitFound: true, MainPID: 2417, ProcessMatchesUnit: &matches, ActiveEnterAt: &started,
				NodePath: home + "/.local/share/clawctl/node/bin/node", RunningDir: running,
				RunningDirExists: true, RunningDirVersion: openclawVersion, NodeVersion: "24.15.0",
				ReleasesDir: releases, ReleasesPresent: true, CurrentLink: releases + "/current",
				DiskFreeBytes: d.diskFreeGiB << 30,
			},
			DB: &model.OpenClawDB{
				Present: true, Layout: "consolidated", Path: home + "/.openclaw/state/openclaw.sqlite",
				LastTaskEndedAt: &lastTask, TaskRunRows: 1840,
			},
		}
		b.Systemd = append(b.Systemd, model.Unit{Name: "openclaw-gateway.service", Present: true, Measured: true, ActiveState: "active", SubState: "running", MainPID: 2417})
		token, err := f.st.CurrentWorkloadPolicyToken(d.name)
		if err != nil {
			f.t.Fatal(err)
		}
		f.credentials = append(f.credentials, token)
		b.WorkloadPolicyToken = token
	}
	if d.hermes {
		b.Systemd = append(b.Systemd, model.Unit{Name: "hermes-gateway.service", Present: true, Measured: true, ActiveState: "active", SubState: "running"})
	}
	f.observeAI(d, &b)
	if err := f.st.RecordObservation(f.machines[d.name], b, at); err != nil {
		f.t.Fatalf("observation %s: %v", d.name, err)
	}
}

func demoToolPath(osName, user, name string) string {
	switch osName {
	case "windows":
		return `C:\Users\` + user + `\AppData\Roaming\npm\` + name + ".cmd"
	case "darwin":
		return "/opt/homebrew/bin/" + name
	}
	return "/home/" + user + "/.local/bin/" + name
}

// demoHint is a stable machine-id hint per device name, so no two sample
// devices look like one cloned machine.
func demoHint(name string) string {
	const hex = "0123456789abcdef"
	sum := 0
	hint := make([]byte, 12)
	for i := range hint {
		for _, c := range name {
			sum = sum*31 + int(c) + i
		}
		hint[i] = hex[(sum%16+16)%16]
	}
	return string(hint)
}

// seed has the two admins make the changes a small team makes in its first
// weeks, through the console's own review and apply forms, and has the
// agents answer the jobs those changes create the way they answer the Hub.
func (f *demoFleet) seed() {
	t := f.t
	for _, d := range demoDevices {
		if d.channel != "" {
			admin := "alex"
			if d.channel == "canary" {
				admin = "jordan"
			}
			f.setChannel(admin, d.name, d.channel)
		}
	}
	f.retire("alex", "build-runner-legacy", "Replaced by build-runner-03")
	f.seedAIPolicy()

	// Configuration and compliance: one policy each, assigned by channel.
	f.publishPolicy("alex", "/machines/configuration", url.Values{
		"policy_id": {"standard-intervals"}, "checkin_interval_seconds": {"120"},
		"observation_interval_seconds": {"600"}, "reason": {"Same check-in rhythm for every device"},
	})
	f.publishPolicy("jordan", "/machines/compliance", url.Values{
		"policy_id": {"disk-floor"}, "rule_disk_free_min_percent": {"on"}, "min_free_percent": {"10"},
		"reason": {"Builds fail below ten percent free disk"},
	})
	for _, channel := range []string{"stable", "canary"} {
		f.assignPolicy("alex", "/machines/configuration", "standard-intervals", channel)
		f.assignPolicy("jordan", "/machines/compliance", "disk-floor", channel)
	}

	// Every device still reporting checks in once more and picks the
	// assigned settings up from the Hub's answer. The runners also
	// acknowledge the signed policy and report their file checks.
	for _, d := range demoDevices {
		if d.lastSeen > 0 && d.lastSeen < 10*time.Minute {
			f.checkin(d, time.Now().UTC())
			if f.policies[d.name] != nil {
				f.observe(d, d.openclaw, time.Now().UTC())
			}
		}
	}

	// Apps: the Hub's fetched artifacts become Store packages and the
	// Default AI CLIs profiles, assigned to two devices.
	node := writeCatalogWebArtifact(t, f.artifacts, "node-runtime", "24.15.0", "")
	openclaw := writeCatalogWebArtifact(t, f.artifacts, "openclaw", "2026.9.2", ">=24.15.0 <25")
	for _, pkg := range []struct{ name, sha, node string }{
		{"node-runtime@24.15.0", node.SHA256, ""}, {"openclaw@2026.9.2", openclaw.SHA256, node.Version},
	} {
		review := f.post("jordan", "/apps/store/packages/preview", url.Values{
			"artifact_sha256": {pkg.sha}, "node_runtime_version": {pkg.node}, "reason": {"Pin for the canary rollout"},
		})
		f.expectRedirect(f.submit("jordan", review, "/apps/store/packages", url.Values{"confirm_package": {pkg.name}}))
	}
	for name, version := range map[string]string{
		"claude-code": "2.0.10", "codex": "0.155.1", "grok": "1.0.40", "antigravity": "1.2.14", "bat-server": "3.2.10",
	} {
		standardfixture.Write(t, f.artifacts, name, version)
	}
	review := f.post("alex", "/apps/profiles/default-preview", url.Values{"reason": {"Standard AI CLIs for new devices"}})
	f.expectOK(f.submit("alex", review, "/apps/profiles/default", url.Values{"confirm_profile_set": {operator.DefaultProfileSetID}}))
	for _, name := range []string{"research-mac-01", "support-win-02"} {
		profile := operator.DefaultProfileSetID + "-" + f.device(name).os + "@1"
		review := f.post("alex", "/apps/profile-assignments/preview", url.Values{
			"machine_id": {f.machines[name]}, "profile": {profile}, "reason": {"New starter device"},
		})
		f.expectRedirect(f.submit("alex", review, "/apps/profile-assignments", url.Values{"confirm_name": {name}}))
	}
	// support-win-02's agent takes its first install job and cannot create
	// the release directory under its profile, as a locked-down Windows
	// account answers.
	f.agentFailsStage("support-win-02")

	// OpenClaw 2026.9.2 goes to the canary channel one device at a time.
	f.deployOpenClaw(openclaw.SHA256)

	// Diagnostics: one finished and one still running.
	f.agentJob(f.diagnosticJob("jordan", "support-win-01"), true, model.JobVerificationRequest{
		RuleID: "noop", Command: "true", StdoutExcerpt: "Job verification completed.", Passed: true,
	})
	f.agentJob(f.diagnosticJob("jordan", "design-mac-01"), false)
	f.seedAttention()
	f.seedErrors()
}

func (f *demoFleet) seedAttention() {
	// Observe the same findings on both sides of the five-minute opening delay.
	for _, at := range []time.Time{f.now.Add(-6 * time.Minute), f.now} {
		if err := f.st.ReconcileFleet(at); err != nil {
			f.t.Fatal(err)
		}
	}
	// The tracker assigns IDs in no particular order. Select by device and finding.
	for _, d := range []struct{ device, code, choice, reason string }{
		{"design-mac-01", "agent.observation-stale", "acknowledged:28800", "A diagnostic job is running."},
		{"lab-mac-03", "reachability.never-reported", "deferred:1209600", "The lab team will finish setup next week."},
	} {
		items, _, _, err := f.st.ListFindings(f.now, store.FindingFilter{Machine: d.device, Code: d.code, Status: "needs-action"})
		if err != nil || len(items) != 1 {
			f.t.Fatalf("%s %s: got %d findings, want one: %v", d.device, d.code, len(items), err)
		}
		review := f.post("alex", "/attention/decision-preview", url.Values{
			"item_ids": {fmt.Sprint(items[0].ItemID)}, "choice": {d.choice}, "reason": {d.reason},
		})
		f.expectRedirect(f.submit("alex", review, "/attention/decisions", nil))
	}

	// The sync supplies fresh evidence. The next pass starts the clearing delay.
	d := f.device("research-mac-02")
	base := "/machines/" + f.machines[d.name] + "/device-sync"
	review := f.post("alex", base+"-preview", url.Values{"timeout": {"60"}, "reason": {"Refresh device data"}})
	rec := f.submit("alex", review, base+"-jobs", url.Values{"confirm": {d.name}})
	f.expectRedirect(rec)
	syncJob := strings.TrimPrefix(rec.Header().Get("Location"), "/jobs/")
	if result := f.agentJob(syncJob, true, model.JobVerificationRequest{
		RuleID: model.DeviceSyncVerificationRuleID, Command: model.DeviceSyncVerificationCommand,
		StdoutExcerpt: model.DeviceSyncVerificationStdout, Passed: true,
	}); result != deploy.Succeeded {
		f.t.Fatalf("device sync state %s", result)
	}
	now := f.st.Now().UTC().Truncate(time.Second)
	f.observe(d, d.openclaw, now)
	if err := f.st.ReconcileFleet(now); err != nil {
		f.t.Fatal(err)
	}
}

func (f *demoFleet) seedErrors() {
	f.s.operator.SetErrorIngestEnabled(true)
	type sample struct {
		device            string
		minutesAgo, count int
	}
	var batch []errlog.Record
	for _, group := range []struct {
		component, code, message string
		context                  map[string]any
		records                  []sample
	}{
		{"agent.sync", "upload.timeout", "The Hub did not respond before the upload timed out.",
			map[string]any{"timeout_seconds": 30}, []sample{{"build-runner-01", 52, 3}, {"design-mac-01", 38, 2}, {"build-runner-01", 17, 2}}},
		{"agent.inventory", "scan.timeout", "The process scan exceeded its time limit.",
			map[string]any{"timeout_seconds": 10}, []sample{{"design-mac-01", 32, 2}, {"design-mac-01", 12, 2}}},
		{"agent.storage", "snapshot.write", "Saving the disk snapshot would exceed the cache quota.",
			map[string]any{"quota_mib": 256}, []sample{{"data-linux-01", 24, 1}, {"data-linux-01", 4, 1}}},
	} {
		for _, r := range group.records {
			record := errlog.Record{
				MachineID: f.machines[r.device], TS: f.now.Add(-time.Duration(r.minutesAgo) * time.Minute),
				Component: group.component, Code: group.code, Msg: group.message, Level: "error", Version: "0.1.0",
				Fingerprint: errlog.Fingerprint(group.component, group.code, group.message), Count: r.count, Context: group.context,
			}
			safe, ok := record.Sanitized()
			if !ok || !safe.Valid() || safe.MachineID == "" {
				f.t.Fatalf("invalid sample error for %s", r.device)
			}
			batch = append(batch, safe)
		}
	}
	result, err := f.st.InsertErrors(f.t.Context(), batch)
	if err != nil || result.Inserted != int64(len(batch)) {
		f.t.Fatalf("stored %d of %d sample errors: %v", result.Inserted, len(batch), err)
	}
}

func (f *demoFleet) device(name string) demoDevice {
	for _, d := range demoDevices {
		if d.name == name {
			return d
		}
	}
	f.t.Fatalf("no sample device %s", name)
	return demoDevice{}
}

func (f *demoFleet) post(admin, path string, form url.Values) string {
	f.t.Helper()
	rec := f.request(admin, http.MethodPost, path, form, "en")
	f.expectOK(rec)
	return rec.Body.String()
}

func (f *demoFleet) expectOK(rec *httptest.ResponseRecorder) {
	f.t.Helper()
	if rec.Code != http.StatusOK {
		f.t.Fatalf("status %d:\n%s", rec.Code, tail(rec.Body.String(), 3000))
	}
}

func (f *demoFleet) expectRedirect(rec *httptest.ResponseRecorder) {
	f.t.Helper()
	if rec.Code != http.StatusSeeOther {
		f.t.Fatalf("status %d:\n%s", rec.Code, tail(rec.Body.String(), 3000))
	}
}

func (f *demoFleet) setChannel(admin, name, channel string) {
	id := f.machines[name]
	body := f.request(admin, http.MethodGet, "/machines/"+id+"?section=actions", nil, "en").Body.String()
	f.expectRedirect(f.submit(admin, body, "/machines/"+id+"/channel", url.Values{
		"channel": {channel}, "confirm": {name},
	}))
}

func (f *demoFleet) retire(admin, name, reason string) {
	id := f.machines[name]
	review := f.post(admin, "/machines/"+id+"/lifecycle-preview", url.Values{
		"desired_state": {"retired"}, "expected_revision": {"0"}, "reason": {reason},
	})
	f.expectRedirect(f.submit(admin, review, "/machines/"+id+"/retire", url.Values{"confirm": {name}}))
}

// publishPolicy reviews and publishes a configuration or compliance policy
// from the page at base.
func (f *demoFleet) publishPolicy(admin, base string, form url.Values) {
	review := f.post(admin, base+"/policy-preview", form)
	values := url.Values{"confirm_policy_id": {form.Get("policy_id")}}
	for key, value := range form {
		values[key] = value
	}
	f.expectRedirect(f.submit(admin, review, base+"/policies", values))
}

func (f *demoFleet) assignPolicy(admin, base, policyID, channel string) {
	review := f.post(admin, base+"/assignment-preview", url.Values{
		"scope": {"channel"}, "scope_id": {channel}, "policy_id": {policyID},
		"policy_revision": {"1"}, "reason": {"Every " + channel + " device"},
	})
	f.expectRedirect(f.submit(admin, review, base+"/assignments", url.Values{"confirm_scope_id": {channel}}))
}

func (f *demoFleet) diagnosticJob(admin, name string) string {
	id := f.machines[name]
	review := f.post(admin, "/machines/"+id+"/diagnostic-noop-preview", url.Values{
		"timeout": {"90"}, "reason": {"Check the job path after the agent update"},
	})
	rec := f.submit(admin, review, "/machines/"+id+"/diagnostic-noop-jobs", url.Values{"confirm": {name}})
	f.expectRedirect(rec)
	return strings.TrimPrefix(rec.Header().Get("Location"), "/jobs/")
}

// deployOpenClaw creates the canary deployment through the console, one
// device per batch. The first device's agent installs and verifies the
// release, Jordan continues past the canary hold, the second device does
// the same, and the third waits for its agent to pick up the job.
func (f *demoFleet) deployOpenClaw(sha string) {
	review := f.post("jordan", "/deployments/preview", url.Values{
		"channel": {"canary"}, "version": {"2026.9.2"}, "artifact_sha256": {sha},
		"batch_size": {"1"}, "execution_timeout_seconds": {"600"}, "irreversible": {"false"},
		"reason": {"Gateway fix for stalled cron runs"},
	})
	f.expectOK(f.submit("jordan", review, "/deployments", url.Values{
		"confirm_channel": {"canary"}, "confirm_version": {"2026.9.2"},
	}))
	for round := 0; round < 2; round++ {
		views, err := f.st.RunningDeployments(time.Now().UTC())
		if err != nil || len(views) != 1 {
			f.t.Fatalf("running deployments: %d %v", len(views), err)
		}
		view := views[0]
		var target store.DeploymentTarget
		for _, candidate := range view.Targets {
			if candidate.BatchNo == view.OpenedBatch && candidate.JobID != "" {
				target = candidate
			}
		}
		d := f.device(target.DisplayName)
		f.agentJob(target.JobID, true, f.openclawVerifications(d, "2026.9.2")...)
		f.observe(d, "2026.9.2", time.Now().UTC())
		if round == 0 {
			body := f.request("jordan", http.MethodGet, "/deployments/"+view.DeploymentID, nil, "en").Body.String()
			review := f.submit("jordan", body, "/deployments/"+view.DeploymentID+"/continue-preview", url.Values{
				"reason": {"Canary device verified"},
			})
			f.expectOK(review)
			f.expectOK(f.submit("jordan", review.Body.String(), "/deployments/"+view.DeploymentID+"/continue",
				url.Values{"confirm_channel": {"canary"}}))
		}
	}
}

// openclawVerifications are the four checks the agent's OpenClaw executor
// reports after it switches the gateway to a new release.
func (f *demoFleet) openclawVerifications(d demoDevice, version string) []model.JobVerificationRequest {
	home := "/home/" + demoUser(d)
	node := home + "/.local/share/clawctl/node/bin/node"
	index := home + "/.local/share/clawctl/openclaw/releases/" + version + "/dist/index.js"
	return []model.JobVerificationRequest{
		{RuleID: "unit_execstart", Command: "systemctl --user show openclaw-gateway.service -p ActiveState -p MainPID -p ExecStart",
			StdoutExcerpt: "ActiveState=active\nMainPID=2588\nExecStart=" + node + " " + index + " gateway", Passed: true},
		{RuleID: "health", Command: "GET http://127.0.0.1:18789/health", StdoutExcerpt: `{"ok":true}`, Passed: true},
		{RuleID: "process_cmdline", Command: "/proc/2588/cmdline", StdoutExcerpt: "MainPID=2588\n" + node + " " + index + " gateway", Passed: true},
		{RuleID: "version", Command: node + " " + index + " --version", StdoutExcerpt: version, Passed: true},
	}
}

var demoStageCommands = map[string]string{
	"antigravity": "create Antigravity releases", "bat-server": "create BAT Server releases",
	"claude-code": "create Claude Code releases", "codex": "create Codex releases",
	"grok": "create Grok releases", "node-runtime": "create Node runtime releases",
}

// agentFailsStage has the named device's agent poll for its next job and
// fail at the first step of the install, as the package executors report it.
func (f *demoFleet) agentFailsStage(name string) {
	t := f.t
	job, ok, err := f.st.NextJobForMachine(f.machines[name])
	if err != nil || !ok {
		t.Fatalf("next job for %s: %v %v", name, ok, err)
	}
	desired, err := f.st.DesiredState(job.DesiredID)
	if err != nil {
		t.Fatal(err)
	}
	command, ok := demoStageCommands[desired.ResourceKind]
	if !ok {
		t.Fatalf("no stage command for %s", desired.ResourceKind)
	}
	dir := `C:\Users\` + demoUser(f.device(name)) + `\.local\share\clawctl\` + desired.ResourceKind + `\releases`
	if state := f.agentJob(job.JobID, true, model.JobVerificationRequest{
		RuleID: "stage", Command: command, ExitCode: 1,
		StderrExcerpt: "mkdir " + dir + ": Access is denied.", Passed: false,
	}); state != deploy.Failed {
		t.Fatalf("%s install job ended %s, want failed", name, state)
	}
}

// agentJob plays one job through the Store calls behind the agent job API:
// claim, the start event, the executor's verifications and, when finish is
// set, the finish event and the Hub's verdict on /complete followed by one
// pass of the Hub's deployment driver.
func (f *demoFleet) agentJob(jobID string, finish bool, verifications ...model.JobVerificationRequest) deploy.JobState {
	t := f.t
	t.Helper()
	job, err := f.st.Job(jobID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	token, err := f.st.ClaimJob(jobID, job.MachineID, now, 2*time.Minute)
	if err != nil {
		t.Fatalf("claim %s: %v", jobID, err)
	}
	f.credentials = append(f.credentials, token)
	f.agentPhase(job, token, 1, "start", deploy.Start)
	for _, v := range verifications {
		if err := f.st.RecordVerification(jobID, job.MachineID, token, v.RuleID, v.Command, v.ExitCode,
			v.StdoutExcerpt, v.StderrExcerpt, v.Passed, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}
	if !finish {
		return deploy.Running
	}
	f.agentPhase(job, token, 2, "finish", deploy.FinishWork)
	now = time.Now().UTC()
	state, err := f.st.MarkSucceededIfVerified(jobID, now)
	if errors.Is(err, store.ErrVerificationFailed) {
		if err := f.st.FailJob(jobID, job.Irreversible, now); err != nil {
			t.Fatal(err)
		}
		job, err = f.st.Job(jobID)
		state = job.State
	}
	if err != nil {
		t.Fatalf("complete %s: %v", jobID, err)
	}
	f.advanceDeployments(now)
	return state
}

func (f *demoFleet) agentPhase(job store.Job, token string, seq int, phase string, ev deploy.Event) {
	now := time.Now().UTC()
	if _, err := f.st.AppendJobEventWithReplay(job.JobID, job.MachineID, token, seq, phase, `{}`, now, now); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.st.AdvanceJobByAgent(job.JobID, job.MachineID, token, ev, now); err != nil {
		f.t.Fatalf("%s %s: %v", phase, job.JobID, err)
	}
}

// advanceDeployments makes the decisions the Hub's deployment driver makes
// after a job ends: pause a batch with a failure, hold after the canary
// batch, open the next batch or finish.
func (f *demoFleet) advanceDeployments(now time.Time) {
	t := f.t
	views, err := f.st.RunningDeployments(now)
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range views {
		var current []rollout.JobState
		for _, target := range view.Targets {
			if target.JobID != "" && target.BatchNo == view.OpenedBatch {
				current = append(current, rollout.JobState{MachineID: target.MachineID, State: target.JobState})
			}
		}
		decision := rollout.Decide(current, view.OpenedBatch < view.TotalBatches)
		switch {
		case decision.Action == rollout.Pause:
			if _, err := f.st.SetDeploymentState(view.DeploymentID, store.DeploymentRunning, store.DeploymentPaused, now); err != nil {
				t.Fatal(err)
			}
			if err := f.st.RecordHubEvent(store.HubDeploymentPaused, fmt.Sprintf("deployment %s paused after batch %d failed; machines=%s",
				view.DeploymentID, view.OpenedBatch, strings.Join(decision.StuckMachineIDs, ",")), now); err != nil {
				t.Fatal(err)
			}
		case decision.Action == rollout.OpenNext && view.PauseAfterCanary && view.OpenedBatch == 1:
			if _, err := f.st.SetDeploymentState(view.DeploymentID, store.DeploymentRunning, store.DeploymentPaused, now); err != nil {
				t.Fatal(err)
			}
			if err := f.st.RecordHubEvent(store.HubDeploymentCanaryHeld, fmt.Sprintf(
				"deployment %s canary batch succeeded; expansion waits for an explicit Continue", view.DeploymentID), now); err != nil {
				t.Fatal(err)
			}
		case decision.Action == rollout.OpenNext:
			if _, err := f.st.OpenDeploymentBatch(view.DeploymentID, view.OpenedBatch+1, now); err != nil {
				t.Fatal(err)
			}
		case decision.Action == rollout.Finish:
			if _, err := f.st.SetDeploymentState(view.DeploymentID, store.DeploymentRunning, store.DeploymentFinished, now); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// request sends one console request as a signed-in admin, through the same
// local-account authorizer the Hub runs before the console sees a request.
func (f *demoFleet) request(admin, method, path string, form url.Values, acceptLanguage string) *httptest.ResponseRecorder {
	f.t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, body)
	req.RemoteAddr = "192.0.2.10:52100"
	req.Header.Set("User-Agent", "Mozilla/5.0")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if acceptLanguage != "" {
		req.Header.Set("Accept-Language", acceptLanguage)
	}
	req.AddCookie(&http.Cookie{Name: localauth.CookieName(false), Value: f.sessions[admin]})
	required := operatorauth.View
	if method != http.MethodGet {
		required = operatorauth.Admin
	}
	authorized, decision := f.auth.Authorize(req, required)
	if !decision.Allowed {
		f.t.Fatalf("%s %s as %s: %+v", method, path, admin, decision)
	}
	mux := http.NewServeMux()
	f.s.Routes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, authorized)
	return rec
}

// page renders one console page for the first admin.
func (f *demoFleet) page(path, acceptLanguage string) string {
	f.t.Helper()
	rec := f.request(demoAdmins[0].username, http.MethodGet, path, nil, acceptLanguage)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "</html>") {
		f.t.Fatalf("GET %s = %d:\n%s", path, rec.Code, tail(rec.Body.String(), 2000))
	}
	return rec.Body.String()
}

var demoHiddenInput = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)"`)

// submit posts the form whose action is action on body, with its hidden
// fields and the given values, the way a browser submits a review page.
func (f *demoFleet) submit(admin, body, action string, values url.Values) *httptest.ResponseRecorder {
	f.t.Helper()
	start := strings.Index(body, `action="`+action+`"`)
	if start < 0 {
		f.t.Fatalf("no form posts to %s:\n%s", action, tail(body, 2000))
	}
	formHTML := body[start:]
	formHTML = formHTML[:strings.Index(formHTML, "</form>")]
	form := url.Values{}
	for _, m := range demoHiddenInput.FindAllStringSubmatch(formHTML, -1) {
		form.Set(html.UnescapeString(m[1]), html.UnescapeString(m[2]))
	}
	for key, value := range values {
		form[key] = value
	}
	return f.request(admin, http.MethodPost, action, form, "en")
}

// Name is the stem of a bilingual page or the filename of a shared download.
// Only the featured machine is listed on the index.
type demoPage struct {
	Name, Route string
	Listed      bool
}

// demoFeaturedDevice is the machine the demo index opens.
const demoFeaturedDevice = "build-runner-01"

func (f *demoFleet) pages() []demoPage {
	pages := []demoPage{
		{"dashboard", "/", true},
		{"attention", "/attention", true},
		{"devices", "/machines", true},
		{"device", "/machines/" + f.machines[demoFeaturedDevice], true},
		{"enrollment", "/machines/enrollment", true},
		{"configuration", "/machines/configuration", true},
		{"compliance", "/machines/compliance", true},
		{"ai-policy", aiPolicyBack, true},
		{"ai-role", aiRolePath(demoAIRole), false},
		{"updates", "/updates", true},
		{"apps", "/apps", true},
		{"deployments", "/deployments", true},
		{"jobs", "/jobs", true},
		{"reports", "/reports", true},
		{"error-records", "/reports/errors", true},
		{"usage", "/reports/usage", true},
		{"usage-alerts", usageAlertsBack, false},
		{"software", "/reports/software", true},
		{"install", "/reports/install", true},
		{"update-report", "/reports/updates", true},
		{"changes", "/reports/changes", true},
		{"daily-report", dailyReportPath, false},
		{"audit", "/audit", true},

		{"diagnostics", "/machines/diagnostics", false},
		{"loops", "/attention/loops", false},
		{"join", "/machines/join", false},
		{"host-profile", "/machines/host-profile", false},
		{"readiness", "/readiness", false},
		{"registry-cleanup", "/machines/lifecycle", false},
		{"retired", "/machines?lifecycle=retired", false},
		{"update-rings", updateRingsBack, false},
		{"signins", "/signins", false},
		{"tailnet", "/settings/tailnet", false},
		{"checks", "/checks", false},
		{"tickets", "/reports/tickets", false},
		{"enrollment-report", "/reports/enrollment", false},
		{"profile-report", "/reports/profile", false},
		{"maintenance", "/tenant/maintenance", false},
		{"offline-alerts", offlineAlertsBack, false},
		{"channels", "/channels", false},
		{"disk-policies", diskPoliciesBack, false},
		{"disk-cleanup", diskCleanBack, false},
		{"approvals", diskApprovalsBack, false},
		{"disk-alerts", "/tenant/disk-alerts", false},
		{"schedules", schedulesBack, false},
		{"new-schedule", schedulesBack + "/new", false},
		{"certificates", "/tenant/certificates", false},
		{"secrets", "/secrets", false},
		{"verifiers", verifiersBack, false},
		{"data-disclosure", "/tenant/data", false},
		{"api-reference", apiReferencePath, false},
		{"network-requirements", networkRequirementsPath, false},
	}
	summary, err := f.s.operator.ErrorSummary(f.t.Context(), operator.ErrorReportRequest{})
	if err != nil {
		f.t.Fatal(err)
	}
	for _, row := range summary.Rows {
		pages = append(pages, demoPage{"error-records-" + row.Fingerprint.Text, row.RecordsURL, false})
	}
	machines, err := f.st.ListMachines()
	if err != nil {
		f.t.Fatal(err)
	}
	for _, m := range machines {
		name, route := "device-"+strings.ToLower(m.DisplayName), "/machines/"+m.MachineID
		if m.DisplayName != demoFeaturedDevice {
			pages = append(pages, demoPage{name, route, false})
		}
		for _, sub := range []string{"disk", "quarantine", "timeline", "data"} {
			pages = append(pages, demoPage{name + "-" + sub, route + "/" + sub, false})
		}
	}
	jobs, err := f.st.ListJobs("", math.MaxInt)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, job := range jobs {
		pages = append(pages, demoPage{"job-" + short(job.JobID, 12), "/jobs/" + job.JobID, false})
	}
	artifacts, err := f.s.operator.ListArtifacts(operator.ArtifactListRequest{}, f.st.Now())
	if err != nil {
		f.t.Fatal(err)
	}
	for _, item := range artifacts.Items {
		pages = append(pages, demoPage{"artifact-" + short(item.ArtifactID, 12), "/apps/artifacts/" + item.ArtifactID, false})
	}
	rings, err := f.st.UpdateRings()
	if err != nil {
		f.t.Fatal(err)
	}
	for _, ring := range rings {
		pages = append(pages, demoPage{"update-ring-" + ring.RingID, updateRingsBack + "/" + ring.RingID, false})
	}
	views, err := f.st.RunningDeployments(time.Now().UTC())
	if err != nil || len(views) != 1 {
		f.t.Fatalf("running deployments: %d %v", len(views), err)
	}
	pages = append(pages, demoPage{"deployment", "/deployments/" + views[0].DeploymentID, false})
	return pages
}

// Downloads share a single file across languages. Take the device IDs
// from the corresponding pages, including the retired device.
func demoDownloads(pages []demoPage) []demoPage {
	files := []demoPage{{"operator-v1.json", apiDocumentPath, false}}
	for _, report := range []string{"usage", "software", "install", "updates", "tickets", "enrollment", "profile"} {
		files = append(files, demoPage{report + ".csv", "/reports/" + report + ".csv", false})
	}
	for _, p := range pages {
		if strings.HasPrefix(p.Route, "/machines/") && (strings.HasSuffix(p.Route, "/timeline") || strings.HasSuffix(p.Route, "/data")) {
			files = append(files, demoPage{p.Name + ".csv", p.Route + ".csv", false})
		}
	}
	return files
}

// Follow views, filters and pagination only on the console paths we export.
// The Hub supplies the exact query, including any cursor or time window.
// Section links share the same HTML and each CSV route has one snapshot.
func demoQueryPages(page demoPage, body string, known map[string]string) []demoPage {
	var extra []demoPage
	z := nethtml.NewTokenizer(strings.NewReader(body))
	for token := z.Next(); token != nethtml.ErrorToken; token = z.Next() {
		if token != nethtml.StartTagToken {
			continue
		}
		tag := z.Token()
		if tag.Data != "a" {
			continue
		}
		for _, attr := range tag.Attr {
			if attr.Key != "href" {
				continue
			}
			link, _, _ := strings.Cut(attr.Val, "#")
			path, query, _ := strings.Cut(link, "?")
			if query == "" || strings.HasPrefix(query, "section=") || strings.HasSuffix(path, ".csv") {
				continue
			}
			if path == "" {
				path, _, _ = strings.Cut(page.Route, "?")
			}
			route := path + "?" + query
			if known[route] != "" || known[path] == "" {
				continue
			}
			name := fmt.Sprintf("%s-filter-%d", known[path], len(known))
			if view, ok := strings.CutPrefix(query, "view="); ok {
				name = known[path] + "-" + view
			}
			known[route] = name
			extra = append(extra, demoPage{name, route, false})
		}
	}
	return extra
}

// demoLanguages are the console languages the demo is exported in, with the
// file suffix build-demo.py reads.
var demoLanguages = []struct{ tag, suffix string }{{"en", "en"}, {"zh-Hant", "zh-Hant"}}

// Use the same walk for the export and the interface copy checks.
func (f *demoFleet) walkPages(queue []demoPage, visit func(demoPage, map[string]string)) {
	// Error records always require a fingerprint and have no bare page.
	known := map[string]string{errorRecordsPath: "error-records"}
	for _, p := range queue {
		known[p.Route] = p.Name
	}
	validName := regexp.MustCompile("^[a-z0-9-]+$")
	names := map[string]bool{}
	for i := 0; i < len(queue); i++ {
		p := queue[i]
		if !validName.MatchString(p.Name) || names[p.Name] {
			f.t.Fatalf("invalid or duplicate demo filename for %s", p.Route)
		}
		names[p.Name] = true
		bodies := map[string]string{}
		for _, lang := range demoLanguages {
			body := f.page(p.Route, lang.tag)
			queue = append(queue, demoQueryPages(p, body, known)...)
			bodies[lang.tag] = body
		}
		visit(p, bodies)
	}
}

// Every export, including downloads and the manifest, passes this check
// before reaching disk. Never include the matched value in an error.
func (f *demoFleet) writeDemoFile(path string, body []byte) error {
	for _, credential := range f.credentials {
		if bytes.Contains(body, []byte(credential)) {
			return fmt.Errorf("%s contains a sample fleet credential", filepath.Base(path))
		}
	}
	return os.WriteFile(path, body, 0o600)
}

func TestDemoExportRejectsCredentials(t *testing.T) {
	f := newDemoFleet(t)
	path := filepath.Join(t.TempDir(), "sample.html")
	session := f.sessions["alex"]
	err := f.writeDemoFile(path, []byte("before "+session+" after"))
	if err == nil || !strings.Contains(err.Error(), "credential") || strings.Contains(err.Error(), session) {
		t.Fatal("expected a credential error without the credential")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unsafe export reached disk")
	}
}

// exportDemoFleet writes one HTML file per language and one shared file per
// download. Listed pages carry their selected primary rail label in both
// languages, so the index follows the console's own grouping and catalog.
func exportDemoFleet(t *testing.T, dir string) {
	t.Helper()
	f := newDemoFleet(t)
	out := filepath.Join(dir, "demo")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name string, body []byte) {
		t.Helper()
		if err := f.writeDemoFile(filepath.Join(out, name), body); err != nil {
			t.Fatal(err)
		}
	}
	type entry struct {
		demoPage
		File string            `json:",omitempty"`
		Area map[string]string `json:",omitempty"`
	}
	var pages []entry
	base := f.pages()
	f.walkPages(base, func(p demoPage, bodies map[string]string) {
		e := entry{demoPage: p}
		if p.Listed {
			e.Area = map[string]string{}
		}
		for _, lang := range demoLanguages {
			body := bodies[lang.tag]
			if p.Listed {
				match := currentWorkloadRE.FindStringSubmatch(body)
				if match == nil {
					t.Fatalf("%s (%s) has no selected workload", p.Name, lang.tag)
				}
				e.Area[lang.tag] = html.UnescapeString(match[1])
			}
			write(p.Name+"."+lang.suffix+".html", []byte(body))
		}
		pages = append(pages, e)
	})
	for _, p := range demoDownloads(base) {
		if p.Route == apiDocumentPath {
			write(p.Name, openapi.OperatorV1)
		} else {
			rec := f.request(demoAdmins[0].username, http.MethodGet, p.Route, nil, "en")
			if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") {
				t.Fatalf("GET %s = %d, want a CSV", p.Route, rec.Code)
			}
			write(p.Name, rec.Body.Bytes())
		}
		pages = append(pages, entry{demoPage: p, File: p.Name})
	}
	manifest, err := json.MarshalIndent(pages, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	write("pages.json", append(manifest, '\n'))
}

// TestDemoFleetExport seeds the sample fleet and renders every demo page in
// both languages, so a change that breaks the public demo fails here. With
// CLAWCTL_DEMO_DIR set it keeps the pages there for ops/pages/build-demo.py.
func TestDemoFleetExport(t *testing.T) {
	dir := os.Getenv("CLAWCTL_DEMO_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	exportDemoFleet(t, dir)
}

func TestDemoAttentionAndErrorRecords(t *testing.T) {
	f := newDemoFleet(t)
	pages := f.pages()
	for after, want := range map[string]demoPage{
		"dashboard": {"attention", "/attention", true},
		"reports":   {"error-records", "/reports/errors", true},
	} {
		i := slices.IndexFunc(pages, func(p demoPage) bool { return p.Name == after })
		if i < 0 || i+1 >= len(pages) || pages[i+1] != want {
			t.Errorf("demo index missing %s after %s", want.Name, after)
		}
	}

	items, counts, err := f.st.AttentionItems(f.st.Now(), "")
	if err != nil {
		t.Fatal(err)
	}
	if counts.NeedsAction != 4 || counts.Quiet != 2 {
		t.Errorf("Attention counts = %+v, want four needing action and two with decisions", counts)
	}
	var got []string
	var deadlines []time.Time
	for _, item := range items {
		if item.ChangedAt.Sub(item.FirstSeenAt) <= 5*time.Minute {
			t.Errorf("%s: finding did not persist for more than five minutes", item.DisplayName)
		}
		status := item.Status
		if d := item.Decision; d != nil {
			status = d.Decision
			deadlines = append(deadlines, d.Until)
			if d.Reason == "" || !d.Until.After(d.DecidedAt) {
				t.Errorf("%s has no reason or deadline", item.DisplayName)
			}
		}
		if item.EvidenceState == "clearing" {
			if item.AbsentSince == nil || item.ClearsAfter == nil || item.ClearsAfter.Sub(*item.AbsentSince) != 5*time.Minute {
				t.Error("missing recovery times")
			}
			if j := item.SyncJob; j == nil || j.State != "succeeded" || j.FinishedAt == nil {
				t.Error("missing completed sync")
			}
		}
		got = append(got, item.DisplayName+" "+item.Code+" "+status+" "+item.EvidenceState)
	}
	want := []string{
		"eval-linux-02 reachability.unreachable needs-action current",
		"eval-linux-02 disk.space needs-action not-reporting",
		"data-linux-01 disk.space needs-action current",
		"research-mac-02 agent.observation-stale needs-action clearing",
		"design-mac-01 agent.observation-stale acknowledged current",
		"lab-mac-03 reachability.never-reported deferred current",
	}
	// Equal severity and first-seen time allow either order for these two devices.
	if len(got) == len(want) {
		slices.Sort(got[2:4])
	}
	if !slices.Equal(got, want) || len(deadlines) != 2 || !deadlines[0].Before(deadlines[1]) {
		t.Errorf("Attention items = %v, want %v with the acknowledgement expiring first", got, want)
	}
	recordsLink := regexp.MustCompile(`href="(/reports/errors/records\?[^"]+)"`)
	for _, lang := range demoLanguages {
		if !strings.Contains(f.page("/", lang.tag), `data-needs="4"`) || strings.Count(f.page("/attention", lang.tag), `data-item="`) != 6 {
			t.Errorf("%s: expected four dashboard reminders and six Attention rows", lang.tag)
		}
		if !strings.Contains(f.page("/reports", lang.tag), `href="/reports/errors"`) {
			t.Errorf("%s: Reports has no Error records link", lang.tag)
			continue
		}
		body := f.page("/reports/errors", lang.tag)
		for _, device := range []string{"build-runner-01", "design-mac-01", "data-linux-01"} {
			if !strings.Contains(body, `href="/machines/`+f.machines[device]+`"`) {
				t.Errorf("%s: missing errors for %s", lang.tag, device)
			}
		}
		links := recordsLink.FindAllStringSubmatch(body, -1)
		if len(links) != 3 {
			t.Errorf("%s: got %d fingerprint links, want 3", lang.tag, len(links))
		}
		for _, link := range links {
			route := html.UnescapeString(link[1])
			if !slices.ContainsFunc(pages, func(p demoPage) bool { return p.Route == route && !p.Listed }) {
				t.Errorf("%s: missing unlisted records page for %s", lang.tag, route)
			}
			if strings.Count(f.page(route, lang.tag), `<article class="panel">`) < 2 {
				t.Errorf("%s: expected repeated records for %s", lang.tag, route)
			}
		}
	}
}

func TestDemoSiteAttention(t *testing.T) {
	page, err := os.ReadFile(filepath.Join("..", "..", "site", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	_, afterInventory, _ := strings.Cut(string(page), ">Device inventory</h3>")
	_, afterInventory, _ = strings.Cut(afterInventory, "</article>")
	panel, _, _ := strings.Cut(afterInventory, "</article>")
	_, afterDashboard, _ := strings.Cut(string(page), `href="demo/dashboard.html"`)
	_, afterDashboard, _ = strings.Cut(afterDashboard, "</li>")
	links, _, _ := strings.Cut(afterDashboard, "</li>")
	for suffix, title := range map[string]string{"": "Attention", ".zh-Hant": "\u5f85\u8655\u7406\u4e8b\u9805"} {
		if !strings.Contains(panel, ">"+title+"</h3>") || !strings.Contains(links, `href="demo/attention`+suffix+`.html"`) {
			t.Errorf("missing %s panel or demo link after inventory and dashboard", title)
		}
	}
}

func TestDemoDailyReportSchedule(t *testing.T) {
	f := newDemoFleet(t)
	if !slices.ContainsFunc(f.pages(), func(p demoPage) bool { return p.Route == dailyReportPath }) {
		t.Error("demo does not export the daily report")
	}
	for _, lang := range demoLanguages {
		body := f.page(dailyReportPath, lang.tag)
		if !strings.Contains(body, html.EscapeString(catalogText(t, lang.tag, "daily_report.send_at", "08:00"))) || !strings.Contains(body, `<pre class="copy wrap">`) {
			t.Errorf("%s demo missing report or send time", lang.tag)
		}
	}
}
