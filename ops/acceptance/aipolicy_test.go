package main

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/catalog"
)

func aiFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "aipolicy", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestAIPolicyOptions(t *testing.T) {
	hub := []string{"wsl.exe", "-d", "Debian-13", "--exec", "/bin/hub", "--db", "/state/hub.sqlite"}
	// Enumerate all combinations, including no source, two sources,
	// missing work or Hub command, and both OpenClaw flags.
	for _, goos := range []string{"darwin", "windows", "linux"} {
		for flags := range 256 {
			o := options{
				keyed: flags&1 != 0, windowsInstaller: flags&2 != 0, openClaw: flags&4 != 0,
				openClawTask: flags&8 != 0, aiPolicy: flags&16 != 0,
			}
			if flags&32 != 0 {
				o.agent = "agent"
			}
			if flags&64 != 0 {
				o.work = "work"
			}
			if flags&128 != 0 {
				o.hub = hub
			}
			plain := o.agent != "" && !o.keyed && !o.windowsInstaller && !o.openClawTask &&
				!o.aiPolicy && (!o.openClaw || goos == "darwin")
			mac := goos == "darwin" && o.agent == "" && o.keyed && !o.windowsInstaller && !o.openClaw && !o.openClawTask
			win := goos == "windows" && o.agent != "" && o.windowsInstaller && !o.keyed && !o.openClaw
			want := (mac || win || plain) && o.work != "" && len(o.hub) > 0
			if err := validateOptions(o, goos); (err == nil) != want {
				t.Errorf("%s %+v: %v, want allowed=%t", goos, o, err, want)
			}
		}
	}
	if strings.Count(errUsage.Error(), "[--ai-policy]") != 2 {
		t.Fatal(errUsage)
	}
	for _, tc := range []struct {
		goos string
		opts options
		want string
	}{
		{"linux", options{keyed: true}, "--keyed-installer runs install-agent-macos.sh; run it on macOS"},
		{"darwin", options{agent: "a", windowsInstaller: true}, "--windows-installer runs install-agent-windows.ps1; run it on Windows"},
		{"windows", options{agent: "a", openClaw: true}, "--openclaw-launchd installs OpenClaw as a LaunchAgent through the Hub; run it on macOS with --agent alone"},
		{"darwin", options{agent: "a", openClawTask: true}, "--openclaw-task installs OpenClaw in the gateway task the Windows installer registers; run it on Windows with --windows-installer"},
		{"darwin", options{agent: "a", openClaw: true, hub: []string{"hub"}}, "--openclaw-launchd needs the Hub command to name its database with --db, so the run can place artifacts beside it"},
		{"windows", options{agent: "a", windowsInstaller: true, openClawTask: true, hub: []string{"hub"}}, "--openclaw-task needs the Hub command to be wsl.exe [-d <distribution>] --exec <hub> ... --db <absolute Linux path>, so the run can copy artifacts beside the database"},
		{"linux", options{agent: "a", aiPolicy: true}, "--ai-policy runs with --keyed-installer on macOS or --windows-installer on Windows"},
	} {
		tc.opts.work = "work"
		if tc.opts.hub == nil {
			tc.opts.hub = hub
		}
		if err := validateOptions(tc.opts, tc.goos); err == nil || err.Error() != tc.want {
			t.Errorf("%+v: got %v, want %s", tc.opts, err, tc.want)
		}
	}
}

func TestAIPolicyKeygenCommand(t *testing.T) {
	for _, tc := range []struct {
		goos string
		hub  []string
		want []string
	}{
		{"darwin", []string{"build/hub", "serve", "--db", "/state/keyed/hub.db"},
			[]string{"build/hub", "ai-policy", "keygen", "--out", "/state/keyed/ai-policy.pem"}},
		{"windows", []string{"wsl.exe", "-d", "Debian-13", "--exec", "/root/hub", "--db=/root/state/hub.db"},
			[]string{"wsl.exe", "-d", "Debian-13", "--exec", "/root/hub", "ai-policy", "keygen", "--out", "/root/state/ai-policy.pem"}},
	} {
		original := slices.Clone(tc.hub)
		argv, path, err := aiKeygenCommand(tc.goos, tc.hub)
		if err != nil || !slices.Equal(argv, tc.want) || path != tc.want[len(tc.want)-1] || !slices.Equal(original, tc.hub) {
			t.Errorf("%s keygen: %q, %q, %v, Hub %q", tc.goos, argv, path, err, tc.hub)
		}
	}
	for _, hub := range [][]string{
		{"hub", "--db", "/state/db"},
		{"wsl.exe", "--exec", "/hub", "--db", "relative/db"},
		{"wsl.exe", "/hub", "--db", "/state/db"},
		{"wsl.exe", "--exec", "/hub"},
	} {
		o := options{agent: "agent", work: "work", hub: hub, windowsInstaller: true, aiPolicy: true}
		if err := validateOptions(o, "windows"); err == nil || !strings.Contains(err.Error(), "wsl.exe") {
			t.Errorf("Windows accepted %q: %v", hub, err)
		}
	}
	if _, _, err := aiKeygenCommand("darwin", []string{"hub"}); err == nil {
		t.Fatal("keygen without --db")
	}
}

