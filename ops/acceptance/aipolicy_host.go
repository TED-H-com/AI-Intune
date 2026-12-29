package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/processenv"
)

func aiKeygenCommand(goos string, hub []string) ([]string, string, error) {
	var argv []string
	var key string
	switch goos {
	case "darwin":
		db, err := hubDatabase(hub)
		if err != nil {
			return nil, "", errors.New("--ai-policy needs the Hub command to name its database with --db")
		}
		argv = []string{hub[0]}
		key = filepath.Join(filepath.Dir(db), "ai-policy.pem")
	case "windows":
		launcher, db, err := wslHub(hub)
		if err != nil {
			return nil, "", errors.New("--ai-policy needs the Hub command to be wsl.exe [-d <distribution>] --exec <hub> ... --db <absolute Linux path>")
		}
		argv = append(launcher, hub[len(launcher)])
		key = path.Join(path.Dir(db), "ai-policy.pem")
	default:
		return nil, "", fmt.Errorf("unsupported helper platform %s", goos)
	}
	return append(argv, "ai-policy", "keygen", "--out", key), key, nil
}

func generateAIKey(hub []string) (string, error) {
	argv, key, err := aiKeygenCommand(runtime.GOOS, hub)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), agentCmdLimit)
	defer cancel()
	if err := processenv.CommandContext(ctx, argv[0], argv[1:]...).Run(); err != nil {
		return "", fmt.Errorf("Hub ai-policy keygen: %w", err)
	}
	return key, nil
}

const (
	aiLaunchJob = "system/com.clawctl.policy-helper"
	aiPlist     = "/Library/LaunchDaemons/com.clawctl.policy-helper.plist"
)

type aiPaths struct {
	settings, role                       string
	binary, config, state, status, inbox string
}

func aiHostPaths(goos string) (aiPaths, error) {
	layout, ok := aipolicy.HelperLayout(goos)
	if !ok || len(layout.Inbox) == 0 {
		return aiPaths{}, fmt.Errorf("no helper inbox on %s", goos)
	}
	var roots map[string]string
	if goos == "windows" {
		roots = map[string]string{"ProgramFiles": os.Getenv("ProgramFiles"), "ProgramData": os.Getenv("ProgramData")}
		if roots["ProgramFiles"] == "" || roots["ProgramData"] == "" {
			return aiPaths{}, errors.New("ProgramFiles and ProgramData are required")
		}
	}
	resolve := func(parts []string) string {
		if goos == "windows" {
			return filepath.Join(roots[parts[0]], filepath.Join(parts[1:]...))
		}
		return filepath.Join("/", filepath.Join(parts...))
	}
	target := func(id aipolicy.FileID) string {
		t, _ := aipolicy.TargetByID(id)
		parts, _ := t.Path(goos)
		return resolve(parts)
	}
	return aiPaths{
		settings: target(aipolicy.FileClaudeSettings), role: target(aipolicy.FileRole),
		binary: resolve(layout.Binary), config: filepath.Join(resolve(layout.ConfigDir), aipolicy.HelperConfigName),
		state: resolve(layout.StateDir), status: resolve(layout.StatusDir), inbox: resolve(layout.Inbox),
	}, nil
}

