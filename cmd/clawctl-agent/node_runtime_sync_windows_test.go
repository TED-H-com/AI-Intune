package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/windows"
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

// TestWindowsLiveNodeRuntimeStageWaitsForAFileStillOpen holds a file in a
// staged release open the way an antivirus scanner does after a job's check
// runs node.exe, so Windows refuses to move the folder. The Agent waits for
// the file to close and then publishes the release, where a plain rename
// failed the job with "Access is denied".
func TestWindowsLiveNodeRuntimeStageWaitsForAFileStillOpen(t *testing.T) {
	releases := filepath.Join(t.TempDir(), "node-runtime", "releases")
	payload := filepath.Join(releases, ".staging-live", "payload")
	if err := os.MkdirAll(filepath.Join(payload, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	node := filepath.Join(payload, "bin", "node.exe")
	if err := os.WriteFile(node, []byte("stand-in node.exe\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(node)
	if err != nil {
		t.Fatal(err)
	}
	held, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	release := filepath.Join(releases, "22.24.0")
	if err := os.Rename(payload, release); err == nil || !releaseRenameTransient(err) {
		windows.CloseHandle(held)
		t.Fatalf("plain rename while node.exe is open: err=%v, want Access is denied or a sharing violation", err)
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		time.Sleep(700 * time.Millisecond)
		windows.CloseHandle(held)
	}()
	start := time.Now()
	err = renameReleaseFolder(context.Background(), payload, release)
	<-closed
	if err != nil {
		t.Fatalf("publish the release after node.exe closed: %v", err)
	}
	if waited := time.Since(start); waited < 500*time.Millisecond {
		t.Fatalf("published after %v, before node.exe closed", waited)
	}
	if _, err := os.Stat(filepath.Join(release, "bin", "node.exe")); err != nil {
		t.Fatalf("published node.exe: %v", err)
	}
}
