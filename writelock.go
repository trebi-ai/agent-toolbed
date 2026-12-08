package toolbed

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// lockWrites takes the write lock of the home: an advisory lock on path
// around one read-change-write of the config or the lock. It waits for
// another writer until ctx ends. The caller calls the func to release it.
func lockWrites(ctx context.Context, path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("write lock: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("write lock: %w", err)
	}
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for {
		ok, err := tryLock(f)
		if err != nil {
			_ = f.Close() // the lock error wins
			return nil, fmt.Errorf("write lock %s: %w", path, err)
		}
		if ok {
			return func() {
				_ = unlockFile(f) // the close releases the lock too
				_ = f.Close()     // nothing to report after the change
			}, nil
		}
		select {
		case <-ctx.Done():
			_ = f.Close() // the context error wins
			return nil, fmt.Errorf("write lock %s: another writer holds it: %w", path, ctx.Err())
		case <-t.C:
		}
	}
}
