//go:build !linux

package bom

import "os"

func auditedFileStat(path string) (regular bool, size, mtimeNS int64, err error) {
	st, err := os.Stat(path)
	if err != nil {
		return false, 0, 0, err
	}
	return st.Mode().IsRegular(), st.Size(), st.ModTime().UnixNano(), nil
}

func sameAuditFile(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

type indexFile struct{}

func NewAuditBatch(string) *AuditBatch                         { return new(AuditBatch) }
func (b *AuditBatch) reuse(path string, st os.FileInfo) string { return "" }
func (b *AuditBatch) Save() error                              { return nil }

func stableAuditStamp(os.FileInfo, int64) bool { return false }
