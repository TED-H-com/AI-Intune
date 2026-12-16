package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/managedinstall"
)

// On macOS and Windows nothing AI-Intune installs runs on its Node runtime:
// the AI CLIs are standalone programs and OpenClaw is Linux only. What can
// still need it is something the user set up by hand, such as a launchd job
// or a scheduled task that starts AI-Intune's node. Deleting the runtime
// under it would make it fail at its next start, so before it deletes
// anything the Agent reads where such programs are started from and refuses
// while one of them names the runtime's folder.
//
// The check matches the folder's path below the home directory
// (/.local/share/clawctl/node-runtime/), in either slash, any letter case,
// and in UTF-8 or UTF-16, so a full path, ~, %USERPROFILE%, a path relative
// to a shortcut and a binary plist are all found. A program that reaches the
// runtime only through a link of its own, or by its PATH, is not found.

// startupDir is one folder of files that start programs: launchd property
// lists on macOS, the Startup folder on Windows.
type startupDir struct {
	path string
	// shared is a folder for every user of the device. A file there that
	// this user cannot read is passed over rather than refusing every
	// removal; one in the user's own folder is a reason to refuse.
	shared bool
	// suffix, when set, is the only kind of file in the folder that counts.
	suffix string
}

// startupEntry is one program that Windows starts at sign-in or on a
// schedule, as the registry or Task Scheduler lists it.
type startupEntry struct {
	// name is what the user knows it by: the registry value's name or the
	// task's path and name.
	name string
	// where says where it is set up, such as the registry key.
	where string
	// command is the text that starts it.
	command string
}

// startupFileReadLimit bounds how much of one startup file the check reads.
// Property lists, shortcuts and scripts there are a few kilobytes; a larger
// file is passed over.
const startupFileReadLimit = maxUnitFileBytes

// scheduledTaskListTimeout bounds the PowerShell call that lists scheduled
// tasks.
const scheduledTaskListTimeout = 2 * time.Minute

// defaultStartupDirs are the folders the check reads on targetOS.
func defaultStartupDirs(home, targetOS string) []startupDir {
	switch targetOS {
	case "darwin":
		return []startupDir{
			{path: filepath.Join(home, "Library", "LaunchAgents"), suffix: ".plist"},
			{path: "/Library/LaunchAgents", shared: true, suffix: ".plist"},
			{path: "/Library/LaunchDaemons", shared: true, suffix: ".plist"},
		}
	case "windows":
		appData := os.Getenv("APPDATA")
		if appData == "" {
			appData = filepath.Join(home, "AppData", "Roaming")
		}
		dirs := []startupDir{{path: filepath.Join(appData, "Microsoft", "Windows", "Start Menu", "Programs", "Startup")}}
		if programData := os.Getenv("ProgramData"); programData != "" {
			dirs = append(dirs, startupDir{
				path:   filepath.Join(programData, "Microsoft", "Windows", "Start Menu", "Programs", "StartUp"),
				shared: true,
			})
		}
		return dirs
	}
	return nil
}

// managedNodeMentioned reports whether body names a path inside AI-Intune's
// Node runtime folder. Letters are compared without case and / and \ count
// as the same, so the match holds for any spelling Windows accepts; the
// UTF-16 forms cover shortcuts and binary property lists.
func managedNodeMentioned(body []byte) bool {
	needle := foldStartupPath([]byte(managedinstall.RootSuffix(agentadapter.ExecutorKindNodeRuntime) + "/"))
	folded := foldStartupPath(body)
	if bytes.Contains(folded, needle) {
		return true
	}
	little := make([]byte, 0, 2*len(needle))
	big := make([]byte, 0, 2*len(needle))
	for _, c := range needle {
		little = append(little, c, 0)
		big = append(big, 0, c)
	}
	return bytes.Contains(folded, little) || bytes.Contains(folded, big)
}

// foldStartupPath copies b with ASCII letters in lower case and every / as \.
// Bytes of other characters stay as they are, apart from the same change to
// any byte in the ASCII letter or slash range. That can only make two
// different texts compare equal, which errs toward refusing.
func foldStartupPath(b []byte) []byte {
	out := make([]byte, len(b))
	for i, c := range b {
		switch {
		case c >= 'A' && c <= 'Z':
			c += 'a' - 'A'
		case c == '/':
			c = '\\'
		}
		out[i] = c
	}
	return out
}

// startupFileOnManagedNode returns the first file directly in dirs that
// names AI-Intune's Node runtime, or "" when none does. A folder that does
// not exist is passed over.
func startupFileOnManagedNode(dirs []startupDir) (string, error) {
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir.path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			if dir.shared && errors.Is(err, fs.ErrPermission) {
				continue
			}
			return "", fmt.Errorf("could not read %s to check for programs on AI-Intune's Node runtime: %w", dir.path, err)
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if dir.suffix == "" || strings.HasSuffix(strings.ToLower(entry.Name()), dir.suffix) {
				names = append(names, entry.Name())
			}
		}
		sort.Strings(names)
		for _, name := range names {
			file := filepath.Join(dir.path, name)
			// Stat follows a link, as launchd and Explorer do.
			info, err := os.Stat(file)
			if err != nil || !info.Mode().IsRegular() || info.Size() > startupFileReadLimit {
				continue
			}
			body, err := os.ReadFile(file)
			if err != nil {
				if dir.shared && errors.Is(err, fs.ErrPermission) {
					continue
				}
				return "", fmt.Errorf("could not read %s to check for programs on AI-Intune's Node runtime: %w", file, err)
			}
			if managedNodeMentioned(body) {
				return file, nil
			}
		}
	}
	return "", nil
}

