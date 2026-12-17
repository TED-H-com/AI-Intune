//go:build !windows

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/artifact"
)

func TestHubDatabaseReadsTheHubsDBFlag(t *testing.T) {
	abs := func(p string) string {
		t.Helper()
		got, err := filepath.Abs(p)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	cases := []struct {
		argv []string
		want string
	}{
		{[]string{"hub", "--db", "/tmp/state/clawctl.sqlite"}, "/tmp/state/clawctl.sqlite"},
		{[]string{"hub", "--db=/tmp/x.sqlite"}, "/tmp/x.sqlite"},
		{[]string{"hub", "-db", "rel/x.sqlite"}, abs("rel/x.sqlite")},
		{[]string{"hub", "-db=rel/y.sqlite"}, abs("rel/y.sqlite")},
	}
	for _, c := range cases {
		got, err := hubDatabase(c.argv)
		if err != nil || got != c.want {
			t.Fatalf("hubDatabase(%q) = %q, %v; want %q", c.argv, got, err, c.want)
		}
	}
	for _, argv := range [][]string{{"hub"}, {"hub", "--db"}, {"hub", "--dbx=/tmp/x"}} {
		if got, err := hubDatabase(argv); err == nil {
			t.Fatalf("hubDatabase(%q) = %q, want an error", argv, got)
		}
	}
}

// fakeNode lays out a Node prefix the way nodejs.org's archives do, with a
// relative link inside npm as real npm releases have had.
func fakeNode(t *testing.T) hostNode {
	t.Helper()
	prefix := t.TempDir()
	npm := filepath.Join(prefix, "lib", "node_modules", "npm")
	for _, dir := range []string{filepath.Join(prefix, "bin"), filepath.Join(npm, "bin"), filepath.Join(npm, "lib")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		filepath.Join(prefix, "bin", "node"):        "#!/bin/sh\necho v22.1.0\n",
		filepath.Join(npm, "bin", "npm-cli.js"):     "#!/usr/bin/env node\nrequire('../lib/cli.js')\n",
		filepath.Join(npm, "lib", "cli.js"):         "module.exports = {}\n",
		filepath.Join(npm, "package.json"):          `{"name":"npm","version":"10.9.0"}`,
		filepath.Join(npm, "bin", "npx-cli.js"):     "#!/usr/bin/env node\n",
		filepath.Join(npm, "lib", "unused-data.md"): "data\n",
	}
	for name, body := range files {
		if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(prefix, "bin", "node"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../lib/cli.js", filepath.Join(npm, "bin", "cli-link.js")); err != nil {
		t.Fatal(err)
	}
	return hostNode{prefix: prefix, node: filepath.Join(prefix, "bin", "node"), npm: npm, binary: "bin/node", version: "22.1.0", major: "22"}
}

func TestStoredArtifactsPassTheHubsCatalogChecks(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "artifacts")
	node := fakeNode(t)
	runtimeArtifact, err := storeArtifact(dir, "node-runtime", node.version, "", packNodeRuntime(node))
	if err != nil {
		t.Fatal(err)
	}
	stored := []storedArtifact{runtimeArtifact}
	for _, version := range []string{openClawFirst, openClawBroken} {
		a, err := storeArtifact(dir, "openclaw", version, ">="+node.major, packOpenClaw(version, version == openClawBroken))
		if err != nil {
			t.Fatal(err)
		}
		stored = append(stored, a)
	}
	leftovers, err := filepath.Glob(filepath.Join(dir, ".acceptance-*"))
	if err != nil || len(leftovers) != 0 {
		t.Fatalf("temporary files left behind: %v %v", leftovers, err)
	}

	ctx := context.Background()
	for _, a := range stored {
		entry, err := artifact.InspectCatalogEntry(ctx, dir, a.sha256)
		if err != nil {
			t.Fatalf("%s %s: %v", a.name, a.version, err)
		}
		if entry.Status != artifact.CatalogReady || entry.Record == nil ||
			entry.Record.Name != a.name || entry.Record.Version != a.version || entry.Record.Size != a.size {
			t.Fatalf("%s %s: the Hub reads %+v (issue %q)", a.name, a.version, entry, entry.Issue)
		}
	}

	entry, err := artifact.InspectCatalogEntry(ctx, dir, runtimeArtifact.sha256)
	if err != nil {
		t.Fatal(err)
	}
	var targets []artifact.NodeRuntimeTarget
	for _, platform := range nodeRuntimePlatforms {
		goos, goarch, _ := strings.Cut(platform, "-")
		targets = append(targets, artifact.NodeRuntimeTarget{OS: goos, Arch: goarch})
	}
	if err := artifact.ValidateNodeRuntimeBundleTargetsContext(ctx, dir, *entry.Record, targets...); err != nil {
		t.Fatalf("the Hub refuses the Node runtime bundle: %v", err)
	}
}

func TestStandInOpenClawCarriesItsVersion(t *testing.T) {
	var buf bytes.Buffer
	if err := packOpenClaw(openClawBroken, true)(&buf); err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(&buf)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	got := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		got[h.Name] = string(body)
	}
	if !strings.Contains(got["package/package.json"], `"version":"`+openClawBroken+`"`) {
		t.Fatalf("package.json = %q", got["package/package.json"])
	}
	script := got["package/dist/index.js"]
	if !strings.Contains(script, "OpenClaw "+openClawBroken+" (stand-in)") || !strings.Contains(script, "if (true)") ||
		strings.Contains(script, "__") {
		t.Fatalf("index.js = %q", script)
	}
}

