package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestWindowsLiveNodeRuntimeStageFlushesItsFolders extracts a Node runtime
// bundle and publishes it the way the Node runtime and AI CLI jobs stage a
// release. Windows refuses FlushFileBuffers on a directory opened read-only,
// so an Agent that flushed the staging and releases folders failed every such
// job after writing its files; the flushes must succeed here.
func TestWindowsLiveNodeRuntimeStageFlushesItsFolders(t *testing.T) {
	platform := "node-runtime/windows-" + runtime.GOARCH + "/"
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range []*tar.Header{
		{Name: "node-runtime/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: platform, Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: platform + "bin/", Typeflag: tar.TypeDir, Mode: 0o755},
	} {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
	}
	body := []byte("stand-in node.exe\n")
	if err := tw.WriteHeader(&tar.Header{Name: platform + "bin/node.exe", Typeflag: tar.TypeReg,
		Mode: 0o755, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	releases := filepath.Join(t.TempDir(), "node-runtime", "releases")
	staging := filepath.Join(releases, ".staging-live")
	if err := os.MkdirAll(staging, 0o700); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(staging, "node-runtime.tgz")
	if err := os.WriteFile(bundle, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	payload := filepath.Join(staging, "payload")
	if err := extractNodeRuntimeBundle(bundle, payload, "windows", runtime.GOARCH); err != nil {
		t.Fatalf("extract and flush the payload folder: %v", err)
	}
	release := filepath.Join(releases, "22.24.0")
	if err := os.Rename(payload, release); err != nil {
		t.Fatal(err)
	}
	if err := syncNodeRuntimeDirectory(releases); err != nil {
		t.Fatalf("flush the releases folder: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(release, "bin", "node.exe"))
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("published node.exe = %q, %v", got, err)
	}
}
