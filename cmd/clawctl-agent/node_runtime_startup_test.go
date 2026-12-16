package main

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

func nodeRuntimeRemovalSpecFor(goos string) string {
	return strings.Replace(nodeRuntimeRemovalSpec, `"target_os":"linux"`, `"target_os":"`+goos+`"`, 1)
}

func utf16Bytes(s string, order binary.ByteOrder) []byte {
	units := utf16.Encode([]rune(s))
	out := make([]byte, 2*len(units))
	for i, u := range units {
		order.PutUint16(out[2*i:], u)
	}
	return out
}

func TestManagedNodeMentioned(t *testing.T) {
	for name, tc := range map[string]struct {
		body []byte
		want bool
	}{
		"XML property list": {
			body: []byte("<array><string>/Users/ann/.local/share/clawctl/node-runtime/current/bin/node</string>" +
				"<string>/Users/ann/bot/index.js</string></array>"),
			want: true,
		},
		// A binary property list stores a string with a character outside
		// ASCII in UTF-16, big end first.
		"binary property list with a non-ASCII home": {
			body: append([]byte("bplist00\x6f\x00\x40"),
				utf16Bytes("/Users/張三/.local/share/clawctl/node-runtime/current/bin/node", binary.BigEndian)...),
			want: true,
		},
		// A shortcut keeps its relative path and arguments in UTF-16, little
		// end first, at whatever offset the parts before it leave.
		"shortcut with a relative path at an odd offset": {
			body: append([]byte("L\x00\x00\x00\x01"),
				utf16Bytes(`..\..\..\..\..\..\..\.local\share\clawctl\node-runtime\current\node.exe`, binary.LittleEndian)...),
			want: true,
		},
		"Run value with the profile variable in capitals": {
			body: []byte(`"%USERPROFILE%\.LOCAL\Share\ClawCtl\Node-Runtime\current\node.exe" C:\bot\index.js`),
			want: true,
		},
		"another package's folder": {
			body: []byte(`C:\Users\ann\.local\share\clawctl\grok\current\grok.exe`),
		},
		"a folder whose name only starts the same": {
			body: []byte(`/Users/ann/.local/share/clawctl/node-runtime-old/bin/node`),
		},
		"a Node of the user's own": {
			body: []byte(`/opt/homebrew/bin/node /Users/ann/bot/index.js`),
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := managedNodeMentioned(tc.body); got != tc.want {
				t.Fatalf("managedNodeMentioned = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNodeRuntimeRemovalOnMacOSKeepsTheRuntimeForALaunchAgent(t *testing.T) {
	home, root := nodeRuntimeInstalled(t)
	agents := filepath.Join(home, "Library", "LaunchAgents")
	shared := filepath.Join(t.TempDir(), "LaunchDaemons")
	dirs := []startupDir{{path: agents, suffix: ".plist"}, {path: shared, shared: true, suffix: ".plist"}}
	// The Agent's own job, a job on another Node and a file that is not a
	// property list do not hold the removal back.
	writeUnitFile(t, filepath.Join(agents, "com.clawctl.agent.plist"),
		"<plist><dict><key>ProgramArguments</key><array><string>"+home+"/.local/bin/clawctl-agent</string></array></dict></plist>")
	writeUnitFile(t, filepath.Join(agents, "com.ann.web.plist"),
		"<plist><array><string>/opt/homebrew/bin/node</string></array></plist>")
	writeUnitFile(t, filepath.Join(agents, "notes.txt"), root+"/current/bin/node")
	bot := filepath.Join(shared, "com.ann.bot.plist")
	writeUnitFile(t, bot, "<plist><array><string>"+root+"/current/bin/node</string></array></plist>")

	exec := packageRemovalExecutor{home: home, targetOS: "darwin", startupDirs: dirs}
	got, err := exec.Run(context.Background(), removalJob(nodeRuntimeRemovalSpecFor("darwin"), "node-runtime", "node-runtime"))
	var reject *rejectError
	if !errors.As(err, &reject) || reject.Code != deploy.PreconditionFailed || got != nil {
		t.Fatalf("Run = %+v, %v; want a precondition refusal", got, err)
	}
	want := "com.ann.bot still starts from AI-Intune's Node runtime (" + bot + "), so Node runtime was not removed. " +
		"Move it to another Node, or remove it, first."
	if reject.Detail != want {
		t.Fatalf("detail = %q, want %q", reject.Detail, want)
	}
	if _, err := os.Stat(filepath.Join(root, "current", "bin", "node")); err != nil {
		t.Fatalf("Node runtime was touched: %v", err)
	}

	// With the job gone the runtime is removed, and the other files stay.
	if err := os.Remove(bot); err != nil {
		t.Fatal(err)
	}
	got, err = exec.Run(context.Background(), removalJob(nodeRuntimeRemovalSpecFor("darwin"), "node-runtime", "node-runtime"))
	if err != nil || len(got) != 1 || !got[0].Passed || got[0].Command != model.PackageRemovalVerificationCommand(root) {
		t.Fatalf("Run = %+v, %v; want the runtime removed", got, err)
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Node runtime folder still exists: %v", err)
	}
	for _, kept := range []string{"com.clawctl.agent.plist", "com.ann.web.plist", "notes.txt"} {
		if _, err := os.Stat(filepath.Join(agents, kept)); err != nil {
			t.Fatalf("%s was touched: %v", kept, err)
		}
	}
}

func TestNodeRuntimeRemovalOnWindowsKeepsTheRuntimeForAStartupEntry(t *testing.T) {
	for name, tc := range map[string]struct {
		file    string
		body    func(root string) []byte
		entries []startupEntry
		want    string
	}{
		"shortcut in the Startup folder": {
			file: "Bot.lnk",
			body: func(string) []byte {
				return append([]byte("L\x00\x00\x00"), utf16Bytes(`..\..\..\..\..\..\..\.local\share\clawctl\node-runtime\current\node.exe`,
					binary.LittleEndian)...)
			},
			want: "Bot.lnk still starts from AI-Intune's Node runtime ({file})",
		},
		"Run value": {
			entries: []startupEntry{
				{name: "OneDrive", where: `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, command: `"C:\Program Files\OneDrive.exe" /background`},
				{name: "Bot", where: `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`,
					command: `"%USERPROFILE%\.local\share\clawctl\node-runtime\current\node.exe" C:\bot\index.js`},
			},
			want: `Bot still starts from AI-Intune's Node runtime (HKCU\Software\Microsoft\Windows\CurrentVersion\Run)`,
		},
		"scheduled task": {
			entries: parseScheduledTaskList("\\clawctl\\clawctl-agent\tC:\\Users\\ann\\.local\\bin\\clawctl-agent.exe  \r\n" +
				"\\Nightly bot\tC:\\Users\\ann\\.local\\share\\clawctl\\node-runtime\\current\\node.exe C:\\bot\\run.js C:\\bot\r\n" +
				scheduledTaskListMarker + "\r\n"),
			want: `\Nightly bot still starts from AI-Intune's Node runtime (Task Scheduler)`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			home, root := nodeRuntimeInstalled(t)
			startup := filepath.Join(home, "AppData", "Roaming", "Microsoft", "Windows", "Start Menu", "Programs", "Startup")
			writeUnitFile(t, filepath.Join(startup, "desktop.ini"), "[.ShellClassInfo]\n")
			file := ""
			if tc.file != "" {
				file = filepath.Join(startup, tc.file)
				if err := os.WriteFile(file, tc.body(root), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			listed := 0
			exec := packageRemovalExecutor{home: home, targetOS: "windows",
				startupDirs: []startupDir{{path: startup}},
				windowsStartup: func(context.Context) ([]startupEntry, error) {
					listed++
					return tc.entries, nil
				}}
			got, err := exec.Run(context.Background(), removalJob(nodeRuntimeRemovalSpecFor("windows"), "node-runtime", "node-runtime"))
			var reject *rejectError
			if !errors.As(err, &reject) || reject.Code != deploy.PreconditionFailed || got != nil {
				t.Fatalf("Run = %+v, %v; want a precondition refusal", got, err)
			}
			want := strings.ReplaceAll(tc.want, "{file}", file) + ", so Node runtime was not removed."
			if !strings.HasPrefix(reject.Detail, want) {
				t.Fatalf("detail = %q, want it to start %q", reject.Detail, want)
			}
			if _, err := os.Stat(filepath.Join(root, "current", "bin", "node")); err != nil {
				t.Fatalf("Node runtime was touched: %v", err)
			}
			if tc.file != "" && listed != 0 {
				t.Fatalf("the registry and tasks were read %d times after the Startup folder refused", listed)
			}
		})
	}
}

func TestNodeRuntimeRemovalOnWindowsRefusesWhenTasksCannotBeListed(t *testing.T) {
	home, root := nodeRuntimeInstalled(t)
	for name, run := range map[string]execRunFunc{
		"PowerShell fails": func(context.Context, string, ...string) (string, string, error) {
			return "", "Get-ScheduledTask : The term 'Get-ScheduledTask' is not recognized", errors.New("exit status 1")
		},
		"the list stops early": func(context.Context, string, ...string) (string, string, error) {
			return "\\a\tb.exe\r\n", "", nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			exec := packageRemovalExecutor{home: home, targetOS: "windows", startupDirs: []startupDir{},
				windowsStartup: func(ctx context.Context) ([]startupEntry, error) { return scheduledTaskEntries(ctx, run) }}
			got, err := exec.Run(context.Background(), removalJob(nodeRuntimeRemovalSpecFor("windows"), "node-runtime", "node-runtime"))
			var reject *rejectError
			if !errors.As(err, &reject) || reject.Code != deploy.PreconditionFailed || got != nil ||
				!strings.HasPrefix(reject.Detail, "could not list scheduled tasks to check for programs on AI-Intune's Node runtime") {
				t.Fatalf("Run = %+v, %v; want a refusal that names the task list", got, err)
			}
			if _, err := os.Stat(filepath.Join(root, "current", "bin", "node")); err != nil {
				t.Fatalf("Node runtime was touched: %v", err)
			}
		})
	}
}

func TestScheduledTaskEntriesRunsPowerShellWithoutAProfile(t *testing.T) {
	t.Setenv("SystemRoot", `C:\Windows`)
	var gotName string
	var gotArgs []string
	run := func(_ context.Context, name string, args ...string) (string, string, error) {
		gotName, gotArgs = name, args
		return "\\Bot\tnode.exe run.js\n" + "second line of the same task\n" + scheduledTaskListMarker + "\n", "", nil
	}
	entries, err := scheduledTaskEntries(context.Background(), run)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(gotName, "powershell.exe") || len(gotArgs) != 4 || gotArgs[0] != "-NoProfile" ||
		gotArgs[1] != "-NonInteractive" || gotArgs[2] != "-Command" || !strings.Contains(gotArgs[3], "Get-ScheduledTask") {
		t.Fatalf("ran %q %q", gotName, gotArgs)
	}
	if len(entries) != 2 || entries[0].name != `\Bot` || entries[1].name != `\Bot` ||
		entries[1].command != "second line of the same task" || entries[0].where != "Task Scheduler" {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestNodeRuntimeRemovalOnWindowsDeletesTheRuntimeWhenNothingStartsFromIt(t *testing.T) {
	home, root := nodeRuntimeInstalled(t)
	exec := packageRemovalExecutor{home: home, targetOS: "windows", startupDirs: []startupDir{{path: filepath.Join(home, "missing")}},
		windowsStartup: func(context.Context) ([]startupEntry, error) {
			return []startupEntry{{name: "Agent", where: "Task Scheduler", command: `C:\Users\ann\.local\bin\clawctl-agent.exe`}}, nil
		}}
	got, err := exec.Run(context.Background(), removalJob(nodeRuntimeRemovalSpecFor("windows"), "node-runtime", "node-runtime"))
	if err != nil || len(got) != 1 || !got[0].Passed {
		t.Fatalf("Run = %+v, %v; want the runtime removed", got, err)
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Node runtime folder still exists: %v", err)
	}
}

func TestStartupFileOnManagedNodePassesOverASharedFileItCannotRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	dir := t.TempDir()
	locked := filepath.Join(dir, "com.vendor.helper.plist")
	writeUnitFile(t, locked, "<plist/>")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	if file, err := startupFileOnManagedNode([]startupDir{{path: dir, shared: true, suffix: ".plist"}}); err != nil || file != "" {
		t.Fatalf("shared folder: %q, %v; want it passed over", file, err)
	}
	if _, err := startupFileOnManagedNode([]startupDir{{path: dir, suffix: ".plist"}}); err == nil {
		t.Fatal("the user's own folder: want an error for a file that cannot be read")
	}
}

func TestDefaultStartupDirs(t *testing.T) {
	t.Setenv("APPDATA", "")
	t.Setenv("ProgramData", `C:\ProgramData`)
	home := filepath.Join("home", "ann")
	mac := defaultStartupDirs(home, "darwin")
	if len(mac) != 3 || mac[0].path != filepath.Join(home, "Library", "LaunchAgents") || mac[0].shared ||
		mac[1].path != "/Library/LaunchAgents" || mac[2].path != "/Library/LaunchDaemons" || !mac[2].shared {
		t.Fatalf("macOS folders = %+v", mac)
	}
	win := defaultStartupDirs(home, "windows")
	if len(win) != 2 || win[0].path != filepath.Join(home, "AppData", "Roaming", "Microsoft", "Windows", "Start Menu", "Programs", "Startup") ||
		win[0].shared || !win[1].shared || win[0].suffix != "" {
		t.Fatalf("Windows folders = %+v", win)
	}
}
