//go:build !linux

package bom

import "os"

func sameAuditFile(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

type indexFile struct{}

func NewAuditBatch(string) *AuditBatch                         { return new(AuditBatch) }
func (b *AuditBatch) reuse(path string, st os.FileInfo) string { return "" }
func (b *AuditBatch) Save() error                              { return nil }

func stableAuditStamp(os.FileInfo, int64) bool { return false }
