//go:build unix

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"golang.org/x/sys/unix"
)

func TestUnsafe(t *testing.T) {
	for _, tc := range []struct{ name, result string }{
		{"link", "symlink"}, {"hardlink", "alias"}, {"fifo", "not_regular"},
		{"size", "too_large"}, {"mode", "unsafe_permissions"}, {"parent", "unsafe_permissions"},
		{"unreadable", "unreadable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := linux(t)
			f.initial()
			before := f.load()
			f.deliver(2, "new")
			// The role parent also holds the config. Change it after locking.
			f.hook = func(point string, n int) error {
				if point != "bundle_stored" {
					return nil
				}
				for _, id := range ids {
					name := f.target(id)
					switch tc.name {
					case "link":
						must(t, os.Remove(name))
						must(t, os.Symlink(f.config, name))
					case "hardlink":
						must(t, os.Link(name, name+".alias"))
					case "fifo":
						must(t, os.Remove(name))
						must(t, unix.Mkfifo(name, 0o600))
					case "size":
						must(t, os.Truncate(name, 64<<10+1))
					case "mode":
						must(t, os.Chmod(name, 0o660))
					case "parent":
						must(t, os.Chmod(filepath.Dir(name), 0o775))
					case "unreadable":
						if os.Geteuid() == 0 {
							t.Skip("root can read mode 000")
						}
						must(t, os.Chmod(name, 0))
					}
				}
				return nil
			}
			s := f.run("partial", tc.result, tc.result)
			for _, file := range s.Files {
				same(t, file.Version, "")
				same(t, file.Authority, "created")
			}
			same(t, f.load().Files, before.Files)
			same(t, f.count("backup"), 0)
		})
	}
}

func TestIdentity(t *testing.T) {
	f := linux(t)
	a := f.initial()
	for _, id := range ids {
		f.swap(f.target(id), a.files[id])
	}
	s := f.run("applied", "adopted", "adopted")
	for _, file := range s.Files {
		same(t, file.Authority, "none")
	}
	f.deliver(2, "new")
	f.run("partial", "takeover_required", "takeover_required")
	same(t, f.count("backup"), 0)
	for _, id := range ids {
		f.check(f.target(id), a.files[id])
		f.put(f.target(id), []byte("{}"))
	}
	f.run("partial", "takeover_required", "takeover_required")
	for _, id := range ids {
		f.check(f.target(id), []byte("{}"))
	}
}

func TestAbsence(t *testing.T) {
	f := linux(t)
	must(t, os.Remove(filepath.Dir(f.target(claude))))
	f.deliver(1, "old")
	s := f.run("partial", "write_failed", "applied")
	same(t, s.Files[0].Version, "absent")
	f.check(filepath.Dir(f.target(claude)), nil)
	must(t, os.Mkdir(filepath.Dir(f.target(claude)), 0o755))
	f.run("applied", "applied", "applied")
	before := f.load().Files
	for _, id := range ids {
		must(t, os.Remove(f.target(id)))
	}
	s = f.run("partial", "drifted", "drifted")
	for _, file := range s.Files {
		same(t, file.Version, "absent")
		f.check(f.target(file.FileID), nil)
	}
	same(t, f.load().Files, before)
	f.deliver(2, "")
	f.run("applied", "clear", "clear")
	same(t, len(f.load().Files), 0)
}

func TestParseFailed(t *testing.T) {
	f := linux(t)
	f.initial()
	before := f.load().Files
	for _, deny := range []string{"new", ""} {
		rev := int64(2)
		if deny == "" {
			rev++
		}
		f.deliver(rev, deny)
		for _, raw := range []string{"[", "[]", `{"x":{"k":2,"k":3}}`, "{\"x\":\"\xff\"}"} {
			for _, id := range ids {
				f.put(f.target(id), []byte(raw))
			}
			f.run("partial", "parse_failed", "parse_failed")
			same(t, f.load().Files, before)
			for _, id := range ids {
				f.check(f.target(id), []byte(raw))
			}
		}
		f.put(f.target(claude), []byte(`{"env":null}`))
		f.run("partial", "parse_failed", "parse_failed")
		same(t, f.load().Files, before)
	}
}

