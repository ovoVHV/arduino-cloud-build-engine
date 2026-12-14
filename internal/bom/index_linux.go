package bom

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Optional, short-lived, local Linux index for read-only SDK files. Bind to
// boot ID, inode and nanosecond ctime as well as size/mtime. Never use at runtime.
type indexFile struct{ Stamp, Hash string }
type diskIndex struct {
	Boot    string
	Created int64
	Files   map[string]indexFile
}

func auditStamp(st os.FileInfo) string {
	s := st.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%x:%x:%d:%d:%d:%d", s.Dev, s.Ino, s.Ctim.Sec, s.Ctim.Nsec, st.ModTime().UnixNano(), st.Size())
}
func indexPath(dir string) string {
	if !filepath.IsAbs(dir) {
		return ""
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return ""
	}
	return filepath.Join(dir, "audit-v1")
}
func NewAuditBatch(dir string) *AuditBatch {
	b := &AuditBatch{cutoff: time.Now().Unix() - 2}
	path := indexPath(dir)
	if path == "" {
		return b
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil || len(boot) == 0 {
		return b
	}
	now := time.Now().Unix()
	b.path = path
	b.boot = string(boot)
	b.created = now
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() > 32<<20 {
		return b
	}
	raw, e := os.ReadFile(path)
	if e != nil || len(raw) < 65 || fmt.Sprintf("%x", sha256.Sum256(raw[64:])) != string(raw[:64]) {
		return b
	}
	var idx diskIndex
	if json.Unmarshal(raw[64:], &idx) == nil && idx.Boot == b.boot && now >= idx.Created && now-idx.Created < 86400 {
		b.index = idx.Files
		b.created = idx.Created // frequent restarts must not renew the full-hash deadline
	}
	return b
}
func (b *AuditBatch) reuse(path string, st os.FileInfo) string {
	if !stableAuditStamp(st, b.cutoff) || st.Size() < 4096 || !st.Mode().IsRegular() {
		return ""
	}
	item, ok := b.index[path]
	if ok && item.Stamp == auditStamp(st) && len(item.Hash) == 64 {
		if _, err := hex.DecodeString(item.Hash); err == nil {
			return item.Hash
		}
	}
	return ""
}

func (b *AuditBatch) Save() error {
	if b.path == "" {
		return nil
	}
	idx := diskIndex{Boot: b.boot, Created: b.created, Files: make(map[string]indexFile)}
	b.entries.Range(func(key, v any) bool {
		item := v.(*auditedFile)
		if item.st != nil && item.st.Size() >= 4096 {
			idx.Files[key.(string)] = indexFile{auditStamp(item.st), item.digest}
		}
		return true
	})
	data, err := json.Marshal(idx)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(b.path), ".audit-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = fmt.Fprintf(f, "%x%s", sha256.Sum256(data), data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), b.path)
}