func aiPresent(paths []string) ([]string, error) {
	var present []string
	for _, name := range paths {
		if _, err := os.Lstat(name); err == nil {
			present = append(present, name)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	return present, nil
}

func (p aiPaths) helperPaths(goos string) []string {
	names := []string{p.binary, p.config, p.state, p.status, p.inbox}
	if goos == "darwin" {
		names = append(names, aiPlist)
	}
	return names
}

func (p aiPaths) uninstalled(goos string, trigger bool, present []string) error {
	if trigger {
		return errors.New("policy helper trigger is still registered")
	}
	for _, name := range p.helperPaths(goos) {
		if slices.Contains(present, name) {
			return fmt.Errorf("%s remains after uninstall", name)
		}
	}
	return nil
}

func (r *aiPolicyRun) checkUninstalled() error {
	trigger, err := r.triggerPresent()
	if err != nil {
		return err
	}
	present, err := aiPresent(r.paths.helperPaths(runtime.GOOS))
	if err != nil {
		return err
	}
	return r.paths.uninstalled(runtime.GOOS, trigger, present)
}

type aiAdminCommands struct {
	source                        string
	mkdir, install, remove, rmdir []string
}

func (p aiPaths) adminCommands(goos, work string) aiAdminCommands {
	if goos != "darwin" {
		return aiAdminCommands{} // Windows uses the runner's file APIs.
	}
	dir := filepath.Dir(p.settings)
	source := filepath.Join(work, "ai-managed-settings.json")
	return aiAdminCommands{
		source:  source,
		mkdir:   []string{"sudo", "-n", "/bin/mkdir", "-p", dir},
		install: []string{"sudo", "-n", "/usr/bin/install", "-m", "0644", source, p.settings},
		remove:  []string{"sudo", "-n", "/bin/rm", "-f", p.settings},
		rmdir:   []string{"sudo", "-n", "/bin/rmdir", dir},
	}
}

func (r *aiPolicyRun) createAdminFile() (bool, error) {
	p := r.paths
	names := []string{p.settings, p.role, p.binary}
	if runtime.GOOS == "darwin" {
		names = append(names, aiPlist)
	}
	present, err := aiPresent(names)
	if err != nil {
		return false, err
	}
	if len(present) != 0 {
		return false, fmt.Errorf("already present: %s", strings.Join(present, ", "))
	}
	trigger, err := r.triggerPresent()
	if err != nil {
		return false, err
	}
	if trigger {
		return false, errors.New("policy helper trigger already registered")
	}

	dir := filepath.Dir(p.settings)
	_, err = os.Lstat(dir)
	create := errors.Is(err, os.ErrNotExist)
	if err != nil && !create {
		return false, err
	}
	switch runtime.GOOS {
	case "darwin":
		cmd := p.adminCommands(runtime.GOOS, r.work)
		if err := os.WriteFile(cmd.source, []byte(aiAdminFile), 0o600); err != nil {
			return false, err
		}
		if create {
			if _, err := r.native("create directory", cmd.mkdir...); err != nil {
				return false, err
			}
		}
		_, err = r.native("create settings", cmd.install...)
	case "windows":
		if create {
			if err := os.Mkdir(dir, 0o755); err != nil {
				return false, err
			}
		}
		err = os.WriteFile(p.settings, []byte(aiAdminFile), 0o644)
	}
	if err != nil {
		return false, errors.Join(err, r.removeAdminFile(create))
	}
	return create, nil
}

func (r *aiPolicyRun) removeAdminFile(createdDir bool) error {
	name := r.paths.settings
	dir := filepath.Dir(name)
	if runtime.GOOS == "darwin" {
		cmd := r.paths.adminCommands(runtime.GOOS, r.work)
		_, err := r.native("delete settings", cmd.remove...)
		if createdDir {
			_, dirErr := r.native("delete directory", cmd.rmdir...)
			err = errors.Join(err, dirErr)
		}
		return err
	}
	err := os.Remove(name)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if createdDir {
		err = errors.Join(err, os.Remove(dir))
	}
	return err
}

// Save the Hub's command verbatim only after checking the intended machine,
// platform and interpreter. Never copy the download URL to the evidence.
func (d aiHelperInstall) script(goos, goarch, machine, work string) ([]string, error) {
	if d.MachineID != machine || d.Platform.OS != goos || d.Platform.Arch != goarch {
		return nil, fmt.Errorf("helper install for %s on %s/%s, want %s on %s/%s",
			d.MachineID, d.Platform.OS, d.Platform.Arch, machine, goos, goarch)
	}
	var argv []string
	switch {
	case goos == "darwin" && d.Shell == "sh":
		argv = []string{"/bin/bash", filepath.Join(work, "ai-helper-install.sh")}
	case goos == "windows" && d.Shell == "powershell":
		argv = []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", filepath.Join(work, "ai-helper-install.ps1")}
	default:
		return nil, fmt.Errorf("unexpected helper install shell %q on %s", d.Shell, goos)
	}
	if d.Command == "" {
		return nil, errors.New("empty helper install command")
	}
	if err := writePrivateFile(argv[len(argv)-1], []byte(d.Command)); err != nil {
		return nil, err
	}
	return argv, nil
}

func (p aiPaths) uninstallCommand(goos string) []string {
	argv := []string{p.binary, "uninstall", "--purge"}
	if goos == "darwin" {
		return append([]string{"sudo", "-n"}, argv...)
	}
	return argv
}

func (r *aiPolicyRun) uninstall() error {
	return r.runHelper("uninstall", r.paths.uninstallCommand(runtime.GOOS))
}

func (r *aiPolicyRun) runHelper(action string, argv []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), installLimit)
	defer cancel()
	cmd := processenv.CommandContext(ctx, argv[0], argv[1:]...)
	if runtime.GOOS == "windows" {
		// Let Windows PowerShell initialize its own module path for the
		// unmodified script and for the helper's ScheduledTasks commands.
		cmd.Env = slices.DeleteFunc(cmd.Env, func(kv string) bool {
			name, _, _ := strings.Cut(kv, "=")
			return strings.EqualFold(name, "PSModulePath")
		})
	}
	log := filepath.Join(r.work, "ai-helper-"+action+".log")
	f, err := os.OpenFile(log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	cmd.Stdout, cmd.Stderr = f, f
	err = cmd.Run()
	if err != nil {
		err = fmt.Errorf("helper %s: %w, see %s", action, err, log)
	}
	return errors.Join(err, f.Close())
}

func (r *aiPolicyRun) native(name string, argv ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), agentCmdLimit)
	defer cancel()
	data, err := processenv.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput()
	header := name + " - " + argv[0]
	if argv[0] != "powershell.exe" {
		header = name + " - " + strings.Join(argv, " ")
	}
	if logErr := r.log("native", header, data); logErr != nil {
		return "", logErr
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w: %s", name, err, firstLine(string(data)))
	}
	return strings.TrimSpace(string(data)), nil
}

