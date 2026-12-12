//go:build linux || darwin || freebsd

package storage

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestPublicationExcludesConcurrentSweep(t *testing.T) {
	if root := os.Getenv("ACBE_GC_LOCK_TEST_DIR"); root != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		if _, err := BeginSweep(ctx, root); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("GC took snapshot during publication: %v", err)
		}
		return
	}
	root := t.TempDir()
	store, err := NewLocalStore(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	unlock, err := store.BeginPublication(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.BeginPublication(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPublicationExcludesConcurrentSweep$")
	cmd.Env = append(os.Environ(), "ACBE_GC_LOCK_TEST_DIR="+root)
	out, err := cmd.CombinedOutput()
	unlock()
	if err != nil {
		t.Fatalf("child: %v %s", err, out)
	}
	release, err := BeginSweep(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 75*time.Millisecond)
	defer stop()
	if _, err := store.BeginPublication(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("publication started during GC: %v", err)
	}
	release()
	after, err := store.BeginPublication(ctx)
	if err != nil {
		t.Fatal(err)
	}
	after()
}
