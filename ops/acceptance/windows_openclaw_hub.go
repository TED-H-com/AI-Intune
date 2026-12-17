package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/managedinstall"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/probe"
	"github.com/TED-H-com/AI-Intune/internal/processenv"
)

// The Hub builds only for Linux and macOS, so on Windows it runs in WSL:
// wsl.exe [-d <distribution>] --exec <hub> ... --db <path>. The run writes
// its artifacts on Windows and copies them into the Hub's store with the
// same wsl.exe and distribution.

// wslHub splits a Hub command run through wsl.exe into the launcher that
// runs a Linux command in the same distribution (wsl.exe ... --exec) and the
// Linux path of the Hub's database.
func wslHub(argv []string) (launcher []string, db string, err error) {
	usage := errors.New("--openclaw-task needs the Hub command to be wsl.exe [-d <distribution>] --exec <hub> ... --db <absolute Linux path>, so the run can copy artifacts beside the database")
	if len(argv) == 0 {
		return nil, "", usage
	}
	base := strings.ToLower(argv[0][strings.LastIndexAny(argv[0], `\/`)+1:])
	if base != "wsl.exe" && base != "wsl" {
		return nil, "", usage
	}
	execAt := -1
	for i, arg := range argv[1:] {
		if arg == "--exec" || arg == "-e" {
			execAt = i + 1
			break
		}
	}
	if execAt < 0 || execAt+1 >= len(argv) {
		return nil, "", usage
	}
	hubArgs := argv[execAt+2:]
	for i, arg := range hubArgs {
		value, ok := "", false
		for _, name := range []string{"--db", "-db"} {
			if arg == name && i+1 < len(hubArgs) {
				value, ok = hubArgs[i+1], true
			} else if v, cut := strings.CutPrefix(arg, name+"="); cut {
				value, ok = v, true
			}
		}
		if ok {
			if !path.IsAbs(value) {
				return nil, "", usage
			}
			return append([]string(nil), argv[:execAt+1]...), path.Clean(value), nil
		}
	}
	return nil, "", usage
}

// openClawTaskRunsHere says whether --openclaw-task can run with these
// options: on Windows, after --windows-installer, with a Hub in WSL.
func openClawTaskRunsHere(opts options) error {
	if runtime.GOOS != "windows" || !opts.windowsInstaller || opts.openClaw {
		return errors.New("--openclaw-task installs OpenClaw in the gateway task the Windows installer registers; run it on Windows with --windows-installer")
	}
	_, _, err := wslHub(opts.hub)
	return err
}

// wslArtifacts stages artifacts in stage on Windows and copies them into
// the Hub's artifact store in WSL, owner-only, beside its database.
func wslArtifacts(launcher []string, stage, store string) hubArtifacts {
	wsl := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), agentCmdLimit)
		defer cancel()
		argv := append(append([]string(nil), launcher...), args...)
		out, err := processenv.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("%s: %v: %s", strings.Join(args, " "), err, firstLine(strings.TrimSpace(string(out))))
		}
		return strings.TrimSpace(string(out)), nil
	}
	return hubArtifacts{dir: stage, sync: func() error {
		entries, err := os.ReadDir(stage)
		if err != nil {
			return err
		}
		from, err := wsl("wslpath", "-u", stage)
		if err != nil {
			return err
		}
		if !path.IsAbs(from) {
			return fmt.Errorf("wslpath read %s as %q", stage, from)
		}
		files := []string{}
		for _, entry := range entries {
			name := entry.Name()
			if entry.Type().IsRegular() && (strings.HasSuffix(name, ".tgz") || strings.HasSuffix(name, ".json")) {
				files = append(files, path.Join(from, name))
			}
		}
		if len(files) == 0 {
			return fmt.Errorf("%s holds no artifacts", stage)
		}
		if _, err := wsl("install", "-d", "-m", "700", store); err != nil {
			return err
		}
		if _, err := wsl(append(append([]string{"install", "-m", "600"}, files...), store+"/")...); err != nil {
			return err
		}
		step("artifact", fmt.Sprintf("copied %d files into the Hub's store at %s", len(files), store))
		return nil
	}}
}

