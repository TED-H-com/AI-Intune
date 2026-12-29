// Command acceptance enrolls one clawctl-agent build on the machine it runs
// on and reads its check-in back through a Hub started for the run.
//
// The Hub runs in local auth mode on a loopback port. The driver finishes
// first-run setup with TOTP over HTTP, opens an enrollment ticket through the
// operator API, runs `clawctl-agent enroll`, the agent itself and
// `clawctl-agent verify`, then requires the Hub to report the machine Online
// with this machine's OS and architecture. Degraded for nothing but the disk
// warning passes when this machine's own system volume is at that line.
//
// Everything after -- is the command that starts the Hub; the driver supplies
// its CLAWCTL_* environment and, for wsl.exe, WSLENV. On Linux:
//
//	make hub agent-bundles VERSION=acceptance
//	install -d -m 700 /tmp/acc/state
//	bash ops/publish-agent-bundles.sh --version acceptance --source-dir build --state-dir /tmp/acc/state
//	go run ./ops/acceptance --agent build/clawctl-agent-linux-amd64 --work /tmp/acc/work \
//	  -- build/clawctl-hub --db /tmp/acc/state/clawctl.sqlite
//
// With --keyed-installer (macOS only) the driver downloads this machine's
// keyed installer from the Hub instead, extracts it with tar and runs
// install-agent-macos.sh with no flags under /bin/bash, as an operator does
// on a stock Mac. The installer enrolls with the embedded hub-url and
// enroll-token, starts the LaunchAgent for the current user and verifies
// check-in. The Hub's state directory needs the darwin agent bundles
// (make agent-bundles-darwin). Run it only on a disposable machine such as a
// CI runner: it installs the agent in the current user's home.
//
// With --windows-installer (Windows only) the driver stages the agent under
// test with the windows rows of ops/agent-bundle-layout.txt and runs
// install-agent-windows.ps1 under Windows PowerShell. It then upgrades the
// console and GUI logon tasks, checks the interactive desktop and verifies
// rollback after an unsuccessful agent start. Task Scheduler must show one
// agent started by its service from the installed binary, as this user in
// session 0, under an S4U task with boot, logon and repeating triggers. The
// driver stops that agent and requires Task Scheduler to start it again and
// the Hub to receive a check-in after the stop. Run it as an administrator on
// a disposable machine such as a CI runner: it installs the agent in the
// current user's profile.
//
// A plain --agent run on an OS where the Agent removes AI CLIs (Linux,
// macOS and Windows) also proves package removal: before the agent starts, the driver
// lays out the Grok CLI in the agent's home as AI-Intune installs it, then
// reads the removal review through the operator API, applies it, waits for
// the agent's job, requires the folder gone and the agent's next report to
// read the package as already absent.
//
// With --openclaw-launchd (macOS, with --agent) the run then has the Hub put
// OpenClaw on this Mac the way an operator would. The driver packs this
// machine's Node and npm as a Node runtime release and three stand-in
// OpenClaw releases into the Hub's artifact store beside --db, publishes
// their standard catalog manifests from the operator API's preview, and
// assigns a profile three times. The first assignment must install the Node
// runtime and OpenClaw as AI-Intune's ai.openclaw.gateway LaunchAgent, the
// second must upgrade OpenClaw, and the third names a release whose gateway
// never starts: that job must fail and leave the second release answering
// /health. After each job the Hub's OpenClaw read must name the release that
// serves. Last, the run removes OpenClaw through the operator API: the job
// must unload the gateway, free its port, delete the LaunchAgent and
// AI-Intune's copy, keep ~/.openclaw, and the Agent's next report must read
// OpenClaw as already absent. The driver refuses a machine where the gateway
// job is loaded or its port is taken, and unloads the job it installed if the
// run ends before the removal.
//
// With --openclaw-task (Windows, with --windows-installer and a Hub run
// through wsl.exe --exec) the run does the same through the gateway task the
// installer registered, \clawctl\openclaw-gateway: it packs this machine's
// node.exe and npm in the Node runtime's layout, copies the artifacts into
// the Hub's store in WSL, and requires the first assignment to install
// OpenClaw in that task, the second to upgrade it and the third to fail and
// leave the second answering /health. The run then removes OpenClaw.
// The driver refuses a machine where the gateway's port is taken, and ends
// the node.exe the task started from AI-Intune's OpenClaw folder once it has
// unregistered the tasks.
//
// With --ai-policy the macOS keyed installer and Windows installer runs
// finish by installing the policy helper with the Hub's command. They time
// delivery of a role, a grant to take over Claude Code managed settings and
// the revocation, then purge the helper before stopping the Agent.
//
// Each run needs a new state directory and an empty work directory.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/catalog"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/probe"
	"github.com/TED-H-com/AI-Intune/internal/processenv"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/totp"
)

