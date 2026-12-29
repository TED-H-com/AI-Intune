//go:build unix

package main

import (
	"crypto/rand"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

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
		self:  executableBytes,
		sleep: time.Sleep,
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
