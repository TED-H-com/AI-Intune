//go:build unix

package main

import (
	"crypto/rand"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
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
		root:       "/",
		command: func(name string, args ...string) error {
			return exec.Command(name, args...).Run()
		},
		self: func() ([]byte, error) {
			path, err := os.Executable()
			if err != nil {
				return nil, err
			}
			return os.ReadFile(path)
		},
		lookup: func(name string) (int, int, string, error) {
			u, err := user.Lookup(name)
			if err != nil {
				return 0, 0, "", err
			}
			uid, err := strconv.Atoi(u.Uid)
			if err != nil {
				return 0, 0, "", err
			}
			gid, err := strconv.Atoi(u.Gid)
			return uid, gid, u.HomeDir, err
		},
		lookupID: func(uid int) (string, error) {
			u, err := user.LookupId(strconv.Itoa(uid))
			if err != nil {
				return "", err
			}
			return u.Username, nil
		},
		resolve: filepath.EvalSymlinks,
	}
}

func (e *env) event(point string) error {
	if e.failpoint != nil {
		return e.failpoint(point)
	}
	return nil
}

func main() { os.Exit(helperMain(os.Args[1:], productionEnv(), os.Stdout, os.Stderr)) }