const (
	adminUser      = "acceptance"
	sessionCookie  = "clawctl_session"
	userAgent      = "clawctl-acceptance/1"
	ticketTTL      = 600
	hubStartLimit  = 90 * time.Second
	onlineLimit    = 60 * time.Second
	agentCmdLimit  = 3 * time.Minute
	installLimit   = 5 * time.Minute
	verifyDeadline = "2m"
	// A keyed installer archive carries the agent binary.
	maxResponseBytes = 64 << 20
	launchdLabel     = "com.clawctl.agent"
)

// evidence is what the run proved, printed to the log and as annotations.
type evidence struct {
	MachineID   string
	State       string
	OS          string
	Arch        string
	Platform    string
	LastCheckin string
	Verify      string
	// Scheduler is what Task Scheduler showed with --windows-installer.
	Scheduler []string
	// GatewayTask is what the Hub holds of the Agent's own reading of the
	// OpenClaw gateway task, with --windows-installer.
	GatewayTask string
	// Removal is what the package removal proved, where the run removes one.
	Removal string
	// NodeRemoval is what removing the Node runtime proved, where it runs.
	NodeRemoval string
	// Resources is the memory, load and boot id the Hub holds for the
	// machine, checked against what this machine reports about itself.
	Resources string
	// OpenClaw is what installing and removing OpenClaw through the Hub
	// proved, with --openclaw-launchd or --openclaw-task.
	OpenClaw string
	// AIPolicy records the helper's native triggers, deliveries and results.
	AIPolicy []string
}

type options struct {
	agent            string
	keyed            bool
	windowsInstaller bool
	openClaw         bool
	openClawTask     bool
	aiPolicy         bool
	work             string
	hub              []string
}

var errUsage = errors.New("usage: acceptance (--agent PATH [--windows-installer [--openclaw-task] [--ai-policy] | --openclaw-launchd] | --keyed-installer [--ai-policy]) --work DIR -- HUB-COMMAND...")

func validateOptions(opts options, goos string) error {
	if opts.aiPolicy && !(goos == "darwin" && opts.keyed || goos == "windows" && opts.windowsInstaller) {
		return errors.New("--ai-policy runs with --keyed-installer on macOS or --windows-installer on Windows")
	}
	oneAgentSource := (opts.agent != "") != opts.keyed
	if !oneAgentSource || (opts.windowsInstaller && opts.agent == "") || opts.work == "" || len(opts.hub) == 0 {
		return errUsage
	}
	if opts.keyed && goos != "darwin" {
		return errors.New("--keyed-installer runs install-agent-macos.sh; run it on macOS")
	}
	if opts.windowsInstaller && goos != "windows" {
		return errors.New("--windows-installer runs install-agent-windows.ps1; run it on Windows")
	}
	if opts.openClaw {
		if err := openClawRunsHere(opts, goos); err != nil {
			return err
		}
	}
	if opts.openClawTask {
		if err := openClawTaskRunsHere(opts, goos); err != nil {
			return err
		}
	}
	if opts.aiPolicy {
		_, _, err := aiKeygenCommand(goos, opts.hub)
		return err
	}
	return nil
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == holdArg {
		time.Sleep(holdLimit)
		return
	}
	var opts options
	flag.StringVar(&opts.agent, "agent", "", "clawctl-agent binary under test")
	flag.BoolVar(&opts.keyed, "keyed-installer", false, "install with this machine's keyed installer from the Hub (macOS)")
	flag.BoolVar(&opts.windowsInstaller, "windows-installer", false, "install --agent with install-agent-windows.ps1 and check the scheduled task (Windows)")
	flag.BoolVar(&opts.openClaw, "openclaw-launchd", false, "after the other checks, have the Hub install, upgrade, fail to upgrade and remove a stand-in OpenClaw as AI-Intune's LaunchAgent (macOS, with --agent)")
	flag.BoolVar(&opts.openClawTask, "openclaw-task", false, "after the --windows-installer checks, have the Hub install, upgrade, fail to upgrade and remove a stand-in OpenClaw in the gateway task the installer registered (Windows, with a Hub run through wsl.exe --exec)")
	flag.BoolVar(&opts.aiPolicy, "ai-policy", false, "after the other checks, have the Hub install the AI policy helper, take over an administrator's Claude Code managed settings through a grant, revoke the role and uninstall the helper (macOS with --keyed-installer, Windows with --windows-installer)")
	flag.StringVar(&opts.work, "work", "", "empty directory for logs, the token file and the agent's home")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, errUsage)
		flag.PrintDefaults()
	}
	flag.Parse()
	opts.hub = flag.Args()
	if err := validateOptions(opts, runtime.GOOS); err != nil {
		if err != errUsage {
			fmt.Fprintln(os.Stderr, err)
		}
		if err == errUsage || opts.aiPolicy {
			flag.Usage()
		}
		os.Exit(2)
	}
	platform := runtime.GOOS + "/" + runtime.GOARCH
	ev, err := run(opts)
	if err != nil {
		ev.printAIPolicy(platform)
		fmt.Printf("acceptance %s: FAIL: %v\n", platform, err)
		annotate("error", platform, err.Error())
		os.Exit(1)
	}
	summary := fmt.Sprintf("machine=%s state=%s os=%q arch=%s platform=%s last_checkin=%s",
		ev.MachineID, ev.State, ev.OS, ev.Arch, ev.Platform, ev.LastCheckin)
	fmt.Printf("acceptance %s: PASS: %s\n", platform, summary)
	annotate("notice", platform, summary)
	lines := append([]string{"verify: " + ev.Verify}, ev.Scheduler...)
	if ev.GatewayTask != "" {
		lines = append(lines, "oc-task: "+ev.GatewayTask)
	}
	lines = append(lines, "resources: "+ev.Resources)
	if ev.Removal != "" {
		lines = append(lines, "removal: "+ev.Removal)
	}
	if ev.NodeRemoval != "" {
		lines = append(lines, "removal: "+ev.NodeRemoval)
	}
	if ev.OpenClaw != "" {
		lines = append(lines, "openclaw: "+ev.OpenClaw)
	}
	for _, line := range lines {
		fmt.Printf("acceptance %s: %s\n", platform, line)
		annotate("notice", platform, line)
	}
	ev.printAIPolicy(platform)
}