const aiTaskScript = `$ErrorActionPreference = 'Stop'
$task = Get-ScheduledTask -TaskPath '\clawctl\' | Where-Object { $_.TaskName -eq 'clawctl-policy-helper' }
if (-not $task) { 'null'; exit 0 }
$info = Get-ScheduledTaskInfo -InputObject $task
[pscustomobject]@{
  UserId = [string]$task.Principal.UserId
  LogonType = [string]$task.Principal.LogonType
  RunLevel = [string]$task.Principal.RunLevel
  Triggers = @($task.Triggers | ForEach-Object {
    [pscustomobject]@{
      Class = $_.CimClass.CimClassName
      Enabled = [bool]$_.Enabled
      Interval = [string]$_.Repetition.Interval
    }
  })
  LastRunTime = $info.LastRunTime.ToUniversalTime().ToString('o')
  LastTaskResult = $info.LastTaskResult
} | ConvertTo-Json -Depth 4 -Compress`

func aiPowerShell(script string) []string {
	return []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-Command", windowsPowerShellPrelude + script}
}

func aiTriggerCommand(goos string) []string {
	if goos == "darwin" {
		return []string{"/bin/launchctl", "print", aiLaunchJob}
	}
	return aiPowerShell(aiTaskScript)
}

func (r *aiPolicyRun) triggerPresent() (bool, error) {
	out, err := r.native("helper trigger", aiTriggerCommand(runtime.GOOS)...)
	if runtime.GOOS == "darwin" {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() > 0 {
			return false, nil
		}
		return err == nil, err
	}
	if err != nil {
		return false, err
	}
	var task *helperTaskFacts
	if err := json.Unmarshal([]byte(out), &task); err != nil {
		return false, err
	}
	return task != nil, nil
}

type launchctlFacts struct {
	state, exit string
	runs        int
}

