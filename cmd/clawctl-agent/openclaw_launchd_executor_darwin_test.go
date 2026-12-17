//go:build darwin

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/probe"
)

// standInGateway is a tiny OpenClaw for the live test: it prints its
// version, accepts "config set", and as "gateway --port N" answers /health
// on 127.0.0.1:N. The broken release exits at once instead.
const standInGateway = `const http = require('http');
const args = process.argv.slice(2);
if (args[0] === '--version') { console.log('OpenClaw __VERSION__ (stand-in)'); process.exit(0); }
if (args[0] === 'config') { process.exit(0); }
if (args[0] === 'gateway') {
  if (__BROKEN__) { console.error('stand-in gateway refuses to start'); process.exit(1); }
  const port = Number(args[args.indexOf('--port') + 1]);
  http.createServer((req, res) => {
    res.setHeader('content-type', 'application/json');
    res.end(req.url === '/health' ? '{"ok":true,"status":"live"}' : '{}');
  }).listen(port, '127.0.0.1');
} else { process.exit(2); }
`

// standInTarball builds the npm tarball npm install -g reads: package/ with
// package.json and dist/index.js.
func standInTarball(t *testing.T, version string, broken bool) []byte {
	t.Helper()
	script := strings.ReplaceAll(standInGateway, "__VERSION__", version)
	script = strings.ReplaceAll(script, "__BROKEN__", fmt.Sprint(broken))
	files := []struct{ name, body string }{
		{"package/package.json", fmt.Sprintf(`{"name":"openclaw","version":%q,"license":"MIT"}`, version)},
		{"package/dist/index.js", script},
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o644, Size: int64(len(f.body)), ModTime: time.Unix(0, 0)}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestDarwinOpenClawLaunchdExecutorOnARealMac installs, upgrades and rolls
// back a stand-in OpenClaw with the production executor: real npm, real
// launchctl, real plutil, the real probe and kern.procargs2. It changes the
// user's launchd domain, so it runs only where CLAWCTL_LAUNCHD_LIVE_TEST=1
// says that is fine (CI's macOS job), and never where a gateway job exists.
func TestDarwinOpenClawLaunchdExecutorOnARealMac(t *testing.T) {
	if os.Getenv("CLAWCTL_LAUNCHD_LIVE_TEST") != "1" {
		t.Skip("set CLAWCTL_LAUNCHD_LIVE_TEST=1 to install a stand-in OpenClaw as ai.openclaw.gateway")
	}
	uid := os.Getuid()
	target := fmt.Sprintf("gui/%d/%s", uid, model.OpenClawLaunchdLabel)
	if err := exec.Command(probe.LaunchctlPath, "print", target).Run(); err == nil {
		t.Skip("an ai.openclaw.gateway job is already loaded; leaving it alone")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on this Mac")
	}
	if real, err := filepath.EvalSymlinks(node); err == nil {
		node = real
	}
	prefix := filepath.Dir(filepath.Dir(node))
	if _, err := os.Stat(filepath.Join(prefix, "lib", "node_modules", "npm", "bin", "npm-cli.js")); err != nil {
		t.Fatalf("node at %s has no npm at the layout AI-Intune's Node runtime uses: %v", node, err)
	}
	nodeVersion, err := exec.Command(node, "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	major := strings.SplitN(strings.TrimPrefix(strings.TrimSpace(string(nodeVersion)), "v"), ".", 2)[0]

	// macOS's temporary folder sits behind the /var -> /private/var link;
	// use the real path so launchd, the probe and the executor name the same
	// files. HOME points there, so the executor, the probe and npm's cache
	// stay inside it.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	runtime := filepath.Join(home, ".local", "share", "clawctl", "node-runtime")
	if err := os.MkdirAll(runtime, 0o755); err != nil {
		t.Fatal(err)
	}
	// AI-Intune's Node runtime, as its own job leaves it: current points at
	// a Node prefix.
	if err := os.Symlink(prefix, filepath.Join(runtime, "current")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = exec.Command(probe.LaunchctlPath, "bootout", target).Run()
	})

	artifacts := map[string][]byte{}
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := artifacts[strings.TrimPrefix(r.URL.Path, "/v1/artifacts/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	defer hub.Close()
	jobFor := func(id, version string, broken bool) model.JobResponse {
		body := standInTarball(t, version, broken)
		sum := sha256.Sum256(body)
		digest := hex.EncodeToString(sum[:])
		artifacts[digest] = body
		spec := fmt.Sprintf(`{"kind":"openclaw","version":%q,"artifact":{"sha256":%q,"size":%d,"url":"/v1/artifacts/%s","engines_node":">=%s"}}`,
			version, digest, len(body), digest, major)
		return model.JobResponse{JobID: id, ResourceKind: agentadapter.ExecutorKindOpenClaw,
			ResourceID: agentadapter.ExecutorKindOpenClaw, Spec: []byte(spec), ArtifactDigest: "sha256:" + digest,
			ExecutionTimeout: 60}
	}
	e := defaultOpenClawLaunchdExecutor(hub.URL, "")
	if e.deps.home != home {
		t.Fatalf("executor home = %q, want %q", e.deps.home, home)
	}
	plist := probe.OpenClawLaunchdPlist(home)
	release := func(version string) string {
		return filepath.Join(home, ".local", "share", "clawctl", "openclaw", "releases", version,
			"lib", "node_modules", "openclaw", "dist", "index.js")
	}
	run := func(job model.JobResponse, budget time.Duration) []model.JobVerificationRequest {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), budget)
		defer cancel()
		vs, err := e.Run(ctx, job)
		if err != nil {
			t.Fatalf("%s: %v", job.JobID, err)
		}
		for _, v := range vs {
			t.Logf("%s %s passed=%v exit=%d\n  stdout: %s\n  stderr: %s", job.JobID, v.RuleID, v.Passed, v.ExitCode,
				v.StdoutExcerpt, v.StderrExcerpt)
		}
		return vs
	}
	launchd := func() string {
		out, err := exec.Command(probe.LaunchctlPath, "print", target).CombinedOutput()
		if err != nil {
			return "not loaded: " + string(out)
		}
		return string(out)
	}
	healthy := func() bool {
		resp, err := http.Get("http://127.0.0.1:18789/health")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}

	// 1. First install: no job, no plist. The executor writes the marked
	// LaunchAgent and loads it.
	vs := run(jobFor("live-1", "2026.6.10", false), 2*time.Minute)
	if !allPassed(vs) || len(vs) != 4 {
		t.Fatalf("first install: %v", ruleIDs(vs))
	}
	if !strings.Contains(launchd(), release("2026.6.10")) || !healthy() {
		t.Fatalf("after the first install launchd has:\n%s", launchd())
	}
	marker, err := exec.Command(probe.PlutilPath, "-extract", "EnvironmentVariables."+model.OpenClawLaunchdMarkerKey, "raw", "-o", "-", plist).Output()
	if err != nil || strings.TrimSpace(string(marker)) != model.OpenClawLaunchdMarker {
		t.Fatalf("marker = %q err=%v", marker, err)
	}

	// A person adds an entry to the LaunchAgent's environment. It is not
	// AI-Intune's, and the upgrade keeps it.
	if out, err := exec.Command(probe.PlutilPath, "-insert", "EnvironmentVariables.OPENCLAW_LIVE_TEST",
		"-string", "kept", plist).CombinedOutput(); err != nil {
		t.Fatalf("plutil -insert: %v: %s", err, out)
	}

	// 2. Upgrade: the probe reads the running job; the executor stops it,
	// writes the new plist and loads it.
	vs = run(jobFor("live-2", "2026.6.11", false), 2*time.Minute)
	if !allPassed(vs) || len(vs) != 4 {
		t.Fatalf("upgrade: %v", ruleIDs(vs))
	}
	if !strings.Contains(launchd(), release("2026.6.11")) || !healthy() {
		t.Fatalf("after the upgrade launchd has:\n%s", launchd())
	}
	kept, err := exec.Command(probe.PlutilPath, "-extract", "EnvironmentVariables.OPENCLAW_LIVE_TEST", "raw", "-o", "-", plist).Output()
	if err != nil || strings.TrimSpace(string(kept)) != "kept" {
		t.Fatalf("the person's environment entry after the upgrade = %q err=%v", kept, err)
	}
	for _, line := range e.AfterSucceeded(context.Background(), jobFor("live-2", "2026.6.11", false)) {
		t.Logf("after live-2: %s", line)
	}
	upgraded, err := os.ReadFile(plist)
	if err != nil {
		t.Fatal(err)
	}

	// 3. A release whose gateway never starts: health fails, and the
	// executor puts 2026.6.11 back and loads it again.
	vs = run(jobFor("live-3", "2026.6.12", true), 45*time.Second)
	last := vs[len(vs)-1]
	if allPassed(vs[:len(vs)-1]) || last.RuleID != "rollback" || !last.Passed {
		t.Fatalf("broken release: %v", ruleIDs(vs))
	}
	if got, err := os.ReadFile(plist); err != nil || !bytes.Equal(got, upgraded) {
		t.Fatalf("plist after rollback differs (err=%v):\n%s", err, got)
	}
	if !strings.Contains(launchd(), release("2026.6.11")) || !healthy() {
		t.Fatalf("after the rollback launchd has:\n%s", launchd())
	}
	current, err := os.Readlink(filepath.Join(home, ".local", "share", "clawctl", "openclaw", "current"))
	if err != nil || current != filepath.Join("releases", "2026.6.11") {
		t.Fatalf("current after rollback = %q err=%v", current, err)
	}
}