func TestUntracked(t *testing.T) {
	f := linux(t)
	a := f.deliver(1, "old")
	for _, id := range ids {
		f.put(f.target(id), []byte("{}"))
	}
	s := f.run("partial", "takeover_required", "takeover_required")
	same(t, f.count("journal1"), 0)
	for _, file := range s.Files {
		same(t, file.Authority, "")
		f.check(f.target(file.FileID), []byte("{}"))
		f.put(f.target(file.FileID), a.files[file.FileID])
	}
	s = f.run("applied", "adopted", "adopted")
	same(t, f.count("journal1"), 0)
	for _, file := range s.Files {
		same(t, file.Authority, "none")
	}
	f.deliver(2, "new")
	f.run("partial", "takeover_required", "takeover_required")
	same(t, f.count("journal1"), 0)
	f.deliver(3, "")
	f.run("applied", "clear", "clear")
	same(t, len(f.load().Files), 0)
	for _, id := range ids {
		f.check(f.target(id), a.files[id])
	}
}

func TestDrift(t *testing.T) {
	f := linux(t)
	a := f.initial()
	before := f.load().Files
	edits := map[string][]byte{
		claude: []byte(`{"deniedMcpServers":[]}`),
		roleID: bytes.TrimSpace(a.files[roleID]),
	}
	for _, id := range ids {
		f.put(f.target(id), edits[id])
	}
	for i, deny := range []string{"new", ""} {
		f.deliver(int64(i+2), deny)
		f.run("partial", "drifted", "drifted")
		same(t, f.load().Files, before)
		same(t, f.count("backup"), 0)
		for _, id := range ids {
			f.check(f.target(id), edits[id])
		}
	}
}

func TestRefresh(t *testing.T) {
	f := linux(t)
	f.initial()
	r := role("old")
	r.Requirements.MCP.Allow = &[]aipolicy.MCPEntry{}
	a := f.issue(2, r, "managed")
	f.put(f.inbox, a.raw)
	name := f.target(claude)
	edited := []byte(`{"deniedMcpServers":[{"serverName":"old"}],"allowedMcpServers":[]}`)
	f.put(name, edited)
	id := f.snapshot(claude).Identity
	f.run("applied", "applied", "applied")
	f.check(name, edited)
	same(t, f.snapshot(claude).Identity, id)
	s := f.load()
	rec := s.record(claude)
	same(t, rec.Owned, []string{"allowedMcpServers", "deniedMcpServers"})
	same(t, rec.ProjectionDigest, aipolicy.ClaudeTarget(r).Digest())
	edited = bytes.Replace(edited, []byte("[]"), []byte("[1]"), 1)
	f.put(name, edited)
	f.run("partial", "drifted", "applied")
	f.check(name, edited)
	same(t, f.count("backup"), 0)
}

func TestRefreshBeforeBackup(t *testing.T) {
	f := linux(t)
	old := f.initial()
	r := role("old")
	r.Requirements.MCP.Allow = &[]aipolicy.MCPEntry{}
	next := f.issue(2, r, "managed")
	name := f.target(claude)
	f.put(name, next.files[claude])
	f.put(f.inbox, next.raw)
	version := f.snapshot(claude).Version(f.read(f.key))
	f.crash("backup")
	f.check(f.slot(roleID, 0), old.files[roleID])
	f.check(f.slot(claude, 0), nil)
	same(t, f.snapshot(claude).Version(f.read(f.key)), version)
	s := f.load()
	rec := s.record(claude)
	same(t, rec.Owned, []string{"allowedMcpServers", "deniedMcpServers"})
	same(t, rec.ProjectionDigest, aipolicy.ClaudeTarget(r).Digest())

	edited := bytes.Replace(next.files[claude], []byte("[]"), []byte(`[{"serverName":"added"}]`), 1)
	f.put(name, edited)
	f.run("partial", "drifted", "applied")
	f.check(name, edited)
	f.check(f.slot(claude, 0), nil)
}

func TestMergeAndRevoke(t *testing.T) {
	f := linux(t)
	f.initial()
	name := f.target(claude)
	f.put(name, []byte(`{"z":1,"deniedMcpServers":[{"serverName":"old"}],"a":2}`))
	a := f.deliver(2, "new")
	f.run("applied", "applied", "applied")
	f.check(name, []byte(`{
  "z": 1,
  "deniedMcpServers": [
    {
      "serverName": "new"
    }
  ],
  "a": 2
}
`))
	f.check(f.target(roleID), a.files[roleID])
	f.deliver(3, "")
	s := f.run("applied", "removed", "removed")
	same(t, s.Files[1].Version, "absent")
	same(t, s.Files[0].Authority, "")
	f.check(name, []byte("{\n  \"z\": 1,\n  \"a\": 2\n}\n"))
	f.check(f.target(roleID), nil)
	same(t, len(f.load().Files), 0)
	f.run("applied", "clear", "clear")
}

