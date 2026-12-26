package main

import (
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestWindowsInstallerRendersEveryTaskPlaceholder(t *testing.T) {
	taskTokens := regexpSet(regexp.MustCompile(`@@[A-Z0-9_]+@@`), readOpsFile(t, "clawctl-agent.task.xml"), 0)
	script := readOpsFile(t, "install-agent-windows.ps1")
	for token := range taskTokens {
		if !strings.Contains(script, ".Replace('"+token+"'") && !strings.Contains(script, `.Replace("`+token+`"`) {
			t.Errorf("佔位符 %s 只在 task XML 裡，安裝程式不會代換它", token)
		}
	}
}

func TestWindowsInstallerWaitsForAgentAndChecksExitCode(t *testing.T) {
	// PowerShell 5.1 only waits for the GUI-subsystem agent and sets LASTEXITCODE when its output is piped.
	lines := strings.Split(readOpsFile(t, "install-agent-windows.ps1"), "\n")
	invocation := regexp.MustCompile(`&\s+\$(BinSrc|BinFile)\b`)
	pipeline := regexp.MustCompile(`\|\s*Out-(String|Host)\b`)
	exitCheck := regexp.MustCompile(`^\s*if \(\$LASTEXITCODE -ne 0\) \{ Fail "[^"]+" \}\s*$`)
	calls := 0
	for i, line := range lines {
		if !invocation.MatchString(line) {
			continue
		}
		calls++
		if !pipeline.MatchString(line) {
			t.Errorf("line %d: agent invocation must pipe output to Out-String or Out-Host", i+1)
		}
		if i+1 >= len(lines) || !exitCheck.MatchString(lines[i+1]) {
			t.Errorf("line %d: agent invocation must immediately check LASTEXITCODE and fail on non-zero", i+1)
		}
	}
	if calls == 0 {
		t.Fatal("no agent invocations found")
	}
}

func TestWindowsScheduledTaskNameIsTheOneTheInstallerControls(t *testing.T) {
	task := readOpsFile(t, "clawctl-agent.task.xml")
	script := readOpsFile(t, "install-agent-windows.ps1")
	uri := regexp.MustCompile(`<URI>\\clawctl\\([^<]+)</URI>`).FindStringSubmatch(task)
	name := regexp.MustCompile(`(?m)^\$TaskName = '([^']+)'`).FindStringSubmatch(script)
	path := regexp.MustCompile(`(?m)^\$TaskPath = '([^']+)'`).FindStringSubmatch(script)
	if uri == nil || name == nil || path == nil {
		t.Fatal("無法同時讀出 task URI、腳本 TaskName 與 TaskPath")
	}
	if uri[1] != name[1] || path[1] != `\clawctl\` {
		t.Errorf("task URI=%q、腳本 TaskName=%q TaskPath=%q 對不上", uri[1], name[1], path[1])
	}
}

func TestWindowsInstallerDefaultBinarySourceMatchesMakefileOutput(t *testing.T) {
	makefileBytes, err := os.ReadFile(filepath.Join("..", "..", "Makefile"))
	if err != nil {
		t.Fatalf("讀取 Makefile 失敗：%v", err)
	}
	makefile := string(makefileBytes)
	start := strings.Index(makefile, "cross-windows:")
	if start < 0 {
		t.Fatal("Makefile 找不到 cross-windows")
	}
	section := makefile[start:]
	if end := strings.Index(section, "\n\n"); end >= 0 {
		section = section[:end]
	}
	outputs := regexpSet(regexp.MustCompile(`-o\s+build/clawctl-agent-windows-([A-Za-z0-9_]+)`), section, 1)
	script := readOpsFile(t, "install-agent-windows.ps1")
	for arch := range outputs {
		if !strings.Contains(script, "clawctl-agent-windows-"+arch) &&
			!strings.Contains(script, `windows-$AgentArch`) {
			t.Errorf("Makefile 會產生 windows-%s，但安裝程式沒有對應候選", arch)
		}
	}
	if !strings.Contains(script, "clawctl-agent-windows-$AgentArch") {
		t.Error("安裝程式預設候選沒有 clawctl-agent-windows-$AgentArch")
	}
}

func TestWindowsScheduledTaskIsWellFormedXML(t *testing.T) {
	decoder := xml.NewDecoder(strings.NewReader(readOpsFile(t, "clawctl-agent.task.xml")))
	for {
		_, err := decoder.Token()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatalf("task XML 壞掉：%v", err)
		}
	}
}

func TestWindowsInstallerNormalizesTaskStringEncodingBeforeRegistration(t *testing.T) {
	script := readOpsFile(t, "install-agent-windows.ps1")
	read := strings.Index(script, "$TaskXml = [IO.File]::ReadAllText($TaskTemplate)")
	normalize := strings.Index(script, `$TaskXml = $TaskXml -replace '^<\?xml[^?]*\?>', '<?xml version="1.0" encoding="UTF-16"?>'`)
	register := strings.Index(script, "Register-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath -Xml $TaskXml ")
	if read < 0 || normalize <= read || register <= normalize {
		t.Fatal("installer must normalize the in-memory XML declaration to UTF-16 before registration")
	}
	if !strings.HasPrefix(readOpsFile(t, "clawctl-agent.task.xml"), `<?xml version="1.0" encoding="UTF-8"?>`) {
		t.Fatal("checked-in task template must retain its UTF-8 declaration")
	}
	if !strings.Contains(script, "-Xml $TaskXml -Force -ErrorAction Stop") ||
		!strings.Contains(script, "} catch {\n  Fail \"Scheduled task registration failed\"") {
		t.Fatal("registration failures must omit exception details")
	}
}

// The agent must keep running while nobody is signed in and after a reboot,
// as the user whose CLI installs and sign-ins it observes, and come back after
// it exits.
func TestWindowsScheduledTaskRunsAsUserWithoutSignInAndRestarts(t *testing.T) {
	var task struct {
		Triggers struct {
			Boot []struct {
				Enabled bool
			} `xml:"BootTrigger"`
			Logon []struct {
				UserID string `xml:"UserId"`
			} `xml:"LogonTrigger"`
			Time []struct {
				Interval string `xml:"Repetition>Interval"`
				Duration string `xml:"Repetition>Duration"`
				Enabled  bool
			} `xml:"TimeTrigger"`
		}
		Principal struct {
			UserID    string `xml:"UserId"`
			LogonType string
			RunLevel  string
		} `xml:"Principals>Principal"`
		Settings struct {
			MultipleInstancesPolicy    string
			DisallowStartIfOnBatteries bool
			StopIfGoingOnBatteries     bool
			ExecutionTimeLimit         string
		}
	}
	if err := xml.Unmarshal([]byte(readOpsFile(t, "clawctl-agent.task.xml")), &task); err != nil {
		t.Fatal(err)
	}
	const user = "@@CLAWCTL_AGENT_USER_SID@@"
	if task.Principal.UserID != user || task.Principal.LogonType != "S4U" || task.Principal.RunLevel != "LeastPrivilege" {
		t.Errorf("principal = %+v, want the installing user with S4U and least privilege", task.Principal)
	}
	if len(task.Triggers.Boot) != 1 || !task.Triggers.Boot[0].Enabled {
		t.Error("task does not start at system startup")
	}
	if len(task.Triggers.Logon) != 1 || task.Triggers.Logon[0].UserID != user {
		t.Error("task does not start at the installing user's sign-in")
	}
	if len(task.Triggers.Time) != 1 || !task.Triggers.Time[0].Enabled || task.Triggers.Time[0].Interval != "PT1M" || task.Triggers.Time[0].Duration != "" {
		t.Errorf("time triggers = %+v, want one that repeats every minute without end", task.Triggers.Time)
	}
	if s := task.Settings; s.MultipleInstancesPolicy != "IgnoreNew" || s.DisallowStartIfOnBatteries || s.StopIfGoingOnBatteries || s.ExecutionTimeLimit != "PT0S" {
		t.Errorf("settings = %+v, want one instance with no battery or time limit", s)
	}
}

func TestWindowsScheduledTaskStartsDaemonAndInstallerRequiresStoredPlatformEvidence(t *testing.T) {
	task := readOpsFile(t, "clawctl-agent.task.xml")
	if strings.Contains(task, "LocalSystem") || strings.Contains(task, "S-1-5-18") {
		t.Fatal("task XML 指定了 LocalSystem")
	}
	if got := dispatch(nil); got != actAgent {
		t.Fatalf("零參數啟動會 dispatch 到 %q，不是 agent check-in loop", got)
	}
	installer := readOpsFile(t, "install-agent-windows.ps1")
	if !strings.Contains(installer, "verify --hub $Hub --since $ServiceStartedAt --timeout $VerifyTimeout --require-platform-evidence") {
		t.Fatal("Windows installer 沒有要求本次 scheduled task 啟動後的 Hub-stored OS/arch evidence")
	}
	if !strings.Contains(installer, "Register-ScheduledTask") {
		t.Fatal("Windows installer 沒有註冊 scheduled task")
	}
}

func TestLinuxInstallerNamesAWindowsInstallerThatExists(t *testing.T) {
	linuxInstaller := readOpsFile(t, "install-agent.sh")
	const windowsPath = "ops/install-agent-windows.ps1"
	if !strings.Contains(linuxInstaller, windowsPath) {
		t.Fatalf("Linux 安裝腳本沒有指出 %s", windowsPath)
	}
	info, err := os.Stat(filepath.Join("..", "..", windowsPath))
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("Linux 安裝腳本指出的 %s 不是存在的一般檔", windowsPath)
	}
}

func TestWindowsScheduledTaskHiddenDirectExec(t *testing.T) {
	task := readOpsFile(t, "clawctl-agent.task.xml")
	var parsed struct {
		Settings struct{ Hidden bool }
		Actions  struct {
			Exec struct {
				Command   string
				Arguments string
			}
		}
	}
	if err := xml.Unmarshal([]byte(task), &parsed); err != nil {
		t.Fatal(err)
	}
	if !parsed.Settings.Hidden {
		t.Fatal("scheduled task must be hidden")
	}
	if parsed.Actions.Exec.Command != "@@CLAWCTL_AGENT_BIN@@" || parsed.Actions.Exec.Arguments != "" || strings.Contains(strings.ToLower(task), "cmd.exe") {
		t.Fatal("scheduled task must launch agent directly without a wrapper")
	}
}

func TestWindowsTaskBindsInstallingUserAndDelaysLogon(t *testing.T) {
	task := readOpsFile(t, "clawctl-agent.task.xml")
	if strings.Count(task, "<UserId>@@CLAWCTL_AGENT_USER_SID@@</UserId>") != 2 ||
		!strings.Contains(task, "<Delay>PT30S</Delay>") {
		t.Fatal("logon trigger and principal must bind the installing user with a startup delay")
	}
	installer := readOpsFile(t, "install-agent-windows.ps1")
	if !strings.Contains(installer, "(XmlEscape $identity.User.Value)") {
		t.Fatal("installer must use its current user SID")
	}
	persist := strings.Index(installer, "Set-AgentConfig $ConfigFile $JobsEnabled $Proxy")
	start := strings.Index(installer, "\nStart-ScheduledTask -TaskName $TaskName")
	if persist < 0 || start <= persist {
		t.Fatal("proxy config must be persisted before task startup")
	}
}

func TestWindowsInstallerReplacesLegacyTaskAndPersistsProxy(t *testing.T) {
	installer := readOpsFile(t, "install-agent-windows.ps1")
	last := -1
	for _, step := range []string{
		"if (-not (Test-GuiImage $BinSrc))",
		"& $BinSrc version",
		"$TaskXml = [IO.File]::ReadAllText($TaskTemplate)",
		"$Step = 'snapshot'",
		"Export-ScheduledTask -InputObject $OldTask",
		"$Rollback = $true",
		"$Step = 'agent stop'",
		"\nStop-ManagedAgent\n",
		"$ServiceStartedAt = [DateTime]::UtcNow",
		"Copy-Item -LiteralPath $BinSrc -Destination $StagedBinary",
		"Set-AgentConfig $ConfigFile $JobsEnabled $Proxy",
		"Register-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath -Xml $TaskXml ",
		"\nStart-ScheduledTask -TaskName $TaskName",
		"& $BinFile verify",
		"\n$Rollback = $false\nRemove-OldSnapshots",
		"\nClear-InstallFiles\nWrite-Output",
		"Managed: agent=$AgentVersion service=$TaskPath$TaskName mode=$TaskMode config=$ConfigFile",
	} {
		at := strings.Index(installer, step)
		if at <= last {
			t.Fatalf("installer must stop and remove the old task and its agent before it replaces the binary and registers the template; %q is missing or out of order", step)
		}
		last = at
	}
	if !strings.Contains(installer, `Where-Object { $_.ExecutablePath -eq $BinFile }`) || !strings.Contains(installer, "-Xml $TaskXml -Force -ErrorAction Stop") {
		t.Fatal("installation must stop every agent started from the managed binary and register the rendered template")
	}
	for _, text := range []string{"'--proxy' {", "$Proxy = [string]$args[$i + 1]", "-NotePropertyName proxy_url -NotePropertyValue $Proxy -Force", "$TaskXml.Replace('@@CLAWCTL_AGENT_BIN@@', (XmlEscape $BinFile))"} {
		if !strings.Contains(installer, text) {
			t.Errorf("installer missing %q", text)
		}
	}
	for _, wrapper := range []string{"cmd.exe", "powershell.exe", ".bat", ".cmd"} {
		if strings.Contains(strings.ToLower(readOpsFile(t, "clawctl-agent.task.xml")), wrapper) {
			t.Errorf("task contains wrapper %q", wrapper)
		}
	}
}

// The agent runs without elevation and cannot register the OpenClaw gateway's
// task itself, so the installer registers it disabled for the same user and
// grants that user read, write and run on it, and no more. Task Scheduler
// refuses that user a new action even so, so the action is fixed: cmd runs a
// launcher in the agent's OpenClaw folder, which the agent writes. A
// reinstall keeps the task the agent may have enabled.
func TestWindowsInstallerRegistersTheOpenClawGatewayTaskForTheAgent(t *testing.T) {
	installer := readOpsFile(t, "install-agent-windows.ps1")
	m := regexp.MustCompile(`(?s)\$GatewayTaskTemplate = @'\n(.*?)\n'@`).FindStringSubmatch(installer)
	if m == nil {
		t.Fatal("installer has no $GatewayTaskTemplate here-string")
	}
	template := m[1]
	if !strings.HasPrefix(template, `<?xml version="1.0" encoding="UTF-16"?>`) {
		t.Error("the gateway task string goes to Task Scheduler as UTF-16 and must say so")
	}
	if tokens := regexpSet(regexp.MustCompile(`@@[A-Z0-9_]+@@`), template, 0); len(tokens) != 2 ||
		!tokens["@@CLAWCTL_AGENT_USER_SID@@"] || !tokens["@@CLAWCTL_OPENCLAW_LAUNCHER@@"] {
		t.Errorf("gateway task placeholders = %v, want the user SID and the launcher", tokens)
	}
	var task struct {
		URI      string `xml:"RegistrationInfo>URI"`
		SD       string `xml:"RegistrationInfo>SecurityDescriptor"`
		Triggers struct {
			Boot  []struct{ Enabled bool } `xml:"BootTrigger"`
			Logon []struct {
				Enabled bool
				UserID  string `xml:"UserId"`
			} `xml:"LogonTrigger"`
			Time []struct{} `xml:"TimeTrigger"`
		}
		Principal struct {
			UserID    string `xml:"UserId"`
			LogonType string
			RunLevel  string
		} `xml:"Principals>Principal"`
		Settings struct {
			Enabled                 bool
			MultipleInstancesPolicy string
			ExecutionTimeLimit      string
		}
		Exec []struct {
			Command   string
			Arguments string
		} `xml:"Actions>Exec"`
	}
	decoder := xml.NewDecoder(strings.NewReader(template))
	decoder.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	if err := decoder.Decode(&task); err != nil {
		t.Fatal(err)
	}
	const user = "@@CLAWCTL_AGENT_USER_SID@@"
	name := regexp.MustCompile(`(?m)^\$GatewayTaskName = '([^']+)'`).FindStringSubmatch(installer)
	if name == nil || task.URI != `\clawctl\`+name[1] {
		t.Errorf("task URI %q does not match $GatewayTaskName %v under $TaskPath", task.URI, name)
	}
	if task.Principal.UserID != user || task.Principal.LogonType != "S4U" || task.Principal.RunLevel != "LeastPrivilege" {
		t.Errorf("principal = %+v, want the installing user with S4U and least privilege, as the agent runs", task.Principal)
	}
	if task.Settings.Enabled || task.Settings.MultipleInstancesPolicy != "IgnoreNew" || task.Settings.ExecutionTimeLimit != "PT0S" {
		t.Errorf("settings = %+v, want disabled, one instance, no time limit", task.Settings)
	}
	if len(task.Triggers.Boot) != 1 || !task.Triggers.Boot[0].Enabled || len(task.Triggers.Logon) != 1 ||
		!task.Triggers.Logon[0].Enabled || task.Triggers.Logon[0].UserID != user || len(task.Triggers.Time) != 0 {
		t.Errorf("triggers = %+v, want boot and the user's logon", task.Triggers)
	}
	if task.SD != "D:(A;;FA;;;SY)(A;;FA;;;BA)(A;;FRFWFX;;;"+user+")" {
		t.Errorf("security descriptor = %q, want full control for SYSTEM and Administrators and read, write and run for the user", task.SD)
	}
	// cmd /s strips the outer quotes and keeps the inner pair, so a path
	// with spaces stays one argument.
	if len(task.Exec) != 1 || task.Exec[0].Command != `%SystemRoot%\System32\cmd.exe` ||
		task.Exec[0].Arguments != `/d /s /c ""@@CLAWCTL_OPENCLAW_LAUNCHER@@""` {
		t.Errorf("actions = %+v, want cmd running the launcher", task.Exec)
	}
	// The launcher sits in the folder the agent keeps OpenClaw in, under the
	// agent's home (openClawRoot), and nowhere cmd would misread.
	launcher := regexp.MustCompile(`(?m)^\$GatewayLauncher = Join-Path \$env:USERPROFILE '([^']+)'$`).FindStringSubmatch(installer)
	if launcher == nil || launcher[1] != `.local\share\clawctl\openclaw\gateway.cmd` {
		t.Errorf("installer launcher = %v, want gateway.cmd in the agent's OpenClaw folder", launcher)
	}
	for _, want := range []string{
		`if ($GatewayLauncher.Contains('"') -or $GatewayLauncher.Contains('%')) {`,
		`$GatewayTaskXml.Replace('@@CLAWCTL_OPENCLAW_LAUNCHER@@', (XmlEscape $GatewayLauncher))`,
	} {
		if !strings.Contains(installer, want) {
			t.Errorf("installer lacks %q", want)
		}
	}

	guard := strings.LastIndex(installer, "if ($null -eq (Get-ScheduledTask -TaskName $GatewayTaskName -TaskPath $TaskPath -ErrorAction SilentlyContinue)) {")
	register := strings.Index(installer, "Register-ScheduledTask -TaskName $GatewayTaskName -TaskPath $TaskPath -Xml $GatewayTaskXml -ErrorAction Stop")
	agent := strings.Index(installer, "Register-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath -Xml $TaskXml ")
	if guard < 0 || register <= guard || agent < 0 || guard <= agent {
		t.Error("installer must register the gateway task, after the agent's, only when it is absent")
	}
	if strings.Contains(installer, "-Xml $GatewayTaskXml -Force") {
		t.Error("gateway task registration must not replace a task the agent may have changed")
	}
}

