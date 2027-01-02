package compiler

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestCacheReadRejectsUnstableFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record")
	write := func(p string, n int) {
		t.Helper()
		if err := os.WriteFile(p, bytes.Repeat([]byte{42}, n), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(path, 256)
	if b, err := limitedRead(path, 256); err != nil || len(b) != 256 || cap(b) != len(b) {
		t.Fatalf("exact-size read: %d/%d %v", len(b), cap(b), err)
	}
	if _, err := limitedRead(path, 255); err == nil {
		t.Fatal("accepted oversized record")
	}
	for _, size := range []int{255, 257, 256} {
		write(path, 256)
		st, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if size == 256 {
			if err := os.Rename(path, path+".old"); err != nil {
				t.Fatal(err)
			}
		}
		write(path, size)
		if err := os.Chtimes(path, st.ModTime(), st.ModTime()); err != nil {
			t.Fatal(err)
		}
		if _, err := readSizedFile(path, st); err == nil {
			t.Fatalf("accepted changed file of size %d", size)
		}
	}
}
