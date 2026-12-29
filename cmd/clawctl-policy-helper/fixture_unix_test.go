//go:build unix

package main

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

func newFixture(t *testing.T, goos string) *fixture {
	t.Helper()
	root := t.TempDir()
	must(t, os.Chmod(root, 0o755))
	f := baseFixture(t, root, goos, "agent")
	home := "/home/agent"
	if goos == "darwin" {
		home = "/Users/agent"
	}
	f.users = map[string]testAccount{"agent": {os.Getuid(), os.Getgid(), home}}
	f.fails = make(map[string]bool)
	f.e = &env{
		fs:         safefile.Rooted(root),
		goos:       goos,
		now:        func() time.Time { return f.now },
		random:     rand.Reader,
		version:    "test.1",
		privileged: func() bool { return true },
		root:       root,
		command: func(name string, args ...string) error {
			call := name + " " + strings.Join(args, " ")
			f.calls = append(f.calls, call)
			if f.fails[call] {
				return os.ErrClosed
			}
			return nil
		},
		self: func() ([]byte, error) { return []byte("fixture executable"), nil },
		lookup: func(name string) (int, int, string, error) {
			user, ok := f.users[name]
			if !ok {
				return 0, 0, "", os.ErrNotExist
			}
			return user.uid, user.gid, user.home, nil
		},
		lookupID: func(uid int) (string, error) {
			for name, user := range f.users {
				if user.uid == uid {
					return name, nil
				}
			}
			return "", os.ErrNotExist
		},
		resolve: func(path string) (string, error) { return path, nil },
		failpoint: func(point string) error {
			f.events = append(f.events, point)
			if f.hook != nil {
				return f.hook(point, f.count(point))
			}
			return nil
		},
	}
	return f
}

func setup(t *testing.T, goos string) *fixture {
	t.Helper()
	f := newFixture(t, goos)
	for _, path := range []string{f.config, f.state, f.status, f.inbox, f.target(claude), f.target(roleID)} {
		must(t, os.MkdirAll(filepath.Dir(path), 0o755))
	}
	must(t, os.Chmod(f.path(f.layout.StateDir), 0o700))
	f.put(f.config, encode(t, f.cfg))
	f.put(f.key, bytes.Repeat([]byte{123}, 32))
	return f
}

func installRoot(t *testing.T, goos string) *fixture {
	t.Helper()
	f := newFixture(t, goos)
	dirs := []string{"usr/local"}
	if goos == "linux" {
		dirs = append(dirs, "etc", "var/lib", "usr/bin", "home/agent")
	} else {
		dirs = append(dirs, "Library/Application Support", "Library/LaunchDaemons", "Users/agent/Library/LaunchAgents")
	}
	for _, dir := range dirs {
		path := filepath.Join(f.root, dir)
		must(t, os.MkdirAll(path, 0o755))
		for ; path != f.root; path = filepath.Dir(path) {
			must(t, os.Chmod(path, 0o755))
		}
	}
	if goos == "linux" {
		path := filepath.Join(f.root, "usr/bin/systemctl")
		must(t, os.WriteFile(path, nil, 0o755))
		must(t, os.Chmod(path, 0o755))
	}
	return f
}

func (f *fixture) checkConfig() {
	f.t.Helper()
	var cfg aipolicy.HelperConfig
	must(f.t, aipolicy.DecodeStrict(f.read(f.config), &cfg))
	same(f.t, cfg, f.cfg)
	f.check(f.config, append(encode(f.t, f.cfg), '\n'))
	f.mode(f.config, 0o644)
}

func (f *fixture) mode(path string, want os.FileMode) os.FileInfo {
	f.t.Helper()
	info, err := os.Lstat(path)
	must(f.t, err)
	if info.Mode() != want {
		f.t.Fatalf("%s: got %v, want %v", path, info.Mode(), want)
	}
	return info
}

func linux(t *testing.T) *fixture { return setup(t, "linux") }

// Keep safefile's fault hooks private. Only change the fixture's own view.
func (f *fixture) setFSHook(name string, hook any) {
	field := reflect.ValueOf(f.e.fs).Elem().FieldByName(name)
	reflect.NewAt(field.Type(), field.Addr().UnsafePointer()).Elem().Set(reflect.ValueOf(hook))
}
