package bom

import (
	"fmt"
	"os"
	"sync"
)

// AuditBatch shares immutable file digests within a startup audit and optionally across a verified Linux restart.
// Runtime drift checks and independent audits always hash again.
type AuditBatch struct {
	entries         sync.Map
	path, boot      string
	created, cutoff int64
	index           map[string]indexFile
}
type auditedFile struct {
	mu     sync.Mutex
	st     os.FileInfo
	digest string
}

func (b *AuditBatch) hashFileStrict(base, path, role string, required bool) (FileEntry, error) {
	if b == nil {
		return hashFileStrict(base, path, role, required)
	}
	v, _ := b.entries.LoadOrStore(path, &auditedFile{})
	item := v.(*auditedFile)
	item.mu.Lock()
	defer item.mu.Unlock()
	st, err := os.Stat(path)
	if err != nil {
		return FileEntry{}, err
	}
	if required && st.Size() == 0 {
		return FileEntry{}, fmt.Errorf("empty required file %s", path)
	}
	if item.st == nil {
		if digest := b.reuse(path, st); digest != "" {
			item.st = st
			item.digest = digest
		}
	}
	if item.st != nil {
		if !sameAuditFile(item.st, st) {
			return FileEntry{}, fmt.Errorf("asset changed during audit: %s", path)
		}
		if !stableAuditStamp(st, b.cutoff) {
			checked, e := hashFileStrict(base, path, role, required)
			if e != nil {
				return FileEntry{}, e
			}
			if checked.SHA256 != item.digest {
				return FileEntry{}, fmt.Errorf("asset changed during audit: %s", path)
			}
			return checked, nil
		}
		rel, e := relSlash(base, path)
		return FileEntry{Role: role, Path: rel, Size: st.Size(), SHA256: item.digest}, e
	}
	fe, err := hashFileStrict(base, path, role, required)
	if err != nil {
		return fe, err
	}
	after, err := os.Stat(path)
	if err != nil || !sameAuditFile(st, after) || fe.Size != after.Size() {
		return FileEntry{}, fmt.Errorf("unstable audit file %s", path)
	}
	item.st = after
	item.digest = fe.SHA256
	return fe, nil
}
