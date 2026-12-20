//go:build linux

package main

import "syscall"

func readFSUsage(path string) (usedPct float64, usedMB int) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil || st.Blocks == 0 {
		return 0, 0
	}
	total := uint64(st.Blocks) * uint64(st.Bsize)
	avail := uint64(st.Bavail) * uint64(st.Bsize)
	if total == 0 {
		return 0, 0
	}
	used := uint64(0)
	if total > avail {
		used = total - avail
	}
	return float64(used) * 100.0 / float64(total), int(used / (1024 * 1024))
}
