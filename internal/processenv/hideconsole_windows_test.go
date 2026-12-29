//go:build windows

package processenv

import (
	"context"
	"fmt"
	"io"
	"os"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestCommandContextHidesConsole(t *testing.T) {
	cmd := CommandContext(context.Background(), "powershell.exe", "-NoProfile")
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.HideWindow || cmd.SysProcAttr.CreationFlags&0x08000000 == 0 {
		t.Fatal("Windows subprocess must hide its window and use CREATE_NO_WINDOW")
	}
}

func TestHideConsolePreservesAttributes(t *testing.T) {
	cmd := CommandContext(context.Background(), "cmd.exe")
	attrs := &syscall.SysProcAttr{CreationFlags: 0x00000200, NoInheritHandles: true}
	cmd.SysProcAttr = attrs
	HideConsole(cmd)
	if cmd.SysProcAttr != attrs || !attrs.NoInheritHandles || attrs.CreationFlags != 0x08000200 || !attrs.HideWindow {
		t.Fatal("HideConsole must merge existing process attributes")
	}
}

// The grandchild inherits the pipe that Wait drains. Killing its parent alone
// leaves both the grandchild and the reader alive.
func TestWindowsCancelProcessTree(t *testing.T) {
	const helper = "CLAWCTL_TREE_HELPER"
	switch os.Getenv(helper) {
	case "child":
		cmd := CommandContext(context.Background(), os.Args[0], "-test.run=^TestWindowsCancelProcessTree$")
		cmd.Env = append(cmd.Env, helper+"=grandchild")
		cmd.Stdout = os.Stdout
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
		return
	case "grandchild":
		fmt.Println(os.Getpid())
		<-time.After(time.Minute)
		return
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd := CommandContext(ctx, os.Args[0], "-test.run=^TestWindowsCancelProcessTree$")
	cmd.Env = append(cmd.Env, helper+"=child")
	r, w := io.Pipe()
	defer r.Close()
	cmd.Stdout = w
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait(); w.Close() }()
	ready := make(chan int, 1)
	go func() {
		var pid int
		fmt.Fscanln(r, &pid)
		ready <- pid
	}()
	var pid int
	select {
	case pid = <-ready:
	case <-time.After(15 * time.Second):
		t.Fatal("grandchild did not start")
	}
	for _, id := range []int{cmd.Process.Pid, pid} {
		h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(id))
		if err != nil {
			t.Fatal(err)
		}
		defer windows.CloseHandle(h)
		defer windows.TerminateProcess(h, 1)
		defer func() {
			// TerminateProcess returns before the process has ended.
			if result, err := windows.WaitForSingleObject(h, 5000); err != nil || result != windows.WAIT_OBJECT_0 {
				t.Errorf("process %d still running 5s after cancellation", id)
			}
		}()
	}
	// A snapshot naming a newer process as the parent must leave this
	// earlier child alone even when the numeric parent PID matches.
	stopDescendants(uint32(cmd.Process.Pid), time.Now().Add(time.Minute).UnixNano())
	grandchild, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(grandchild)
	if result, err := windows.WaitForSingleObject(grandchild, 0); err != nil || result != uint32(windows.WAIT_TIMEOUT) {
		t.Fatal("older child killed through a reused parent PID")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled child succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Error("grandchild kept stdout open for 5s after cancellation")
	}
	if cmd.WaitDelay != 5*time.Second {
		t.Errorf("WaitDelay = %v, want 5s", cmd.WaitDelay)
	}
}
