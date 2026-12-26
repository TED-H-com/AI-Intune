package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/processenv"
	"golang.org/x/sys/windows"
)

func TestWindowsAgentContainment(t *testing.T) {
	const child = "CLAWCTL_CONTAINMENT_CHILD"
	switch os.Getenv(child) {
	case "hold":
		<-time.After(time.Minute)
		return
	case "console", "daemon":
		if cp, _ := windows.GetConsoleCP(); cp == 0 {
			windows.NewLazySystemDLL("kernel32.dll").NewProc("AllocConsole").Call()
		}
		if cp, _ := windows.GetConsoleCP(); cp == 0 {
			t.Fatal("fixture needs an attached console")
		}
		console := os.Getenv(child) == "console"
		if err := setupPlatformLogging(true, console); err != nil {
			t.Fatal(err)
		}
		if cp, _ := windows.GetConsoleCP(); (cp != 0) != console {
			t.Fatalf("console attached = %t, want %t", cp != 0, console)
		}
		if console {
			return
		}
		if err := containAgent(); err != nil {
			t.Fatal(err)
		}
		cmd := processenv.CommandContext(context.Background(), os.Args[0], "-test.run=^TestWindowsAgentContainment$")
		cmd.Env = append(cmd.Env, child+"=hold")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(os.Getenv("LOCALAPPDATA"), "pid"), []byte(fmt.Sprint(cmd.Process.Pid)), 0600); err != nil {
			t.Fatal(err)
		}
		_ = cmd.Wait()
		return
	}

	for _, mode := range []string{"console", "daemon"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			cmd := processenv.CommandContext(ctx, os.Args[0], "-test.run=^TestWindowsAgentContainment$")
			cmd.Env = append(cmd.Env, child+"="+mode, "LOCALAPPDATA="+dir)
			var out bytes.Buffer
			cmd.Stdout = &out
			if mode == "console" {
				if err := cmd.Run(); err != nil {
					t.Fatalf("%v: %s", err, &out)
				}
				return
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			for {
				select {
				case err := <-done:
					t.Fatalf("fixture exited: %v: %s", err, &out)
				case <-time.After(50 * time.Millisecond):
				}
				data, err := os.ReadFile(filepath.Join(dir, "pid"))
				if err != nil || len(data) == 0 {
					continue
				}
				pid, err := strconv.Atoi(string(data))
				if err != nil {
					t.Fatal(err)
				}
				h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(pid))
				if err != nil {
					t.Fatal(err)
				}
				defer windows.CloseHandle(h)
				defer windows.TerminateProcess(h, 1)
				if result, err := windows.WaitForSingleObject(h, 0); result != uint32(windows.WAIT_TIMEOUT) || err != nil {
					t.Fatal("child exited before agent")
				}
				if err := cmd.Process.Kill(); err != nil {
					t.Fatal(err)
				}
				<-done
				if result, err := windows.WaitForSingleObject(h, 5000); result != windows.WAIT_OBJECT_0 || err != nil {
					t.Fatal("child survived agent termination")
				}
				return
			}
		})
	}
}
