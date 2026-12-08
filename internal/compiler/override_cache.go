package compiler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	// maxOverrideLibCacheBytes caps persistent custom-config library caches (e.g. per-student
	// TFT_eSPI User_Setup.h object files, ~150 KiB each -> holds ~1,700 distinct setups).
	maxOverrideLibCacheBytes int64 = 256 * 1024 * 1024
	minOverrideLibEvictAge         = 2 * time.Minute
)

// computeSketchHeadersHash hashes every .h/.hpp file in files (sorted deterministically)
// so editing sketch.ino hits cache while modifying User_Setup.h or any local header it
// includes immediately invalidates the override library cache entry.
func computeSketchHeadersHash(files map[string]string) string {
	var hdrs []string
	for name := range files {
		ext := strings.ToLower(filepath.Ext(name))
		if ext == ".h" || ext == ".hpp" || ext == ".hh" || ext == ".hxx" {
			hdrs = append(hdrs, name)
		}
	}
	sort.Strings(hdrs)
	h := sha256.New()
	for _, name := range hdrs {
		body := files[name]
		fmt.Fprintf(h, "%s:%d\n%s\n", name, len(body), body)
	}
	return hex.EncodeToString(h.Sum(nil))[:24]
}

type pendingOverrideCacheSave struct {
	lib          *LibraryInfo
	cacheParent  string
	finalDir     string
	cacheKey     string
	hostObjPaths []string
	relObjNames  []string
}

func (r *Runner) overrideLibCacheLocation(prof *FastPathProfile, lib *LibraryInfo, depHash, sketchHdrHash string) (parent, finalDir, cacheKey, extraBind string) {
	cacheRoot, needsExtraBind := r.resolveRuntimeCacheRoot()
	parent = filepath.Join(cacheRoot, "override-libs")
	kh := sha256.Sum256([]byte("ov1|" + profileCompileSignature(prof) + "|" + lib.Key + "|" + lib.ContentHash + "|" + depHash + "|" + sketchHdrHash))
	cacheKey = fmt.Sprintf("%s_%s_%s", prof.Chip, sanitizeCacheToken(lib.DirName), hex.EncodeToString(kh[:])[:20])
	finalDir = filepath.Join(parent, cacheKey)
	if needsExtraBind {
		extraBind = cacheRoot
	}
	return parent, finalDir, cacheKey, extraBind
}

func (r *Runner) lookupOverrideLibCache(prof *FastPathProfile, lib *LibraryInfo, depHash, sketchHdrHash string) (*CompiledLibraryArtifact, bool) {
	_, finalDir, _, extraBind := r.overrideLibCacheLocation(prof, lib, depHash, sketchHdrHash)
	art, ok := loadRuntimeLibArtifact(finalDir, lib, extraBind)
	if !ok {
		return nil, false
	}
	now := time.Now()
	_ = os.Chtimes(filepath.Join(finalDir, "meta.json"), now, now)
	return art, true
}

func saveOverrideLibCache(p pendingOverrideCacheSave) {
	if p.lib == nil || p.finalDir == "" || len(p.hostObjPaths) == 0 || len(p.hostObjPaths) != len(p.relObjNames) {
		return
	}
	if _, ok := loadRuntimeLibArtifact(p.finalDir, p.lib, ""); ok {
		return
	}
	if err := os.MkdirAll(p.cacheParent, 0o755); err != nil {
		return
	}
	stageDir := filepath.Join(p.cacheParent, ".stage_"+p.cacheKey+"_"+randomHex(6))
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return
	}
	defer os.RemoveAll(stageDir)

	meta := runtimeLibMeta{
		ContentHash: p.lib.ContentHash,
		DotALinkage: false,
	}
	for i, srcHost := range p.hostObjPaths {
		relName := p.relObjNames[i]
		if err := copyFileExact(srcHost, filepath.Join(stageDir, relName)); err != nil {
			return
		}
		meta.ObjFiles = append(meta.ObjFiles, filepath.Join(p.finalDir, relName))
	}
	metaBytes, err := json.MarshalIndent(&meta, "", "  ")
	if err != nil {
		return
	}
	if err := os.WriteFile(filepath.Join(stageDir, "meta.json"), metaBytes, 0o644); err != nil {
		return
	}
	if err := os.Rename(stageDir, p.finalDir); err != nil {
		return
	}
	pruneOverrideLibCacheLRU(p.cacheParent, maxOverrideLibCacheBytes, p.cacheKey)
}

func pruneOverrideLibCacheLRU(parent string, maxBytes int64, keepDirName string) {
	if maxBytes <= 0 {
		return
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	type diskEnt struct {
		name  string
		path  string
		size  int64
		mtime time.Time
	}
	var items []diskEnt
	var total int64
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dir := filepath.Join(parent, e.Name())
		var sz int64
		var mt time.Time
		if sub, err := os.ReadDir(dir); err == nil {
			for _, f := range sub {
				if fi, err := f.Info(); err == nil && !fi.IsDir() {
					sz += fi.Size()
					if fi.ModTime().After(mt) {
						mt = fi.ModTime()
					}
				}
			}
		}
		total += sz
		items = append(items, diskEnt{name: e.Name(), path: dir, size: sz, mtime: mt})
	}
	if total <= maxBytes {
		return
	}
	sort.Slice(items, func(i, j int) bool { return items[i].mtime.Before(items[j].mtime) })
	cutoff := time.Now().Add(-minOverrideLibEvictAge)
	for _, it := range items {
		if total <= maxBytes {
			break
		}
		if it.name == keepDirName || it.mtime.After(cutoff) {
			continue
		}
		if err := os.RemoveAll(it.path); err == nil {
			total -= it.size
		}
	}
}
