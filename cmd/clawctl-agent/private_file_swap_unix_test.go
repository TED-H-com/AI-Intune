//go:build unix

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// swapAfterLstat makes the next Lstat calls of readPrivateRegularFile replace
// path with replace() after reading it, which is what a concurrent saveConfig
// does between the reader's Lstat and Open.
func swapAfterLstat(t *testing.T, swaps int, replace func(path string)) {
	t.Helper()
	t.Cleanup(func() { lstatPrivateFile = os.Lstat })
	lstatPrivateFile = func(path string) (os.FileInfo, error) {
		info, err := os.Lstat(path)
		if swaps > 0 {
			swaps--
			replace(path)
		}
		return info, err
	}
}

func newPrivateFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent.json")
	if err := writePrivateFile(path, []byte(body)); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadPrivateRegularFileReadsAtomicReplacement(t *testing.T) {
	path := newPrivateFile(t, "before save")
	swapAfterLstat(t, 1, func(path string) {
		if err := writePrivateFile(path, []byte("after save")); err != nil {
			t.Fatal(err)
		}
	})
	body, err := readPrivateRegularFile(path)
	if err != nil || string(body) != "after save" {
		t.Fatalf("readPrivateRegularFile = %q, %v; want the replaced file", body, err)
	}
}

func TestReadPrivateRegularFileRefusesSwapToSymlink(t *testing.T) {
	path := newPrivateFile(t, "config")
	elsewhere := newPrivateFile(t, "another private file")
	swapAfterLstat(t, 1, func(path string) {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, path); err != nil {
			t.Fatal(err)
		}
	})
	body, err := readPrivateRegularFile(path)
	if !errors.Is(err, errPrivateRegularFile) || body != nil {
		t.Fatalf("readPrivateRegularFile through a swapped symlink = %q, %v; want errPrivateRegularFile", body, err)
	}
}

func TestReadPrivateRegularFileRefusesSwapToNonPrivateFile(t *testing.T) {
	path := newPrivateFile(t, "config")
	swapAfterLstat(t, 1, func(path string) {
		exposed := filepath.Join(filepath.Dir(path), "exposed")
		if err := os.WriteFile(exposed, []byte("readable by others"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(exposed, path); err != nil {
			t.Fatal(err)
		}
	})
	body, err := readPrivateRegularFile(path)
	if !errors.Is(err, errPrivateFileChanged) || body != nil {
		t.Fatalf("readPrivateRegularFile after a swap to a 0644 file = %q, %v; want errPrivateFileChanged", body, err)
	}
}

func TestReadPrivateRegularFileStopsWhenFileKeepsChanging(t *testing.T) {
	path := newPrivateFile(t, "config")
	swapAfterLstat(t, privateFileReadAttempts, func(path string) {
		if err := writePrivateFile(path, []byte("rewritten again")); err != nil {
			t.Fatal(err)
		}
	})
	body, err := readPrivateRegularFile(path)
	if !errors.Is(err, errPrivateFileChanged) || body != nil {
		t.Fatalf("readPrivateRegularFile with a swap before every open = %q, %v; want errPrivateFileChanged", body, err)
	}
}
