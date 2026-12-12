package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The enrollment token is single-use, so a finished enrollment removes the
// token file it read and says so.
func TestFinishedEnrollmentRemovesItsTokenFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "enroll-token")
	if err := os.WriteFile(path, []byte("one-time-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	notice := removeSpentEnrollToken(path)
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("token file still there after enrollment: %v", err)
	}
	if notice != "Removed the used enrollment token file "+path+"\n" {
		t.Fatalf("notice = %q", notice)
	}
	if notice := removeSpentEnrollToken(path); notice != "" {
		t.Fatalf("a token file someone already removed is not news: %q", notice)
	}

	// A file the agent cannot remove is named with what to do about it.
	stuck := filepath.Join(dir, "stuck")
	if err := os.MkdirAll(filepath.Join(stuck, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	notice = removeSpentEnrollToken(stuck)
	if !strings.HasPrefix(notice, "The enrollment token in "+stuck+" is used up but could not be removed (") ||
		!strings.HasSuffix(notice, "). Delete it.\n") {
		t.Fatalf("notice = %q", notice)
	}
}
