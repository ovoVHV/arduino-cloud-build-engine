package cache

import (
	"fmt"
	"os"
	"syscall"
)

// A directory flock covers the runtime tree, including readers in another worker.
// Sweeps never wait behind a compiler or block a queued reader waiting for a writer.
func lock(root string, exclusive bool) (func(), error) {
	f, err := os.Open(root)
	if err != nil {
		return nil, err
	}
	op := syscall.LOCK_SH
	if exclusive {
		op = syscall.LOCK_EX | syscall.LOCK_NB
	}
	if err = syscall.Flock(int(f.Fd()), op); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}
func usage(root string) (int, int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(root, &st); err != nil {
		return 0, 0, err
	}
	used := int64(st.Blocks - st.Bfree)
	total := used + int64(st.Bavail)
	if total <= 0 {
		return 0, 0, fmt.Errorf("no usable volume")
	}
	return int(100 * used / total), (used - total*74/100) * st.Bsize, nil
}