func TestWindowsInstallerPreflight(t *testing.T) {
	preflight, _, ok := strings.Cut(readOpsFile(t, "install-agent-windows.ps1"), "$Step = 'snapshot'")
	if !ok {
		t.Error("missing snapshot boundary")
	}
	for _, want := range []string{
		"$TaskMode = 'background'", "'--task-mode' {", "$ReadinessSeconds = 120", "'--readiness-timeout' {",
		"if (-not (Test-GuiImage $BinSrc))", "$reader.ReadUInt16() -eq 2",
		"Signed-in mode needs $($identity.Name) signed in on this device. Sign in and run this installer again.",
		"LogonType = 'InteractiveToken'", "RemoveChild($triggers.BootTrigger)",
		"if ($TaskXml.Contains('@@'))", "Token file must be a regular file",
		"Assert-PrivateFile $TokenFile", "Assert-PrivateFile $ConfigFile", "if ($HadConfig)", "$VerifyTimeout = \"$($ReadinessSeconds)s\"",
	} {
		if !strings.Contains(preflight, want) {
			t.Errorf("missing preflight %q", want)
		}
	}
}

func TestWindowsInstallerStopsDescendants(t *testing.T) {
	script := readOpsFile(t, "install-agent-windows.ps1")
	for _, want := range []string{
		"Get-CimInstance Win32_Process", "$_.ParentProcessId -eq $Parent.ProcessId",
		"$_.CreationDate -ge $Parent.CreationDate", "Stop-Descendants $child", "Stop-Descendants $agentProcess",
		"Stop-ScheduledTask -InputObject $task", "Unregister-ScheduledTask -InputObject $task -Confirm:$false",
		"Stop-Instance $agentProcess", "Stop-Process -InputObject $live -Force",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("missing process tree control %q", want)
		}
	}
}

