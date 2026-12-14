package bom

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateIndexRevalidatesChangedFiles(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	f := filepath.Join(dir, "sdk")
	os.WriteFile(f, bytes.Repeat([]byte("a"), 4096), 0600)
	a := NewAuditBatch(dir)
	first, e := a.hashFileStrict(dir, f, "test", true)
	if e != nil {
		t.Fatal(e)
	}
	if e = a.Save(); e != nil {
		t.Fatal(e)
	}
	st, _ := os.Stat(f)
	b := NewAuditBatch(dir)
	if b.reuse(f, st) != "" {
		t.Fatal("recent files must be hashed again")
	}
	warm := NewAuditBatch(dir)
	warm.cutoff += 10 // simulate a later restart once ctime has settled
	if warm.reuse(f, st) != first.SHA256 {
		t.Fatal("warm miss")
	}
	os.WriteFile(f, bytes.Repeat([]byte("b"), 4096), 0600)
	os.Chtimes(f, st.ModTime(), st.ModTime())
	if _, err := a.hashFileStrict(dir, f, "test", true); err == nil {
		t.Fatal("same-size rewrite missed during audit")
	}
	changed, e := b.hashFileStrict(dir, f, "test", true)
	if e != nil || changed.SHA256 == first.SHA256 {
		t.Fatal("stale digest")
	}
	os.WriteFile(indexPath(dir), []byte("broken"), 0600)
	if len(NewAuditBatch(dir).index) > 0 {
		t.Fatal("accepted corrupt index")
	}
	os.Remove(f)
	if _, err := b.hashFileStrict(dir, f, "test", true); err == nil {
		t.Fatal("missing file accepted")
	}
}
