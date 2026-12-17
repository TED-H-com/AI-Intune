package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

const removalTestRoot = "/home/example-user/.local/share/clawctl/claude-code"

// removalFixture is one managed Linux device whose Agent can remove apps and
// whose last report measured AI-Intune's copy of Claude Code.
func removalFixture(t *testing.T) (*Store, *time.Time) {
	t.Helper()
	s := newDeployTestStore(t)
	clock := deployTestNow
	s.nowFn = func() time.Time { return clock }
	registerDeployMachine(t, s, "dev-1")
	if _, err := s.DB().Exec(`UPDATE machine_registry SET os='Ubuntu 24.04.1 LTS' WHERE machine_id='dev-1'`); err != nil {
		t.Fatal(err)
	}
	recordRemovalCheckin(t, s, "dev-1", clock, true)
	recordManaged(t, s, "dev-1", clock, model.ManagedPackage{PackageID: "claude-code", Root: removalTestRoot,
		Present: true, Current: "2.1.278", Releases: 1}, &model.CLITool{Name: "claude", Present: true, OnPath: true,
		Path: removalTestRoot + "/current/bin/claude", RealPath: removalTestRoot + "/releases/2.1.278/bin/claude"})
	return s, &clock
}

func recordRemovalCheckin(t *testing.T, s *Store, machineID string, at time.Time, supports bool) {
	t.Helper()
	uptime := int64(60)
	if err := s.RecordCheckin(machineID, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: at, AgentVersion: "test", BootID: "boot",
		UptimeSeconds: &uptime, PackageRemovalV1: supports,
	}, at); err != nil {
		t.Fatal(err)
	}
}

func recordManaged(t *testing.T, s *Store, machineID string, at time.Time, m model.ManagedPackage, tool *model.CLITool) {
	t.Helper()
	batch := model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: at,
		ManagedPackages: []model.ManagedPackage{m}}
	if tool != nil {
		batch.CLITools = []model.CLITool{*tool}
	}
	if err := s.RecordObservation(machineID, batch, at); err != nil {
		t.Fatal(err)
	}
}

func removalRequest(preview OperatorPackageRemovalPreview, key string) OperatorPackageRemovalRequest {
	return OperatorPackageRemovalRequest{
		PackageID: preview.PackageID, ScopeType: preview.ScopeType, ScopeID: preview.ScopeID,
		PreviewDigest: preview.PreviewDigest, Reason: "the team moved to another tool",
		IdempotencyKey: key, RequestDigest: "sha256:" + sha256Hex(key+preview.PreviewDigest),
		Audit: AuditEntry{SourceAddr: "100.64.0.20", AuthSubject: "tailscale-user:20", SourceKind: "operator-api"},
	}
}

func requireOperatorCode(t *testing.T, err error, code string) {
	t.Helper()
	var refusal *OperatorRequestError
	if !errors.As(err, &refusal) || refusal.Code != code {
		t.Fatalf("error = %v, want operator code %s", err, code)
	}
}

