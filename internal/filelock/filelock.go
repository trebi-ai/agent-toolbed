// Package filelock takes advisory file locks around short read-change-write
// sections of one file. A second caller waits for the first until its
// context ends.
package filelock

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Lock is one held advisory lock on a file.
type Lock struct {
	f    *os.File
	path string
}

// Acquire locks path and gives the lock. It makes the parent folder with
// mode 0700 and the file with mode 0600. It waits for another holder until
// ctx ends.
func Acquire(ctx context.Context, path string) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for {
		ok, err := tryLock(f)
		if err != nil {
			_ = f.Close() // the lock error wins
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		if ok {
			return &Lock{f: f, path: path}, nil
		}
		select {
		case <-ctx.Done():
			_ = f.Close() // the context error wins
			return nil, fmt.Errorf("lock %s: another writer holds it: %w", path, ctx.Err())
		case <-t.C:
		}
	}
}

// Release unlocks the file and closes it.
func (l *Lock) Release() error {
	unlockErr := unlockFile(l.f)
	closeErr := l.f.Close()
	if unlockErr != nil {
		return fmt.Errorf("unlock %s: %w", l.path, unlockErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close %s: %w", l.path, closeErr)
	}
	return nil
}
