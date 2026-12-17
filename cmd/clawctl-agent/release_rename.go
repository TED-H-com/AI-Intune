package main

import (
	"context"
	"errors"
	"os"
	"time"
)

// releaseRenameWait is how long renameReleaseFolder keeps trying a move that
// Windows refused because a file in the folder was still open.
const releaseRenameWait = 30 * time.Second

// renameReleaseFolder moves a staged release folder into place, or an existing
// release aside, for the Node runtime, OpenClaw and AI CLI jobs. On Windows a
// file in the folder can stay open for a moment after the job's own checks are
// done with it, most often while an antivirus scanner reads a program a check
// has just run, and moving the folder then fails with "Access is denied" or a
// sharing violation. Those two errors are tried again for up to
// releaseRenameWait. Any other error, a destination that already exists, a
// job that is cancelled, and every error on Linux and macOS return at once.
func renameReleaseFolder(ctx context.Context, from, to string) error {
	return retryReleaseRename(ctx, from, to, os.Rename, releaseRenameTransient, sleepContext, releaseRenameWait)
}

func retryReleaseRename(ctx context.Context, from, to string,
	rename func(string, string) error, transient func(error) bool,
	sleep func(context.Context, time.Duration) error, wait time.Duration,
) error {
	delay := 25 * time.Millisecond
	var waited time.Duration
	for {
		err := rename(from, to)
		if err == nil || !transient(err) || waited >= wait {
			return err
		}
		// Windows also answers "Access is denied" when the destination
		// folder exists, which waiting does not change.
		if _, statErr := os.Lstat(to); !errors.Is(statErr, os.ErrNotExist) {
			return err
		}
		delay = min(delay, wait-waited)
		if sleepErr := sleep(ctx, delay); sleepErr != nil {
			return err
		}
		waited += delay
		delay = min(2*delay, time.Second)
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