// TestPackageRemovalRemovesOnlyAfterTheHubMeasuresItGone walks one removal
// end to end: preview, refused confirmations, the apply, a replay, the job's
// evidence gate, and the later measurement that shows the copy gone.
func TestPackageRemovalRemovesOnlyAfterTheHubMeasuresItGone(t *testing.T) {
	s, clock := removalFixture(t)

	preview, err := s.PreviewPackageRemoval("claude-code", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	if preview.Removing != 1 || preview.Refused != 0 || len(preview.Devices) != 1 ||
		preview.Devices[0].Outcome != PackageRemovalRemove || preview.Devices[0].Release != "2.1.278" ||
		preview.PackageTitle != "Claude Code" || preview.Devices[0].MeasuredAt == nil {
		t.Fatalf("preview = %+v", preview)
	}

	noDigest := removalRequest(preview, "key-none")
	noDigest.PreviewDigest = ""
	_, err = s.ApplyPackageRemoval(noDigest)
	requireOperatorCode(t, err, OperatorCodePreviewRequired)

	noReason := removalRequest(preview, "key-reason")
	noReason.Reason = " "
	_, err = s.ApplyPackageRemoval(noReason)
	requireOperatorCode(t, err, OperatorCodeReasonRequired)

	stale := removalRequest(preview, "key-stale")
	stale.PreviewDigest = "sha256:" + strings.Repeat("0", 64)
	_, err = s.ApplyPackageRemoval(stale)
	requireOperatorCode(t, err, OperatorCodePreviewStale)

	result, err := s.ApplyPackageRemoval(removalRequest(preview, "key-1"))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Devices) != 1 || result.Devices[0].JobID == "" || result.Replayed || !result.Audited {
		t.Fatalf("result = %+v", result)
	}
	jobID := result.Devices[0].JobID

	replay, err := s.ApplyPackageRemoval(removalRequest(preview, "key-1"))
	if err != nil || !replay.Replayed || replay.Devices[0].JobID != jobID {
		t.Fatalf("replay = %+v err=%v", replay, err)
	}
	var jobs int
	if err := s.DB().QueryRow(`SELECT COUNT(*) FROM jobs WHERE machine_id='dev-1'`).Scan(&jobs); err != nil || jobs != 1 {
		t.Fatalf("jobs = %d err=%v", jobs, err)
	}
	var audits int
	if err := s.DB().QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action=? AND outcome='ok' AND machine_id='dev-1' AND detail LIKE 'Asked the Agent to remove%'`, string(AuditPackageRemoval)).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("audit rows = %d err=%v", audits, err)
	}

	// While the job is open, a second removal of the same app is refused.
	again, err := s.PreviewPackageRemoval("claude-code", "machine", "dev-1")
	if err != nil || again.Devices[0].Refusal != PackageRemovalRefusedJobPending {
		t.Fatalf("second preview = %+v err=%v", again, err)
	}

	token, err := s.ClaimJob(jobID, "dev-1", *clock, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range []deploy.Event{deploy.Start, deploy.FinishWork} {
		if _, err := s.AdvanceJobByAgent(jobID, "dev-1", token, event, *clock); err != nil {
			t.Fatal(err)
		}
	}
	// A self-report does not finish it (TestPackageRemovalEvidenceNamesTheManagedRoot
	// covers evidence about the wrong path).
	if err := s.RecordVerification(jobID, "dev-1", token, "self-report", "echo removed", 0, "ok", "", true, *clock); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MarkSucceededIfVerified(jobID, clock.Add(time.Second)); !errors.Is(err, ErrNoVerification) {
		t.Fatalf("self-report: error=%v, want no verification", err)
	}
	if err := s.RecordVerification(jobID, "dev-1", token, model.PackageRemovalVerificationRuleID,
		model.PackageRemovalVerificationCommand(removalTestRoot), 0, model.PackageRemovalVerificationStdout, "", true, *clock); err != nil {
		t.Fatal(err)
	}
	if state, err := s.MarkSucceededIfVerified(jobID, clock.Add(time.Second)); err != nil || state != deploy.Succeeded {
		t.Fatalf("state=%q err=%v", state, err)
	}

	// The job succeeded, but until the Agent reports again the Hub's own
	// measurement still finds the copy.
	fleet, err := s.FleetManagedPackages()
	if err != nil || len(fleet) != 1 || !fleet[0].Present {
		t.Fatalf("fleet before report = %+v err=%v", fleet, err)
	}
	*clock = clock.Add(time.Minute)
	recordManaged(t, s, "dev-1", *clock, model.ManagedPackage{PackageID: "claude-code", Root: removalTestRoot}, nil)
	fleet, err = s.FleetManagedPackages()
	if err != nil || len(fleet) != 1 || fleet[0].Present || fleet[0].Error != "" || !fleet[0].ReceivedAt.Equal(*clock) {
		t.Fatalf("fleet after report = %+v err=%v", fleet, err)
	}

	after, err := s.PreviewPackageRemoval("claude-code", "machine", "dev-1")
	if err != nil || after.Devices[0].Outcome != PackageRemovalAlreadyAbsent || after.AlreadyAbsent != 1 {
		t.Fatalf("preview after removal = %+v err=%v", after, err)
	}
}

func TestPackageRemovalRefusesACopyAIIntuneDidNotInstall(t *testing.T) {
	s, clock := removalFixture(t)
	recordManaged(t, s, "dev-1", *clock, model.ManagedPackage{PackageID: "claude-code", Root: removalTestRoot},
		&model.CLITool{Name: "claude", Present: true, OnPath: true, Path: "/usr/local/bin/claude",
			RealPath: "/usr/local/lib/node_modules/@anthropic-ai/claude-code/cli.js"})
	preview, err := s.PreviewPackageRemoval("claude-code", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	d := preview.Devices[0]
	if d.Refusal != PackageRemovalRefusedInstalledElsewhere || !strings.Contains(d.Detail, "/usr/local/lib/node_modules") ||
		d.Path == "" || preview.Refused != 1 {
		t.Fatalf("device = %+v", d)
	}
	_, err = s.ApplyPackageRemoval(removalRequest(preview, "key-elsewhere"))
	requireOperatorCode(t, err, OperatorCodePackageRemovalNoDevice)
}

func TestPackageRemovalRefusesAnOldAgentAndUnknownTargets(t *testing.T) {
	s, clock := removalFixture(t)
	*clock = clock.Add(time.Minute)
	recordRemovalCheckin(t, s, "dev-1", *clock, false)
	preview, err := s.PreviewPackageRemoval("claude-code", "machine", "dev-1")
	if err != nil || preview.Devices[0].Refusal != PackageRemovalRefusedAgentTooOld {
		t.Fatalf("preview = %+v err=%v", preview, err)
	}
	_, err = s.PreviewPackageRemoval("no-such-package", "machine", "dev-1")
	requireOperatorCode(t, err, OperatorCodePackageNotFound)
	_, err = s.PreviewPackageRemoval("claude-code", "machine", "no-such-device")
	requireOperatorCode(t, err, OperatorCodeMachineNotFound)
	_, err = s.PreviewPackageRemoval("claude-code", "channel", "beta")
	requireOperatorCode(t, err, OperatorCodePackageRemovalBadTarget)
	_, err = s.PreviewPackageRemoval("claude-code", "tag", "x")
	requireOperatorCode(t, err, OperatorCodePackageRemovalBadTarget)
}

func TestPackageRemovalSpecOnlyComesFromTheRemovalPath(t *testing.T) {
	s := newDeployTestStore(t)
	registerDeployMachine(t, s, "dev-1")
	spec := `{"kind":"package-removal","schema_version":1,"package_id":"claude-code","target_os":"linux"}`
	if _, _, err := s.CreateDesiredState("machine", "dev-1", "claude-code", "claude-code", spec, "test"); !errors.Is(err, ErrManagedCatalogDeploymentRequired) {
		t.Fatalf("direct removal desired state error = %v", err)
	}
}

func TestPackageRemovalDecisionCoversEveryRefusal(t *testing.T) {
	contract, ok := agentadapter.ContractForPackage("claude-code")
	if !ok {
		t.Fatal("claude-code contract missing")
	}
	present := &model.ManagedPackage{PackageID: "claude-code", Root: removalTestRoot, Present: true}
	ready := packageRemovalFacts{MachineID: "m", DisplayName: "m", OSFamily: "linux", CheckedIn: true,
		JobsEnabled: true, Capability: true, Managed: present}
	cases := map[PackageRemovalRefusal]func(*packageRemovalFacts, *agentadapter.Contract){
		PackageRemovalRefusedRetired:     func(f *packageRemovalFacts, _ *agentadapter.Contract) { f.Retired = true },
		PackageRemovalRefusedMonitorOnly: func(f *packageRemovalFacts, _ *agentadapter.Contract) { f.MonitorOnly = true },
		PackageRemovalRefusedNeededBy:    func(f *packageRemovalFacts, _ *agentadapter.Contract) { f.NeededBy = "openclaw" },
		PackageRemovalRefusedUnsupportedPackage: func(_ *packageRemovalFacts, c *agentadapter.Contract) {
			c.RemovalOS = nil
		},
		PackageRemovalRefusedUnsupportedOS: func(f *packageRemovalFacts, _ *agentadapter.Contract) { f.OSFamily = "freebsd" },
		PackageRemovalRefusedNoCheckin:     func(f *packageRemovalFacts, _ *agentadapter.Contract) { f.CheckedIn = false },
		PackageRemovalRefusedJobsDisabled:  func(f *packageRemovalFacts, _ *agentadapter.Contract) { f.JobsEnabled = false },
		PackageRemovalRefusedAgentTooOld:   func(f *packageRemovalFacts, _ *agentadapter.Contract) { f.Capability = false },
		PackageRemovalRefusedJobPending:    func(f *packageRemovalFacts, _ *agentadapter.Contract) { f.PendingJob = true },
		PackageRemovalRefusedNotMeasured:   func(f *packageRemovalFacts, _ *agentadapter.Contract) { f.Managed = nil },
		PackageRemovalRefusedMeasurementFailed: func(f *packageRemovalFacts, _ *agentadapter.Contract) {
			f.Managed = &model.ManagedPackage{PackageID: "claude-code", Error: "permission denied"}
		},
		PackageRemovalRefusedInstalledElsewhere: func(f *packageRemovalFacts, _ *agentadapter.Contract) {
			f.Tool = &model.CLITool{Name: "claude", Present: true, RunningExe: "/opt/claude/bin/claude"}
		},
		PackageRemovalRefusedOwnService: func(f *packageRemovalFacts, _ *agentadapter.Contract) {
			f.OwnService = "/home/u/.config/systemd/user/openclaw-gateway.service"
			f.HandBack, f.OwnReason = true, "the unit has no ExecStart of its own"
		},
	}
	for _, refusal := range PackageRemovalRefusals() {
		mutate, ok := cases[refusal]
		if !ok {
			t.Fatalf("refusal %q has no case", refusal)
		}
		f, c := ready, contract
		mutate(&f, &c)
		d := evaluatePackageRemoval(c, f)
		if d.Outcome != PackageRemovalRefused || d.Refusal != refusal || d.Detail == "" {
			t.Fatalf("refusal %q: got %+v", refusal, d)
		}
	}
	if d := evaluatePackageRemoval(contract, ready); d.Outcome != PackageRemovalRemove {
		t.Fatalf("ready device: %+v", d)
	}
	// A Mac removes the AI CLIs; the refusal for another system names the
	// systems as people write them.
	mac := ready
	mac.OSFamily = "darwin"
	if d := evaluatePackageRemoval(contract, mac); d.Outcome != PackageRemovalRemove {
		t.Fatalf("Mac device: %+v", d)
	}
	// Windows removes the AI CLIs too, and judges paths as Windows writes
	// them: a drive path, compared without case.
	const winRoot = `C:\Users\ana\.local\share\clawctl\claude-code`
	windows := ready
	windows.OSFamily = "windows"
	windows.Managed = &model.ManagedPackage{PackageID: "claude-code", Root: winRoot, Present: true}
	if d := evaluatePackageRemoval(contract, windows); d.Outcome != PackageRemovalRemove {
		t.Fatalf("Windows device: %+v", d)
	}
	for exe, elsewhere := range map[string]bool{
		`c:\users\ana\.local\share\clawctl\claude-code\releases\2.1.278\bin\claude.exe`: false,
		`C:/Users/ana/.local/share/clawctl/claude-code/releases/2.1.278/bin/claude.exe`: false,
		`C:\Users\ana\.local\share\clawctl\claude-code-old\bin\claude.exe`:              true,
		`C:\Program Files\nodejs\claude.exe`:                                            true,
		`C:\Users\ana\.local\share\clawctl\claude-code\..\..\bin\claude.exe`:            true,
	} {
		f := windows
		f.Tool = &model.CLITool{Name: "claude", Present: true, RunningExe: exe}
		d := evaluatePackageRemoval(contract, f)
		if got := d.Refusal == PackageRemovalRefusedInstalledElsewhere; got != elsewhere {
			t.Fatalf("Windows copy running from %s: %+v; want installed elsewhere %v", exe, d, elsewhere)
		}
	}
	bat, _ := agentadapter.ContractForPackage("bat-server")
	if d := evaluatePackageRemoval(bat, mac); d.Detail != "Removing BAT Server works on Linux only; this device runs macOS." {
		t.Fatalf("BAT Server on a Mac: %q", d.Detail)
	}
	if d := evaluatePackageRemoval(bat, windows); d.Detail != "Removing BAT Server works on Linux only; this device runs Windows." {
		t.Fatalf("BAT Server on Windows: %q", d.Detail)
	}
	absent := ready
	absent.Managed = &model.ManagedPackage{PackageID: "claude-code", Root: removalTestRoot}
	if d := evaluatePackageRemoval(contract, absent); d.Outcome != PackageRemovalAlreadyAbsent {
		t.Fatalf("absent device: %+v", d)
	}
	// A copy found running from the managed root is AI-Intune's own.
	own := ready
	own.Tool = &model.CLITool{Name: "claude", Present: true, RunningExe: removalTestRoot + "/releases/2.1.278/bin/claude"}
	if d := evaluatePackageRemoval(contract, own); d.Outcome != PackageRemovalRemove {
		t.Fatalf("own running copy: %+v", d)
	}
}

func TestManagedPackageObservationsKeepOnlyMeasuredRemovablePackages(t *testing.T) {
	got := managedPackageObservations([]model.ManagedPackage{
		{PackageID: "openclaw", Root: "/home/u/.local/share/clawctl/openclaw", Present: true},
		{PackageID: "claude-code", Root: removalTestRoot, Present: true, Current: "2.1.278", Releases: -3},
		{PackageID: "claude-code", Root: "/elsewhere", Present: true},
		{PackageID: "codex", Root: "/etc/passwd", Present: true, Current: "x"},
		{PackageID: "grok", Root: "/home/u/.local/share/clawctl/grok", Present: true, Error: "denied\x1b[31m"},
		{PackageID: "antigravity", Root: `D:\Users\u\.local\share\clawctl\antigravity`, Present: true, Current: "1.0.0"},
	})
	if len(got) != 5 {
		t.Fatalf("rows = %+v", got)
	}
	if got[0].PackageID != "openclaw" || !got[0].Present {
		t.Fatalf("openclaw = %+v", got[0])
	}
	got = got[1:]
	if got[0].PackageID != "claude-code" || !got[0].Present || got[0].Releases != 0 || got[0].Current != "2.1.278" {
		t.Fatalf("claude-code = %+v", got[0])
	}
	if got[1].PackageID != "codex" || got[1].Present || got[1].Error == "" || got[1].Current != "" {
		t.Fatalf("codex with a foreign root = %+v", got[1])
	}
	if got[2].PackageID != "grok" || got[2].Present || strings.ContainsRune(got[2].Error, '\x1b') {
		t.Fatalf("grok with an error = %+v", got[2])
	}
	if got[3].PackageID != "antigravity" || !got[3].Present || got[3].Error != "" || got[3].Current != "1.0.0" {
		t.Fatalf("antigravity on Windows = %+v", got[3])
	}
}

func TestPackageRemovalEvidenceNamesTheManagedRoot(t *testing.T) {
	absent := model.PackageRemovalVerificationStdout
	for _, c := range []struct {
		command, stdout string
		want            bool
	}{
		{model.PackageRemovalVerificationCommand(removalTestRoot), absent, true},
		{model.PackageRemovalVerificationCommand(removalTestRoot), absent + "\n", true},
		{model.PackageRemovalVerificationCommand(removalTestRoot), "present", false},
		{"test ! -e /tmp/elsewhere", absent, false},
		{"test ! -e /home/x/.local/share/clawctl/codex", absent, false},
		{"test ! -e /home/../.local/share/clawctl/claude-code", absent, false},
		{"test ! -e /.local/share/clawctl/claude-code", absent, false},
		{"test ! -e home/x/.local/share/clawctl/claude-code", absent, false},
		{"rm -rf /home/x/.local/share/clawctl/claude-code", absent, false},
		// A Windows Agent names its root as Windows writes it.
		{`test ! -e C:\Users\Ana Lee\.local\share\clawctl\claude-code`, absent, true},
		{`test ! -e C:\.local\share\clawctl\claude-code`, absent, false},
		{`test ! -e C:\Users\..\.local\share\clawctl\claude-code`, absent, false},
		{`test ! -e C:\Users\\ana\.local\share\clawctl\claude-code`, absent, false},
		{`test ! -e C:/Users/ana/.local/share/clawctl/claude-code`, absent, false},
		{`test ! -e \\server\share\.local\share\clawctl\claude-code`, absent, false},
		{`test ! -e C:\Users\ana\.local\share\clawctl\codex`, absent, false},
	} {
		if got := packageRemovalEvidenceMatches(c.command, c.stdout, "claude-code"); got != c.want {
			t.Errorf("%q / %q: got %v, want %v", c.command, c.stdout, got, c.want)
		}
	}
}

// TestBATServerRemovalNeedsTheNewerAgentAndSaysWhatGoes covers the one
// removable package with a service: an Agent that can remove the AI CLIs but
// not stop BAT Server's unit is too old, and the sentence says the token and
// data in AI-Intune's folder go with it.
func TestBATServerRemovalNeedsTheNewerAgentAndSaysWhatGoes(t *testing.T) {
	s, clock := removalFixture(t)
	const batRoot = "/home/example-user/.local/share/clawctl/bat-server"
	recordManaged(t, s, "dev-1", *clock, model.ManagedPackage{PackageID: "bat-server", Root: batRoot,
		Present: true, Current: "3.2.10", Releases: 1}, nil)

	preview, err := s.PreviewPackageRemoval("bat-server", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	d := preview.Devices[0]
	if d.Refusal != PackageRemovalRefusedAgentTooOld ||
		d.Detail != "This device's Agent is too old to remove BAT Server. Update the Agent first." {
		t.Fatalf("Agent with only package_removal_v1: %+v", d)
	}

	*clock = clock.Add(time.Minute)
	uptime := int64(60)
	if err := s.RecordCheckin("dev-1", model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: *clock, AgentVersion: "test", BootID: "boot",
		UptimeSeconds: &uptime, PackageRemovalV1: true, PackageRemovalBATServerV1: true,
	}, *clock); err != nil {
		t.Fatal(err)
	}
	preview, err = s.PreviewPackageRemoval("bat-server", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	d = preview.Devices[0]
	if d.Outcome != PackageRemovalRemove || d.Detail != BATServerRemovalSentence || d.Release != "3.2.10" ||
		preview.PackageTitle != "BAT Server" {
		t.Fatalf("Agent with both capabilities: %+v", d)
	}
	result, err := s.ApplyPackageRemoval(removalRequest(preview, "key-bat"))
	if err != nil {
		t.Fatal(err)
	}
	var kind, id, spec string
	if err := s.DB().QueryRow(`SELECT d.resource_kind, d.resource_id, d.spec FROM jobs j
	  JOIN desired_state d ON d.desired_id=j.desired_id WHERE j.job_id=?`, result.Devices[0].JobID).Scan(&kind, &id, &spec); err != nil {
		t.Fatal(err)
	}
	if kind != "bat-server" || id != "bat-server" ||
		spec != `{"kind":"package-removal","schema_version":1,"package_id":"bat-server","target_os":"linux"}` {
		t.Fatalf("job resource %s/%s spec %s", kind, id, spec)
	}

	// The claude-code removal of the same Agent needs only package_removal_v1.
	claude, err := s.PreviewPackageRemoval("claude-code", "machine", "dev-1")
	if err != nil || claude.Devices[0].Outcome != PackageRemovalRemove ||
		claude.Devices[0].Detail != "AI-Intune removes its copy of Claude Code. Sign-in state, tokens and settings stay." {
		t.Fatalf("claude-code preview = %+v err=%v", claude, err)
	}
}

// TestNodeRuntimeRemovalStaysWhileOpenClawRunsOnIt covers the runtime: an
// Agent without the Node runtime capability is too old; while the last
// OpenClaw measurement found the gateway on AI-Intune's Node, OpenClaw needs
// it even with no assignment left; once the gateway runs on another Node the
// removal goes ahead with the runtime's own sentence.
func TestNodeRuntimeRemovalStaysWhileOpenClawRunsOnIt(t *testing.T) {
	s, clock := removalFixture(t)
	const nodeRoot = "/home/example-user/.local/share/clawctl/node-runtime"
	recordManaged(t, s, "dev-1", *clock, model.ManagedPackage{PackageID: "node-runtime", Root: nodeRoot,
		Present: true, Current: "22.22.3", Releases: 1}, nil)

	preview, err := s.PreviewPackageRemoval("node-runtime", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	if d := preview.Devices[0]; d.Refusal != PackageRemovalRefusedAgentTooOld ||
		d.Detail != "This device's Agent is too old to remove Node runtime. Update the Agent first." {
		t.Fatalf("Agent with only package_removal_v1: %+v", d)
	}

	*clock = clock.Add(time.Minute)
	uptime := int64(60)
	if err := s.RecordCheckin("dev-1", model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: *clock, AgentVersion: "test", BootID: "boot",
		UptimeSeconds: &uptime, PackageRemovalV1: true, PackageRemovalNodeRuntimeV1: true,
	}, *clock); err != nil {
		t.Fatal(err)
	}
	recordOpenClaw := func(nodePath string, mainPID int, folderThere bool) {
		t.Helper()
		*clock = clock.Add(time.Minute)
		batch := model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: *clock,
			ManagedPackages: []model.ManagedPackage{{PackageID: "node-runtime", Root: nodeRoot,
				Present: true, Current: "22.22.3", Releases: 1}},
			OpenClaw: model.OpenClaw{Present: true, Install: &model.OpenClawInstall{UnitFound: true,
				NodePath: nodePath, ExecStart: nodePath + " /x/index.js gateway --port 18789",
				MainPID: mainPID, RunningDirExists: folderThere}}}
		if err := s.RecordObservation("dev-1", batch, *clock); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name        string
		mainPID     int
		folderThere bool
	}{{"running", 4242, true}, {"stopped with OpenClaw installed", 0, true}, {"running from a folder since deleted", 4242, false}} {
		recordOpenClaw(nodeRoot+"/current/bin/node", c.mainPID, c.folderThere)
		preview, err = s.PreviewPackageRemoval("node-runtime", "machine", "dev-1")
		if err != nil {
			t.Fatal(err)
		}
		if d := preview.Devices[0]; d.Refusal != PackageRemovalRefusedNeededBy || d.NeededBy != "openclaw" ||
			d.Detail != "OpenClaw on this device needs Node runtime, so Node runtime stays." {
			t.Fatalf("OpenClaw on AI-Intune's Node, %s: %+v", c.name, d)
		}
	}

	// A Mac whose user is signed out has AI-Intune's OpenClaw LaunchAgent on
	// disk but not loaded, so the measurement names no Node; the LaunchAgent
	// still starts OpenClaw on AI-Intune's Node at the next sign-in.
	*clock = clock.Add(time.Minute)
	if err := s.RecordObservation("dev-1", model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: *clock,
		ManagedPackages: []model.ManagedPackage{{PackageID: "node-runtime", Root: nodeRoot,
			Present: true, Current: "22.22.3", Releases: 1}},
		OpenClaw: model.OpenClaw{Present: true, Install: &model.OpenClawInstall{Service: model.OpenClawServiceLaunchd,
			UnitFound: true, UnitManaged: true, UnitPath: "/Users/example-user/Library/LaunchAgents/ai.openclaw.gateway.plist"}}},
		*clock); err != nil {
		t.Fatal(err)
	}
	preview, err = s.PreviewPackageRemoval("node-runtime", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	if d := preview.Devices[0]; d.Refusal != PackageRemovalRefusedNeededBy || d.NeededBy != "openclaw" {
		t.Fatalf("AI-Intune's OpenClaw LaunchAgent not loaded: %+v", d)
	}

	// Windows: the installer registers \clawctl\openclaw-gateway on every
	// device. With OpenClaw's folder there, its launcher starts OpenClaw on
	// AI-Intune's Node even while the task is not running; with no gateway
	// running and no folder, the task alone does not need the Node.
	recordTask := func(mainPID int, folderThere bool) {
		t.Helper()
		*clock = clock.Add(time.Minute)
		if err := s.RecordObservation("dev-1", model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: *clock,
			ManagedPackages: []model.ManagedPackage{{PackageID: "node-runtime", Root: nodeRoot,
				Present: true, Current: "22.22.3", Releases: 1}},
			OpenClaw: model.OpenClaw{Present: true, Install: &model.OpenClawInstall{Service: model.OpenClawServiceScheduledTask,
				UnitFound: true, UnitManaged: true, UnitPath: model.OpenClawWindowsTask,
				NodePath: `C:\Users\example-user\.local\share\clawctl\node-runtime\releases\22.22.3\bin\node.exe`,
				MainPID:  mainPID, RunningDirExists: folderThere}}},
			*clock); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name        string
		mainPID     int
		folderThere bool
	}{{"running", 4242, true}, {"stopped with OpenClaw installed", 0, true}} {
		recordTask(c.mainPID, c.folderThere)
		preview, err = s.PreviewPackageRemoval("node-runtime", "machine", "dev-1")
		if err != nil {
			t.Fatal(err)
		}
		if d := preview.Devices[0]; d.Refusal != PackageRemovalRefusedNeededBy || d.NeededBy != "openclaw" {
			t.Fatalf("OpenClaw in the Windows gateway task, %s: %+v", c.name, d)
		}
	}
	recordTask(0, false)
	preview, err = s.PreviewPackageRemoval("node-runtime", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	if d := preview.Devices[0]; d.Outcome != PackageRemovalRemove {
		t.Fatalf("the installer's Windows task with no OpenClaw installed: %+v", d)
	}

	// The Agent installer's own unit names AI-Intune's Node on every Linux
	// machine. With no gateway running and no OpenClaw folder for it to
	// start, it does not need the Node.
	recordOpenClaw(nodeRoot+"/current/bin/node", 0, false)
	preview, err = s.PreviewPackageRemoval("node-runtime", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	if d := preview.Devices[0]; d.Outcome != PackageRemovalRemove {
		t.Fatalf("the installer's unit with no OpenClaw installed: %+v", d)
	}

	recordOpenClaw("/usr/bin/node", 4242, true)
	preview, err = s.PreviewPackageRemoval("node-runtime", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	d := preview.Devices[0]
	if d.Outcome != PackageRemovalRemove || d.Detail != NodeRuntimeRemovalSentence || d.Release != "22.22.3" ||
		preview.PackageTitle != "Node runtime" {
		t.Fatalf("OpenClaw on another Node: %+v", d)
	}
	result, err := s.ApplyPackageRemoval(removalRequest(preview, "key-node"))
	if err != nil {
		t.Fatal(err)
	}
	var kind, id, spec string
	if err := s.DB().QueryRow(`SELECT d.resource_kind, d.resource_id, d.spec FROM jobs j
	  JOIN desired_state d ON d.desired_id=j.desired_id WHERE j.job_id=?`, result.Devices[0].JobID).Scan(&kind, &id, &spec); err != nil {
		t.Fatal(err)
	}
	if kind != "node-runtime" || id != "node-runtime" ||
		spec != `{"kind":"package-removal","schema_version":1,"package_id":"node-runtime","target_os":"linux"}` {
		t.Fatalf("job resource %s/%s spec %s", kind, id, spec)
	}
	if PackageRemovalEffect("node-runtime") != PackageRemovalEffectNodeRuntime ||
		PackageRemovalEffect("bat-server") != PackageRemovalEffectBATServer || PackageRemovalEffect("codex") != "" {
		t.Fatal("PackageRemovalEffect does not name each package's effect")
	}
}

// TestOpenClawRemovalOnlyOnTheInstallersUnit covers OpenClaw: an Agent
// without the OpenClaw capability is too old; on the installer's unit the
// removal goes ahead with OpenClaw's own sentence, even with an openclaw CLI
// of the user's on the PATH; on the user's own unit an Agent that cannot hand
// OpenClaw back is too old, and the sentence names that unit; the
// installer's empty folder is already absent.
func TestOpenClawRemovalOnlyOnTheInstallersUnit(t *testing.T) {
	s, clock := removalFixture(t)
	const root = "/home/example-user/.local/share/clawctl/openclaw"
	const unit = "/home/example-user/.config/systemd/user/openclaw-gateway.service"
	record := func(present, managed bool) {
		t.Helper()
		*clock = clock.Add(time.Minute)
		m := model.ManagedPackage{PackageID: "openclaw", Root: root}
		if present {
			m.Present, m.Current = true, "2026.6.4"
		}
		batch := model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: *clock,
			ManagedPackages: []model.ManagedPackage{m},
			CLITools:        []model.CLITool{{Name: "openclaw", Present: true, OnPath: true, Path: "/usr/local/bin/openclaw"}},
			OpenClaw: model.OpenClaw{Present: true, Install: &model.OpenClawInstall{UnitFound: true,
				UnitPath: unit, UnitManaged: managed, MainPID: 4242}}}
		if err := s.RecordObservation("dev-1", batch, *clock); err != nil {
			t.Fatal(err)
		}
	}
	record(true, true)
	preview, err := s.PreviewPackageRemoval("openclaw", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	if d := preview.Devices[0]; d.Refusal != PackageRemovalRefusedAgentTooOld {
		t.Fatalf("Agent with only package_removal_v1: %+v", d)
	}

	*clock = clock.Add(time.Minute)
	uptime := int64(60)
	if err := s.RecordCheckin("dev-1", model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: *clock, AgentVersion: "test", BootID: "boot",
		UptimeSeconds: &uptime, PackageRemovalV1: true, PackageRemovalOpenClawV1: true,
	}, *clock); err != nil {
		t.Fatal(err)
	}
	record(true, true)
	preview, err = s.PreviewPackageRemoval("openclaw", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	if d := preview.Devices[0]; d.Outcome != PackageRemovalRemove || d.Detail != OpenClawRemovalSentence ||
		d.Release != "2026.6.4" || preview.PackageTitle != "OpenClaw" {
		t.Fatalf("OpenClaw on the installer's unit: %+v", d)
	}

	record(true, false)
	preview, err = s.PreviewPackageRemoval("openclaw", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	if d := preview.Devices[0]; d.Refusal != PackageRemovalRefusedAgentTooOld || d.Path != unit ||
		d.Detail != "This device's Agent is too old to hand OpenClaw back to a service of your own ("+unit+
			"). Update the Agent first." {
		t.Fatalf("OpenClaw on the user's own unit: %+v", d)
	}

	record(false, false)
	preview, err = s.PreviewPackageRemoval("openclaw", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	if d := preview.Devices[0]; d.Outcome != PackageRemovalAlreadyAbsent {
		t.Fatalf("no AI-Intune copy next to the user's own unit: %+v", d)
	}

	record(true, true)
	preview, err = s.PreviewPackageRemoval("openclaw", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.ApplyPackageRemoval(removalRequest(preview, "key-openclaw"))
	if err != nil {
		t.Fatal(err)
	}
	var kind, id, spec string
	if err := s.DB().QueryRow(`SELECT d.resource_kind, d.resource_id, d.spec FROM jobs j
	  JOIN desired_state d ON d.desired_id=j.desired_id WHERE j.job_id=?`, result.Devices[0].JobID).Scan(&kind, &id, &spec); err != nil {
		t.Fatal(err)
	}
	if kind != "openclaw" || id != "openclaw" ||
		spec != `{"kind":"package-removal","schema_version":1,"package_id":"openclaw","target_os":"linux"}` {
		t.Fatalf("job resource %s/%s spec %s", kind, id, spec)
	}
	if PackageRemovalEffect("openclaw") != PackageRemovalEffectOpenClaw || !PackageRemovalStopsService("openclaw") {
		t.Fatal("OpenClaw's removal effect is not named")
	}
}

// TestOpenClawRemovalOnAMac covers OpenClaw on a Mac: an Agent from before
// macOS removal reports no package_removal_openclaw_v1 and is too old; a
// newer one removes AI-Intune's LaunchAgent with the Mac's own sentence. A
// LaunchAgent of the user's own is never handed back (AI-Intune never took
// it over), so the review offers the same removal and the Agent leaves that
// LaunchAgent alone.
func TestOpenClawRemovalOnAMac(t *testing.T) {
	s, clock := removalFixture(t)
	if _, err := s.DB().Exec(`UPDATE machine_registry SET os='macOS 15.2' WHERE machine_id='dev-1'`); err != nil {
		t.Fatal(err)
	}
	const root = "/Users/example-user/.local/share/clawctl/openclaw"
	const plist = "/Users/example-user/Library/LaunchAgents/ai.openclaw.gateway.plist"
	record := func(managed bool) {
		t.Helper()
		*clock = clock.Add(time.Minute)
		batch := model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: *clock,
			ManagedPackages: []model.ManagedPackage{{PackageID: "openclaw", Root: root, Present: true,
				Current: "2026.12.2", Releases: 2}},
			OpenClaw: model.OpenClaw{Present: true, Install: &model.OpenClawInstall{Service: model.OpenClawServiceLaunchd,
				UnitFound: true, UnitPath: plist, UnitManaged: managed, MainPID: 4242}}}
		if err := s.RecordObservation("dev-1", batch, *clock); err != nil {
			t.Fatal(err)
		}
	}
	record(true)
	preview, err := s.PreviewPackageRemoval("openclaw", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	if d := preview.Devices[0]; d.Refusal != PackageRemovalRefusedAgentTooOld {
		t.Fatalf("Mac Agent without package_removal_openclaw_v1: %+v", d)
	}

	*clock = clock.Add(time.Minute)
	uptime := int64(60)
	if err := s.RecordCheckin("dev-1", model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: *clock, AgentVersion: "test", BootID: "boot",
		UptimeSeconds: &uptime, PackageRemovalV1: true, PackageRemovalOpenClawV1: true, OpenClawLaunchdV1: true,
	}, *clock); err != nil {
		t.Fatal(err)
	}
	for _, managed := range []bool{false, true} {
		record(managed)
		preview, err = s.PreviewPackageRemoval("openclaw", "machine", "dev-1")
		if err != nil {
			t.Fatal(err)
		}
		if d := preview.Devices[0]; d.Outcome != PackageRemovalRemove || d.Detail != OpenClawLaunchdRemovalSentence ||
			d.OS != "darwin" || d.HandBack || d.Path != "" || d.Release != "2026.12.2" {
			t.Fatalf("OpenClaw on a Mac (AI-Intune's LaunchAgent %v): %+v", managed, d)
		}
	}
	result, err := s.ApplyPackageRemoval(removalRequest(preview, "key-openclaw-mac"))
	if err != nil {
		t.Fatal(err)
	}
	var spec string
	if err := s.DB().QueryRow(`SELECT d.spec FROM jobs j JOIN desired_state d ON d.desired_id=j.desired_id
	  WHERE j.job_id=?`, result.Devices[0].JobID).Scan(&spec); err != nil {
		t.Fatal(err)
	}
	if spec != `{"kind":"package-removal","schema_version":1,"package_id":"openclaw","target_os":"darwin"}` {
		t.Fatalf("spec %s", spec)
	}
}

// TestOpenClawRemovalOnWindows covers OpenClaw in the Agent installer's task
// \clawctl\openclaw-gateway: an Agent that cannot remove it there is too old,
// and one that can gets the removal, which says the task stays disabled.
func TestOpenClawRemovalOnWindows(t *testing.T) {
	s, clock := removalFixture(t)
	if _, err := s.DB().Exec(`UPDATE machine_registry SET os='Windows 11 Pro' WHERE machine_id='dev-1'`); err != nil {
		t.Fatal(err)
	}
	const root = `C:\Users\example-user\.local\share\clawctl\openclaw`
	*clock = clock.Add(time.Minute)
	if err := s.RecordObservation("dev-1", model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: *clock,
		ManagedPackages: []model.ManagedPackage{{PackageID: "openclaw", Root: root, Present: true,
			Current: "2026.12.2", Releases: 2}},
		OpenClaw: model.OpenClaw{Present: true, Install: &model.OpenClawInstall{Service: model.OpenClawServiceScheduledTask,
			UnitFound: true, UnitManaged: true, UnitPath: model.OpenClawWindowsTask, MainPID: 4242,
			TaskState: model.OpenClawTaskRunning, RunningDirExists: true}}}, *clock); err != nil {
		t.Fatal(err)
	}
	checkin := func(openClaw bool) {
		t.Helper()
		*clock = clock.Add(time.Minute)
		uptime := int64(60)
		if err := s.RecordCheckin("dev-1", model.Checkin{
			SchemaVersion: model.SchemaVersion, SentAt: *clock, AgentVersion: "test", BootID: "boot",
			UptimeSeconds: &uptime, PackageRemovalV1: true, PackageRemovalOpenClawV1: openClaw,
		}, *clock); err != nil {
			t.Fatal(err)
		}
	}
	checkin(false)
	preview, err := s.PreviewPackageRemoval("openclaw", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	if d := preview.Devices[0]; d.Refusal != PackageRemovalRefusedAgentTooOld {
		t.Fatalf("Windows Agent without package_removal_openclaw_v1: %+v", d)
	}
	checkin(true)
	preview, err = s.PreviewPackageRemoval("openclaw", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	if d := preview.Devices[0]; d.Outcome != PackageRemovalRemove || d.Detail != OpenClawTaskRemovalSentence ||
		d.OS != "windows" || d.HandBack || d.Path != "" || d.Release != "2026.12.2" {
		t.Fatalf("OpenClaw in the Windows gateway task: %+v", d)
	}
	if !strings.Contains(OpenClawTaskRemovalSentence, `\clawctl\openclaw-gateway`) {
		t.Fatalf("sentence does not name the task: %q", OpenClawTaskRemovalSentence)
	}
	result, err := s.ApplyPackageRemoval(removalRequest(preview, "key-openclaw-windows"))
	if err != nil {
		t.Fatal(err)
	}
	var spec string
	if err := s.DB().QueryRow(`SELECT d.spec FROM jobs j JOIN desired_state d ON d.desired_id=j.desired_id
	  WHERE j.job_id=?`, result.Devices[0].JobID).Scan(&spec); err != nil {
		t.Fatal(err)
	}
	if spec != `{"kind":"package-removal","schema_version":1,"package_id":"openclaw","target_os":"windows"}` {
		t.Fatalf("spec %s", spec)
	}
}

// TestOpenClawHandBackToTheUsersOwnUnit covers OpenClaw on the user's own
// openclaw-gateway.service with an Agent that can hand it back: the removal
// goes ahead and names the user's own version and Node, with a caveat when
// that version is older than AI-Intune's release or cannot be compared with
// it; it is refused when the Agent could not read the unit's own command,
// and waits when the Agent has not reported it yet.
func TestOpenClawHandBackToTheUsersOwnUnit(t *testing.T) {
	s, clock := removalFixture(t)
	const root = "/home/example-user/.local/share/clawctl/openclaw"
	const unit = "/home/example-user/.config/systemd/user/openclaw-gateway.service"
	*clock = clock.Add(time.Minute)
	uptime := int64(60)
	if err := s.RecordCheckin("dev-1", model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: *clock, AgentVersion: "test", BootID: "boot",
		UptimeSeconds: &uptime, PackageRemovalV1: true, PackageRemovalOpenClawV1: true,
		PackageRemovalOpenClawHandBackV1: true,
	}, *clock); err != nil {
		t.Fatal(err)
	}
	record := func(install model.OpenClawInstall) PackageRemovalDevice {
		t.Helper()
		*clock = clock.Add(time.Minute)
		install.UnitFound, install.UnitPath, install.MainPID = true, unit, 4242
		batch := model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: *clock,
			ManagedPackages: []model.ManagedPackage{{PackageID: "openclaw", Root: root, Present: true, Current: "2026.6.4"}},
			OpenClaw:        model.OpenClaw{Present: true, Install: &install}}
		if err := s.RecordObservation("dev-1", batch, *clock); err != nil {
			t.Fatal(err)
		}
		preview, err := s.PreviewPackageRemoval("openclaw", "machine", "dev-1")
		if err != nil {
			t.Fatal(err)
		}
		return preview.Devices[0]
	}
	const head = "AI-Intune hands OpenClaw back to your own install (version %s on /opt/node24/bin/node) and deletes " +
		"its release 2026.6.4 and its drop-in. Your configuration and data in ~/.openclaw stay, including gateway.mode=local."
	const putBack = " If OpenClaw is running and your own version does not start, AI-Intune puts its release back and deletes nothing."
	cases := []struct {
		own, caveat, detail string
	}{
		{"2026.5.20", HandBackCaveatOwnVersionOlder, fmt.Sprintf(head, "2026.5.20") +
			" Your own version is older than AI-Intune's release, which may have changed this data." + putBack},
		{"2026.6.4", "", fmt.Sprintf(head, "2026.6.4")},
		{"2026.6.10", "", fmt.Sprintf(head, "2026.6.10")},
		{"2026.6.4-beta.1", HandBackCaveatVersionOrderUnknown, fmt.Sprintf(head, "2026.6.4-beta.1") +
			" AI-Intune cannot tell whether your own version is older than its release." + putBack},
	}
	for _, tc := range cases {
		d := record(model.OpenClawInstall{OwnVersion: tc.own, OwnNodePath: "/opt/node24/bin/node",
			OwnExecStart: "/opt/node24/bin/node /srv/openclaw/dist/index.js gateway", OwnRunningDir: "/srv/openclaw"})
		if d.Outcome != PackageRemovalRemove || !d.HandBack || d.Path != unit || d.Release != "2026.6.4" ||
			d.OwnVersion != tc.own || d.OwnNode != "/opt/node24/bin/node" || d.HandBackCaveat != tc.caveat || d.Detail != tc.detail {
			t.Fatalf("own version %s: %+v", tc.own, d)
		}
	}

	// A macOS LaunchAgent is never read as the user's own systemd unit, so
	// the decision names no own service and offers no hand-back.
	if d := record(model.OpenClawInstall{Service: model.OpenClawServiceLaunchd, OwnVersion: "2026.6.4"}); d.Path != "" ||
		d.HandBack || d.Refusal != "" || d.OwnVersion != "" {
		t.Fatalf("launchd job read as an own systemd unit: %+v", d)
	}

	d := record(model.OpenClawInstall{OwnReason: "the unit has no ExecStart of its own"})
	if d.Refusal != PackageRemovalRefusedOwnService || d.Path != unit || d.HandBack ||
		d.OwnReason != "the unit has no ExecStart of its own" ||
		d.Detail != "OpenClaw on this device runs from a service of your own ("+unit+"), and AI-Intune could not read "+
			"how that service starts OpenClaw without AI-Intune's drop-in: the unit has no ExecStart of its own. "+
			"OpenClaw stays. To hand it back yourself, delete zz-clawctl-release.conf from the service's drop-in folder, "+
			"run systemctl --user daemon-reload and restart the service." {
		t.Fatalf("own command not readable: %+v", d)
	}

	d = record(model.OpenClawInstall{})
	if d.Refusal != PackageRemovalRefusedNotMeasured || d.Path != unit ||
		d.Detail != "The Agent has not yet reported how your own service starts OpenClaw. Wait for its next report." {
		t.Fatalf("own command not reported: %+v", d)
	}

	// The removal job is the same as on the installer's unit; the Agent reads
	// the unit again and hands OpenClaw back.
	record(model.OpenClawInstall{OwnVersion: "2026.6.10", OwnNodePath: "/opt/node24/bin/node"})
	preview, err := s.PreviewPackageRemoval("openclaw", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.ApplyPackageRemoval(removalRequest(preview, "key-handback"))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Devices) != 1 || result.Devices[0].JobID == "" || result.Devices[0].Outcome != PackageRemovalRemove {
		t.Fatalf("hand-back apply: %+v", result)
	}
}

// TestHermesRemovalNeedsItsCapabilityAndKeepsData covers the one removable
// package whose data stays: what AI-Intune keeps for Hermes Agent is its
// settings file, so that file is what the Agent measures and what the job's
// evidence names, never the Hermes folder that holds the user's data.
func TestHermesRemovalNeedsItsCapabilityAndKeepsData(t *testing.T) {
	s, clock := removalFixture(t)
	const env = "/home/example-user/.config/clawctl/hermes.env"
	const data = "/home/example-user/.local/share/clawctl/hermes"
	recordManaged(t, s, "dev-1", *clock, model.ManagedPackage{PackageID: "hermes-agent", Root: env,
		Present: true, Current: "2026.5.16"}, nil)
	preview, err := s.PreviewPackageRemoval("hermes-agent", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	if d := preview.Devices[0]; d.Refusal != PackageRemovalRefusedAgentTooOld {
		t.Fatalf("Agent with only package_removal_v1: %+v", d)
	}

	*clock = clock.Add(time.Minute)
	uptime := int64(60)
	if err := s.RecordCheckin("dev-1", model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: *clock, AgentVersion: "test", BootID: "boot",
		UptimeSeconds: &uptime, PackageRemovalV1: true, PackageRemovalHermesV1: true,
	}, *clock); err != nil {
		t.Fatal(err)
	}
	recordManaged(t, s, "dev-1", *clock, model.ManagedPackage{PackageID: "hermes-agent", Root: env,
		Present: true, Current: "2026.5.16"}, nil)
	preview, err = s.PreviewPackageRemoval("hermes-agent", "machine", "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	if d := preview.Devices[0]; d.Outcome != PackageRemovalRemove || d.Detail != HermesRemovalSentence ||
		d.Release != "2026.5.16" || preview.PackageTitle != "Hermes Agent" {
		t.Fatalf("Hermes Agent: %+v", d)
	}
	if PackageRemovalEffect("hermes-agent") != PackageRemovalEffectHermes || !PackageRemovalStopsService("hermes-agent") {
		t.Fatal("Hermes Agent's removal effect is not named")
	}

	result, err := s.ApplyPackageRemoval(removalRequest(preview, "key-hermes"))
	if err != nil {
		t.Fatal(err)
	}
	jobID := result.Devices[0].JobID
	var kind, id, spec string
	if err := s.DB().QueryRow(`SELECT d.resource_kind, d.resource_id, d.spec FROM jobs j
	  JOIN desired_state d ON d.desired_id=j.desired_id WHERE j.job_id=?`, jobID).Scan(&kind, &id, &spec); err != nil {
		t.Fatal(err)
	}
	if kind != "hermes-agent" || id != "hermes-agent" ||
		spec != `{"kind":"package-removal","schema_version":1,"package_id":"hermes-agent","target_os":"linux"}` {
		t.Fatalf("job resource %s/%s spec %s", kind, id, spec)
	}

	token, err := s.ClaimJob(jobID, "dev-1", *clock, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range []deploy.Event{deploy.Start, deploy.FinishWork} {
		if _, err := s.AdvanceJobByAgent(jobID, "dev-1", token, event, *clock); err != nil {
			t.Fatal(err)
		}
	}
	// The Hermes folder holds the user's data and stays, so evidence that it
	// is gone is evidence about the wrong path.
	for _, wrong := range []string{data, data + "/data", "/home/example-user/.local/share/clawctl/hermes-agent"} {
		if packageRemovalEvidenceMatches(model.PackageRemovalVerificationCommand(wrong),
			model.PackageRemovalVerificationStdout, "hermes-agent") {
			t.Fatalf("evidence about %s counts for Hermes Agent", wrong)
		}
	}
	if err := s.RecordVerification(jobID, "dev-1", token, model.PackageRemovalVerificationRuleID,
		model.PackageRemovalVerificationCommand(env), 0, model.PackageRemovalVerificationStdout, "", true, *clock); err != nil {
		t.Fatal(err)
	}
	if state, err := s.MarkSucceededIfVerified(jobID, clock.Add(time.Second)); err != nil || state != deploy.Succeeded {
		t.Fatalf("state=%q err=%v", state, err)
	}

	*clock = clock.Add(time.Minute)
	recordManaged(t, s, "dev-1", *clock, model.ManagedPackage{PackageID: "hermes-agent", Root: env}, nil)
	after, err := s.PreviewPackageRemoval("hermes-agent", "machine", "dev-1")
	if err != nil || after.Devices[0].Outcome != PackageRemovalAlreadyAbsent {
		t.Fatalf("preview after removal = %+v err=%v", after, err)
	}

	// A measurement that names the Hermes folder instead of the settings
	// file is not one the Agent makes, so it cannot say Hermes is gone.
	*clock = clock.Add(time.Minute)
	recordManaged(t, s, "dev-1", *clock, model.ManagedPackage{PackageID: "hermes-agent", Root: data}, nil)
	fleet, err := s.MachineManagedPackages("dev-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range fleet {
		if m.PackageID == "hermes-agent" && m.Error == "" {
			t.Fatalf("Hermes measured at its data folder: %+v", m)
		}
	}
}

// TestPackageRemovalSpecNamesTheDevicesOS checks that the job spec carries
// the device's own operating system family, because the Agent rejects a spec
// whose target is not the system it runs on. A Mac must get "darwin".
func TestPackageRemovalSpecNamesTheDevicesOS(t *testing.T) {
	for _, tc := range []struct{ os, want string }{
		{"Ubuntu 24.04.1 LTS", "linux"},
		{"macOS 15.2", "darwin"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			s, _ := removalFixture(t)
			if _, err := s.DB().Exec(`UPDATE machine_registry SET os=? WHERE machine_id='dev-1'`, tc.os); err != nil {
				t.Fatal(err)
			}
			preview, err := s.PreviewPackageRemoval("claude-code", "machine", "dev-1")
			if err != nil || preview.Removing != 1 {
				t.Fatalf("preview = %+v err=%v", preview, err)
			}
			result, err := s.ApplyPackageRemoval(removalRequest(preview, "key-os-"+tc.want))
			if err != nil || len(result.Devices) != 1 || result.Devices[0].JobID == "" {
				t.Fatalf("result = %+v err=%v", result, err)
			}
			var raw string
			if err := s.DB().QueryRow(`SELECT spec FROM desired_state WHERE desired_id=?`,
				result.Devices[0].DesiredID).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var spec model.PackageRemovalSpec
			if err := json.Unmarshal([]byte(raw), &spec); err != nil || spec.TargetOS != tc.want {
				t.Fatalf("spec = %s err=%v, want target_os %s", raw, err, tc.want)
			}
		})
	}
}

// TestWindowsRemovalJobReachesTheAgent applies a removal on a Windows device
// and checks the Agent's next poll gets the job and can claim it. The Windows
// job gate is fail-closed, so a removal kind it does not know never leaves
// the queue.
func TestWindowsRemovalJobReachesTheAgent(t *testing.T) {
	s, clock := removalFixture(t)
	const winRoot = `C:\Users\ana\.local\share\clawctl\grok`
	if _, err := s.DB().Exec(`UPDATE machine_registry SET os='Windows 11 Pro' WHERE machine_id='dev-1'`); err != nil {
		t.Fatal(err)
	}
	recordManaged(t, s, "dev-1", *clock, model.ManagedPackage{PackageID: "grok", Root: winRoot,
		Present: true, Current: "0.0.0-acceptance", Releases: 1}, nil)
	preview, err := s.PreviewPackageRemoval("grok", "machine", "dev-1")
	if err != nil || preview.Removing != 1 {
		t.Fatalf("preview = %+v err=%v", preview, err)
	}
	result, err := s.ApplyPackageRemoval(removalRequest(preview, "key-windows-dispatch"))
	if err != nil || len(result.Devices) != 1 || result.Devices[0].JobID == "" {
		t.Fatalf("result = %+v err=%v", result, err)
	}
	jobID := result.Devices[0].JobID
	job, ok, err := s.NextJobForMachine("dev-1")
	if err != nil || !ok || job.JobID != jobID {
		t.Fatalf("next job = %+v ok=%t err=%v, want %s", job, ok, err, jobID)
	}
	if _, err := s.ClaimJob(jobID, "dev-1", *clock, time.Minute); err != nil {
		t.Fatalf("claim: %v", err)
	}
}
