// Package standardfixture writes Hub catalog artifacts whose bundles pass the
// Standard Store target checks for the Default AI CLIs. Only tests import it.
package standardfixture

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/artifact"
	"github.com/andybalholm/brotli"
)

var allTargets = []struct{ osName, arch string }{
	{"linux", "amd64"}, {"linux", "arm64"},
	{"darwin", "amd64"}, {"darwin", "arm64"},
	{"windows", "amd64"}, {"windows", "arm64"},
}

// Write stores one ready artifact for a Default AI CLIs package.
func Write(t testing.TB, dir, name, version string) artifact.Sidecar {
	t.Helper()
	switch name {
	case "claude-code":
		return ClaudeCode(t, dir, version)
	case "codex":
		return Codex(t, dir, version)
	case "grok":
		return Grok(t, dir, version)
	case "antigravity":
		return Antigravity(t, dir, version)
	case "bat-server":
		return BATServer(t, dir, version)
	}
	t.Fatalf("standardfixture: no fixture for %s", name)
	return artifact.Sidecar{}
}

func ClaudeCode(t testing.TB, dir, version string) artifact.Sidecar {
	t.Helper()
	var entries []entry
	for _, target := range allTargets {
		binary := "claude"
		if target.osName == "windows" {
			binary = "claude.exe"
		}
		entries = append(entries, entry{
			name: "claude-code/" + target.osName + "-" + target.arch + "/bin/" + binary, mode: 0o755,
			body: []byte("claude " + version + " " + target.osName + "-" + target.arch),
		})
	}
	return writeRecord(t, dir, "claude-code", version,
		"https://downloads.claude.ai/claude-code-releases/"+version+"/manifest.json", gzipTar(t, entries))
}

func Codex(t testing.TB, dir, version string) artifact.Sidecar {
	t.Helper()
	script := []byte("#!/bin/sh\necho codex-cli " + version + "\n")
	var lines []string
	entries := []entry{{name: "codex/", mode: 0o755, dir: true}}
	for _, target := range allTargets {
		filename, ok := artifact.CodexPackageFilename(target.osName, target.arch)
		if !ok {
			t.Fatalf("standardfixture: missing Codex package for %s/%s", target.osName, target.arch)
		}
		var packageEntries []entry
		for _, relative := range artifact.CodexPackageRequiredPaths(target.osName) {
			body, mode := script, int64(0o755)
			if relative == "codex-package.json" {
				body, mode = []byte("{}\n"), 0o644
			}
			packageEntries = append(packageEntries, entry{name: relative, mode: mode, body: body})
		}
		pkg := gzipTar(t, packageEntries)
		sum := sha256.Sum256(pkg)
		lines = append(lines, hex.EncodeToString(sum[:])+"  "+filename)
		base := "codex/" + target.osName + "-" + target.arch + "/"
		entries = append(entries, entry{name: base, mode: 0o755, dir: true},
			entry{name: base + filename, mode: 0o644, body: pkg})
	}
	entries = append(entries, entry{name: "codex/" + artifact.CodexChecksumAssetName(), mode: 0o644,
		body: []byte(strings.Join(lines, "\n") + "\n")})
	return writeRecord(t, dir, "codex", version,
		"https://releases.openai.com/codex/releases/"+version+"/release.json", gzipTar(t, entries))
}

