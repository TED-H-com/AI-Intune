package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/catalog"
	"github.com/TED-H-com/AI-Intune/internal/managedinstall"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/probe"
	"github.com/TED-H-com/AI-Intune/internal/processenv"
)

const (
	// The stand-in OpenClaw releases the run installs, upgrades to and then
	// fails to upgrade to. They are dated after any OpenClaw the Agent might
	// meet so nothing else on the machine claims them.
	openClawFirst  = "2026.12.1"
	openClawSecond = "2026.12.2"
	openClawBroken = "2026.12.3"
	// openClawProfile is the machine profile the run assigns.
	openClawProfile = "acceptance-openclaw"
	// openClawPackage is OpenClaw's package id in the catalog and the
	// removal routes.
	openClawPackage = "openclaw"
	// openClawGatewayPort is the port AI-Intune's LaunchAgent gives the
	// gateway.
	openClawGatewayPort = 18789
	// openClawReportLimit bounds the wait for the Agent's next report after
	// a job. The Agent measures again as soon as the Hub confirms a job's
	// end, after any measurement already under way.
	openClawReportLimit = 2 * time.Minute
	// openClawJobLimit bounds an OpenClaw job. A release whose gateway never
	// answers is rolled back after the Agent's three-minute health wait, so
	// the job needs that wait, the rollback and a poll on top.
	openClawJobLimit = 6 * time.Minute
	// acceptanceTarballHost marks the artifacts this run writes as its own;
	// .invalid never resolves, so nothing can mistake them for a download.
	acceptanceTarballHost = "https://acceptance.invalid/"
)