func TestAIPolicyHubEnv(t *testing.T) {
	const name = "CLAWCTL_AI_POLICY_SIGNING_KEY"
	t.Setenv(name, "inherited")
	t.Setenv("WSLENV", name)
	for _, paths := range [][]string{nil, {""}, {"/state/ai-policy.pem"}} {
		env := hubEnv(1234, "setup", paths...)
		var forwarded []string
		count := 0
		for _, kv := range env {
			k, v, _ := strings.Cut(kv, "=")
			switch k {
			case "WSLENV":
				forwarded = strings.Split(v, ":")
			case name:
				count++
				if v != "/state/ai-policy.pem" {
					t.Error("wrong signing key path")
				}
			}
		}
		want := len(paths) == 1 && paths[0] != ""
		if count > 1 || (count == 1) != want || slices.Contains(forwarded, name) != want || !slices.Contains(forwarded, "CLAWCTL_SETUP_CODE") {
			t.Errorf("want signing=%t, count=%d WSLENV=%v", want, count, forwarded)
		}
	}
}

func TestAIPolicyRoleProjection(t *testing.T) {
	role, err := aipolicy.DecodeDraft([]byte(aiDraft))
	if err != nil {
		t.Fatal(err)
	}
	if role.Role != "acceptance" || !slices.Equal(role.Tools, []string{"claude"}) || role.Requirements.Usage.ClaudeCodeMetrics {
		t.Fatalf("unexpected role %+v", role)
	}
	want := map[string]json.RawMessage{
		"allowedMcpServers": json.RawMessage(`[{"serverUrl":"https://mcp.example.com/docs/*"}]`),
		"deniedMcpServers":  json.RawMessage(`[{"serverName":"shell-exec"}]`),
	}
	if got := aipolicy.ClaudeTarget(&role); !reflect.DeepEqual(got.Values, want) || !slices.Equal(got.Keys, []string{"allowedMcpServers", "deniedMcpServers"}) {
		t.Fatalf("unexpected Claude settings %+v", got)
	}
}

