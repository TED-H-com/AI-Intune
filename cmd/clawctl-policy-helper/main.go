//go:build unix

package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

var version = "dev"

type env struct {
	fs         *safefile.FS
	goos       string
	now        func() time.Time
	random     io.Reader
	version    string
	lockWait   time.Duration
	privileged func() bool
	failpoint  func(point string) error
}

func productionEnv() *env {
	return &env{
		fs:         safefile.System(),
		goos:       runtime.GOOS,
		now:        time.Now,
		random:     rand.Reader,
		version:    version,
		lockWait:   60 * time.Second,
		privileged: func() bool { return os.Geteuid() == 0 },
	}
}

func (e *env) event(point string) error {
	if e.failpoint != nil {
		return e.failpoint(point)
	}
	return nil
}

func main() { os.Exit(helperMain(os.Args[1:], productionEnv(), os.Stdout, os.Stderr)) }

var errWrite = errors.New("write_failed")

func helperMain(args []string, e *env, stdout, stderr io.Writer) int {
	if e.goos != "linux" && e.goos != "darwin" {
		fmt.Fprintln(stderr, "unsupported_os")
		return 2
	}
	layout, _ := aipolicy.HelperLayout(e.goos)
	if len(args) > 0 && args[0] == "status" {
		return printStatus(e.fs, layout, stdout, stderr)
	}
	if len(args) == 0 || args[0] != "run" {
		fmt.Fprintln(stderr, "usage: clawctl-policy-helper run|status")
		return 2
	}
	if !e.privileged() {
		fmt.Fprintln(stderr, "not_privileged")
		return 2
	}
	dir, state := e.fs.OpenDir(layout.ConfigDir, safefile.Rule{})
	if state == safefile.Absent {
		return 0
	}
	if state != safefile.OK {
		fmt.Fprintln(stderr, "unsafe_permissions")
		return 2
	}
	defer dir.Close()
	lock, err := dir.Lock(aipolicy.HelperLockName, e.lockWait)
	if err == safefile.ErrLockTimeout {
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, "unsafe_permissions")
		return 2
	}
	defer lock.Release()
	r := runner{env: e, layout: layout}
	if err := r.run(dir); err != nil {
		if err == errWrite {
			fmt.Fprintln(stderr, "write_failed")
		}
		return 1
	}
	return 0
}
