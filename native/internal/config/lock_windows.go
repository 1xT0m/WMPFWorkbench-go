//go:build windows

package config

import (
	"context"
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

func lockFile(ctx context.Context, path string) (func(), error) {
	file, err := openLockFile(ctx, path)
	if err != nil {
		return nil, err
	}
	var overlap windows.Overlapped
	for {
		err = windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &overlap)
		if err == nil {
			return func() { windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &overlap); file.Close() }, nil
		}
		if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			file.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			file.Close()
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// openLockFile retries creation because Windows briefly reports "Access is
// denied" when several goroutines create the same lock file at once (sharing
// and AV scanners both cause transient denials on the first open).
func openLockFile(ctx context.Context, path string) (*os.File, error) {
	var lastErr error
	for attempt := 0; attempt < 100; attempt++ {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
		if err == nil {
			return file, nil
		}
		lastErr = err
		if !isTransientOpenError(err) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	return nil, lastErr
}

// isTransientOpenError reports denials that a short retry can clear.
func isTransientOpenError(err error) bool {
	return errors.Is(err, os.ErrPermission) ||
		errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_ACCESS_DENIED)
}
