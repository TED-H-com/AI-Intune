package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/probe"
)

const (
	macHome     = "/Users/tester"
	macUID      = 501
	macOldVer   = "2026.6.6"
	macNodeVers = "v24.15.0"
)

// launchdFixture stands in for one Mac: a file system under root, launchd's
// view of the gateway's job, the processes it runs and the gateway's health.
// launchctl bootstrap reads the plist the executor wrote, the way launchd
// does, so every check reads back what was really written.
type launchdFixture struct {
	t        *testing.T
	root     string
	body     []byte
	install  *model.OpenClawInstall
	loaded   bool
	args     []string
	pid      int
	nextPID  int
	calls    []string
	npmCalls int
	// healthy says whether the gateway launchd runs with these arguments
	// answers /health.
	healthy func(args []string) bool
	// argvOf overrides what the process table says about a pid.
	argvOf     func(pid int, args []string) []string
	printErr   error
	portErr    error
	bootstrapE error
}

func newLaunchdFixture(t *testing.T) *launchdFixture {
	t.Helper()
	f := &launchdFixture{t: t, root: t.TempDir(), body: []byte("openclaw tarball"), nextPID: 700,
		healthy: func([]string) bool { return true }}
	f.install = &model.OpenClawInstall{Service: model.OpenClawServiceLaunchd,
		UnitReason: "no launchd job " + model.OpenClawLaunchdLabel + " in gui/501"}
	for _, dir := range []string{
		filepath.Join(macHome, ".local", "share"),
		filepath.Join(macHome, "Library", "LaunchAgents"),
		filepath.Join(macHome, ".openclaw", "state"),
	} {
		if err := os.MkdirAll(f.path(dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f.write(f.node(), []byte("node"), 0o755)
	f.write(f.npm(), []byte("npm"), 0o644)
	f.write(filepath.Join(macHome, ".openclaw", "openclaw.json"), []byte(`{"token":"never print this"}`), 0o600)
	f.write(filepath.Join(macHome, ".openclaw", "state", "openclaw.sqlite"), []byte("old-db"), 0o600)
	return f
}

func (f *launchdFixture) path(logical string) string {
	return filepath.Join(f.root, strings.TrimPrefix(filepath.Clean(logical), string(filepath.Separator)))
}

func (f *launchdFixture) write(logical string, b []byte, mode os.FileMode) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(f.path(logical)), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(f.path(logical), b, mode); err != nil {
		f.t.Fatal(err)
	}
}

func (f *launchdFixture) read(logical string) string {
	f.t.Helper()
	b, err := os.ReadFile(f.path(logical))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func (f *launchdFixture) node() string {
	return filepath.Join(macHome, ".local", "share", "clawctl", "node-runtime", "current", "bin", "node")
}

func (f *launchdFixture) npm() string {
	return filepath.Join(macHome, ".local", "share", "clawctl", "node-runtime", "current",
		"lib", "node_modules", "npm", "bin", "npm-cli.js")
}

func (f *launchdFixture) plist() string {
	return filepath.Join(macHome, "Library", "LaunchAgents", model.OpenClawLaunchdLabel+".plist")
}

func (f *launchdFixture) releasePkg(version string) string {
	return filepath.Join(macHome, ".local", "share", "clawctl", "openclaw", "releases", version, "lib", "node_modules", "openclaw")
}

func (f *launchdFixture) index(version string) string {
	return filepath.Join(f.releasePkg(version), "dist", "index.js")
}

func (f *launchdFixture) current() string {
	return filepath.Join(macHome, ".local", "share", "clawctl", "openclaw", "current")
}

func (f *launchdFixture) job() model.JobResponse {
	sum := sha256.Sum256(f.body)
	digest := hex.EncodeToString(sum[:])
	spec := fmt.Sprintf(`{"kind":"openclaw","version":%q,"artifact":{"sha256":%q,"size":%d,"url":"/v1/artifacts/%s","engines_node":">=22.22.3 <23 || >=24.15.0 <25 || >=25.9.0"}}`,
		testVersion, digest, len(f.body), digest)
	return model.JobResponse{JobID: "job-1", ResourceKind: agentadapter.ExecutorKindOpenClaw,
		ResourceID: agentadapter.ExecutorKindOpenClaw, Spec: []byte(spec), ArtifactDigest: "sha256:" + digest,
		ExecutionTimeout: 1}
}

// manageOld makes this Mac run release macOldVer from a LaunchAgent that
// AI-Intune wrote earlier, with an entry a person added to its environment.
func (f *launchdFixture) manageOld(port string) {
	f.write(filepath.Join(f.releasePkg(macOldVer), "package.json"), []byte(`{"version":"`+macOldVer+`"}`), 0o644)
	f.write(f.index(macOldVer), []byte("index"), 0o644)
	if err := os.Symlink(filepath.Join("releases", macOldVer), f.path(f.current())); err != nil {
		f.t.Fatal(err)
	}
	args := []string{f.node(), f.index(macOldVer), "gateway", "--port", port}
	f.write(f.plist(), launchdPlistContent(args, map[string]string{
		model.OpenClawLaunchdMarkerKey: model.OpenClawLaunchdMarker,
		"OPENCLAW_GATEWAY_TOKEN":       "kept-by-person",
		"PATH":                         "/usr/bin:/bin",
	}, "/tmp/old.log"), 0o644)
	f.loaded, f.args, f.pid = true, args, 650
	matched := true
	f.install = &model.OpenClawInstall{Service: model.OpenClawServiceLaunchd, UnitFound: true, UnitManaged: true,
		UnitPath: f.plist(), MainPID: 650, ExecStart: strings.Join(args, " "), NodePath: f.node(),
		RunningDir: f.releasePkg(macOldVer), GatewayArgs: []string{"gateway", "--port", port},
		ProcessMatchesUnit: &matched}
}

func (f *launchdFixture) executor() openclawLaunchdExecutor {
	d := execDeps{home: macHome, fsRoot: f.root, hubURL: "https://hub.example", token: "secret",
		now: func() time.Time { return jobsTestNow },
		// Every wait ends at once: the fake launchd and process table answer
		// at once, so only a check that would wait for ever reaches here.
		sleep:    func(context.Context, time.Duration) error { return context.DeadlineExceeded },
		discover: func(context.Context) *model.OpenClawInstall { c := *f.install; return &c },
		dbDir: func() (string, string, bool) {
			return filepath.Join(macHome, ".openclaw", "state"), "consolidated", true
		},
		httpGet: func(ctx context.Context, rawURL string) (*http.Response, error) {
			if strings.Contains(rawURL, "/v1/artifacts/") {
				return response(http.StatusOK, f.body), nil
			}
			if f.loaded && f.healthy(f.args) {
				return response(http.StatusOK, []byte(`{"ok":true}`)), nil
			}
			return nil, errors.New("connection refused")
		},
		run: f.run,
	}
	return openclawLaunchdExecutor{deps: d, uid: macUID, launchctl: f.launchctl,
		procArgv: func(pid int) ([]string, error) {
			if !f.loaded || pid != f.pid || pid == 0 {
				return nil, errors.New("no such process")
			}
			if f.argvOf != nil {
				return f.argvOf(pid, f.args), nil
			}
			return f.args, nil
		},
		portFree: func(int) error { return f.portErr },
	}
}

func (f *launchdFixture) run(ctx context.Context, name string, args ...string) (string, string, error) {
	if name == "/usr/bin/env" {
		if len(args) < 3 || !strings.HasPrefix(args[0], "PATH="+filepath.Dir(f.node())+string(os.PathListSeparator)) ||
			args[1] != f.node() || args[2] != f.npm() {
			return "", "", fmt.Errorf("npm not run by AI-Intune's Node: %v", args)
		}
		f.npmCalls++
		prefix := args[6]
		pkg := filepath.Join(prefix, "lib", "node_modules", "openclaw")
		f.write(filepath.Join(pkg, "package.json"), []byte(fmt.Sprintf(`{"version":%q}`, testVersion)), 0o644)
		f.write(filepath.Join(pkg, "dist", "index.js"), []byte("index"), 0o644)
		return "installed", "", nil
	}
	if name == probe.PlutilPath {
		return f.plutil(args)
	}
	if name != f.node() {
		return "", "", fmt.Errorf("unexpected run: %s %v", name, args)
	}
	switch {
	case reflect.DeepEqual(args, []string{"--version"}):
		return macNodeVers + "\n", "", nil
	case len(args) == 5 && args[1] == "config":
		f.calls = append(f.calls, "config set "+args[0])
		return "Updated gateway.mode.\n", "", nil
	case len(args) == 2 && args[1] == "--version":
		version := testVersion
		if strings.Contains(args[0], "/"+macOldVer+"/") {
			version = macOldVer
		}
		return "OpenClaw " + version + "\n", "", nil
	}
	return "", "", fmt.Errorf("unexpected node run: %v", args)
}

// plutil answers -extract EnvironmentVariables json the way macOS does,
// from the plist on disk.
func (f *launchdFixture) plutil(args []string) (string, string, error) {
	if len(args) != 6 || args[0] != "-extract" || args[1] != "EnvironmentVariables" || args[2] != "json" || args[5] != f.plist() {
		return "", "", fmt.Errorf("unexpected plutil: %v", args)
	}
	_, env := parseTestPlist(f.t, []byte(f.read(f.plist())))
	if env == nil {
		return "", f.plist() + ": Could not extract value, error: No value at that key path or invalid key path: EnvironmentVariables\n", errors.New("exit 1")
	}
	b, _ := json.Marshal(env)
	return string(b), "", nil
}

func (f *launchdFixture) launchctl(ctx context.Context, args ...string) (string, string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	target := fmt.Sprintf("gui/%d/%s", macUID, model.OpenClawLaunchdLabel)
	switch {
	case len(args) == 2 && args[0] == "print" && args[1] == target:
		if f.printErr != nil {
			return "", "launchctl: unexpected failure", f.printErr
		}
		if !f.loaded {
			return "", "Could not find service \"" + model.OpenClawLaunchdLabel + "\" in domain for user gui: 501\n", errors.New("exit status 113")
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s = {\n\tactive count = 1\n\tpath = %s\n\ttype = LaunchAgent\n\tstate = running\n\n\tprogram = %s\n\targuments = {\n",
			target, f.plist(), f.args[0])
		for _, arg := range f.args {
			fmt.Fprintf(&b, "\t\t%s\n", arg)
		}
		fmt.Fprintf(&b, "\t}\n\n\tpid = %d\n}\n", f.pid)
		return b.String(), "", nil
	case len(args) == 2 && args[0] == "bootout" && args[1] == target:
		if !f.loaded {
			return "", "Boot-out failed: 3: No such process\n", errors.New("exit status 3")
		}
		f.loaded, f.args, f.pid = false, nil, 0
		return "", "", nil
	case len(args) == 3 && args[0] == "bootstrap" && args[1] == fmt.Sprintf("gui/%d", macUID) && args[2] == f.plist():
		if f.bootstrapE != nil {
			return "", "Bootstrap failed: 5: Input/output error\n", f.bootstrapE
		}
		if f.loaded {
			return "", "Bootstrap failed: 5: Input/output error\n", errors.New("exit status 5")
		}
		argv, _ := parseTestPlist(f.t, []byte(f.read(f.plist())))
		f.loaded, f.args, f.pid = true, argv, f.nextPID
		f.nextPID++
		return "", "", nil
	}
	return "", "", fmt.Errorf("unexpected launchctl %v", args)
}

// parseTestPlist reads ProgramArguments and EnvironmentVariables back out
// of a plist with encoding/xml, so a plist that is not well-formed fails.
func parseTestPlist(t *testing.T, body []byte) ([]string, map[string]string) {
	t.Helper()
	var doc struct {
		Dict struct {
			Items []struct {
				XMLName xml.Name
				Value   string   `xml:",chardata"`
				Strings []string `xml:"string"`
				Keys    []string `xml:"key"`
			} `xml:",any"`
		} `xml:"dict"`
	}
	if err := xml.Unmarshal(body, &doc); err != nil {
		t.Fatalf("plist is not well-formed XML: %v\n%s", err, body)
	}
	var argv []string
	var env map[string]string
	items := doc.Dict.Items
	for i := 0; i+1 < len(items); i++ {
		if items[i].XMLName.Local != "key" {
			continue
		}
		switch items[i].Value {
		case "ProgramArguments":
			argv = items[i+1].Strings
		case "EnvironmentVariables":
			env = map[string]string{}
			for j, key := range items[i+1].Keys {
				env[key] = items[i+1].Strings[j]
			}
		}
	}
	return argv, env
}

func ruleIDs(vs []model.JobVerificationRequest) []string {
	ids := make([]string, 0, len(vs))
	for _, v := range vs {
		ids = append(ids, fmt.Sprintf("%s=%v", v.RuleID, v.Passed))
	}
	return ids
}

func TestLaunchdFirstInstallWritesMarkedLaunchAgentAndLoadsIt(t *testing.T) {
	f := newLaunchdFixture(t)
	vs, err := f.executor().Run(context.Background(), f.job())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"launchd_job=true", "health=true", "process_cmdline=true", "version=true"}
	if got := ruleIDs(vs); !reflect.DeepEqual(got, want) {
		t.Fatalf("verifications=%v want %v\n%+v", got, want, vs)
	}
	argv, env := parseTestPlist(t, []byte(f.read(f.plist())))
	wantArgv := []string{f.node(), f.index(testVersion), "gateway", "--port", "18789"}
	if !reflect.DeepEqual(argv, wantArgv) || !reflect.DeepEqual(f.args, wantArgv) {
		t.Fatalf("plist argv=%v launchd argv=%v want %v", argv, f.args, wantArgv)
	}
	if env[model.OpenClawLaunchdMarkerKey] != model.OpenClawLaunchdMarker ||
		env["PATH"] != filepath.Dir(f.node())+":/usr/bin:/bin:/usr/sbin:/sbin" || len(env) != 2 {
		t.Fatalf("plist environment=%v", env)
	}
	if target, err := os.Readlink(f.path(f.current())); err != nil || target != filepath.Join("releases", testVersion) {
		t.Fatalf("current=%q err=%v", target, err)
	}
	if f.npmCalls != 1 {
		t.Fatalf("npm calls=%d", f.npmCalls)
	}
	if strings.Contains(strings.Join(f.calls, ","), "bootout") {
		t.Fatalf("a first install booted something out: %v", f.calls)
	}
	var previous previousRelease
	if err := json.Unmarshal([]byte(f.read(filepath.Join(macHome, ".local", "share", "clawctl", "openclaw", "snapshots", "job-1", "previous.json"))), &previous); err != nil {
		t.Fatal(err)
	}
	if previous.PlistExisted || previous.Loaded || previous.RunningDir != "" {
		t.Fatalf("previous=%+v", previous)
	}
}

func TestLaunchdUpgradeCarriesEnvironmentAndPort(t *testing.T) {
	f := newLaunchdFixture(t)
	f.manageOld("18790")
	vs, err := f.executor().Run(context.Background(), f.job())
	if err != nil || !allPassed(vs) || len(vs) != 4 {
		t.Fatalf("verifications=%v err=%v", ruleIDs(vs), err)
	}
	argv, env := parseTestPlist(t, []byte(f.read(f.plist())))
	if want := []string{f.node(), f.index(testVersion), "gateway", "--port", "18790"}; !reflect.DeepEqual(argv, want) {
		t.Fatalf("plist argv=%v want %v", argv, want)
	}
	if env["OPENCLAW_GATEWAY_TOKEN"] != "kept-by-person" || env["PATH"] != filepath.Dir(f.node())+":/usr/bin:/bin:/usr/sbin:/sbin" ||
		env[model.OpenClawLaunchdMarkerKey] != model.OpenClawLaunchdMarker {
		t.Fatalf("plist environment=%v", env)
	}
	if got := strings.Join(f.calls, ","); !strings.Contains(got, "bootout gui/501/"+model.OpenClawLaunchdLabel) ||
		strings.Index(got, "bootout") > strings.Index(got, "config set") {
		t.Fatalf("the old gateway was not stopped before openclaw.json changed: %v", f.calls)
	}
	if f.pid != 700 {
		t.Fatalf("launchd pid=%d", f.pid)
	}
	for _, v := range vs {
		if strings.Contains(v.StdoutExcerpt+v.StderrExcerpt+v.Command, "kept-by-person") ||
			strings.Contains(v.StdoutExcerpt+v.StderrExcerpt, "never print this") {
			t.Fatalf("evidence carries a secret: %+v", v)
		}
	}
}

func TestLaunchdUpgradeRollsBackWhenTheNewGatewayIsUnhealthy(t *testing.T) {
	f := newLaunchdFixture(t)
	f.manageOld("18790")
	oldPlist := f.read(f.plist())
	oldArgs := append([]string(nil), f.args...)
	f.healthy = func(args []string) bool { return len(args) > 1 && args[1] == f.index(macOldVer) }
	vs, err := f.executor().Run(context.Background(), f.job())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"launchd_job=true", "health=false", "process_cmdline=true", "version=true", "rollback=true"}
	if got := ruleIDs(vs); !reflect.DeepEqual(got, want) {
		t.Fatalf("verifications=%v want %v\n%+v", got, want, vs)
	}
	if got := f.read(f.plist()); got != oldPlist {
		t.Fatalf("plist after rollback:\n%s\nwant the earlier one:\n%s", got, oldPlist)
	}
	if !f.loaded || !reflect.DeepEqual(f.args, oldArgs) {
		t.Fatalf("launchd after rollback loaded=%v args=%v", f.loaded, f.args)
	}
	if target, err := os.Readlink(f.path(f.current())); err != nil || target != filepath.Join("releases", macOldVer) {
		t.Fatalf("current=%q err=%v", target, err)
	}
	if got := f.read(filepath.Join(macHome, ".openclaw", "state", "openclaw.sqlite")); got != "old-db" {
		t.Fatalf("database after rollback=%q", got)
	}
	if got := f.read(filepath.Join(macHome, ".openclaw", "openclaw.json")); got != `{"token":"never print this"}` {
		t.Fatalf("openclaw.json after rollback=%q", got)
	}
}

// A gateway that never answers and whose process never stays up: once health
// has failed, the checks after it give up after their own short wait, so the
// rollback is not held until the job's time limit.
func TestLaunchdChecksAfterAFailedHealthDoNotHoldTheRollback(t *testing.T) {
	f := newLaunchdFixture(t)
	f.manageOld("18790")
	f.healthy = func(args []string) bool { return len(args) > 1 && args[1] == f.index(macOldVer) }
	f.argvOf = func(pid int, args []string) []string {
		if len(args) > 1 && args[1] == f.index(testVersion) {
			return nil // gone before it could be read, every time
		}
		return args
	}
	e := f.executor()
	e.deps.sleep = sleepWithContext
	e.deps.healthWait = 50 * time.Millisecond
	e.deps.checksAfterFailedHealth = 50 * time.Millisecond
	type result struct {
		vs  []model.JobVerificationRequest
		err error
	}
	done := make(chan result, 1)
	go func() {
		vs, err := e.Run(context.Background(), f.job())
		done <- result{vs, err}
	}()
	var r result
	select {
	case r = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the job was still running 20s after a 50ms health wait")
	}
	if r.err != nil {
		t.Fatal(r.err)
	}
	want := []string{"launchd_job=true", "health=false", "process_cmdline=false", "version=true", "rollback=true"}
	if got := ruleIDs(r.vs); !reflect.DeepEqual(got, want) {
		t.Fatalf("verifications=%v want %v\n%+v", got, want, r.vs)
	}
	if !strings.Contains(r.vs[1].StderrExcerpt, "did not answer within 50ms") ||
		!strings.Contains(r.vs[2].StderrExcerpt, "timed out waiting for the gateway process") {
		t.Fatalf("health=%+v process=%+v", r.vs[1], r.vs[2])
	}
}

func TestLaunchdFailedFirstInstallLeavesNoLaunchAgent(t *testing.T) {
	f := newLaunchdFixture(t)
	f.healthy = func([]string) bool { return false }
	vs, err := f.executor().Run(context.Background(), f.job())
	if err != nil {
		t.Fatal(err)
	}
	last := vs[len(vs)-1]
	if last.RuleID != "rollback" || !last.Passed || !strings.Contains(last.StdoutExcerpt, "no LaunchAgent left behind") {
		t.Fatalf("rollback=%+v", last)
	}
	if _, err := os.Lstat(f.path(f.plist())); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("plist left behind: %v", err)
	}
	if f.loaded {
		t.Fatalf("launchd still runs %v", f.args)
	}
	if _, err := os.Lstat(f.path(f.current())); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("current left behind: %v", err)
	}
}

func TestLaunchdBootstrapFailureRollsBack(t *testing.T) {
	f := newLaunchdFixture(t)
	f.manageOld("18789")
	oldPlist := f.read(f.plist())
	f.bootstrapE = errors.New("exit status 5")
	executor := f.executor()
	launchctl := executor.launchctl
	executor.launchctl = func(ctx context.Context, args ...string) (string, string, error) {
		// The new plist fails to load; the earlier one loads again.
		if args[0] == "bootstrap" && f.read(f.plist()) == oldPlist {
			f.bootstrapE = nil
		}
		return launchctl(ctx, args...)
	}
	vs, err := executor.Run(context.Background(), f.job())
	if err != nil {
		t.Fatal(err)
	}
	if got := ruleIDs(vs); !reflect.DeepEqual(got, []string{"switch=false", "rollback=true"}) {
		t.Fatalf("verifications=%v\n%+v", got, vs)
	}
	if !strings.Contains(vs[0].StderrExcerpt, "launchctl bootstrap failed") {
		t.Fatalf("switch evidence=%+v", vs[0])
	}
	if f.read(f.plist()) != oldPlist || !f.loaded || f.args[1] != f.index(macOldVer) {
		t.Fatalf("after rollback loaded=%v args=%v", f.loaded, f.args)
	}
}

func TestLaunchdProcessRunningSomethingElseFailsAtOnce(t *testing.T) {
	f := newLaunchdFixture(t)
	f.argvOf = func(pid int, args []string) []string {
		if len(args) > 1 && args[1] == f.index(testVersion) {
			return []string{"/usr/bin/python3", "-m", "http.server", "18789"}
		}
		return args
	}
	vs, err := f.executor().Run(context.Background(), f.job())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"launchd_job=true", "health=true", "process_cmdline=false", "version=true", "rollback=true"}
	if got := ruleIDs(vs); !reflect.DeepEqual(got, want) {
		t.Fatalf("verifications=%v want %v", got, want)
	}
	if !strings.Contains(vs[2].StderrExcerpt, "is not "+f.node()+" running "+f.index(testVersion)) {
		t.Fatalf("process evidence=%+v", vs[2])
	}
}

