package compiler

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

var splitAssets = [...]string{"meta.json", "base.sym.elf", "base_segments.bin", "overlay.ld", "overlay_entry.o"}

// Only a freshly built staging directory may be sealed. Never bless an old cache on first read.
func sealSplitBase(dir string) error {
	sums := make(map[string]string)
	for _, name := range splitAssets {
		data, err := splitFile(dir, name)
		if err != nil {
			return err
		}
		sums[name] = fmt.Sprintf("%x", sha256.Sum256(data))
	}
	b, err := json.Marshal(sums)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "integrity.json"), b, 0644)
}

func splitFile(dir, name string) ([]byte, error) {
	path := filepath.Join(dir, name)
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() == 0 || fi.Size() > 32<<20 {
		return nil, fmt.Errorf("invalid split asset %s", name)
	}
	return os.ReadFile(path)
}

func isDynamicRoot(root string) bool {
	return filepath.Base(root) == "split" && filepath.Base(filepath.Dir(filepath.Dir(root))) == "profiles"
}

// Read and verify the exact bytes used by the linker, including on a warm cache hit.
// Old offline sets are already covered by the worker's immutable environment BoM.
func readSplitBase(root, tier string) ([]byte, []byte, string, error) {
	dir := filepath.Join(root, tier)
	for _, p := range []string{root, dir} {
		if fi, e := os.Lstat(p); e != nil || !fi.IsDir() {
			return nil, nil, "", fmt.Errorf("missing split directory %s", p)
		}
	}
	seal, err := splitFile(dir, "integrity.json")
	var sums map[string]string
	if !isDynamicRoot(root) && os.IsNotExist(err) {
		// Only legacy static environments can lack a sidecar.
	} else if err != nil || json.Unmarshal(seal, &sums) != nil || len(sums) != len(splitAssets) {
		return nil, nil, "", fmt.Errorf("missing or malformed split integrity manifest")
	}
	var raw, blob []byte
	h := sha256.New()
	for _, name := range splitAssets {
		data, e := splitFile(dir, name)
		if e != nil {
			return nil, nil, "", e
		}
		sum := sha256.Sum256(data)
		if sums != nil && sums[name] != fmt.Sprintf("%x", sum) {
			return nil, nil, "", fmt.Errorf("split checksum mismatch: %s", name)
		}
		h.Write(sum[:])
		switch name {
		case "meta.json":
			raw = data
		case "base_segments.bin":
			blob = data
		}
	}
	return raw, blob, fmt.Sprintf("%x", h.Sum(nil)), nil
}

// Called by the single-flight builder, never by a reader. Quarantine with a rename
// before publishing the new generation. Offline bases must never be modified.
func prepareSplitRebuild(root, chip, tier string) (bool, error) {
	if !isDynamicRoot(root) {
		return false, fmt.Errorf("refuse to rebuild outside profiles")
	}
	if _, ok := getDynSplitTierSpec(tier); !ok {
		return false, fmt.Errorf("invalid tier")
	}
	dir := filepath.Join(root, tier)
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	if _, err := loadSplitLinkBaseEntryFromDir(root, chip, tier); err == nil {
		return false, nil
	}
	if fi, err := os.Lstat(root); err != nil || !fi.IsDir() {
		return false, fmt.Errorf("invalid split root")
	}
	dst := filepath.Join(root, fmt.Sprintf(".corrupt-%s-%d", tier, time.Now().UnixNano()))
	if err := os.Rename(dir, dst); err != nil {
		return false, err
	}
	invalidateSplitTierListCache(root)
	return true, nil
}