// Nested launchctl blocks (notably resource coalitions) have their own
// state field. Only the service block describes the helper.
func parseLaunchctlPrint(out string) (launchctlFacts, error) {
	facts := launchctlFacts{runs: -1, exit: "absent"}
	depth := 0
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasSuffix(line, " {") {
			depth++
			continue
		}
		if line == "}" {
			depth--
			continue
		}
		if depth != 1 {
			continue
		}
		key, value, _ := strings.Cut(line, " = ")
		switch key {
		case "state":
			facts.state = value
		case "runs":
			n, err := strconv.Atoi(value)
			if err != nil {
				return facts, fmt.Errorf("launchctl runs: %w", err)
			}
			facts.runs = n
		case "last exit code":
			if value != "0" && value != "(never exited)" {
				return facts, fmt.Errorf("%s last exit code %s", aiLaunchJob, value)
			}
			facts.exit = value
		}
	}
	if facts.state == "" || facts.runs < 0 {
		return facts, errors.New("launchctl print missing helper state or runs")
	}
	return facts, nil
}

type helperTaskFacts struct {
	UserID    string `json:"UserId"`
	LogonType string
	RunLevel  string
	Triggers  []struct {
		Class    string
		Enabled  bool
		Interval string
	}
	LastRunTime    time.Time
	LastTaskResult *int64
}

func parseHelperTask(out string) (helperTaskFacts, error) {
	var task helperTaskFacts
	if err := json.Unmarshal([]byte(out), &task); err != nil {
		return task, err
	}
	if (task.UserID != "SYSTEM" && task.UserID != "S-1-5-18") || task.LogonType != "ServiceAccount" || task.RunLevel != "Highest" {
		return task, fmt.Errorf("unexpected helper principal %q %q %q", task.UserID, task.LogonType, task.RunLevel)
	}
	var boot, repeat int
	for _, t := range task.Triggers {
		if t.Enabled && t.Class == "MSFT_TaskBootTrigger" {
			boot++
		}
		if t.Enabled && t.Class == "MSFT_TaskTimeTrigger" && t.Interval == "PT1M" {
			repeat++
		}
	}
	if len(task.Triggers) != 2 || boot != 1 || repeat != 1 {
		return task, fmt.Errorf("expected boot and PT1M helper triggers, got %+v", task.Triggers)
	}
	if task.LastTaskResult == nil || task.LastRunTime.IsZero() {
		return task, errors.New("missing helper task result or run time")
	}
	return task, nil
}

func checkTaskRuns(first, next helperTaskFacts) error {
	if *first.LastTaskResult != 0 || *next.LastTaskResult != 0 {
		return fmt.Errorf("helper task results %d and %d, want 0", *first.LastTaskResult, *next.LastTaskResult)
	}
	if gap := next.LastRunTime.Sub(first.LastRunTime); gap <= 0 || gap > aiTaskRunGap {
		return fmt.Errorf("helper task run gap %s, want an advance of at most %s", gap, aiTaskRunGap)
	}
	return nil
}

func (r *aiPolicyRun) triggerFacts(stage string) error {
	argv := aiTriggerCommand(runtime.GOOS)
	if runtime.GOOS == "darwin" {
		out, err := r.native(stage, argv...)
		if err != nil {
			return err
		}
		f, err := parseLaunchctlPrint(out)
		if err != nil {
			return err
		}
		r.record("%s %s state=%s runs=%d last exit code=%s", stage, aiLaunchJob, f.state, f.runs, f.exit)
		return nil
	}

	var first helperTaskFacts
	return r.wait("two successful SYSTEM task runs", func() (bool, error) {
		out, err := r.native("helper task", argv...)
		if err != nil {
			return false, err
		}
		task, err := parseHelperTask(out)
		if err != nil {
			return false, err
		}
		// Task Scheduler can report a running task between completed runs.
		if *task.LastTaskResult != 0 {
			return false, nil
		}
		if first.LastRunTime.IsZero() {
			first = task
			r.record("helper task UserId=%s LogonType=%s RunLevel=%s", task.UserID, task.LogonType, task.RunLevel)
			for _, t := range task.Triggers {
				r.record("helper trigger %s enabled=%t interval=%s", t.Class, t.Enabled, t.Interval)
			}
			r.record("helper LastRunTime=%s LastTaskResult=%d", task.LastRunTime.Format(time.RFC3339Nano), *task.LastTaskResult)
			return false, nil
		}
		if task.LastRunTime.Equal(first.LastRunTime) {
			return false, nil
		}
		r.record("helper LastRunTime=%s LastTaskResult=%d", task.LastRunTime.Format(time.RFC3339Nano), *task.LastTaskResult)
		return true, checkTaskRuns(first, task)
	})
}

