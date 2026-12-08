//go:build !unix

package compiler

import "os"

func isProcessAlive(pid int) bool {
	return pid > 0 && pid == os.Getpid()
}