func TestLaunchdProcessOnAnotherNodeFails(t *testing.T) {
	f := newLaunchdFixture(t)
	f.argvOf = func(pid int, args []string) []string {
		return append([]string{"/opt/homebrew/bin/node"}, args[1:]...)
	}
	vs, err := f.executor().Run(context.Background(), f.job())
	if err != nil {
		t.Fatal(err)
	}
	if got := ruleIDs(vs); len(got) != 5 || got[2] != "process_cmdline=false" || got[4] != "rollback=true" {
		t.Fatalf("verifications=%v", got)
	}
}

func TestLaunchdAlreadyOnTargetOnlyVerifies(t *testing.T) {
	f := newLaunchdFixture(t)
	f.manageOld("18789")
	f.write(filepath.Join(f.releasePkg(testVersion), "package.json"), []byte(`{"version":"`+testVersion+`"}`), 0o644)
	f.write(f.index(testVersion), []byte("index"), 0o644)
	f.args = []string{f.node(), f.index(testVersion), "gateway", "--port", "18789"}
	f.install.RunningDir = f.releasePkg(testVersion)
	before := f.read(f.plist())
	vs, err := f.executor().Run(context.Background(), f.job())
	if err != nil || !allPassed(vs) || len(vs) != 4 {
		t.Fatalf("verifications=%v err=%v", ruleIDs(vs), err)
	}
	if !strings.Contains(vs[0].StdoutExcerpt, "already on target release") {
		t.Fatalf("launchd evidence=%+v", vs[0])
	}
	if f.npmCalls != 0 || f.read(f.plist()) != before {
		t.Fatalf("npm calls=%d, plist changed=%v", f.npmCalls, f.read(f.plist()) != before)
	}
	for _, call := range f.calls {
		if !strings.HasPrefix(call, "print ") {
			t.Fatalf("launchctl %q on a Mac already on the target release", call)
		}
	}
}

