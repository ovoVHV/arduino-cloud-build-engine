package compiler

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPrivatePresetAtomicRestore(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "source")
	path := filepath.Join(root, "private", "preset")
	dst := filepath.Join(root, "recovered")
	for _, name := range presetFiles {
		if name == "file_opts" {
			continue
		}
		p := filepath.Join(src, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		data := []byte(name)
		if name == "build_opt.h" {
			data = nil
		}
		if err := os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := saveBundle(path, "expected", src, presetFiles); err != nil {
		t.Fatal(err)
	}
	if restoreBundle(path, "stale", dst, presetFiles) {
		t.Fatal("different environment accepted")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)-1] ^= 1
	if err = os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	if restoreBundle(path, "expected", dst, presetFiles) {
		t.Fatal("corrupt seed accepted")
	}
	if _, err = os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("published partial files")
	}
	if err := saveBundle(path, "expected", src, presetFiles); err != nil {
		t.Fatal(err)
	}
	if !restoreBundle(path, "expected", dst, presetFiles) {
		t.Fatal("failed to restore")
	}
	if restoreBundle(path, "expected", dst, presetFiles) {
		t.Fatal("overwrote runtime directory")
	}
	for _, name := range presetFiles {
		a, err1 := os.ReadFile(filepath.Join(src, name))
		b, err2 := os.ReadFile(filepath.Join(dst, name))
		if !bytes.Equal(a, b) || os.IsNotExist(err1) != os.IsNotExist(err2) {
			t.Fatal(name)
		}
	}
}

func TestUnitMemoryBoundAndExpiry(t *testing.T) {
	var s unitStore
	for i := 0; i < 90; i++ {
		s.put([32]byte{byte(i)}, &unitEntry{bytes: unitLimit})
	}
	if s.bytes > unitBudget || len(s.entries) > unitBudget/unitLimit {
		t.Fatal("unbounded results")
	}
	k := [32]byte{99}
	s.put(k, &unitEntry{bytes: 1})
	s.entries[k].last = time.Now().Add(-time.Hour)
	if s.load(k) != nil {
		t.Fatal("expired result")
	}
}