func (ev evidence) printAIPolicy(platform string) {
	for _, line := range ev.AIPolicy {
		step("ai-policy:", line)
		annotate("notice", platform, "ai-policy: "+line)
	}
}

func run(opts options) (evidence, error) {
	work, err := prepareWork(opts.work)
	if err != nil {
		return evidence{}, err
	}
	var artifacts hubArtifacts
	var gateway string
	if opts.openClaw {
		db, err := hubDatabase(opts.hub)
		if err != nil {
			return evidence{}, err
		}
		artifacts = hubArtifacts{dir: filepath.Join(filepath.Dir(db), "artifacts")}
		gateway = model.OpenClawLaunchdLabel
		unload, err := claimOpenClawGateway()
		if err != nil {
			return evidence{}, err
		}
		// Unloaded after the Agent stops, so nothing loads it again.
		defer unload()
	}
	if opts.openClawTask {
		launcher, db, err := wslHub(opts.hub)
		if err != nil {
			return evidence{}, err
		}
		artifacts = wslArtifacts(launcher, filepath.Join(work, "artifacts"), path.Join(path.Dir(db), "artifacts"))
		gateway = windowsTaskPath + gatewayTaskName
		end, err := claimOpenClawTask(work)
		if err != nil {
			return evidence{}, err
		}
		// Run after the deferred cleanup below unregisters the tasks, so
		// Task Scheduler cannot start the gateway again.
		defer end()
	}
	port, err := freeLoopbackPort()
	if err != nil {
		return evidence{}, err
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	setupCode, password := randomText(20), randomText(24)

	var keyPath string
	if opts.aiPolicy {
		keyPath, err = generateAIKey(opts.hub)
		if err != nil {
			return evidence{}, fmt.Errorf("AI policy: %w", err)
		}
	}
	hub, err := start("hub", opts.hub, hubEnv(port, setupCode, keyPath), filepath.Join(work, "hub.log"))
	if err != nil {
		return evidence{}, err
	}
	defer hub.stop()
	step("hub", "starting at "+base)
	if err := waitHealthy(base, hub); err != nil {
		return evidence{}, err
	}

	hc := newHubClient(base)
	if err := hc.setup(setupCode, password); err != nil {
		return evidence{}, fmt.Errorf("setup: %w", err)
	}
	step("setup", "admin created, TOTP confirmed")
	displayName := "acceptance-" + runtime.GOOS + "-" + runtime.GOARCH
	machineID, token, err := hc.openTicket(displayName)
	if err != nil {
		return evidence{}, fmt.Errorf("enrollment ticket: %w", err)
	}
	step("ticket", "machine "+machineID)

	var verify, managedRoot, nodeRoot, nodeStartup string
	var daemon *process
	desktop := &windowsDesktop{work: work}
	if opts.keyed {
		defer stopLaunchAgent(work)
		verify, err = hc.installKeyed(work, runtime.GOOS+"-"+runtime.GOARCH, machineID, token)
	} else if opts.windowsInstaller {
		defer stopWindowsTask(work)
		verify, err = desktop.installWindows(opts.agent, work, machineID, base, token)
	} else {
		if removalRuns(opts) {
			if managedRoot, err = seedManagedCLI(filepath.Join(work, "home")); err != nil {
				return evidence{}, fmt.Errorf("lay out %s: %w", removalPackage, err)
			}
			step("seed", removalPackage+" release "+removalRelease+" as AI-Intune installs it")
			if nodeRoot, nodeStartup, err = seedNodeRuntime(filepath.Join(work, "home")); err != nil {
				return evidence{}, fmt.Errorf("lay out %s: %w", nodeRemovalPackage, err)
			}
			step("seed", nodeRemovalPackage+" release "+removalRelease+", and "+nodeStartup+" that starts from it")
		}
		verify, daemon, err = enrollAndStart(opts.agent, work, base, machineID, token)
		if daemon != nil {
			defer daemon.stop()
		}
	}
	if err != nil {
		return evidence{}, err
	}
	step("verify", verify)

	var scheduler []string
	if opts.windowsInstaller {
		var stoppedAt time.Time
		scheduler, stoppedAt, err = checkWindowsTask(work)
		if err != nil {
			return evidence{}, err
		}
		for _, line := range scheduler {
			step("task", line)
		}
		agent := filepath.Join(os.Getenv("LOCALAPPDATA"), "clawctl", "bin", "clawctl-agent.exe")
		out, err := agentCommand(agent, os.Environ(), work, "verify-restart", "verify", "--hub", base,
			"--since", stoppedAt.Format(time.RFC3339), "--timeout", verifyDeadline, "--require-platform-evidence")
		if err != nil {
			return evidence{}, err
		}
		if verify = lastLine(out); !strings.HasPrefix(verify, "Hub ready: machine_id="+machineID+" ") {
			return evidence{}, fmt.Errorf("verify after the restart did not report Hub ready for %s: %q", machineID, verify)
		}
		step("verify", "after restart: "+verify)
	}

	ev, err := hc.waitOnline(machineID, daemon)
	if err != nil {
		return evidence{}, err
	}
	ev.Verify = verify
	ev.Scheduler = scheduler
	if opts.windowsInstaller {
		if ev.GatewayTask, err = hc.checkGatewayTaskOnHub(machineID); err != nil {
			return ev, fmt.Errorf("OpenClaw gateway task: %w", err)
		}
		step("oc-task", ev.GatewayTask)
	}
	if ev.Resources, err = hc.checkResources(machineID, daemon); err != nil {
		return ev, fmt.Errorf("resources: %w", err)
	}
	if managedRoot != "" {
		if ev.Removal, err = hc.removeManagedCLI(machineID, managedRoot, daemon); err != nil {
			// The job log on the Hub says only that the job never moved; the
			// Agent's own lines say why, and CI keeps no readable copy of them.
			for _, line := range logTail(filepath.Join(work, "agent.log"), 15) {
				step("agent", line)
			}
			return ev, fmt.Errorf("removal: %w", err)
		}
	}
	if nodeRoot != "" {
		if ev.NodeRemoval, err = hc.removeNodeRuntime(machineID, nodeRoot, nodeStartup, daemon); err != nil {
			for _, line := range logTail(filepath.Join(work, "agent.log"), 15) {
				step("agent", line)
			}
			return ev, fmt.Errorf("Node runtime removal: %w", err)
		}
	}
	if opts.openClawTask {
		if err := desktop.installSignedIn(machineID, base); err != nil {
			return ev, err
		}
		if ev.OpenClaw, err = hc.installOpenClaw(machineID, artifacts, gateway, nil, func() error { return desktop.restartSignedIn(machineID, base) }); err != nil {
			// Task Scheduler's Agent writes its own log; the run copies it
			// into work only when it stops the task.
			for _, line := range logTail(filepath.Join(os.Getenv("LOCALAPPDATA"), "clawctl", "logs", "agent.log"), 25) {
				step("agent", line)
			}
			return ev, fmt.Errorf("OpenClaw: %w", err)
		}
		removed, err := hc.removeOpenClawTask(machineID, work)
		if err != nil {
			for _, line := range logTail(filepath.Join(os.Getenv("LOCALAPPDATA"), "clawctl", "logs", "agent.log"), 25) {
				step("agent", line)
			}
			return ev, fmt.Errorf("OpenClaw removal: %w", err)
		}
		ev.OpenClaw += "; " + removed
	}
	if opts.openClaw {
		if ev.OpenClaw, err = hc.installOpenClaw(machineID, artifacts, gateway, daemon, nil); err != nil {
			for _, line := range logTail(filepath.Join(work, "agent.log"), 25) {
				step("agent", line)
			}
			return ev, fmt.Errorf("OpenClaw: %w", err)
		}
		removed, err := hc.removeOpenClaw(machineID, filepath.Join(work, "home"), daemon)
		if err != nil {
			for _, line := range logTail(filepath.Join(work, "agent.log"), 25) {
				step("agent", line)
			}
			return ev, fmt.Errorf("OpenClaw removal: %w", err)
		}
		ev.OpenClaw += "; " + removed
	}
	if opts.aiPolicy {
		policy := aiPolicyRun{hub: hc, machine: machineID, work: work}
		err := policy.run()
		ev.AIPolicy = policy.lines
		if err != nil {
			if policy.lastReport != "" {
				step("ai-policy", policy.lastReport)
			}
			if opts.windowsInstaller {
				for _, line := range logTail(filepath.Join(os.Getenv("LOCALAPPDATA"), "clawctl", "logs", "agent.log"), 25) {
					step("agent", line)
				}
			}
			return ev, fmt.Errorf("AI policy: %w", err)
		}
	}
	return ev, nil
}

// enrollAndStart enrolls the agent binary in a home of its own, starts it in
// the foreground and returns verify's Hub ready line.
func enrollAndStart(agentPath, work, base, machineID, token string) (string, *process, error) {
	agent, err := filepath.Abs(agentPath)
	if err != nil {
		return "", nil, err
	}
	env := agentEnv(work)
	tokenFile := filepath.Join(work, "enroll-token")
	if err := writePrivateFile(tokenFile, []byte(token)); err != nil {
		return "", nil, fmt.Errorf("write token file: %w", err)
	}
	out, err := agentCommand(agent, env, work, "enroll", "enroll", "--hub", base, "--token-file", tokenFile)
	_ = os.Remove(tokenFile)
	if err != nil {
		return "", nil, err
	}
	if !strings.Contains(out, machineID) {
		return "", nil, fmt.Errorf("enroll output does not name machine %s", machineID)
	}
	step("enroll", firstLine(out))

	daemon, err := start("agent", []string{agent, "--console"}, env, filepath.Join(work, "agent.log"))
	if err != nil {
		return "", nil, err
	}
	out, err = agentCommand(agent, env, work, "verify",
		"verify", "--hub", base, "--timeout", verifyDeadline, "--require-platform-evidence")
	if err != nil {
		return "", daemon, err
	}
	verify := lastLine(out)
	if !strings.HasPrefix(verify, "Hub ready: machine_id="+machineID+" ") {
		return "", daemon, fmt.Errorf("verify did not report Hub ready for %s: %q", machineID, verify)
	}
	return verify, daemon, nil
}

// installKeyed downloads the keyed installer for the bundle key through the
// ticket page's form, extracts it and runs the installer with no flags. It
// returns the installer's Hub ready line.
func (c *hubClient) installKeyed(work, key, machineID, token string) (string, error) {
	form := url.Values{"token": {token}, "arch": {key}}
	resp, archive, err := c.do(http.MethodPost, "/machines/"+url.PathEscape(machineID)+"/keyed-installer",
		"application/x-www-form-urlencoded", []byte(form.Encode()), nil)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("POST keyed installer %s: HTTP %d %s", key, resp.StatusCode, firstLine(string(archive)))
	}
	step("keyed", fmt.Sprintf("%s, %d bytes, %s", key, len(archive), resp.Header.Get("Content-Disposition")))

	dir := filepath.Join(work, "keyed")
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", err
	}
	archivePath := filepath.Join(work, "keyed.tar.gz")
	if err := writePrivateFile(archivePath, archive); err != nil {
		return "", err
	}
	defer os.Remove(archivePath)
	if out, err := processenv.CommandContext(context.Background(), "tar", "-xzf", archivePath, "-C", dir).CombinedOutput(); err != nil {
		return "", fmt.Errorf("extract keyed installer: %v: %s", err, out)
	}

	ctx, cancel := context.WithTimeout(context.Background(), installLimit)
	defer cancel()
	// /bin/bash is the bash 3.2 a stock Mac runs the installer with.
	cmd := processenv.CommandContext(ctx, "/bin/bash", "./install-agent-macos.sh")
	cmd.Dir = dir
	cmd.Env = processenv.WithoutSystemdNotifications(os.Environ())
	out, err := cmd.CombinedOutput()
	_ = os.WriteFile(filepath.Join(work, "install.log"), out, 0o600)
	text := strings.TrimSpace(string(out))
	if err != nil {
		return "", fmt.Errorf("install-agent-macos.sh: %v: %s", err, lastLine(text))
	}
	step("install", lastLine(text))
	if _, err := os.Stat(filepath.Join(dir, "enroll-token")); !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("embedded enroll-token is still in %s after enrollment", dir)
	}
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "Hub ready: machine_id="+machineID+" ") {
			return line, nil
		}
	}
	return "", fmt.Errorf("installer did not report Hub ready for %s; see %s", machineID, filepath.Join(work, "install.log"))
}