func TestLaunchdGateRefusesWithoutWriting(t *testing.T) {
	cases := []struct {
		name  string
		setup func(f *launchdFixture)
		want  string
	}{
		{"users own LaunchAgent", func(f *launchdFixture) {
			f.manageOld("18789")
			f.install.UnitManaged = false
		}, "AI-Intune does not take over a LaunchAgent it did not write"},
		{"plist without a job the probe saw", func(f *launchdFixture) {
			f.write(f.plist(), []byte("<plist/>"), 0o644)
		}, "appeared while the job was checked"},
		{"another program on the port", func(f *launchdFixture) {
			f.portErr = errors.New("bind: address already in use")
		}, "another program listens on 127.0.0.1:18789"},
		{"no AI-Intune Node runtime", func(f *launchdFixture) {
			if err := os.Remove(f.path(f.node())); err != nil {
				f.t.Fatal(err)
			}
		}, "install the Node runtime first"},
		{"launchctl cannot be read", func(f *launchdFixture) {
			f.printErr = errors.New("exit status 1")
		}, "cannot read launchd"},
		{"plist changed without a restart", func(f *launchdFixture) {
			f.manageOld("18789")
			matched := false
			f.install.ProcessMatchesUnit = &matched
			f.install.ProcessReason = "the process runs another index.js"
		}, "the LaunchAgent was changed without a restart"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newLaunchdFixture(t)
			tc.setup(f)
			before := fsFingerprint(t, f.root)
			_, err := f.executor().Run(context.Background(), f.job())
			var rejected *rejectError
			if !errors.As(err, &rejected) || rejected.Code != deploy.PreconditionFailed || !strings.Contains(rejected.Detail, tc.want) {
				t.Fatalf("err=%v want a precondition refusal containing %q", err, tc.want)
			}
			if after := fsFingerprint(t, f.root); !reflect.DeepEqual(before, after) {
				t.Fatalf("a refused job changed files:\nbefore=%v\nafter=%v", before, after)
			}
			for _, call := range f.calls {
				if !strings.HasPrefix(call, "print ") {
					t.Fatalf("a refused job ran launchctl %q", call)
				}
			}
		})
	}
}

func TestLaunchdPlistEscapesItsValues(t *testing.T) {
	argv := []string{"/Users/a&b/node", "/Users/a&b/<x>/index.js", "gateway"}
	env := map[string]string{"B": `"quoted" & <tagged>`, "A": "plain"}
	body := launchdPlistContent(argv, env, "/Users/a&b/Library/Logs/clawctl/openclaw-gateway.log")
	gotArgv, gotEnv := parseTestPlist(t, body)
	if !reflect.DeepEqual(gotArgv, argv) || !reflect.DeepEqual(gotEnv, env) {
		t.Fatalf("round trip argv=%v env=%v", gotArgv, gotEnv)
	}
	if strings.Index(string(body), "<key>A</key>") > strings.Index(string(body), "<key>B</key>") {
		t.Fatalf("environment keys are not in order:\n%s", body)
	}
}