func Grok(t testing.TB, dir, version string) artifact.Sidecar {
	t.Helper()
	var compressed bytes.Buffer
	writer := brotli.NewWriterLevel(&compressed, brotli.BestSpeed)
	if _, err := writer.Write([]byte("#!/bin/sh\necho grok " + version + "\n")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	var entries []entry
	for _, target := range allTargets {
		name, ok := artifact.GrokBundleMember(target.osName, target.arch)
		if !ok {
			t.Fatalf("standardfixture: missing Grok member for %s/%s", target.osName, target.arch)
		}
		entries = append(entries, entry{name: name, mode: 0o644, body: compressed.Bytes()})
	}
	return writeRecord(t, dir, "grok", version,
		"https://registry.npmjs.org/@xai-official/grok/"+version, gzipTar(t, entries))
}

func BATServer(t testing.TB, dir, version string) artifact.Sidecar {
	t.Helper()
	inner := func(root, arch string) []byte {
		return gzipTar(t, []entry{{name: root + "/bat-server", mode: 0o755, body: []byte(arch + "-bat " + version)}})
	}
	body := gzipTar(t, []entry{
		{name: "bat-server/linux-amd64/bat-server.tar.gz", mode: 0o644, body: inner("bat-server-linux-x86_64", "amd64")},
		{name: "bat-server/linux-arm64/bat-server.tar.gz", mode: 0o644, body: inner("bat-server-linux-aarch64", "arm64")},
	})
	return writeRecord(t, dir, "bat-server", version,
		"https://api.github.com/repos/tony1223/better-agent-terminal/releases/tags/v"+version, body)
}

func Antigravity(t testing.TB, dir, version string) artifact.Sidecar {
	t.Helper()
	return AntigravityRecord(t, dir, version,
		"https://storage.googleapis.com/antigravity-public/antigravity-cli/"+version+"-4571742832820224/",
		AntigravityBundle(t, version, ""))
}

// AntigravityRecord stores body under an exact upstream release directory.
func AntigravityRecord(t testing.TB, dir, version, tarballURL string, body []byte) artifact.Sidecar {
	t.Helper()
	return writeRecord(t, dir, "antigravity", version, tarballURL, body)
}

// AntigravityBundle builds the six-target bundle. A nonempty tamperedFile
// gives that file a manifest digest that does not match its bytes.
func AntigravityBundle(t testing.TB, version, tamperedFile string) []byte {
	t.Helper()
	platforms := []struct{ osName, arch, dir, file string }{
		{"linux", "amd64", "linux-x64", "cli_linux_x64.tar.gz"},
		{"linux", "arm64", "linux-arm", "cli_linux_arm64.tar.gz"},
		{"darwin", "amd64", "darwin-x64", "cli_mac_x64.tar.gz"},
		{"darwin", "arm64", "darwin-arm", "cli_mac_arm64.tar.gz"},
		{"windows", "amd64", "windows-x64", "cli_windows_x64.exe"},
		{"windows", "arm64", "windows-arm", "cli_windows_arm64.exe"},
	}
	entries := []entry{{name: "antigravity/", mode: 0o755, dir: true}}
	for _, platform := range platforms {
		entries = append(entries, entry{name: "antigravity/" + platform.osName + "-" + platform.arch + "/", mode: 0o755, dir: true})
	}
	for _, platform := range platforms {
		body := []byte("antigravity-bytes-" + platform.file)
		sum := sha512.Sum512(body)
		if platform.file == tamperedFile {
			sum = sha512.Sum512([]byte("tampered-" + platform.file))
		}
		manifest, err := json.Marshal(map[string]string{
			"version": version,
			"url": "https://storage.googleapis.com/antigravity-public/antigravity-cli/" + version +
				"-4571742832820224/" + platform.dir + "/" + platform.file,
			"sha512": hex.EncodeToString(sum[:]),
		})
		if err != nil {
			t.Fatal(err)
		}
		base := "antigravity/" + platform.osName + "-" + platform.arch + "/"
		entries = append(entries, entry{name: base + platform.file, mode: 0o644, body: body},
			entry{name: base + "manifest.json", mode: 0o644, body: manifest})
	}
	return gzipTar(t, entries)
}

type entry struct {
	name string
	mode int64
	body []byte
	dir  bool
}

func gzipTar(t testing.TB, entries []entry) []byte {
	t.Helper()
	var output bytes.Buffer
	gz := gzip.NewWriter(&output)
	tw := tar.NewWriter(gz)
	for _, item := range entries {
		header := &tar.Header{Name: item.name, Typeflag: tar.TypeReg, Mode: item.mode, Size: int64(len(item.body))}
		if item.dir {
			header.Typeflag, header.Size = tar.TypeDir, 0
		}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if header.Size > 0 {
			if _, err := tw.Write(item.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func writeRecord(t testing.TB, dir, name, version, tarballURL string, body []byte) artifact.Sidecar {
	t.Helper()
	sum := sha256.Sum256(body)
	source := sha512.Sum512([]byte(name + " standard " + version))
	digest := hex.EncodeToString(sum[:])
	record := artifact.Sidecar{
		Name: name, Version: version, TarballURL: tarballURL,
		SHA512Integrity: "sha512-" + base64.StdEncoding.EncodeToString(source[:]),
		SHA256:          digest, Size: int64(len(body)),
		FetchedAt: time.Now().UTC().Truncate(time.Second), FetchedBy: "operator:test",
	}
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, digest+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, digest+".tgz"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	return record
}