// stopLaunchAgent stops the agent the keyed installer started and keeps its
// log with the run's other logs.
func stopLaunchAgent(work string) {
	_ = processenv.CommandContext(context.Background(), "launchctl", "bootout", fmt.Sprintf("gui/%d/%s", os.Getuid(), launchdLabel)).Run()
	if home, err := os.UserHomeDir(); err == nil {
		if log, err := os.ReadFile(filepath.Join(home, "Library", "Logs", "clawctl", "agent.log")); err == nil {
			_ = os.WriteFile(filepath.Join(work, "agent.log"), log, 0o600)
		}
	}
}

func prepareWork(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return "", err
	}
	if len(entries) != 0 {
		return "", fmt.Errorf("work directory %s is not empty; pass a new one", abs)
	}
	return abs, nil
}

func freeLoopbackPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func randomText(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
}

func hubEnv(port int, setupCode string, keyPath ...string) []string {
	vars := map[string]string{
		"CLAWCTL_AUTH_MODE":  "local",
		"CLAWCTL_LISTEN":     fmt.Sprintf("127.0.0.1:%d", port),
		"CLAWCTL_PUBLIC_URL": fmt.Sprintf("http://127.0.0.1:%d", port),
		"CLAWCTL_SETUP_CODE": setupCode,
	}
	const signingKey = "CLAWCTL_AI_POLICY_SIGNING_KEY"
	if len(keyPath) > 0 && keyPath[0] != "" {
		vars[signingKey] = keyPath[0]
	}
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !strings.EqualFold(name, signingKey) && !strings.EqualFold(name, "WSLENV") {
			env = append(env, kv)
		}
	}
	names := make([]string, 0, len(vars))
	for name, value := range vars {
		env = append(env, name+"="+value)
		names = append(names, name)
	}
	// wsl.exe forwards only the variables WSLENV names to the Linux Hub.
	return append(env, "WSLENV="+strings.Join(names, ":"))
}