// standInOpenClaw is the OpenClaw the run installs, the same as the Agent's
// live LaunchAgent test uses: it prints its version, accepts "config", and
// as "gateway --port N" answers /health on 127.0.0.1:N. The broken release
// exits at once instead of serving.
const standInOpenClaw = `const http = require('http');
const args = process.argv.slice(2);
if (args[0] === '--version') {
  if (process.platform === 'win32') {
    // During the install job, leave one grandchild alive past the version
    // command. The harness kills the agent while its gateway is serving.
    const fs = require('fs');
    const path = require('path').join(process.env.LOCALAPPDATA, 'clawctl', 'acceptance-child.json');
    if (!fs.existsSync(path)) {
      // Keep the helper out of Node's own child job so it survives the
      // version command. It still inherits the agent's Windows Job Object.
      const child = require('child_process').spawn(process.execPath,
        ['-e', 'setTimeout(()=>{}, 900000)', 'clawctl-job-acceptance'], {stdio:'ignore', windowsHide:true, detached:true});
      child.unref();
      fs.writeFileSync(path, JSON.stringify({agent:process.ppid, node:process.pid, grandchild:child.pid}));
    }
  }
  console.log('OpenClaw __VERSION__ (stand-in)'); process.exit(0); }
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

var nodeVersionLine = regexp.MustCompile(`^v((0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*))$`)

// openClawRunsHere says whether --openclaw-launchd can run with these
// options on this machine: only the plain macOS run, whose Agent lives in a
// home under the work directory and runs as the signed-in user.
func openClawRunsHere(opts options, goos string) error {
	if goos != "darwin" || opts.agent == "" || opts.keyed || opts.windowsInstaller {
		return errors.New("--openclaw-launchd installs OpenClaw as a LaunchAgent through the Hub; run it on macOS with --agent alone")
	}
	if _, err := hubDatabase(opts.hub); err != nil {
		return err
	}
	return nil
}

// hubDatabase reads the --db path from the Hub's command line. The Hub
// keeps its artifacts next to that file.
func hubDatabase(argv []string) (string, error) {
	for i, arg := range argv {
		for _, name := range []string{"--db", "-db"} {
			if arg == name && i+1 < len(argv) {
				return filepath.Abs(argv[i+1])
			}
			if value, ok := strings.CutPrefix(arg, name+"="); ok {
				return filepath.Abs(value)
			}
		}
	}
	return "", errors.New("--openclaw-launchd needs the Hub command to name its database with --db, so the run can place artifacts beside it")
}

// openClawGatewayTarget is the gateway's job in this user's launchd domain.
func openClawGatewayTarget() string {
	return fmt.Sprintf("gui/%d/%s", os.Getuid(), model.OpenClawLaunchdLabel)
}

// claimOpenClawGateway refuses a machine where a gateway job is loaded or
// its port is taken, so the run never touches an OpenClaw it did not
// install. It returns the cleanup that unloads the job the run installs.
func claimOpenClawGateway() (func(), error) {
	target := openClawGatewayTarget()
	if err := processenv.CommandContext(context.Background(), probe.LaunchctlPath, "print", target).Run(); err == nil {
		return nil, fmt.Errorf("%s is already loaded for this user; run --openclaw-launchd where no OpenClaw gateway runs", target)
	}
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", openClawGatewayPort))
	if err != nil {
		return nil, fmt.Errorf("port %d is taken (%v); run --openclaw-launchd where no OpenClaw gateway runs", openClawGatewayPort, err)
	}
	_ = l.Close()
	return func() {
		_ = processenv.CommandContext(context.Background(), probe.LaunchctlPath, "bootout", target).Run()
	}, nil
}

// hostNode is the Node on this machine's PATH: the node binary, npm's
// folder and the prefix they sit under. On macOS and Linux that is laid out
// as AI-Intune's Node runtime is, <prefix>/bin/node and npm at
// <prefix>/lib/node_modules/npm; nodejs.org's Windows Node keeps node.exe
// and node_modules\npm in the prefix itself.
type hostNode struct {
	prefix, node, npm, version, major string
	// binary is where the runtime keeps node: bin/node, or bin/node.exe
	// on Windows.
	binary string
}

// hostNodeLayout is where a node binary's prefix and npm folder are on
// goos, and where the Node runtime keeps the binary: nodejs.org's Windows
// Node keeps node.exe and node_modules\npm in one folder, and the runtime
// keeps bin/node.exe; Node elsewhere keeps bin/node beside
// lib/node_modules/npm, as the runtime does.
func hostNodeLayout(goos, node string) (prefix, npm, binary string) {
	if goos == "windows" {
		prefix = filepath.Dir(node)
		return prefix, filepath.Join(prefix, "node_modules", "npm"), "bin/node.exe"
	}
	prefix = filepath.Dir(filepath.Dir(node))
	return prefix, filepath.Join(prefix, "lib", "node_modules", "npm"), "bin/node"
}

func findHostNode() (hostNode, error) {
	node, err := exec.LookPath("node")
	if err != nil {
		return hostNode{}, fmt.Errorf("the OpenClaw run packs this machine's Node as the Node runtime: %w", err)
	}
	if real, err := filepath.EvalSymlinks(node); err == nil {
		node = real
	}
	prefix, npm, binary := hostNodeLayout(runtime.GOOS, node)
	if _, err := os.Stat(filepath.Join(npm, "bin", "npm-cli.js")); err != nil {
		return hostNode{}, fmt.Errorf("node at %s has no npm at %s: %w", node, npm, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := processenv.CommandContext(ctx, node, "--version").Output()
	if err != nil {
		return hostNode{}, fmt.Errorf("%s --version: %w", node, err)
	}
	match := nodeVersionLine.FindStringSubmatch(strings.TrimSpace(string(out)))
	if match == nil {
		return hostNode{}, fmt.Errorf("%s --version printed %q, not vX.Y.Z", node, strings.TrimSpace(string(out)))
	}
	return hostNode{prefix: prefix, node: node, npm: npm, binary: binary, version: match[1], major: match[2]}, nil
}

// storedArtifact is one artifact the run wrote into the Hub's store.
type storedArtifact struct {
	name, version, sha256 string
	size                  int64
}

// storeArtifact writes what fill produces into dir as <sha256>.tgz with the
// sidecar the Hub's catalog reads, as `clawctl-hub artifact fetch` would
// leave them. The sidecar's tarball_url names acceptance.invalid, so the
// record says the bytes came from this run.
func storeArtifact(dir, name, version, engines string, fill func(io.Writer) error) (storedArtifact, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return storedArtifact{}, err
	}
	tmp, err := os.CreateTemp(dir, ".acceptance-*.part")
	if err != nil {
		return storedArtifact{}, err
	}
	defer os.Remove(tmp.Name())
	sum256, sum512 := sha256.New(), sha512.New()
	var size countingWriter
	if err := fill(io.MultiWriter(tmp, sum256, sum512, &size)); err != nil {
		tmp.Close()
		return storedArtifact{}, fmt.Errorf("pack %s %s: %w", name, version, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return storedArtifact{}, err
	}
	if err := tmp.Close(); err != nil {
		return storedArtifact{}, err
	}
	digest := hex.EncodeToString(sum256.Sum(nil))
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return storedArtifact{}, err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, digest+".tgz")); err != nil {
		return storedArtifact{}, err
	}
	sidecar, err := json.Marshal(struct {
		Name            string    `json:"name"`
		Version         string    `json:"version"`
		TarballURL      string    `json:"tarball_url"`
		SHA512Integrity string    `json:"sha512_integrity"`
		SHA256          string    `json:"sha256"`
		Size            int64     `json:"size"`
		EnginesNode     string    `json:"engines_node"`
		FetchedAt       time.Time `json:"fetched_at"`
		FetchedBy       string    `json:"fetched_by"`
	}{
		Name: name, Version: version, TarballURL: acceptanceTarballHost + name + "-" + version + ".tgz",
		SHA512Integrity: "sha512-" + base64.StdEncoding.EncodeToString(sum512.Sum(nil)),
		SHA256:          digest, Size: int64(size), EnginesNode: engines,
		FetchedAt: time.Now().UTC().Truncate(time.Second), FetchedBy: "acceptance",
	})
	if err != nil {
		return storedArtifact{}, err
	}
	if err := writePrivateFile(filepath.Join(dir, digest+".json"), sidecar); err != nil {
		return storedArtifact{}, err
	}
	return storedArtifact{name: name, version: version, sha256: digest, size: int64(size)}, nil
}

type countingWriter int64

func (c *countingWriter) Write(p []byte) (int, error) {
	*c += countingWriter(len(p))
	return len(p), nil
}

// tarWriter writes entries the way the Hub's own bundles do: fixed modes,
// owner and time, so only the content varies.
type tarWriter struct{ tw *tar.Writer }

func (t tarWriter) header(name string, kind byte, size int64, link string, executable bool) error {
	mode := int64(0o644)
	if kind == tar.TypeDir || executable {
		mode = 0o755
	} else if kind == tar.TypeSymlink {
		mode = 0o777
	}
	return t.tw.WriteHeader(&tar.Header{
		Name: name, Typeflag: kind, Mode: mode, Size: size, Linkname: link,
		ModTime: time.Unix(0, 0).UTC(), Format: tar.FormatPAX,
	})
}

func (t tarWriter) dir(name string) error { return t.header(name, tar.TypeDir, 0, "", false) }

func (t tarWriter) text(name, body string, executable bool) error {
	if err := t.header(name, tar.TypeReg, int64(len(body)), "", executable); err != nil {
		return err
	}
	_, err := io.WriteString(t.tw, body)
	return err
}

func (t tarWriter) file(name, source string, info fs.FileInfo) error {
	return t.fileAs(name, source, info, info.Mode().Perm()&0o111 != 0)
}

// fileAs packs source with the executable bit set as asked. Windows reports
// no execute bits at all, so a program packed there says it is one itself.
func (t tarWriter) fileAs(name, source string, info fs.FileInfo, executable bool) error {
	f, err := os.Open(source)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := t.header(name, tar.TypeReg, info.Size(), "", executable); err != nil {
		return err
	}
	written, err := io.Copy(t.tw, f)
	if err == nil && written != info.Size() {
		err = fmt.Errorf("%s changed size while being packed", source)
	}
	return err
}

// gzipTar runs body against a tar stream inside gzip.
func gzipTar(w io.Writer, body func(tarWriter) error) error {
	gz, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(gz)
	if err := body(tarWriter{tw: tw}); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

// nodeRuntimePlatforms are the platforms the Hub's Node runtime manifest
// lists; its preview reads Node and npm for every one of them.
var nodeRuntimePlatforms = []string{
	"linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64", "windows-amd64", "windows-arm64",
}

// packNodeRuntime builds a Node runtime bundle in the layout the Hub fetches
// from nodejs.org. This machine's platform carries this machine's Node and
// npm; the others carry placeholders that say so, which the Agent never
// extracts because it unpacks only its own platform.
func packNodeRuntime(node hostNode) func(io.Writer) error {
	host := runtime.GOOS + "-" + runtime.GOARCH
	return func(w io.Writer) error {
		return gzipTar(w, func(t tarWriter) error {
			if err := t.dir("node-runtime/"); err != nil {
				return err
			}
			for _, platform := range nodeRuntimePlatforms {
				root := "node-runtime/" + platform + "/"
				if err := t.dir(root); err != nil {
					return err
				}
				var err error
				if platform == host {
					err = packHostNode(t, root, node)
				} else {
					err = packPlaceholderNode(t, root, platform, host)
				}
				if err != nil {
					return err
				}
			}
			return nil
		})
	}
}

// packHostNode packs this machine's Node in the runtime's layout, its
// binary and lib/node_modules/npm, wherever the host keeps them.
func packHostNode(t tarWriter, root string, node hostNode) error {
	for _, dir := range []string{"bin/", "lib/", "lib/node_modules/"} {
		if err := t.dir(root + dir); err != nil {
			return err
		}
	}
	info, err := os.Stat(node.node)
	if err != nil {
		return err
	}
	// The Hub turns down a runtime whose node is not executable, and on
	// Windows the file mode never says it is.
	if err := t.fileAs(root+node.binary, node.node, info, true); err != nil {
		return err
	}
	if err := packNodeLibraries(t, root, node.prefix); err != nil {
		return err
	}
	return filepath.WalkDir(node.npm, func(source string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(node.npm, source)
		if err != nil {
			return err
		}
		relative := path.Clean("lib/node_modules/npm/" + filepath.ToSlash(rel))
		name := root + relative
		info, err := entry.Info()
		if err != nil {
			return err
		}
		switch {
		case info.IsDir():
			return t.dir(name + "/")
		case info.Mode().IsRegular():
			return t.file(name, source, info)
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := os.Readlink(source)
			if err != nil {
				return err
			}
			resolved := path.Clean(path.Join(path.Dir(relative), link))
			if link == "" || path.IsAbs(link) || strings.Contains(link, "\\") ||
				resolved == ".." || strings.HasPrefix(resolved, "../") {
				return fmt.Errorf("npm's %s links outside the Node runtime (%s)", relative, link)
			}
			return t.header(name, tar.TypeSymlink, 0, link, false)
		default:
			return fmt.Errorf("npm's %s is neither a file, a folder nor a link", relative)
		}
	})
}

// packNodeLibraries carries the libnode beside a Node built as a shared
// library. Homebrew's node is a small program that loads
// @rpath/libnode.N.dylib from the lib folder next to its bin folder, so
// without it the copy the Agent installs cannot start. nodejs.org's Node
// has no such file, and this packs nothing for it.
func packNodeLibraries(t tarWriter, root, prefix string) error {
	libraries, err := filepath.Glob(filepath.Join(prefix, "lib", "libnode*"))
	if err != nil {
		return err
	}
	for _, source := range libraries {
		info, err := os.Lstat(source)
		if err != nil {
			return err
		}
		base := filepath.Base(source)
		name := root + "lib/" + base
		switch {
		case info.Mode().IsRegular():
			if err := t.file(name, source, info); err != nil {
				return err
			}
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := os.Readlink(source)
			if err != nil {
				return err
			}
			if link == "" || strings.ContainsAny(link, `/\`) {
				return fmt.Errorf("Node's lib/%s links outside its lib folder (%s)", base, link)
			}
			if err := t.header(name, tar.TypeSymlink, 0, link, false); err != nil {
				return err
			}
		default:
			return fmt.Errorf("Node's lib/%s is neither a file nor a link", base)
		}
	}
	return nil
}

func packPlaceholderNode(t tarWriter, root, platform, host string) error {
	node := "bin/node"
	if strings.HasPrefix(platform, "windows-") {
		node = "bin/node.exe"
	}
	note := "this acceptance bundle carries a working Node only for " + host
	if err := t.text(root+node, "#!/bin/sh\necho '"+note+"' >&2\nexit 1\n", true); err != nil {
		return err
	}
	return t.text(root+"lib/node_modules/npm/bin/npm-cli.js", "// "+note+"\nprocess.exit(1);\n", false)
}

// packOpenClaw builds the npm tarball of a stand-in OpenClaw release.
func packOpenClaw(version string, broken bool) func(io.Writer) error {
	script := strings.ReplaceAll(standInOpenClaw, "__VERSION__", version)
	script = strings.ReplaceAll(script, "__BROKEN__", fmt.Sprint(broken))
	manifest := fmt.Sprintf(`{"name":"openclaw","version":%q,"license":"MIT"}`, version)
	return func(w io.Writer) error {
		return gzipTar(w, func(t tarWriter) error {
			if err := t.text("package/package.json", manifest, false); err != nil {
				return err
			}
			return t.text("package/dist/index.js", script, false)
		})
	}
}

// publishStandard previews the Hub's standard manifest for an artifact and
// publishes exactly what the preview showed, as an operator does.
func (c *hubClient) publishStandard(a storedArtifact, nodeRuntimeVersion string) error {
	var preview struct {
		Manifest      json.RawMessage `json:"manifest"`
		PreviewDigest string          `json:"preview_digest"`
	}
	request := map[string]string{"artifact_sha256": a.sha256, "node_runtime_version": nodeRuntimeVersion}
	if err := c.postJSON("/v1/operator/catalog-manifests/standard-preview", nil, request, &preview, http.StatusOK); err != nil {
		return fmt.Errorf("preview %s %s: %w", a.name, a.version, err)
	}
	var manifest struct {
		ID        string             `json:"id"`
		Version   string             `json:"version"`
		Platforms []catalog.Platform `json:"platforms"`
	}
	if err := json.Unmarshal(preview.Manifest, &manifest); err != nil {
		return fmt.Errorf("decode the %s manifest: %w", a.name, err)
	}
	if manifest.ID != a.name || manifest.Version != a.version {
		return fmt.Errorf("the preview of %s %s shows %s %s", a.name, a.version, manifest.ID, manifest.Version)
	}
	here := catalog.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}
	listed := false
	for _, platform := range manifest.Platforms {
		listed = listed || platform == here
	}
	if !listed {
		return fmt.Errorf("the %s %s manifest lists no %s/%s", a.name, a.version, here.OS, here.Arch)
	}
	body := map[string]any{
		"manifest": preview.Manifest, "confirm_package_id": manifest.ID, "confirm_version": manifest.Version,
		"preview_digest": preview.PreviewDigest, "reason": "CI acceptance",
	}
	var published json.RawMessage
	if err := c.postJSON("/v1/operator/catalog-manifests", idempotency("catalog"), body, &published, http.StatusCreated); err != nil {
		return fmt.Errorf("publish %s %s: %w", a.name, a.version, err)
	}
	step("catalog", fmt.Sprintf("published %s %s (%d bytes)", a.name, a.version, a.size))
	return nil
}

// publishProfile previews and publishes one revision of the run's profile
// with OpenClaw at version.
func (c *hubClient) publishProfile(revision int64, version string) error {
	profile := catalog.MachineProfile{
		SchemaVersion: catalog.SchemaVersion, ID: openClawProfile, Revision: revision,
		Packages: []catalog.PackageRef{{PackageID: "openclaw", Version: version}},
	}
	var preview struct {
		PreviewDigest string `json:"preview_digest"`
	}
	if err := c.postJSON("/v1/operator/machine-profiles/preview", nil, map[string]any{"profile": profile},
		&preview, http.StatusOK); err != nil {
		return fmt.Errorf("preview profile revision %d: %w", revision, err)
	}
	body := map[string]any{
		"profile": profile, "confirm_profile_id": profile.ID, "confirm_revision": revision,
		"preview_digest": preview.PreviewDigest, "reason": "CI acceptance",
	}
	var published json.RawMessage
	if err := c.postJSON("/v1/operator/machine-profiles", idempotency("profile"), body, &published, http.StatusCreated); err != nil {
		return fmt.Errorf("publish profile revision %d: %w", revision, err)
	}
	return nil
}

// assignedPackage is one package of an assignment and the job it created,
// if it created one.
type assignedPackage struct {
	PackageID      string `json:"package_id"`
	PackageVersion string `json:"package_version"`
	JobID          string `json:"job_id"`
}

// assignProfile previews the assignment of a profile revision to the
// machine and applies it with the preview's digest.
func (c *hubClient) assignProfile(machineID string, revision int64) ([]assignedPackage, error) {
	base := "/v1/operator/machines/" + url.PathEscape(machineID)
	var preview struct {
		DisplayName   string   `json:"display_name"`
		PreviewDigest string   `json:"preview_digest"`
		Blockers      []string `json:"blockers"`
	}
	request := map[string]any{"profile_id": openClawProfile, "profile_revision": revision}
	if err := c.postJSON(base+"/profile-assignment-preview", nil, request, &preview, http.StatusOK); err != nil {
		return nil, fmt.Errorf("preview assigning profile revision %d: %w", revision, err)
	}
	if len(preview.Blockers) != 0 {
		return nil, fmt.Errorf("assigning profile revision %d is blocked: %s", revision, strings.Join(preview.Blockers, ", "))
	}
	request["confirm_display_name"] = preview.DisplayName
	request["preview_digest"] = preview.PreviewDigest
	request["reason"] = "CI acceptance"
	var assigned struct {
		Packages []assignedPackage `json:"packages"`
	}
	if err := c.postJSON(base+"/profile-assignments", idempotency("assignment"), request, &assigned, http.StatusCreated); err != nil {
		return nil, fmt.Errorf("assign profile revision %d: %w", revision, err)
	}
	return assigned.Packages, nil
}

func idempotency(kind string) map[string]string {
	key := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		panic(err)
	}
	return map[string]string{"Idempotency-Key": "acceptance-" + kind + "-" + hex.EncodeToString(key)}
}

// runAssignment assigns a profile revision and waits for every job it
// created, in the order the Hub planned them. It returns the jobs by
// package and the first job that did not succeed, with its state.
func (c *hubClient) runAssignment(machineID string, revision int64, agent *process) (map[string]string, string, string, error) {
	packages, err := c.assignProfile(machineID, revision)
	if err != nil {
		return nil, "", "", err
	}
	jobs := map[string]string{}
	for _, p := range packages {
		if p.JobID == "" {
			continue
		}
		jobs[p.PackageID] = p.JobID
		step("job", fmt.Sprintf("%s %s: job %s", p.PackageID, p.PackageVersion, p.JobID))
		limit := jobLimit
		if p.PackageID == "openclaw" {
			limit = openClawJobLimit
		}
		state, err := c.waitJobWithin(p.JobID, agent, limit)
		if err != nil {
			return jobs, "", "", err
		}
		if state != "succeeded" {
			return jobs, p.JobID, state, nil
		}
		step("job", p.JobID+" succeeded")
	}
	if jobs["openclaw"] == "" {
		return jobs, "", "", fmt.Errorf("assigning profile revision %d created no OpenClaw job", revision)
	}
	return jobs, "", "", nil
}

// openClawInstall is the Hub's read of the machine's OpenClaw.
type openClawInstall struct {
	MachineID        string     `json:"machine_id"`
	State            string     `json:"state"`
	GatewayUnitFound *bool      `json:"gateway_unit_found"`
	Version          *string    `json:"version"`
	Release          string     `json:"release"`
	NodeVersion      *string    `json:"node_version"`
	MeasuredAt       *time.Time `json:"measured_at"`
	ReceivedAt       *time.Time `json:"received_at"`
	LastSucceededJob *struct {
		JobID string `json:"job_id"`
	} `json:"last_succeeded_job"`
}

func (r openClawInstall) String() string {
	text := func(p *string) string {
		if p == nil {
			return "none"
		}
		return *p
	}
	found := "unknown"
	if r.GatewayUnitFound != nil {
		found = fmt.Sprint(*r.GatewayUnitFound)
	}
	job := "none"
	if r.LastSucceededJob != nil {
		job = r.LastSucceededJob.JobID
	}
	return fmt.Sprintf("state=%s gateway_job_found=%s version=%s release=%s node=%s last_succeeded_job=%s measured_at=%s received_at=%s",
		r.State, found, text(r.Version), r.Release, text(r.NodeVersion), job, instant(r.MeasuredAt), instant(r.ReceivedAt))
}

// instant writes a time the Hub returned, or none.
func instant(t *time.Time) string {
	if t == nil {
		return "none"
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// waitOpenClaw reads the Hub's OpenClaw list until the machine's row says
// the gateway runs version from AI-Intune's release folder, on node, that
// job is the last one that succeeded, and the report was measured no earlier
// than since. The Hub keeps whole seconds, and the Agent's report right after
// a job is often measured in the same second as the job's end, so the same
// second counts.
func (c *hubClient) waitOpenClaw(machineID, version, node, job string, since time.Time, agent *process) (openClawInstall, error) {
	deadline := time.Now().Add(openClawReportLimit)
	var last openClawInstall
	for time.Now().Before(deadline) {
		if err := agent.exited(); err != nil {
			return last, err
		}
		resp, data, err := c.do(http.MethodGet, "/v1/operator/openclaw-installs", "", nil, nil)
		if err != nil {
			return last, err
		}
		if resp.StatusCode != http.StatusOK {
			return last, fmt.Errorf("GET /v1/operator/openclaw-installs: HTTP %d", resp.StatusCode)
		}
		var list struct {
			Items []openClawInstall `json:"items"`
		}
		if err := json.Unmarshal(data, &list); err != nil {
			return last, fmt.Errorf("decode /v1/operator/openclaw-installs: %w", err)
		}
		for _, item := range list.Items {
			if item.MachineID == machineID {
				last = item
			}
		}
		if last.State == "reported" && last.Version != nil && *last.Version == version &&
			last.Release == "ai_intune" && last.NodeVersion != nil && strings.TrimPrefix(*last.NodeVersion, "v") == node &&
			last.LastSucceededJob != nil && last.LastSucceededJob.JobID == job &&
			last.MeasuredAt != nil && !last.MeasuredAt.Before(since) && last.ReceivedAt != nil {
			return last, nil
		}
		time.Sleep(2 * time.Second)
	}
	return last, fmt.Errorf("the Hub did not read OpenClaw %s from AI-Intune's release on Node %s after job %s, which ended at %s, within %s; last read: %s",
		version, node, job, instant(&since), openClawReportLimit, last)
}

// jobTerminalAt reads when the Hub recorded a job's end. The Agent measures
// again only once the Hub has confirmed the end, so a report measured at this
// time or later shows the device after the job.
func (c *hubClient) jobTerminalAt(jobID string) (time.Time, error) {
	resp, data, err := c.do(http.MethodGet, "/v1/operator/jobs/"+url.PathEscape(jobID), "", nil, nil)
	if err != nil {
		return time.Time{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return time.Time{}, fmt.Errorf("GET job %s: HTTP %d", jobID, resp.StatusCode)
	}
	var job struct {
		Item struct {
			TerminalAt *time.Time `json:"terminal_at"`
		} `json:"item"`
	}
	if err := json.Unmarshal(data, &job); err != nil {
		return time.Time{}, fmt.Errorf("decode job %s: %w", jobID, err)
	}
	if job.Item.TerminalAt == nil {
		return time.Time{}, fmt.Errorf("job %s has no end time", jobID)
	}
	return *job.Item.TerminalAt, nil
}

// gatewayHealth asks the gateway the run installed whether it is live.
func gatewayHealth() error {
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/health", openClawGatewayPort))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return err
	}
	var health struct {
		OK     bool   `json:"ok"`
		Status string `json:"status"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &health) != nil || !health.OK || health.Status != "live" {
		return fmt.Errorf("/health answered HTTP %d %q", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

// hubArtifacts is where the run stores artifacts for the Hub. With no sync,
// dir is the Hub's own artifact store. A Hub this machine cannot write to
// directly, such as one in WSL, reads them only once sync has copied dir
// into its store.
type hubArtifacts struct {
	dir  string
	sync func() error
}

// installOpenClaw proves the Hub can put OpenClaw on this machine and keep
// it there. It stores a Node runtime packed from this machine's Node and
// three stand-in OpenClaw releases in the Hub's artifact store, publishes
// them, then assigns a profile three times: the first installs the Node
// runtime and OpenClaw under gateway, AI-Intune's LaunchAgent on a Mac or
// the installer's gateway task on Windows, the second upgrades OpenClaw, and
// the third asks for a release whose gateway never starts. That job must
// fail and leave the second release serving.
func (c *hubClient) installOpenClaw(machineID string, artifacts hubArtifacts, gateway string, agent *process, afterFirst func() error) (string, error) {
	node, err := findHostNode()
	if err != nil {
		return "", err
	}
	engines := ">=" + node.major
	runtimeArtifact, err := storeArtifact(artifacts.dir, "node-runtime", node.version, "", packNodeRuntime(node))
	if err != nil {
		return "", err
	}
	step("artifact", fmt.Sprintf("Node runtime %s packed from %s", node.version, node.prefix))
	releases := map[string]storedArtifact{}
	for _, version := range []string{openClawFirst, openClawSecond, openClawBroken} {
		a, err := storeArtifact(artifacts.dir, "openclaw", version, engines,
			packOpenClaw(version, version == openClawBroken))
		if err != nil {
			return "", err
		}
		releases[version] = a
	}
	if artifacts.sync != nil {
		if err := artifacts.sync(); err != nil {
			return "", fmt.Errorf("copy the artifacts into the Hub's store: %w", err)
		}
	}
	if err := c.publishStandard(runtimeArtifact, ""); err != nil {
		return "", err
	}
	for _, version := range []string{openClawFirst, openClawSecond, openClawBroken} {
		if err := c.publishStandard(releases[version], node.version); err != nil {
			return "", err
		}
	}

	var proof []string
	serving := ""
	for i, version := range []string{openClawFirst, openClawSecond} {
		revision := int64(i + 1)
		if err := c.publishProfile(revision, version); err != nil {
			return "", err
		}
		jobs, failed, state, err := c.runAssignment(machineID, revision, agent)
		if err != nil {
			return "", err
		}
		if failed != "" {
			return "", fmt.Errorf("job %s for OpenClaw %s ended %s%s", failed, version, state, c.jobOutcome(failed))
		}
		finished, err := c.jobTerminalAt(jobs["openclaw"])
		if err != nil {
			return "", err
		}
		read, err := c.waitOpenClaw(machineID, version, node.version, jobs["openclaw"], finished, agent)
		if err != nil {
			return "", err
		}
		if err := gatewayHealth(); err != nil {
			return "", fmt.Errorf("after OpenClaw %s the gateway is not live: %w", version, err)
		}
		step("openclaw", read.String()+"; /health is live")
		serving = jobs["openclaw"]
		if i == 0 {
			if afterFirst != nil {
				if err := afterFirst(); err != nil {
					return "", err
				}
			}
			proof = append(proof, fmt.Sprintf("Node runtime %s by job %s and OpenClaw %s by job %s installed as %s",
				node.version, jobs["node-runtime"], version, jobs["openclaw"], gateway))
		} else {
			proof = append(proof, fmt.Sprintf("upgraded to %s by job %s", version, jobs["openclaw"]))
		}
	}

	if err := c.publishProfile(3, openClawBroken); err != nil {
		return "", err
	}
	_, failed, state, err := c.runAssignment(machineID, 3, agent)
	if err != nil {
		return "", err
	}
	if failed == "" || state != "failed" {
		return "", fmt.Errorf("OpenClaw %s, whose gateway never starts, did not fail its job (state %q)", openClawBroken, state)
	}
	finished, err := c.jobTerminalAt(failed)
	if err != nil {
		return "", err
	}
	reason := c.jobOutcome(failed)
	step("job", failed+" failed"+reason)
	if err := gatewayHealth(); err != nil {
		return "", fmt.Errorf("after the failed upgrade to %s the gateway is not live: %w", openClawBroken, err)
	}
	read, err := c.waitOpenClaw(machineID, openClawSecond, node.version, serving, finished, agent)
	if err != nil {
		return "", fmt.Errorf("after the failed upgrade to %s: %w", openClawBroken, err)
	}
	step("openclaw", read.String()+"; /health is live")
	proof = append(proof, fmt.Sprintf("job %s for %s failed and %s still serves /health", failed, openClawBroken, openClawSecond))
	return strings.Join(proof, "; "), nil
}

// openClawDataNote is a file the run leaves in ~/.openclaw before it removes
// OpenClaw, standing in for the user's own OpenClaw data, which the removal
// must keep.
const openClawDataNote = "acceptance-keep.txt"

// removeOpenClaw proves the Hub can take OpenClaw off this Mac again: the
// review names the LaunchAgent, the job succeeds, launchd no longer has the
// gateway, its port is free, the LaunchAgent and AI-Intune's copy are gone,
// the data in ~/.openclaw stays, and the Agent's next report reads OpenClaw
// as already absent.
func (c *hubClient) removeOpenClaw(machineID, home string, agent *process) (string, error) {
	data := filepath.Join(home, ".openclaw")
	if err := os.MkdirAll(data, 0o700); err != nil {
		return "", err
	}
	note := filepath.Join(data, openClawDataNote)
	if err := os.WriteFile(note, []byte("acceptance\n"), 0o600); err != nil {
		return "", err
	}
	review, err := c.waitReview(machineID, openClawPackage, "remove", agent)
	if err != nil {
		return "", err
	}
	if detail := review.Devices[0].Detail; !strings.Contains(detail, "LaunchAgent") {
		return "", fmt.Errorf("removal review does not name the LaunchAgent: %q", detail)
	}
	root := managedinstall.Root(home, openClawPackage)
	jobID, _, err := c.removeAndWait(machineID, openClawPackage, openClawSecond, root, agent)
	if err != nil {
		return "", err
	}
	plist := filepath.Join(home, "Library", "LaunchAgents", model.OpenClawLaunchdLabel+".plist")
	if _, err := os.Lstat(plist); !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("removal job %s succeeded but %s is still there (%v)", jobID, plist, err)
	}
	target := openClawGatewayTarget()
	if err := processenv.CommandContext(context.Background(), probe.LaunchctlPath, "print", target).Run(); err == nil {
		return "", fmt.Errorf("removal job %s succeeded but launchd still has %s", jobID, target)
	}
	if err := waitPortFree(openClawGatewayPort, 10*time.Second); err != nil {
		return "", fmt.Errorf("removal job %s succeeded but %w", jobID, err)
	}
	if body, err := os.ReadFile(note); err != nil || string(body) != "acceptance\n" {
		return "", fmt.Errorf("removal job %s did not keep %s (%v)", jobID, note, err)
	}
	step("openclaw", "removed: "+target+" unloaded, its LaunchAgent and AI-Intune's copy gone, ~/.openclaw kept")
	return fmt.Sprintf("removed %s by job %s: launchd no longer has %s, port %d is free, ~/.openclaw stays; "+
		"the Agent's next report reads it absent", openClawSecond, jobID, model.OpenClawLaunchdLabel, openClawGatewayPort), nil
}

// waitPortFree waits until nothing listens on the loopback port.
func waitPortFree(port int, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	for {
		l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			return l.Close()
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("port %d is still taken after %s: %v", port, limit, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}