// claimOpenClawTask refuses a machine where something already listens on
// the gateway's port, so the run never reads an OpenClaw it did not install.
// It returns the cleanup that ends the node.exe the gateway task started
// from AI-Intune's OpenClaw folder, for after the run has unregistered the
// task: Stop-ScheduledTask ends cmd.exe, not the node.exe it started.
func claimOpenClawTask(work string) (func(), error) {
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", openClawGatewayPort))
	if err != nil {
		return nil, fmt.Errorf("port %d is taken (%v); run --openclaw-task where no OpenClaw gateway runs", openClawGatewayPort, err)
	}
	_ = l.Close()
	root := filepath.Dir(probe.OpenClawWindowsLauncherPath(os.Getenv("USERPROFILE")))
	return func() {
		_, _ = powershell(work, "openclaw-cleanup", `$root = `+psQuote(root+`\`)+`
Get-CimInstance Win32_Process -Filter "Name = 'node.exe'" |
  Where-Object { $_.CommandLine -and $_.CommandLine.IndexOf($root, [StringComparison]::OrdinalIgnoreCase) -ge 0 } |
  ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }`)
	}, nil
}

// removeOpenClawTask proves the Hub can take OpenClaw off this Windows PC
// again: the review names the gateway task, the job succeeds, nothing
// answers on the gateway's port, AI-Intune's copy and its gateway.cmd are
// gone, the installer's task is still registered as the installer left it
// (disabled, with its own action, user and triggers), the data in .openclaw
// stays, and the Agent's next report reads OpenClaw as already absent.
func (c *hubClient) removeOpenClawTask(machineID, work string) (string, error) {
	home := os.Getenv("USERPROFILE")
	if home == "" {
		return "", errors.New("USERPROFILE is not set")
	}
	data := filepath.Join(home, ".openclaw")
	if err := os.MkdirAll(data, 0o700); err != nil {
		return "", err
	}
	note := filepath.Join(data, openClawDataNote)
	if err := os.WriteFile(note, []byte("acceptance\n"), 0o600); err != nil {
		return "", err
	}
	// The note stands in for the user's own data only during the run.
	defer os.Remove(note)
	review, err := c.waitReview(machineID, openClawPackage, "remove", nil)
	if err != nil {
		return "", err
	}
	if detail := review.Devices[0].Detail; !strings.Contains(detail, model.OpenClawWindowsTask) {
		return "", fmt.Errorf("removal review does not name %s: %q", model.OpenClawWindowsTask, detail)
	}
	root := managedinstall.Root(home, openClawPackage)
	jobID, _, err := c.removeAndWait(machineID, openClawPackage, openClawSecond, root, nil)
	if err != nil {
		return "", err
	}
	if err := waitPortFree(openClawGatewayPort, 30*time.Second); err != nil {
		return "", fmt.Errorf("removal job %s succeeded but %w", jobID, err)
	}
	launcher := probe.OpenClawWindowsLauncherPath(home)
	if _, err := os.Lstat(launcher); !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("removal job %s succeeded but %s is still there (%v)", jobID, launcher, err)
	}
	task, err := readGatewayTask(work, gatewayTaskName)
	if err != nil {
		return "", err
	}
	if !task.Found {
		return "", fmt.Errorf("removal job %s unregistered %s; the installer's task must stay", jobID, model.OpenClawWindowsTask)
	}
	if err := task.installedDisabled(task.Me, task.installerLauncher()); err != nil {
		return "", fmt.Errorf("after removal job %s, %s: %w", jobID, model.OpenClawWindowsTask, err)
	}
	if body, err := os.ReadFile(note); err != nil || string(body) != "acceptance\n" {
		return "", fmt.Errorf("removal job %s did not keep %s (%v)", jobID, note, err)
	}
	step("openclaw", "removed: the gateway ended, "+model.OpenClawWindowsTask+" disabled as the installer left it, "+
		"AI-Intune's copy and gateway.cmd gone, .openclaw kept")
	return fmt.Sprintf("removed %s by job %s: port %d is free, %s is disabled with the installer's action, .openclaw stays; "+
		"the Agent's next report reads it absent", openClawSecond, jobID, openClawGatewayPort, model.OpenClawWindowsTask), nil
}