// agentEnv gives the agent a home of its own, so its config, state and logs
// stay in the work directory on every OS.
func agentEnv(work string) []string {
	home := filepath.Join(work, "home")
	// Windows reads the home directory from USERPROFILE, not HOME.
	overrides := map[string]string{
		"HOME":            home,
		"USERPROFILE":     home,
		"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
		"XDG_CACHE_HOME":  filepath.Join(home, ".cache"),
		"XDG_STATE_HOME":  filepath.Join(home, ".local", "state"),
		"APPDATA":         filepath.Join(home, "AppData", "Roaming"),
		"LOCALAPPDATA":    filepath.Join(home, "AppData", "Local"),
	}
	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if _, replaced := overrides[strings.ToUpper(name)]; replaced || strings.EqualFold(name, "CLAWCTL_CONFIG") {
			continue
		}
		env = append(env, kv)
	}
	for name, value := range overrides {
		env = append(env, name+"="+value)
	}
	return env
}

type process struct {
	name string
	cmd  *exec.Cmd
	log  *os.File
	done chan struct{}
	err  error
}

func start(name string, argv, env []string, logPath string) (*process, error) {
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	cmd := processenv.CommandContext(context.Background(), argv[0], argv[1:]...)
	cmd.Env = processenv.WithoutSystemdNotifications(env)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		log.Close()
		return nil, fmt.Errorf("start %s: %w", name, err)
	}
	p := &process{name: name, cmd: cmd, log: log, done: make(chan struct{})}
	go func() {
		p.err = cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

// logTail returns up to the last n lines of a log file, or nothing when the
// file cannot be read.
func logTail(path string, n int) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimRight(string(data), "\r\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, "\r")
	}
	return lines
}