func TestWindowsInstallerRollback(t *testing.T) {
	script := readOpsFile(t, "install-agent-windows.ps1")
	for _, want := range []string{
		"if ($Rollback) {", "Restore-Agent", "Set-PrivateFile $SavedConfig",
		"Register-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath -Xml $SavedTask",
		"if ($WasRunning)", "if (-not $WasEnabled)", "Previous agent restored: $PreviousVersion.",
		"Restore failed: $RestoreStep.", "This device is enrolled.",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("missing rollback %q", want)
		}
	}
}

func TestWindowsJobAssignmentFailureIsRecordedOnce(t *testing.T) {
	_, records := captureFailures(t)
	startContainment(func() error { return errors.New("access denied") })
	got := records()
	if len(got) != 1 || got[0].Code != "agent.job_object.failed" || got[0].Level != "error" || got[0].Count != 1 || !got[0].Valid() {
		t.Fatalf("expected one job assignment error, got %d records", len(got))
	}
}

func TestWindowsRecoveryContracts(t *testing.T) {
	s := readOpsFile(t, "install-agent-windows.ps1")
	lock := strings.Index(s, "\nEnter-InstallLock $identity.User.Value\n")
	for _, read := range []string{"foreach ($dir in @((Split-Path", "foreach ($file in @($BinFile, $ConfigFile))", "$OldTask = Get-ScheduledTask", "$config = Get-Enrollment"} {
		if lock < 0 || strings.Index(s, read) <= lock {
			t.Errorf("installation lock must precede %s", read)
		}
	}
	// Cleanup releases the lock, so the sweep of earlier backups comes first.
	if !strings.Contains(s, "$Rollback = $false\nRemove-OldSnapshots ([IO.Path]::GetTempPath())\nClear-InstallFiles\nWrite-Output \"Managed:") {
		t.Error("missing backup cleanup under the lock after readiness")
	}
	if !strings.Contains(s, "  # Release last: the cleanup above runs under the lock.\n  Exit-InstallLock\n}\n") ||
		!strings.Contains(s, "function Enter-InstallLock([string]$Sid) {") || strings.Contains(s, "$InstallLock") {
		t.Error("the installation lock must be released by cleanup and held by the session, not by a script variable")
	}
	for _, check := range []string{"Restore-AgentConfig", "Previous agent files: $Snapshot", "Previous agent kept:", "Another installer is running on this device.", "$WasRunning = @(Get-ManagedAgent).Count -gt 0", "The agent is not running.", "This device is enrolled with $address"} {
		if !strings.Contains(s, check) {
			t.Errorf("missing %s", check)
		}
	}
	for _, banned := range []string{"Agent installed:", "Scheduled task registration failed:"} {
		if strings.Contains(s, banned) {
			t.Errorf("unexpected %s", banned)
		}
	}
	if !strings.Contains(readOpsFile(t, "windows-console-windows.ps1"), "No console window is open on this desktop.") {
		t.Error("missing safe desktop inventory")
	}
	for _, name := range []string{"OPERATOR-GUIDE.md", "WINDOWS-AGENT-VALIDATION.md", "WINDOWS-AGENT-VALIDATION.zh-TW.md"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "docs", name))
		if err != nil || !(strings.Contains(string(b), "opens its own window") || strings.Contains(string(b), "自行開啟視窗")) {
			t.Errorf("%s missing signed-in desktop impact", name)
		}
	}
}
