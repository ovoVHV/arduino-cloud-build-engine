package compiler

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func makeSealedTier(t *testing.T, root string) string {
	t.Helper()
	dir := filepath.Join(root, "core")
	if e := os.MkdirAll(dir, 0755); e != nil {
		t.Fatal(e)
	}
	for _, n := range splitAssets[1:] {
		if e := os.WriteFile(filepath.Join(dir, n), []byte("ab"), 0644); e != nil {
			t.Fatal(e)
		}
	}
	m := SplitLinkBaseMeta{SchemaVersion: 1, Chip: "esp32", Tier: "core", IROMSegIdx: 1, SymELFPath: filepath.Join(dir, "base.sym.elf"),
		BaseSegsSHA: fmt.Sprintf("%x", sha256.Sum256([]byte("ab"))), BaseSegsPath: filepath.Join(dir, "base_segments.bin"),
		OverlayLDPath: filepath.Join(dir, "overlay.ld"), OverlayObj: filepath.Join(dir, "overlay_entry.o"),
		Segments: []SplitLinkSegmentDesc{{Length: 1}, {Offset: 1, Length: 1}}}
	b, _ := json.Marshal(m)
	if e := os.WriteFile(filepath.Join(dir, "meta.json"), b, 0644); e != nil {
		t.Fatal(e)
	}
	if e := sealSplitBase(dir); e != nil {
		t.Fatal(e)
	}
	return dir
}
func TestSplitIntegrityWarmTamperAndRecovery(t *testing.T) {
	for _, name := range append(splitAssets[:], "integrity.json") {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "profiles", "esp32_aaaaaaaaaaaaaaaa", "split")
			dir := makeSealedTier(t, root)
			load := func() error { _, err := loadSplitLinkBaseEntryFromDir(root, "esp32", "core"); return err }
			if e := load(); e != nil {
				t.Fatal(e)
			}
			file := filepath.Join(dir, name)
			raw, _ := os.ReadFile(file)
			st, _ := os.Stat(file)
			raw[len(raw)/2] ^= 1
			if err := os.WriteFile(file, raw, 0644); err != nil {
				t.Fatal(err)
			}
			os.Chtimes(file, st.ModTime(), st.ModTime())
			if load() == nil {
				t.Fatal("accepted damaged warm asset")
			}
			if ok, e := prepareSplitRebuild(root, "esp32", "core"); !ok || e != nil {
				t.Fatal(ok, e)
			}
			if _, e := os.Stat(dir); !os.IsNotExist(e) {
				t.Fatal("did not quarantine")
			}
			makeSealedTier(t, root)
			if e := load(); e != nil {
				t.Fatal(e)
			}
			if ok, e := prepareSplitRebuild(root, "esp32", "core"); ok || e != nil {
				t.Fatal("healthy replacement lost")
			}
		})
	}
}
func TestNoUnsignedDynamicOrMalformedBase(t *testing.T) {
	root := filepath.Join(t.TempDir(), "profiles", "esp32_aaaaaaaaaaaaaaaa", "split")
	dir := makeSealedTier(t, root)
	os.Remove(filepath.Join(dir, "integrity.json"))
	if _, err := loadSplitLinkBaseEntryFromDir(root, "esp32", "core"); err == nil {
		t.Fatal("unsealed dynamic tier")
	}
	if ok, err := prepareSplitRebuild(filepath.Join(t.TempDir(), "static", "split"), "esp32", "core"); ok || err == nil {
		t.Fatal("static path modified")
	}
}