// exited reports a process that has ended. A nil process, the Agent that
// Task Scheduler runs after --windows-installer, has nothing to report.
func (p *process) exited() error {
	if p == nil {
		return nil
	}
	select {
	case <-p.done:
		return fmt.Errorf("%s exited: %v; see %s", p.name, p.err, p.log.Name())
	default:
		return nil
	}
}

func (p *process) stop() {
	if p.exited() == nil {
		if runtime.GOOS == "windows" {
			_ = p.cmd.Process.Kill()
		} else {
			_ = p.cmd.Process.Signal(os.Interrupt)
		}
		select {
		case <-p.done:
		case <-time.After(10 * time.Second):
			_ = p.cmd.Process.Kill()
			<-p.done
		}
	}
	p.log.Close()
}

func waitHealthy(base string, hub *process) error {
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}
	deadline := time.Now().Add(hubStartLimit)
	for time.Now().Before(deadline) {
		if err := hub.exited(); err != nil {
			return err
		}
		resp, err := client.Get(base + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("hub did not answer %s/healthz within %s; see %s", base, hubStartLimit, hub.log.Name())
}

// agentCommand runs one agent subcommand to completion and keeps its output
// in <work>/<name>.log.
func agentCommand(agent string, env []string, work, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), agentCmdLimit)
	defer cancel()
	cmd := processenv.CommandContext(ctx, agent, args...)
	cmd.Env = processenv.WithoutSystemdNotifications(env)
	out, err := cmd.CombinedOutput()
	_ = os.WriteFile(filepath.Join(work, name+".log"), out, 0o600)
	text := strings.TrimSpace(string(out))
	if err != nil {
		return text, fmt.Errorf("clawctl-agent %s: %v: %s", name, err, lastLine(text))
	}
	return text, nil
}

