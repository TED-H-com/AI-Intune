//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"io"
	"path/filepath"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
	"github.com/TED-H-com/AI-Intune/internal/processenv"
	"golang.org/x/sys/windows"
)

func productionEnv() *env {
	return &env{
		fs:             safefile.System(),
		goos:           "windows",
		now:            time.Now,
		random:         rand.Reader,
		version:        version,
		lockWait:       60 * time.Second,
		privileged:     func() bool { return windows.GetCurrentProcessToken().IsElevated() },
		self:           executableBytes,
		sleep:          time.Sleep,
		powershell:     runPowerShell,
		canonicalSID:   canonicalSID,
		lookupSID:      lookupUserSID,
		deleteAtReboot: deleteAtReboot,
	}
}

func deleteAtReboot(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(name, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT)
}

type powerShellOutput []byte

func (out *powerShellOutput) Write(p []byte) (int, error) {
	if len(p) > (64<<10)-len(*out) {
		return 0, io.ErrShortBuffer
	}
	*out = append(*out, p...)
	return len(p), nil
}

func runPowerShell(script string) (string, error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	path := filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := processenv.CommandContext(context.Background(), path, "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", encodePowerShell(script))
	var out powerShellOutput
	cmd.Stdout, cmd.Stderr = &out, io.Discard
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return string(out), nil
}
