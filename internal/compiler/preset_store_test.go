package compiler

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOLEDSeedIsIndependentAndAudited(t *testing.T) {
	root := t.TempDir()
	r := &Runner{cfg: RunnerConfig{BaseDir: root, PresetDir: filepath.Join(root, "seeds")}}
	const board = "esp32:esp32:esp32s3"
	r.BindEnvironment(board, "one")
	snapshot := func(name string, files []string) string {
		dir := filepath.Join(root, "libs", "esp32s3_"+name+"_abc")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if err := os.WriteFile(filepath.Join(dir, f), []byte(name), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.auxSeed("esp32s3", dir, true); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	pixel := snapshot("Adafruit_NeoPixel", pixelFiles)
	oled := snapshot("U8g2", oledFiles)
	r.BindEnvironment(board, "two")
	_ = r.auxSeed("esp32s3", oled, false)
	if _, err := os.Stat(oled); !os.IsNotExist(err) {
		t.Fatal("restored a stale SDK snapshot")
	}
	r.BindEnvironment(board, "one")
	for dir, file := range map[string]string{pixel: "libAdafruit_NeoPixel.a", oled: "libU8g2.a"} {
		_ = r.auxSeed("esp32s3", dir, false)
		if _, err := os.Stat(filepath.Join(dir, file)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStandardPresetWithoutSplitBase(t *testing.T) {
	const board = "esp32:esp32:esp32c3"
	root := t.TempDir()
	r := &Runner{cfg: RunnerConfig{BaseDir: root, PresetDir: filepath.Join(root, "private"), EnableFastPath: true}}
	r.BindEnvironment(board, "sdk")
	if !r.CanWarmPreset(board) || r.AllowsSplitLink(board) {
		t.Fatal("standard fast path should warm without split-link")
	}
	path, files := r.profileBundle("esp32c3")
	for _, name := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := saveBundle(path, "key", root, files); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(root, "restored")
	if !r.restorePreset("esp32c3", "key", dst) {
		t.Fatal("failed to restore a standard preset")
	}
	r.cfg.EnableSplitLink = true
	if r.restorePreset("esp32c3", "key", filepath.Join(root, "split")) {
		t.Fatal("accepted a standard-only preset as a verified split base")
	}
}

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
