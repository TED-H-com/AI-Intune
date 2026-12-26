// This overlay preserves an interactive console and leaves a long-lived
// command tree outside a job, as an earlier agent could do during upgrade.
package main

import (
	"context"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/TED-H-com/AI-Intune/internal/processenv"
)

func detachConsole() {
	// A classic console is owned by the console host, not necessarily
	// by the process whose title it displays.
	title, _ := windows.UTF16PtrFromString("clawctl-acceptance-L1")
	windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleTitleW").Call(uintptr(unsafe.Pointer(title)))
}

func containAgent() error {
	cmd := processenv.CommandContext(context.Background(), "cmd.exe", "/d", "/c",
		"powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		"Wait-Event -SourceIdentifier clawctl-legacy-acceptance -Timeout 900")
	return cmd.Start()
}