func TestTakenOver(t *testing.T) {
	f := linux(t)
	r := role("old")
	r.Requirements.MCP.Allow = &[]aipolicy.MCPEntry{}
	r.Requirements.Usage.ClaudeCodeMetrics = true
	a := f.issue(1, r, "managed")
	f.put(f.inbox, a.raw)
	f.run("applied", "applied", "applied")
	s := f.load()
	for i := range s.Files {
		s.Files[i].Authority = "taken_over"
	}
	f.put(f.state, encode(t, s))

	// The remaining deny list already matches. Only formerly owned keys
	// distinguish this document from the next projection.
	name := f.target(claude)
	doc, err := aipolicy.ParseObject(f.read(name))
	must(t, err)
	raw, _ := doc.Get("env")
	env, err := aipolicy.ParseObject(raw)
	must(t, err)
	env.Set("PERSONAL", []byte(`"kept"`))
	raw, err = env.Bytes()
	must(t, err)
	doc.Set("env", raw)
	b, err := doc.Bytes()
	must(t, err)
	f.put(name, b)
	a = f.deliver(2, "old")
	status := f.run("applied", "applied", "applied")
	for _, file := range status.Files {
		same(t, file.Authority, "taken_over")
	}
	want, err := aipolicy.ParseObject(a.files[claude])
	must(t, err)
	want.Set("env", []byte(`{"PERSONAL":"kept"}`))
	b, err = want.Bytes()
	must(t, err)
	f.check(name, b)
	f.check(f.target(roleID), a.files[roleID])
}

func TestRevoke(t *testing.T) {
	for _, authority := range []string{"created", "taken_over", "none"} {
		t.Run(authority, func(t *testing.T) {
			f := linux(t)
			a := f.initial()
			s := f.load()
			for i := range s.Files {
				s.Files[i].Authority = authority
			}
			f.put(f.state, encode(t, s))
			f.deliver(2, "")
			if authority == "none" {
				f.run("applied", "clear", "clear")
				for _, id := range ids {
					f.check(f.target(id), a.files[id])
				}
			} else {
				f.run("applied", "removed", "removed")
				var want []byte
				if authority == "taken_over" {
					want = []byte("{}\n")
				}
				f.check(f.target(claude), want)
				f.check(f.target(roleID), nil)
			}
			same(t, len(f.load().Files), 0)
		})
	}
	f := linux(t)
	f.initial()
	f.put(f.target(claude), []byte(`{"personal":1}`))
	f.deliver(2, "")
	f.run("applied", "clear", "removed")
	f.check(f.target(claude), []byte(`{"personal":1}`))
	same(t, len(f.load().Files), 0)
}

func TestInspectionOnly(t *testing.T) {
	for _, state := range []string{"monitor_only", "expired"} {
		t.Run(state, func(t *testing.T) {
			f := linux(t)
			inspect := func(rev int64, r *aipolicy.Role) assignment {
				exec := "monitor_only"
				if state == "expired" {
					exec = "managed"
				}
				a := f.issue(rev, r, exec)
				f.put(f.inbox, a.raw)
				if state == "expired" {
					f.now = f.now.Add(time.Hour)
				}
				return a
			}
			a := inspect(1, role("old"))
			s := f.run(state, "out_of_date", "out_of_date")
			for _, file := range s.Files {
				same(t, file.Version, "absent")
				f.check(f.target(file.FileID), nil)
			}
			for _, id := range ids {
				f.put(f.target(id), a.files[id])
			}
			f.run(state, "adopted", "adopted")
			same(t, len(f.load().Files), 2)
			inspect(2, nil)
			f.run(state, "clear", "clear")
			same(t, len(f.load().Files), 0)
			for _, id := range ids {
				f.check(f.target(id), a.files[id])
				must(t, os.Remove(f.target(id)))
			}
			a = f.deliver(3, "old")
			f.run("applied", "applied", "applied")
			before := f.load().Files
			for i, r := range []*aipolicy.Role{role("new"), nil} {
				inspect(int64(i+4), r)
				f.run(state, "out_of_date", "out_of_date")
				same(t, f.count("backup"), 0)
				same(t, f.load().Files, before)
				for _, id := range ids {
					f.check(f.target(id), a.files[id])
				}
			}
		})
	}
}
