package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestWSLHubSplitsTheLauncherFromTheHub(t *testing.T) {
	ci := []string{"wsl.exe", "-d", "Debian-13", "--exec", "/root/acceptance-installer/clawctl-hub",
		"--db", "/root/acceptance-installer/state/clawctl.sqlite"}
	cases := []struct {
		argv     []string
		launcher []string
		db       string
	}{
		{ci, []string{"wsl.exe", "-d", "Debian-13", "--exec"}, "/root/acceptance-installer/state/clawctl.sqlite"},
		{[]string{`C:\Windows\System32\wsl.exe`, "-e", "/opt/hub", "--db=/srv/state/../state/hub.sqlite"},
			[]string{`C:\Windows\System32\wsl.exe`, "-e"}, "/srv/state/hub.sqlite"},
		{[]string{"WSL.EXE", "--exec", "/opt/hub", "-db", "/srv/hub.sqlite"}, []string{"WSL.EXE", "--exec"}, "/srv/hub.sqlite"},
	}
	for _, c := range cases {
		launcher, db, err := wslHub(c.argv)
		if err != nil || !reflect.DeepEqual(launcher, c.launcher) || db != c.db {
			t.Fatalf("wslHub(%q) = %q, %q, %v; want %q, %q", c.argv, launcher, db, err, c.launcher, c.db)
		}
	}
	launcher, _, _ := wslHub(ci)
	launcher[0] = "changed"
	if ci[0] != "wsl.exe" {
		t.Fatalf("wslHub returned the caller's slice: %q", ci)
	}

	for _, argv := range [][]string{
		nil,
		{"/root/clawctl-hub", "--db", "/root/state/clawctl.sqlite"},
		{"wsl.exe", "-d", "Debian-13", "/root/clawctl-hub", "--db", "/root/state/clawctl.sqlite"},
		{"wsl.exe", "--exec"},
		{"wsl.exe", "--exec", "/root/clawctl-hub"},
		{"wsl.exe", "--exec", "/root/clawctl-hub", "--db", "state/clawctl.sqlite"},
		{"wsl.exe", "--exec", "/root/clawctl-hub", "--db"},
		{"wsl.exe", "--exec", "/root/clawctl-hub", "--db", `C:\state\clawctl.sqlite`},
	} {
		if launcher, db, err := wslHub(argv); err == nil {
			t.Fatalf("wslHub(%q) = %q, %q; want an error", argv, launcher, db)
		}
	}
}

func TestHostNodeLayoutReadsWindowsAndUnixFolders(t *testing.T) {
	prefix, npm, binary := hostNodeLayout("windows", filepath.Join("nodejs", "node.exe"))
	if prefix != "nodejs" || npm != filepath.Join("nodejs", "node_modules", "npm") || binary != "bin/node.exe" {
		t.Fatalf("windows layout = %q, %q, %q", prefix, npm, binary)
	}
	prefix, npm, binary = hostNodeLayout("darwin", filepath.Join("usr", "local", "bin", "node"))
	if prefix != filepath.Join("usr", "local") || npm != filepath.Join("usr", "local", "lib", "node_modules", "npm") || binary != "bin/node" {
		t.Fatalf("darwin layout = %q, %q, %q", prefix, npm, binary)
	}
}

// nodejs.org's Windows Node keeps node.exe and node_modules\npm in one
// folder; the bundle puts them where the Agent's Node runtime reads them.
func TestWindowsHostNodePacksInTheRuntimeLayout(t *testing.T) {
	node := fakeWindowsHostNode(t)
	var buf bytes.Buffer
	if err := packNodeRuntime(node)(&buf); err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(&buf)
	if err != nil {
		t.Fatal(err)
	}
	root := "node-runtime/" + runtime.GOOS + "-" + runtime.GOARCH + "/"
	want := map[string]string{
		root + "bin/node.exe":                        "MZ node",
		root + "lib/node_modules/npm/bin/npm-cli.js": "require('../lib/cli.js')\n",
		root + "lib/node_modules/npm/package.json":   `{"name":"npm","version":"10.9.0"}`,
		root + "lib/node_modules/npm/":               "",
		root + "lib/node_modules/npm/bin/":           "",
		root + "lib/node_modules/":                   "",
		root + "bin/":                                "",
		root + "lib/":                                "",
		root:                                         "",
		"node-runtime/":                              "",
	}
	got := map[string]string{}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(h.Name, root) && h.Name != "node-runtime/" {
			continue
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		got[h.Name] = string(body)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("host platform entries = %q\nwant %q", got, want)
	}
}

// fakeWindowsHostNode lays out nodejs.org's Windows Node: node.exe and
// node_modules\npm in one folder. node.exe is written 0644, as Windows reports
// every file, with no execute bits.
func fakeWindowsHostNode(t *testing.T) hostNode {
	t.Helper()
	prefix := t.TempDir()
	npm := filepath.Join(prefix, "node_modules", "npm")
	if err := os.MkdirAll(filepath.Join(npm, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		filepath.Join(prefix, "node.exe"):       "MZ node",
		filepath.Join(npm, "bin", "npm-cli.js"): "require('../lib/cli.js')\n",
		filepath.Join(npm, "package.json"):      `{"name":"npm","version":"10.9.0"}`,
	}
	for name, body := range files {
		if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return hostNode{prefix: prefix, node: filepath.Join(prefix, "node.exe"), npm: npm, binary: "bin/node.exe",
		version: "22.1.0", major: "22"}
}