func TestAIPolicyInstallScript(t *testing.T) {
	const command = "first line\r\nsecond line  \n"
	for _, tc := range []struct {
		goos, arch, shell, name string
		runner                  []string
	}{
		{"darwin", "arm64", "sh", "ai-helper-install.sh", []string{"/bin/bash"}},
		{"windows", "amd64", "powershell", "ai-helper-install.ps1", []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File"}},
	} {
		work := t.TempDir()
		d := aiHelperInstall{MachineID: "m", Platform: catalog.Platform{OS: tc.goos, Arch: tc.arch}, Shell: tc.shell, Command: command}
		for _, mutate := range []func(*aiHelperInstall){
			func(d *aiHelperInstall) { d.MachineID = "other" },
			func(d *aiHelperInstall) { d.Platform.OS = "linux" },
			func(d *aiHelperInstall) { d.Platform.Arch = "other" },
			func(d *aiHelperInstall) { d.Shell = "other" },
			func(d *aiHelperInstall) { d.Command = "" },
		} {
			bad := d
			mutate(&bad)
			if _, err := bad.script(tc.goos, tc.arch, "m", work); err == nil {
				t.Errorf("%s: accepted %+v", tc.goos, bad)
			}
		}
		if entries, err := os.ReadDir(work); err != nil || len(entries) != 0 {
			t.Fatal("refused descriptor wrote a script", err)
		}
		path := filepath.Join(work, tc.name)
		got, err := d.script(tc.goos, tc.arch, "m", work)
		if err != nil || !slices.Equal(got, append(tc.runner, path)) {
			t.Fatalf("%s: argv %q, %v", tc.goos, got, err)
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != command {
			t.Errorf("%s: command changed, %v", tc.goos, err)
		}
	}
}

func TestAIPolicyReportPredicates(t *testing.T) {
	var reports map[string]aiBoard
	if err := json.Unmarshal(aiFixture(t, "reports.json"), &reports); err != nil {
		t.Fatal(err)
	}
	assigned := reports["delivered"].Machines[0]
	revoked := reports["revoked"].Machines[0]
	check := func(name string, ready func(aiMachine) bool, changes ...func(*aiMachine)) {
		t.Helper()
		good := reports[name].Machines[0]
		if !ready(good) {
			t.Fatalf("%s: refused fixture %+v", name, good)
		}
		for i, change := range changes {
			bad := good
			bad.Files = slices.Clone(good.Files)
			change(&bad)
			if ready(bad) {
				t.Errorf("%s: accepted change %d: %+v", name, i, bad)
			}
		}
	}
	check("settings", func(m aiMachine) bool { return m.settingsApplied(1) },
		func(m *aiMachine) { m.PolicyID = "another" },
		func(m *aiMachine) { m.PolicyRevision++ },
		func(m *aiMachine) { m.Verdict = "pending" })
	check("delivered", func(m aiMachine) bool { return m.delivered("role1") },
		func(m *aiMachine) { m.Effective.Role = "other" },
		func(m *aiMachine) { m.Effective.Digest = "wrong" },
		func(m *aiMachine) { m.Effective.Revision++ },
		func(m *aiMachine) { m.Latest = aiIssue{} },
		func(m *aiMachine) { m.Delivered.State = "pending" })
	check("first", func(m aiMachine) bool { return m.firstApply(assigned) },
		func(m *aiMachine) { m.Latest.Digest = "wrong" },
		func(m *aiMachine) { m.Latest.Revision-- },
		func(m *aiMachine) { m.Helper.Version = "" },
		func(m *aiMachine) { m.Helper.State = "status_unavailable" },
		func(m *aiMachine) { m.Applied.Error = "status_unreadable" },
		func(m *aiMachine) { m.Applied.State = "pending" },
		func(m *aiMachine) { m.Files[0].Result = "applied" },
		func(m *aiMachine) { m.Files[2].Result = "adopted" })
	check("takeover", func(m aiMachine) bool { return m.takenOver(assigned) },
		func(m *aiMachine) { m.Latest.Digest = "wrong" },
		func(m *aiMachine) { m.Latest.Revision-- },
		func(m *aiMachine) { m.Files[0].Authority = "created" },
		func(m *aiMachine) { m.Files[0].Result = "adopted" },
		func(m *aiMachine) { m.Delivered.State = "pending" },
		func(m *aiMachine) { m.Helper.State = "partial" },
		func(m *aiMachine) { m.Applied.State = "pending" },
		func(m *aiMachine) { m.Checked.State = "pending" },
		func(m *aiMachine) { m.InEffect = false })
	check("revoked", func(m aiMachine) bool { return m.revoked(assigned.Latest) },
		func(m *aiMachine) { m.Latest.Revision = assigned.Latest.Revision },
		func(m *aiMachine) { m.Latest.Digest = assigned.Latest.Digest },
		func(m *aiMachine) { m.Delivered.State = "delivered" },
		func(m *aiMachine) { m.Helper.State = "not_installed" })
	check("uninstalled", func(m aiMachine) bool { return m.notInstalled(revoked.Latest) },
		func(m *aiMachine) { m.Latest = assigned.Latest },
		func(m *aiMachine) { m.Helper.State = "status_unavailable" })
}

func TestAIPolicyFileChecks(t *testing.T) {
	dir := t.TempDir()
	p := aiPaths{settings: filepath.Join(dir, "settings.json"), role: filepath.Join(dir, "role.json"), status: dir}
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const original = "{\"permissions\":{\"deny\":[\"WebFetch\"]}}\n"
	write(p.settings, original)
	if p.checkFirstApply() == nil {
		t.Fatal("accepted missing role file")
	}
	write(p.role, `{"schema":"wrong"}`)
	if p.checkFirstApply() == nil {
		t.Fatal("accepted wrong role file schema")
	}
	write(p.role, `{"schema":"clawctl-ai-role-file/v1"}`)
	if err := p.checkFirstApply(); err != nil {
		t.Fatal(err)
	}
	write(p.settings, strings.TrimSpace(original))
	if p.checkFirstApply() == nil {
		t.Fatal("accepted missing newline before takeover")
	}

	role, err := aipolicy.DecodeDraft([]byte(aiDraft))
	if err != nil {
		t.Fatal(err)
	}
	const permissions = `"permissions": { "deny": [ "WebFetch" ] }`
	const allow = `"allowedMcpServers": [ {"serverUrl":"https://mcp.example.com/docs/*"} ]`
	const deny = `"deniedMcpServers": [ {"serverName":"shell-exec"} ]`
	const takeover = "{" + deny + "," + permissions + "," + allow + "}"
	const revoked = "{" + permissions + "}"
	for _, tc := range []struct {
		data string
		role *aipolicy.Role
		ok   bool
	}{
		{takeover, &role, true},
		{"{" + permissions + "," + allow + "}", &role, false},
		{"{" + permissions + "," + deny + "}", &role, false},
		{strings.Replace(takeover, "shell-exec", "other", 1), &role, false},
		{strings.Replace(takeover, `"shell-exec"}`, `"shell-exec"},{"serverName":"extra"}`, 1), &role, false},
		{strings.Replace(takeover, "WebFetch", "Bash", 1), &role, false},
		{revoked, nil, true},
		{original, nil, true},
		{"{" + permissions + "," + deny + "}", nil, false},
		{"{" + permissions + "," + allow + "}", nil, false},
		{"{" + permissions + `,"allowedMcpServers":null}`, nil, false},
		{strings.Replace(revoked, "WebFetch", "Bash", 1), nil, false},
		{"{}", nil, false},
		{"{", nil, false},
	} {
		write(p.settings, tc.data)
		if err := p.checkSettings(tc.role); (err == nil) != tc.ok {
			t.Errorf("settings %s: %v, want accepted=%t", tc.data, err, tc.ok)
		}
	}
	r := aiPolicyRun{paths: p}
	write(p.settings, revoked)
	write(filepath.Join(dir, "status.json"), `{"envelope_digest":"revoked","issue_revision":2,"files":[
		{"file_id":"clawctl/ai-role","result":"clear"},{"file_id":"claude-code/managed-settings","result":"removed"}]}`)
	issue := aiIssue{Revision: 2, Digest: "revoked"}
	if r.checkRevocation(issue) == nil {
		t.Fatal("accepted role file left on disk")
	}
	if err := os.Remove(p.role); err != nil {
		t.Fatal(err)
	}
	if err := r.checkRevocation(issue); err != nil || len(r.lines) != 2 {
		t.Fatalf("revocation %v, %v", r.lines, err)
	}
	issue.Digest = "other"
	if r.checkRevocation(issue) == nil {
		t.Fatal("accepted status for another issue")
	}
}

func TestLaunchctlPrintFacts(t *testing.T) {
	sample := string(aiFixture(t, "launchctl-print.txt"))
	for _, tc := range []struct {
		line, exit string
	}{
		{"last exit code = 0", "0"},
		{"", "absent"},
		{"last exit code = (never exited)", "(never exited)"},
	} {
		f, err := parseLaunchctlPrint(strings.Replace(sample, "last exit code = 0", tc.line, 1))
		if err != nil || f.runs != 3 || f.state != "not running" || f.exit != tc.exit {
			t.Errorf("launchctl %q: %+v, %v", tc.line, f, err)
		}
	}
	for _, bad := range []string{"", strings.Replace(sample, "exit code = 0", "exit code = 2", 1),
		strings.Replace(sample, "runs = 3", "runs = bad", 1), strings.Replace(sample, "state = not running", "", 1)} {
		if _, err := parseLaunchctlPrint(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestHelperTaskFacts(t *testing.T) {
	sample := string(aiFixture(t, "task.json"))
	first, err := parseHelperTask(sample)
	if err != nil || first.LastRunTime.Format(time.RFC3339Nano) != "2026-12-29T14:18:00.1234567Z" {
		t.Fatalf("task %+v, %v", first, err)
	}
	for _, pair := range [][2]string{
		{"SYSTEM", "Administrator"}, {"ServiceAccount", "S4U"}, {"Highest", "Limited"},
		{"MSFT_TaskBootTrigger", "MSFT_TaskLogonTrigger"}, {"PT1M", "PT2M"},
		{`"Interval":"PT1M"}`, `"Interval":"PT1M"},{"Class":"MSFT_TaskLogonTrigger","Enabled":true,"Interval":""}`},
		{"true", "false"}, {"LastTaskResult", "missing"}, {"LastRunTime", "missing"},
	} {
		if _, err := parseHelperTask(strings.Replace(sample, pair[0], pair[1], 1)); err == nil {
			t.Errorf("accepted %s = %s", pair[0], pair[1])
		}
	}
	next, err := parseHelperTask(strings.Replace(sample, "SYSTEM", "S-1-5-18", 1))
	if err != nil {
		t.Fatal(err)
	}
	for _, gap := range []time.Duration{-time.Second, 0, time.Minute, 90 * time.Second, 90*time.Second + time.Nanosecond} {
		next.LastRunTime = first.LastRunTime.Add(gap)
		want := gap > 0 && gap <= 90*time.Second
		if err := checkTaskRuns(first, next); (err == nil) != want {
			t.Errorf("task gap %s: %v, want accepted=%t", gap, err, want)
		}
	}
	next.LastRunTime = first.LastRunTime.Add(time.Minute)
	*next.LastTaskResult = 1
	if checkTaskRuns(first, next) == nil {
		t.Error("accepted failed second run")
	}
	*next.LastTaskResult, *first.LastTaskResult = 0, 1
	if checkTaskRuns(first, next) == nil {
		t.Error("accepted failed first run")
	}
}

func TestAIPolicyDeliveryDelay(t *testing.T) {
	start := time.Unix(1800000000, 0).UTC()
	for goos, limit := range map[string]time.Duration{"darwin": 20 * time.Second, "windows": 90 * time.Second} {
		for _, delta := range []time.Duration{-time.Second, 0, limit - time.Millisecond, limit, limit + time.Millisecond} {
			got, err := aiDeliveryDelay(goos, start, start.Add(delta))
			if got != delta || (err == nil) != (delta >= 0 && delta <= limit) {
				t.Errorf("%s delta %s got %s, %v", goos, delta, got, err)
			}
		}
		if _, err := aiDeliveryDelay(goos, time.Time{}, start); err == nil {
			t.Fatal("accepted missing delivery")
		}
		if _, err := aiDeliveryDelay(goos, start, time.Time{}); err == nil {
			t.Fatal("accepted missing result")
		}
	}

	// A repeated observation must not reset either end of a delivery.
	private := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	public := private.Public().(ed25519.PublicKey)
	d := newAIDeliveries()
	observe := func(name, body string, after time.Duration) {
		t.Helper()
		if err := d.observe(name, []byte(body), start.Add(after), public); err != nil {
			t.Fatal(err)
		}
	}
	var assignment, revocation string
	for i := range 2 {
		envelope := aipolicy.Envelope{
			Schema: aipolicy.EnvelopeSchema, MachineID: "m", KeyID: aipolicy.KeyID(public),
			IssueRevision: int64(i + 1), Execution: "managed", Scope: "machine", ScopeID: "m",
			AssignmentRevision: int64(i + 1), IssuedAt: aipolicy.FormatTime(start), ExpiresAt: aipolicy.FormatTime(start.Add(time.Hour)),
		}
		var body []byte
		if i == 0 {
			role, err := aipolicy.DecodeDraft([]byte(aiDraft))
			if err != nil {
				t.Fatal(err)
			}
			role.Revision = 1
			body, err = aipolicy.Canonical(role)
			if err != nil {
				t.Fatal(err)
			}
			envelope.Role, envelope.RoleRevision, envelope.RoleDigest = &role.Role, 1, aipolicy.Digest(body)
		}
		_, signed, digest, err := aipolicy.IssueEnvelope(private, envelope)
		if err != nil {
			t.Fatal(err)
		}
		bundle, err := aipolicy.MarshalBundle(signed, body)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			assignment = digest
		} else {
			revocation = digest
		}
		at := time.Duration(i) * time.Minute
		observe("bundle.json", string(bundle), at)
		observe("bundle.json", string(bundle), at+time.Second)
		status := fmt.Sprintf(`{"envelope_digest":%q}`, digest)
		observe("status.json", status, at+time.Duration(i+3)*time.Second)
		observe("status.json", status, at+50*time.Second)
	}
	observe("restore-grant.json", "grant", 10*time.Second)
	observe("restore-grant.json", "refresh", 15*time.Second)
	observe("restore-result.json", `{"job_id":"other"}`, 11*time.Second)
	observe("restore-result.json", `{"job_id":"job"}`, 16*time.Second)
	observe("restore-result.json", `{"job_id":"job"}`, 55*time.Second)
	var r aiPolicyRun
	want := []string{"assignment delivery 3s", "grant delivery 6s", "revocation delivery 4s"}
	if err := r.checkDeliveries("darwin", d, assignment, "job", revocation); err != nil || !slices.Equal(r.lines, want) {
		t.Fatalf("deliveries %v, %v", r.lines, err)
	}
	if err := r.checkDeliveries("windows", d, assignment, "restore", revocation); err == nil {
		t.Fatal("accepted wrong job ID")
	}
	if err := r.checkDeliveries("windows", d, assignment, "job", "missing"); err == nil {
		t.Fatal("accepted missing revocation")
	}

	// Exercise the goroutine and the final poll without a timer or a live helper.
	dir := t.TempDir()
	path := filepath.Join(dir, "restore-result.json")
	if err := os.WriteFile(path, []byte(`{"job_id":"job"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, start, start); err != nil {
		t.Fatal(err)
	}
	stop := watchAIDeliveries(aiPaths{inbox: dir, status: dir}, public)
	snapshot := stop()
	if !snapshot.results["job"].Equal(start) || len(snapshot.problems) == 0 || stop() != snapshot {
		t.Fatalf("watcher snapshot %+v", snapshot)
	}
}

func TestAIPolicyUninstallChecks(t *testing.T) {
	t.Setenv("ProgramFiles", "/programs")
	t.Setenv("ProgramData", "/data")
	for _, goos := range []string{"darwin", "windows"} {
		p, err := aiHostPaths(goos)
		if err != nil {
			t.Fatal(err)
		}
		base := "/Library/Application Support"
		exe := "/usr/local/libexec/clawctl/clawctl-policy-helper"
		cmd := []string{"sudo", "-n", exe, "uninstall", "--purge"}
		if goos == "windows" {
			base = "/data"
			exe = "/programs/clawctl/clawctl-policy-helper.exe"
			cmd = []string{exe, "uninstall", "--purge"}
		}
		if got := p.uninstallCommand(goos); !slices.Equal(got, cmd) {
			t.Errorf("%s uninstall %q, want %q", goos, got, cmd)
		}
		absent := []string{exe, base + "/clawctl/ai-policy-helper.json", base + "/clawctl-policy",
			base + "/clawctl-policy-status", base + "/clawctl-policy-inbox"}
		if goos == "darwin" {
			absent = append(absent, "/Library/LaunchDaemons/com.clawctl.policy-helper.plist")
		}
		if err := p.uninstalled(goos, false, []string{p.settings, base + "/clawctl/ai-policy-helper.lock"}); err != nil {
			t.Errorf("%s: %v", goos, err)
		}
		if p.uninstalled(goos, true, nil) == nil {
			t.Errorf("%s accepted remaining trigger", goos)
		}
		for _, name := range absent {
			if p.uninstalled(goos, false, []string{name}) == nil {
				t.Errorf("%s accepted remaining %s", goos, name)
			}
		}
	}
}

// Serve the operator protocol in memory. No listener, Agent or OS task is
// needed to check the driver's session, confirmations and restore IDs.
type aiTransport func(*http.Request) (*http.Response, error)

func (f aiTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestAIPolicyOperatorFlow(t *testing.T) {
	const settings = `"policy_id":"acceptance-ai-policy","checkin_interval_seconds":30,"observation_interval_seconds":60`
	const scope = `"scope":"machine","scope_id":"m","policy_id":"acceptance-ai-policy","policy_revision":1`
	const assign = `"scope_type":"machine","scope_id":"m","mode":"role","role":"acceptance","role_revision":1`
	const revoke = `"scope_type":"machine","scope_id":"m","mode":"none"`
	const restore = `"machine_id":"m","file_id":"claude-code/managed-settings"`
	const digest = `"preview_digest":"preview"`
	const draft = `"draft":` + aiDraft
	requests := []struct {
		route, fields, response string
		code                    int
	}{
		{"setting-policies/preview", settings, `{"preview_digest":"preview","current_revision":0}`, 200},
		{"setting-policies", settings + "," + digest + `,"confirm_policy_id":"acceptance-ai-policy","expected_revision":0,"reason":"CI acceptance"`, `{"policy_revision":1}`, 201},
		{"setting-assignments/preview", scope, `{"preview_digest":"preview"}`, 200},
		{"setting-assignments", scope + "," + digest + `,"confirm_scope_id":"m","reason":"CI acceptance"`, "{}", 201},
		{"settings", "", "{\n\"machines\":[{\"machine_id\":\"m\",\"policy_id\":\"acceptance-ai-policy\",\"policy_revision\":1,\"verdict\":\"applied\"}]}\n", 200},
		{"ai-roles/preview", draft, `{"preview_digest":"preview","current_revision":0}`, 200},
		{"ai-roles", draft + "," + digest + `,"expected_revision":0`, `{"role":"acceptance","revision":1,"digest":"role1"}`, 201},
		{"ai-role-assignments/preview", assign, `{"preview_digest":"preview","current_assignment_revision":0}`, 200},
		{"ai-role-assignments", assign + "," + digest + `,"expected_assignment_revision":0`, "{}", 201},
		{"ai-file-restores/preview", restore, `{"operation":"takeover","precondition":"ver:1234567890abcdef1234567890abcdef","preview_digest":"preview"}`, 200},
		{"ai-file-restores", restore + "," + digest + `,"confirm_machine_id":"m"`, `{"restore_id":"approval","job_id":"job"}`, 201},
		{"jobs/job", "", `{"item":{"state":"succeeded"}}`, 200},
		{"ai-file-restores?machine=m", "", `{"restores":[{"restore_id":"approval","outcome":"restored"}]}`, 200},
		{"ai-role-assignments/preview", revoke, `{"preview_digest":"preview","current_assignment_revision":1}`, 200},
		{"ai-role-assignments", revoke + "," + digest + `,"expected_assignment_revision":1`, "{}", 201},
	}
	keys := map[string]bool{}
	keyPattern := regexp.MustCompile(`^acceptance-[0-9a-f]{32}$`)
	hub := newHubClient("http://hub.invalid")
	hub.session = "session"
	hub.http.Transport = aiTransport(func(req *http.Request) (*http.Response, error) {
		if len(requests) == 0 {
			t.Fatalf("extra request %s", req.URL)
		}
		want := requests[0]
		requests = requests[1:]
		cookie, err := req.Cookie(sessionCookie)
		if err != nil || cookie.Value != hub.session || req.URL.RequestURI() != "/v1/operator/"+want.route {
			t.Fatalf("unexpected session or route %s", req.URL)
		}
		if want.fields != "" {
			var fields, got map[string]any
			if err := json.Unmarshal([]byte("{"+want.fields+"}"), &fields); err != nil {
				t.Fatal(err)
			}
			if req.Method != http.MethodPost || json.NewDecoder(req.Body).Decode(&got) != nil || !reflect.DeepEqual(fields, got) {
				t.Fatalf("%s got %v, want %v", want.route, got, fields)
			}
		} else if req.Method != http.MethodGet {
			t.Fatalf("expected GET %s", want.route)
		}
		key := req.Header.Get("Idempotency-Key")
		if want.code == http.StatusCreated {
			if !keyPattern.MatchString(key) || keys[key] {
				t.Errorf("bad or reused idempotency key for %s", want.route)
			}
			keys[key] = true
		} else if key != "" {
			t.Errorf("unexpected key for %s", want.route)
		}
		return &http.Response{StatusCode: want.code, Body: io.NopCloser(strings.NewReader(want.response))}, nil
	})
	r := aiPolicyRun{hub: hub, machine: "m", work: t.TempDir()}
	if err := r.setReportingPace(); err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(filepath.Join(r.work, "ai-policy-report.log"))
	if err != nil || !strings.Contains(string(log), r.lastReport) || !json.Valid([]byte(r.lastReport)) || strings.Contains(r.lastReport, "\n") {
		t.Fatalf("report log %q, %v", log, err)
	}
	if got, err := r.publishRole(); err != nil || got != "role1" {
		t.Fatalf("publish %q, %v", got, err)
	}
	if err := r.assignRole("role"); err != nil {
		t.Fatal(err)
	}
	if job, err := r.takeOver(); err != nil || job != "job" {
		t.Fatalf("restore job %q, %v", job, err)
	}
	if err := r.assignRole("none"); err != nil || len(requests) != 0 {
		t.Fatalf("revoke: %v, %d requests missing", err, len(requests))
	}
	for _, preview := range []string{
		`{"operation":"restore","precondition":"ver:1234567890abcdef1234567890abcdef","preview_digest":"preview"}`,
		`{"operation":"takeover","precondition":"absent","preview_digest":"preview"}`,
		`{"operation":"takeover","precondition":"ver:bad","preview_digest":"preview"}`,
	} {
		hub.http.Transport = aiTransport(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path != "/v1/operator/ai-file-restores/preview" {
				t.Fatalf("applied invalid restore preview %s", preview)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(preview))}, nil
		})
		if _, err := r.takeOver(); err == nil || !strings.Contains(err.Error(), "restore preview") {
			t.Errorf("expected restore preview refusal, got %v", err)
		}
	}
}

func TestAIPolicyNativeCommands(t *testing.T) {
	p, err := aiHostPaths("darwin")
	if err != nil {
		t.Fatal(err)
	}
	const base = "/Library/Application Support"
	const dir = base + "/ClaudeCode"
	const settings = dir + "/managed-settings.json"
	const source = "work/ai-managed-settings.json"
	admin := p.adminCommands("darwin", "work")
	want := aiAdminCommands{
		source:  source,
		mkdir:   []string{"sudo", "-n", "/bin/mkdir", "-p", dir},
		install: []string{"sudo", "-n", "/usr/bin/install", "-m", "0644", source, settings},
		remove:  []string{"sudo", "-n", "/bin/rm", "-f", settings},
		rmdir:   []string{"sudo", "-n", "/bin/rmdir", dir},
	}
	if !reflect.DeepEqual(admin, want) || p.role != base+"/clawctl/ai-role.json" {
		t.Errorf("macOS paths or commands %+v, %+v", p, admin)
	}
	if argv := aiTriggerCommand("darwin"); !slices.Equal(argv, []string{"/bin/launchctl", "print", "system/com.clawctl.policy-helper"}) {
		t.Error(argv)
	}
	checkCommands := func(stage string, want ...[]string) {
		t.Helper()
		var got [][]string
		for _, command := range p.fileCommands("darwin", stage) {
			got = append(got, command.argv)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %q, want %q", stage, got, want)
		}
	}
	file := []string{"/bin/ls", "-lO", settings}
	checkCommands("administrator", file, []string{"/usr/bin/csrutil", "status"},
		[]string{"/bin/ls", "-ldO", base}, []string{"/bin/ls", "-ldO", dir})
	checkCommands("takeover", file, []string{"/usr/bin/stat", "-f", "%Su %Sp", base + "/clawctl-policy-inbox"})
	r := aiPolicyRun{paths: p}
	if r.recordFileFacts("darwin", "administrator", "directory", "drwxr-xr-x  2 root wheel restricted 64 "+dir) == nil {
		t.Error("accepted restricted directory")
	}

	t.Setenv("ProgramFiles", "/Program Files")
	t.Setenv("ProgramData", "/data")
	p, err = aiHostPaths("windows")
	if err != nil {
		t.Fatal(err)
	}
	r = aiPolicyRun{paths: p}
	if !reflect.DeepEqual(p.adminCommands("windows", "work"), aiAdminCommands{}) || p.role != "/data/clawctl/ai-role.json" {
		t.Errorf("unexpected Windows file commands or role path %+v", p)
	}
	checkScript := func(argv []string, parts ...string) {
		t.Helper()
		if len(argv) != 5 || !slices.Equal(argv[:4], []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-Command"}) {
			t.Fatalf("unexpected PowerShell argv %q", argv)
		}
		for _, part := range parts {
			if !strings.Contains(argv[4], part) {
				t.Errorf("missing %q in %s", part, argv[4])
			}
		}
	}
	checkScript(aiTriggerCommand("windows"), "Get-ScheduledTask -TaskPath '\\clawctl\\'", "clawctl-policy-helper",
		"Get-ScheduledTaskInfo", "LastRunTime.ToUniversalTime().ToString('o')", "LastTaskResult", "CimClassName",
		"Repetition.Interval", "Principal.UserId", "Principal.LogonType", "Principal.RunLevel")
	const acl = `{"Version":"10.0.26100.0","FileSystem":"NTFS","ACLs":[
		{"Path":"/data","Sddl":"D:AI"},{"Path":"/Program Files","Sddl":"D:AI"},
		{"Path":"/Program Files/ClaudeCode","Sddl":"D:AI"},
		{"Path":"/Program Files/ClaudeCode/managed-settings.json","Sddl":"D:AI"}`
	const before = acl + "]}"
	const after = acl + `,{"Path":"/data/clawctl-policy-inbox","Sddl":"D:AI"}]}`
	for stage, data := range map[string]string{"administrator": before, "takeover": after} {
		cmd := p.fileCommands("windows", stage)[0]
		checkScript(cmd.argv, "[Environment]::OSVersion.Version", "(Get-Volume -DriveLetter $env:SystemDrive[0]).FileSystem",
			"(Get-Acl -LiteralPath $_).Sddl", "'/data'", "'/Program Files'", "'/Program Files/ClaudeCode'", "'/Program Files/ClaudeCode/managed-settings.json'")
		if strings.Contains(cmd.argv[4], "'/data/clawctl-policy-inbox'") != (stage == "takeover") {
			t.Error("unexpected inbox timing", stage)
		}
		if err := r.recordFileFacts("windows", stage, cmd.name, data); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{before, strings.Replace(after, "NTFS", "FAT32", 1), strings.Replace(after, "D:AI", "", 1)} {
		if r.recordFileFacts("windows", "takeover", "ACL", bad) == nil {
			t.Errorf("accepted incomplete or wrong facts %s", bad)
		}
	}
}
