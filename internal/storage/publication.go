package storage

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/keylock"
)

// BeginPublication protects both old immutable objects reused by a job and new
// ones whose references will only become visible when CompleteJob commits.
func (s *LocalStore) BeginPublication(ctx context.Context) (func(), error) {
	return lockLocalStore(ctx, s.root, false)
}

// BeginSweep must cover the database snapshot, artifact sweep and BoM sweep.
func BeginSweep(ctx context.Context, root string) (func(), error) {
	return lockLocalStore(ctx, root, true)
}

// GC holds the entry gate while waiting for active publishers, so new jobs cannot starve it.
func lockLocalStore(ctx context.Context, root string, sweep bool) (func(), error) {
	if !keylock.CrossProcess {
		if sweep {
			return nil, errors.New("local GC requires cross-process directory locks on this platform")
		}
		return func() {}, nil
	}
	release, err := keylock.Directory(ctx, filepath.Join(root, ".tmp"), sweep)
	if err != nil {
		return nil, err
	}
	defer release()
	return keylock.Directory(ctx, root, sweep)
}
