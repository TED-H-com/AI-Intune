package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var errStillOpen = errors.New("a file in the folder is still open")

func stillOpen(err error) bool { return errors.Is(err, errStillOpen) }

type renameScript struct {
	failures int
	err      error
	calls    int
	slept    []time.Duration
}

func (s *renameScript) rename(string, string) error {
	s.calls++
	if s.calls <= s.failures {
		return s.err
	}
	return nil
}

func (s *renameScript) sleep(_ context.Context, d time.Duration) error {
	s.slept = append(s.slept, d)
	return nil
}

func TestReleaseRenameRetriesAFolderWindowsStillHolds(t *testing.T) {
	to := filepath.Join(t.TempDir(), "22.24.0")
	s := &renameScript{failures: 3, err: errStillOpen}
	if err := retryReleaseRename(context.Background(), "payload", to, s.rename, stillOpen, s.sleep, time.Minute); err != nil {
		t.Fatalf("rename after the file closed: %v", err)
	}
	if s.calls != 4 {
		t.Fatalf("rename tried %d times, want 4", s.calls)
	}
	want := []time.Duration{25 * time.Millisecond, 50 * time.Millisecond, 100 * time.Millisecond}
	if len(s.slept) != len(want) {
		t.Fatalf("slept %v, want %v", s.slept, want)
	}
	for i := range want {
		if s.slept[i] != want[i] {
			t.Fatalf("slept %v, want %v", s.slept, want)
		}
	}
}

func TestReleaseRenameGivesUpAfterItsWait(t *testing.T) {
	to := filepath.Join(t.TempDir(), "22.24.0")
	s := &renameScript{failures: 1 << 30, err: errStillOpen}
	err := retryReleaseRename(context.Background(), "payload", to, s.rename, stillOpen, s.sleep, 3*time.Second)
	if !errors.Is(err, errStillOpen) {
		t.Fatalf("err = %v, want the rename's own error", err)
	}
	var total time.Duration
	for _, d := range s.slept {
		if d > time.Second {
			t.Fatalf("one pause of %v, want at most 1s", d)
		}
		total += d
	}
	if total != 3*time.Second {
		t.Fatalf("waited %v in all, want exactly 3s", total)
	}
}

func TestReleaseRenameReturnsOtherErrorsAtOnce(t *testing.T) {
	to := filepath.Join(t.TempDir(), "22.24.0")
	other := errors.New("disk full")
	s := &renameScript{failures: 1, err: other}
	if err := retryReleaseRename(context.Background(), "payload", to, s.rename, stillOpen, s.sleep, time.Minute); !errors.Is(err, other) {
		t.Fatalf("err = %v, want %v", err, other)
	}
	if s.calls != 1 || len(s.slept) != 0 {
		t.Fatalf("calls=%d slept=%v, want one try and no wait", s.calls, s.slept)
	}
}

func TestReleaseRenameDoesNotWaitWhenTheDestinationExists(t *testing.T) {
	to := filepath.Join(t.TempDir(), "22.24.0")
	if err := os.Mkdir(to, 0o700); err != nil {
		t.Fatal(err)
	}
	s := &renameScript{failures: 1, err: errStillOpen}
	if err := retryReleaseRename(context.Background(), "payload", to, s.rename, stillOpen, s.sleep, time.Minute); !errors.Is(err, errStillOpen) {
		t.Fatalf("err = %v, want the rename's own error", err)
	}
	if s.calls != 1 || len(s.slept) != 0 {
		t.Fatalf("calls=%d slept=%v, want one try and no wait", s.calls, s.slept)
	}
}

func TestReleaseRenameStopsWhenTheJobIsCancelled(t *testing.T) {
	to := filepath.Join(t.TempDir(), "22.24.0")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := &renameScript{failures: 1 << 30, err: errStillOpen}
	err := retryReleaseRename(ctx, "payload", to, s.rename, stillOpen, sleepContext, time.Minute)
	if !errors.Is(err, errStillOpen) || s.calls != 1 {
		t.Fatalf("err=%v calls=%d, want the rename's own error after one try", err, s.calls)
	}
}
