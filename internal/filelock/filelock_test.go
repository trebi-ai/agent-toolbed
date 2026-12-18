package filelock

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

func TestMain(m *testing.M) { fakebin.Main(m) }

func TestAcquireWaits(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "a.lock")
	first, err := Acquire(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan *Lock, 1)
	go func() {
		l, err := Acquire(context.Background(), path)
		if err != nil {
			t.Errorf("second acquire: %v", err)
			done <- nil
			return
		}
		done <- l
	}()
	select {
	case l := <-done:
		if l != nil {
			_ = l.Release() // test cleanup
		}
		t.Fatal("second acquire did not wait")
	case <-time.After(150 * time.Millisecond):
	}
	if err := first.Release(); err != nil {
		t.Fatal(err)
	}
	select {
	case l := <-done:
		if l == nil {
			t.Fatal("second acquire failed")
		}
		if err := l.Release(); err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second acquire did not finish after release")
	}
}

func TestAcquireContext(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "a.lock")
	first, err := Acquire(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Release() }() // test cleanup
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err = Acquire(ctx, path)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
}