type hubClient struct {
	base    string
	session string
	http    *http.Client
}

func newHubClient(base string) *hubClient {
	return &hubClient{base: base, http: &http.Client{
		Timeout:       30 * time.Second,
		Transport:     &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (c *hubClient) do(method, path, contentType string, body []byte, header map[string]string) (*http.Response, []byte, error) {
	req, err := http.NewRequest(method, c.base+path, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	if c.session != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: c.session})
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	return resp, data, err
}

var totpSecretCode = regexp.MustCompile(`<code>([A-Z2-7]{4}(?: [A-Z2-7]{1,4})+)</code>`)

// setup creates the first admin with the setup code and confirms TOTP in the
// same session, as an operator does in the browser.
func (c *hubClient) setup(setupCode, password string) error {
	form := url.Values{"username": {adminUser}, "password": {password}, "setup_code": {setupCode}}
	resp, _, err := c.do(http.MethodPost, "/setup", "application/x-www-form-urlencoded", []byte(form.Encode()), nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/account/security?enroll=1" {
		return fmt.Errorf("POST /setup: HTTP %d, want 303 to MFA enrollment", resp.StatusCode)
	}
	for _, cookie := range resp.Cookies() {
		if cookie.Name == sessionCookie {
			c.session = cookie.Value
		}
	}
	if c.session == "" {
		return errors.New("POST /setup set no session cookie")
	}
	resp, page, err := c.do(http.MethodGet, "/account/security?enroll=1", "", nil, nil)
	if err != nil {
		return err
	}
	match := totpSecretCode.FindSubmatch(page)
	if resp.StatusCode != http.StatusOK || match == nil {
		return fmt.Errorf("GET /account/security: HTTP %d, no TOTP secret on the page", resp.StatusCode)
	}
	code, err := totp.Code(strings.ReplaceAll(string(match[1]), " ", ""), time.Now().Unix()/30)
	if err != nil {
		return err
	}
	form = url.Values{"code": {code}}
	resp, _, err = c.do(http.MethodPost, "/account/security/totp/confirm", "application/x-www-form-urlencoded", []byte(form.Encode()), nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("POST /account/security/totp/confirm: HTTP %d", resp.StatusCode)
	}
	return nil
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (c *hubClient) postJSON(path string, header map[string]string, in, out any, want int) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	resp, data, err := c.do(http.MethodPost, path, "application/json", body, header)
	if err != nil {
		return err
	}
	if resp.StatusCode != want {
		var e apiError
		_ = json.Unmarshal(data, &e)
		return fmt.Errorf("POST %s: HTTP %d %s %s", path, resp.StatusCode, e.Code, e.Message)
	}
	return json.Unmarshal(data, out)
}

func (c *hubClient) openTicket(displayName string) (machineID, token string, err error) {
	var preview struct {
		PreviewDigest string `json:"preview_digest"`
	}
	request := map[string]any{"display_name": displayName, "ttl_seconds": ticketTTL}
	if err := c.postJSON("/v1/operator/enrollment-tokens/preview", nil, request, &preview, http.StatusOK); err != nil {
		return "", "", err
	}
	key := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		return "", "", err
	}
	var created struct {
		MachineID       string `json:"machine_id"`
		EnrollmentToken string `json:"enrollment_token"`
	}
	request["preview_digest"] = preview.PreviewDigest
	request["reason"] = "CI acceptance"
	header := map[string]string{"Idempotency-Key": "acceptance-" + hex.EncodeToString(key)}
	if err := c.postJSON("/v1/operator/enrollment-tokens", header, request, &created, http.StatusCreated); err != nil {
		return "", "", err
	}
	if created.MachineID == "" || created.EnrollmentToken == "" {
		return "", "", errors.New("Hub returned no machine ID or token")
	}
	return created.MachineID, created.EnrollmentToken, nil
}

type machineDetail struct {
	Item struct {
		MachineID             string     `json:"machine_id"`
		State                 *string    `json:"state"`
		LastCheckinReceivedAt *time.Time `json:"last_checkin_received_at"`
	} `json:"item"`
	Judgement struct {
		Reason   struct{ Text string } `json:"reason"`
		Findings findingPage           `json:"findings"`
	} `json:"judgement"`
	Identity struct {
		Value *struct {
			OS   struct{ Text string } `json:"os"`
			Arch struct{ Text string } `json:"arch"`
		} `json:"value"`
	} `json:"identity"`
}

// findingPage is the Hub's judgement findings for one machine.
type findingPage struct {
	Invalid   int  `json:"invalid"`
	Truncated bool `json:"truncated"`
	Items     []struct {
		Kind     string `json:"kind"`
		Severity int    `json:"severity"`
		Advisory bool   `json:"advisory"`
		Message  struct {
			Text string `json:"text"`
		} `json:"message"`
	} `json:"items"`
}

// waitOnline reads the machine through the operator API until the Hub
// reports it Online with identity evidence, then checks the platform. A
// machine the Hub reads Degraded only for its disk warning passes too, when
// this machine's own system volume is at that warning line: hosted CI
// runners start close to it, and the Hub is right to say so.
func (c *hubClient) waitOnline(machineID string, agent *process) (evidence, error) {
	deadline := time.Now().Add(onlineLimit)
	last := "no answer"
	for time.Now().Before(deadline) {
		if agent != nil {
			if err := agent.exited(); err != nil {
				return evidence{}, err
			}
		}
		resp, data, err := c.do(http.MethodGet, "/v1/operator/machines/"+url.PathEscape(machineID), "", nil, nil)
		switch {
		case err != nil:
			last = err.Error()
		case resp.StatusCode != http.StatusOK:
			last = fmt.Sprintf("HTTP %d", resp.StatusCode)
		default:
			var d machineDetail
			if err := json.Unmarshal(data, &d); err != nil {
				return evidence{}, fmt.Errorf("decode machine %s: %w", machineID, err)
			}
			state := "unknown"
			if d.Item.State != nil {
				state = *d.Item.State
			}
			last = machineState(state, d.Judgement.Reason.Text)
			if d.Identity.Value != nil && d.Item.LastCheckinReceivedAt != nil {
				if state == "Online" {
					return checkPlatform(machineID, state, d)
				}
				if note, ok := hostDiskDegraded(state, d.Judgement.Findings, probe.OSVolumeUsage); ok {
					step("disk", note)
					return checkPlatform(machineID, state, d)
				}
			}
		}
		time.Sleep(time.Second)
	}
	return evidence{}, fmt.Errorf("Hub did not report machine %s Online within %s: %s", machineID, onlineLimit, last)
}

// machineState says what the Hub last reported, with its reason when the
// machine is not Online, so a run that times out says why.
func machineState(state, reason string) string {
	if reason = firstLine(reason); state == "Online" || reason == "" {
		return "state=" + state
	}
	return "state=" + state + " (" + reason + ")"
}

// hostDiskDegraded reports whether the Hub reads the machine Degraded for
// nothing but its disk warning while this machine's own system volume, read
// the way the Agent reads it, is at that warning line. One point under it
// still counts, for what other programs wrote or freed between the Agent's
// reading and this one. A disk that is low or critical, any other finding
// that degrades the machine, or a page the Hub cut short does not pass.
func hostDiskDegraded(reported string, findings findingPage, volume func() (free, total int64)) (string, bool) {
	if reported != string(state.Degraded) || findings.Truncated || findings.Invalid != 0 {
		return "", false
	}
	warning := ""
	for _, f := range findings.Items {
		if f.Severity < 2 {
			continue
		}
		if f.Kind != "disk" || f.Severity != 2 || f.Advisory {
			return "", false
		}
		warning = firstLine(f.Message.Text)
	}
	if warning == "" {
		return "", false
	}
	free, total := volume()
	if total <= 0 || free < 0 || free > total {
		return "", false
	}
	used := 100 - int(free*100/total)
	if used < state.DiskWarnPct-1 {
		return "", false
	}
	return fmt.Sprintf("the Hub reads this machine Degraded only for its disk (%s); its system volume is %d%% used here, against the %d%% warning line, so the warning is right",
		warning, used, state.DiskWarnPct), true
}

func checkPlatform(machineID, state string, d machineDetail) (evidence, error) {
	ev := evidence{
		MachineID: machineID, State: state,
		OS: d.Identity.Value.OS.Text, Arch: d.Identity.Value.Arch.Text,
		LastCheckin: d.Item.LastCheckinReceivedAt.UTC().Format(time.RFC3339),
	}
	if d.Item.MachineID != machineID {
		return ev, fmt.Errorf("Hub returned machine %s for %s", d.Item.MachineID, machineID)
	}
	got, err := catalog.PlatformFromProbeIdentity(ev.OS, ev.Arch)
	if err != nil {
		return ev, fmt.Errorf("Hub identity os=%q arch=%q: %w", ev.OS, ev.Arch, err)
	}
	ev.Platform = got.OS + "/" + got.Arch
	if want := runtime.GOOS + "/" + runtime.GOARCH; ev.Platform != want {
		return ev, fmt.Errorf("Hub identity os=%q arch=%q is %s, want %s", ev.OS, ev.Arch, ev.Platform, want)
	}
	return ev, nil
}

func step(name, detail string) {
	fmt.Printf("acceptance: %-7s %s\n", name, detail)
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(line)
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// annotate writes a GitHub Actions workflow command so the result shows on
// the run summary and in the check run's annotations.
func annotate(level, platform, message string) {
	escape := strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A")
	fmt.Printf("::%s title=acceptance %s::%s\n", level, platform, escape.Replace(message))
}
