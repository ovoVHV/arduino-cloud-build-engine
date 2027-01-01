//go:build !linux

package compiler

import "fmt"

func headRoom(string) bool { return false }

func verifyTmpfs(dir string) error {
	return fmt.Errorf("compiler RequireTmpfs is enabled, but tmpfs verification is only supported on Linux (TmpBase=%s)", dir)
}

func verifyTmpfsPathOrAncestor(dir string) error {
	return verifyTmpfs(dir)
}
