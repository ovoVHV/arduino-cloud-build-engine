package bom

import (
	"os"
	"syscall"
)

// Keep the stat buffer on the stack during the per-job scan of the entire SDK.
func auditedFileStat(path string) (regular bool, size, mtimeNS int64, err error) {
	var st syscall.Stat_t
	for {
		err = syscall.Stat(path, &st)
		if err != syscall.EINTR {
			break
		}
	}
	return st.Mode&syscall.S_IFMT == syscall.S_IFREG, st.Size, st.Mtim.Nano(), err
}

func sameAuditFile(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && a.Sys().(*syscall.Stat_t).Ctim == b.Sys().(*syscall.Stat_t).Ctim
}

// Linux can coalesce two ctime updates within a clock tick. Never trust a
// metadata-only hit for files touched around the start of this audit.
func stableAuditStamp(st os.FileInfo, cutoff int64) bool {
	return cutoff > 0 && st.Sys().(*syscall.Stat_t).Ctim.Sec < cutoff
}