type aiFactCommand struct {
	name string
	argv []string
}

func (p aiPaths) aclPaths(stage string) []string {
	paths := []string{os.Getenv("ProgramData"), os.Getenv("ProgramFiles"), filepath.Dir(p.settings), p.settings}
	// The helper creates its inbox at install, after the first ACL reading.
	if stage == "takeover" {
		paths = append(paths, p.inbox)
	}
	return paths
}

func (p aiPaths) fileCommands(goos, stage string) []aiFactCommand {
	dir := filepath.Dir(p.settings)
	if goos == "darwin" {
		commands := []aiFactCommand{{"settings", []string{"/bin/ls", "-lO", p.settings}}}
		if stage == "administrator" {
			return append(commands,
				aiFactCommand{"SIP", []string{"/usr/bin/csrutil", "status"}},
				aiFactCommand{"directory", []string{"/bin/ls", "-ldO", filepath.Dir(dir)}},
				aiFactCommand{"directory", []string{"/bin/ls", "-ldO", dir}})
		}
		return append(commands, aiFactCommand{"inbox owner and mode", []string{"/usr/bin/stat", "-f", "%Su %Sp", p.inbox}})
	}

	paths := p.aclPaths(stage)
	for i := range paths {
		paths[i] = psQuote(paths[i])
	}
	script := `$ErrorActionPreference = 'Stop'
$paths = @(` + strings.Join(paths, ", ") + `)
[pscustomobject]@{
  Version = [Environment]::OSVersion.Version.ToString()
  FileSystem = (Get-Volume -DriveLetter $env:SystemDrive[0]).FileSystem
  ACLs = @($paths | ForEach-Object {
    [pscustomobject]@{ Path = $_; Sddl = (Get-Acl -LiteralPath $_).Sddl }
  })
} | ConvertTo-Json -Depth 4 -Compress`
	return []aiFactCommand{{"Windows build, volume and ACLs", aiPowerShell(script)}}
}

func (r *aiPolicyRun) fileFacts(stage string) error {
	for _, command := range r.paths.fileCommands(runtime.GOOS, stage) {
		out, err := r.native(stage+" "+command.name, command.argv...)
		if err != nil {
			return err
		}
		if err := r.recordFileFacts(runtime.GOOS, stage, command.name, out); err != nil {
			return err
		}
	}
	return nil
}

func (r *aiPolicyRun) recordFileFacts(goos, stage, name, out string) error {
	if goos == "darwin" {
		if name == "directory" && strings.Contains(out, "restricted") {
			return fmt.Errorf("restricted directory: %s", out)
		}
		r.record("%s %s %s", stage, name, out)
		return nil
	}
	var facts struct {
		Version    string
		FileSystem string
		ACLs       []struct{ Path, Sddl string }
	}
	if err := json.Unmarshal([]byte(out), &facts); err != nil {
		return err
	}
	if facts.Version == "" || facts.FileSystem != "NTFS" {
		return fmt.Errorf("expected Windows build and NTFS, got %q %q", facts.Version, facts.FileSystem)
	}
	r.record("%s Windows build=%s", stage, facts.Version)
	r.record("%s system volume=%s", stage, facts.FileSystem)
	sddl := make(map[string]string)
	for _, acl := range facts.ACLs {
		sddl[acl.Path] = acl.Sddl
	}
	for _, name := range r.paths.aclPaths(stage) {
		if sddl[name] == "" {
			return fmt.Errorf("missing SDDL for %s", name)
		}
		r.record("%s %s SDDL=%s", stage, name, sddl[name])
	}
	return nil
}
