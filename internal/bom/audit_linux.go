package bom

import (
	"os"
	"syscall"
)

func sameAuditFile(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && a.Sys().(*syscall.Stat_t).Ctim == b.Sys().(*syscall.Stat_t).Ctim
}

// Linux can coalesce two ctime updates within a clock tick. Never trust a
// metadata-only hit for files touched around the start of this audit.
func stableAuditStamp(st os.FileInfo, cutoff int64) bool {
	return cutoff > 0 && st.Sys().(*syscall.Stat_t).Ctim.Sec < cutoff
}
