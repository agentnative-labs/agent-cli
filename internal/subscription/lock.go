package subscription

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const (
	lockDirMode  = 0o700
	lockFileMode = 0o600
	lockPoll     = 50 * time.Millisecond
	lockSuffix   = ".lock"
)

// lockRecord serialises every write of the record stored under name: refreshes, sign-ins
// and sign-outs, in this process and in others.
func lockRecord(ctx context.Context, dir, name string) (unlock func(), err error) {
	return lockFile(ctx, filepath.Join(dir, name+lockSuffix))
}

// lockFile takes an exclusive advisory lock on path, polling so ctx can end the wait.
// flock locks belong to the open file, so two opens in one process exclude each other too.
func lockFile(ctx context.Context, path string) (unlock func(), err error) {
	if err := os.MkdirAll(filepath.Dir(path), lockDirMode); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, lockFileMode)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			_ = f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(lockPoll):
		}
	}
}
