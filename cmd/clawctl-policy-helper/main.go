//go:build unix || windows

package main

import (
	"io"
	"os"
	"time"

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
	root       string
	command    func(name string, args ...string) error
	self       func() ([]byte, error)
	lookup     func(name string) (uid, gid int, home string, err error)
	lookupID   func(uid int) (name string, err error)
	resolve    func(path string) (string, error)
	sleep      func(time.Duration)

	powershell     func(script string) (string, error)
	lookupSID      func(account string) (string, error)
	canonicalSID   func(s string) (string, bool)
	deleteAtReboot func(path string) error
}

func executableBytes() ([]byte, error) {
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

func (e *env) event(point string) error {
	if e.failpoint != nil {
		return e.failpoint(point)
	}
	return nil
}

func main() { os.Exit(helperMain(os.Args[1:], productionEnv(), os.Stdout, os.Stderr)) }