func TestHostNodeLinksMayNotLeaveTheRuntime(t *testing.T) {
	node := fakeNode(t)
	link := filepath.Join(node.prefix, "lib", "node_modules", "npm", "bin", "escape.js")
	if err := os.Symlink("../../../../../etc/passwd", link); err != nil {
		t.Fatal(err)
	}
	if err := packNodeRuntime(node)(io.Discard); err == nil || !strings.Contains(err.Error(), "links outside") {
		t.Fatalf("packing a link out of the runtime: %v, want a refusal", err)
	}
}

// A Node built as a shared library, as Homebrew builds it, starts only with
// the libnode beside it, so the bundle carries that library and its link.
func TestHostNodeCarriesItsSharedLibrary(t *testing.T) {
	node := fakeNode(t)
	lib := filepath.Join(node.prefix, "lib")
	if err := os.WriteFile(filepath.Join(lib, "libnode.137.dylib"), []byte("library"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("libnode.137.dylib", filepath.Join(lib, "libnode.dylib")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := packNodeRuntime(node)(&buf); err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(&buf)
	if err != nil {
		t.Fatal(err)
	}
	root := "node-runtime/" + runtime.GOOS + "-" + runtime.GOARCH + "/lib/"
	tr := tar.NewReader(gz)
	var file, link bool
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		switch h.Name {
		case root + "libnode.137.dylib":
			body, err := io.ReadAll(tr)
			file = err == nil && h.Typeflag == tar.TypeReg && string(body) == "library"
		case root + "libnode.dylib":
			link = h.Typeflag == tar.TypeSymlink && h.Linkname == "libnode.137.dylib"
		}
	}
	if !file || !link {
		t.Fatalf("bundle carries libnode.137.dylib=%v and its link=%v, want both", file, link)
	}

	if err := os.Remove(filepath.Join(lib, "libnode.dylib")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../elsewhere/libnode.dylib", filepath.Join(lib, "libnode.dylib")); err != nil {
		t.Fatal(err)
	}
	if err := packNodeRuntime(node)(io.Discard); err == nil || !strings.Contains(err.Error(), "outside its lib folder") {
		t.Fatalf("packing a libnode link out of lib: %v, want a refusal", err)
	}
}

func TestWaitPortFreeWaitsForTheListenerToGo(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	if err := waitPortFree(port, 300*time.Millisecond); err == nil || !strings.Contains(err.Error(), "still taken") {
		_ = l.Close()
		t.Fatalf("waitPortFree with a listener = %v, want a still-taken error", err)
	}
	go func() {
		time.Sleep(200 * time.Millisecond)
		_ = l.Close()
	}()
	if err := waitPortFree(port, 5*time.Second); err != nil {
		t.Fatalf("waitPortFree after the listener closes = %v", err)
	}
}
