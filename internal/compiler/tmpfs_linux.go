//go:build linux

package compiler

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

const linuxTmpfsMagic = 0x01021994

func headRoom(dir string) bool {
	var st syscall.Statfs_t
	return syscall.Statfs(dir, &st) == nil && uint64(st.Type) == linuxTmpfsMagic &&
		st.Bavail*uint64(st.Bsize) >= 768<<20
}

// verifyTmpfs verifies that dir itself resides on a Linux tmpfs mount.
func verifyTmpfs(dir string) error {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return fmt.Errorf("statfs %s: %w", dir, err)
	}
	if uint64(st.Type) != linuxTmpfsMagic {
		return fmt.Errorf("compiler TmpBase %s is not mounted on tmpfs (fs magic=0x%x, expected 0x%x)", dir, uint64(st.Type), linuxTmpfsMagic)
	}
	return nil
}

// verifyTmpfsPathOrAncestor verifies dir if it exists, or its deepest existing ancestor otherwise.
func verifyTmpfsPathOrAncestor(dir string) error {
	cur := filepath.Clean(dir)
	for {
		if _, err := os.Stat(cur); err == nil {
			return verifyTmpfs(cur)
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("stat %s: %w", cur, err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return fmt.Errorf("cannot locate existing ancestor for TmpBase %s", dir)
		}
		cur = parent
	}
}
