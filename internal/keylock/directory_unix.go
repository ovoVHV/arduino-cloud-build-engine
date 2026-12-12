//go:build linux || darwin || freebsd

package keylock

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

const CrossProcess = true

// Directory locks a stable inode shared by all processes, not a replaceable file.
func Directory(ctx context.Context, path string, exclusive bool) (func(), error) {
	mode := syscall.LOCK_SH
	if exclusive {
		mode = syscall.LOCK_EX
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	for {
		if err = ctx.Err(); err != nil {
			break
		}
		err = syscall.Flock(int(f.Fd()), mode|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(25 * time.Millisecond):
		}
	}
	_ = f.Close()
	return nil, err
}