// startupEntryOnManagedNode returns the first entry whose command names
// AI-Intune's Node runtime.
func startupEntryOnManagedNode(entries []startupEntry) (startupEntry, bool) {
	for _, entry := range entries {
		if managedNodeMentioned([]byte(entry.command)) {
			return entry, true
		}
	}
	return startupEntry{}, false
}

// scheduledTaskListMarker is the last line the task listing prints. Without
// it the listing did not finish, and the tasks are not known.
const scheduledTaskListMarker = "clawctl-scheduled-tasks-end"

// scheduledTaskListScript prints one line per program a scheduled task
// starts: the task's path and name, a tab, then the program, its arguments
// and its working folder. Tasks this user cannot see are passed over by
// Get-ScheduledTask; any other error stops the script before the marker.
const scheduledTaskListScript = "$ErrorActionPreference = 'Stop'; " +
	"Get-ScheduledTask -ErrorAction SilentlyContinue | ForEach-Object { $t = $_; " +
	"foreach ($a in @($t.Actions)) { " +
	"\"{0}{1}`t{2}\" -f $t.TaskPath, $t.TaskName, " +
	"((@($a.Execute, $a.Arguments, $a.WorkingDirectory) -join ' ') -replace '[\\r\\n]+', ' ') } }; " +
	"'" + scheduledTaskListMarker + "'"

// scheduledTaskEntries lists the programs scheduled tasks start, through
// Windows PowerShell.
func scheduledTaskEntries(ctx context.Context, run execRunFunc) ([]startupEntry, error) {
	if run == nil {
		run = runExecutorCommand
	}
	ctx, cancel := context.WithTimeout(ctx, scheduledTaskListTimeout)
	defer cancel()
	powershell := "powershell.exe"
	if root := os.Getenv("SystemRoot"); root != "" {
		powershell = filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	}
	stdout, stderr, err := run(ctx, powershell, "-NoProfile", "-NonInteractive", "-Command", scheduledTaskListScript)
	if err == nil && !strings.Contains(stdout, scheduledTaskListMarker) {
		err = errors.New("the task list did not finish")
	}
	if err != nil {
		detail := strings.TrimSpace(stderr)
		if len(detail) > 300 {
			detail = detail[:300] + "..."
		}
		if detail != "" {
			err = fmt.Errorf("%w: %s", err, detail)
		}
		return nil, fmt.Errorf("could not list scheduled tasks to check for programs on AI-Intune's Node runtime: %w", err)
	}
	return parseScheduledTaskList(stdout), nil
}

// parseScheduledTaskList reads scheduledTaskListScript's output.
func parseScheduledTaskList(stdout string) []startupEntry {
	var entries []startupEntry
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || line == scheduledTaskListMarker {
			continue
		}
		name, command, ok := strings.Cut(line, "\t")
		if !ok {
			// A line without a tab is not one the script prints; it still
			// counts, under the task before it.
			command = line
			name = ""
			if len(entries) > 0 {
				name = entries[len(entries)-1].name
			}
		}
		entries = append(entries, startupEntry{name: name, where: "Task Scheduler", command: command})
	}
	return entries
}

// realWindowsStartupEntries lists what the registry's Run and RunOnce keys
// and Task Scheduler start.
func realWindowsStartupEntries(run execRunFunc) func(context.Context) ([]startupEntry, error) {
	return func(ctx context.Context) ([]startupEntry, error) {
		entries, err := registryRunEntries()
		if err != nil {
			return nil, err
		}
		tasks, err := scheduledTaskEntries(ctx, run)
		if err != nil {
			return nil, err
		}
		return append(entries, tasks...), nil
	}
}

// nodeRuntimeStartupDetail is the refusal when a program set up outside
// AI-Intune on macOS or Windows still starts from AI-Intune's Node runtime.
// Nothing has been changed.
func nodeRuntimeStartupDetail(name, where string) string {
	return fmt.Sprintf("%s still starts from AI-Intune's Node runtime (%s), so Node runtime was not removed. "+
		"Move it to another Node, or remove it, first.", name, where)
}

// nodeRuntimeInUse returns the refusal when something on the device still
// starts from AI-Intune's Node runtime, or "" when nothing does. An error is
// a check that could not be made, which also refuses the removal.
func (e packageRemovalExecutor) nodeRuntimeInUse(ctx context.Context, targetOS string) (string, error) {
	switch targetOS {
	case "linux":
		systemctl := e.systemctl
		if systemctl == nil {
			systemctl = realSystemctl
		}
		file, err := userServiceOnManagedNode(ctx, e.home, systemctl)
		if err != nil || file == "" {
			return "", err
		}
		return nodeRuntimeInUseDetail(file), nil
	case "darwin", "windows":
		dirs := e.startupDirs
		if dirs == nil {
			dirs = defaultStartupDirs(e.home, targetOS)
		}
		file, err := startupFileOnManagedNode(dirs)
		if err != nil {
			return "", err
		}
		if file != "" {
			name := filepath.Base(file)
			if targetOS == "darwin" {
				name = strings.TrimSuffix(name, filepath.Ext(name))
			}
			return nodeRuntimeStartupDetail(name, file), nil
		}
		if targetOS != "windows" {
			return "", nil
		}
		list := e.windowsStartup
		if list == nil {
			list = realWindowsStartupEntries(e.run)
		}
		entries, err := list(ctx)
		if err != nil {
			return "", err
		}
		if entry, ok := startupEntryOnManagedNode(entries); ok {
			return nodeRuntimeStartupDetail(entry.name, entry.where), nil
		}
		return "", nil
	}
	return "", fmt.Errorf("AI-Intune cannot check what runs on its Node runtime on %s", targetOS)
}
