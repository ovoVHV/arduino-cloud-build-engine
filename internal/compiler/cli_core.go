package compiler

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// Arduino CLI can invalidate a whole platform's core cache when additional
// precompiled libraries for other chips are installed. Accept only that case:
// newer sources, headers, settings, symlinks or unreadable paths disqualify it.
func onlyForeignArchivesNewer(platform, chip string, built time.Time) bool {
	found := false
	err := filepath.WalkDir(platform, func(path string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := de.Info()
		if err != nil || (!de.IsDir() && !info.Mode().IsRegular()) {
			return fs.ErrInvalid
		}
		if !info.ModTime().After(built) {
			return nil
		}
		rel, err := filepath.Rel(platform, path)
		if err != nil {
			return err
		}
		p := strings.Split(filepath.ToSlash(rel), "/")
		if len(p) < 3 || p[0] != "libraries" || p[2] != "src" {
			return fs.ErrInvalid
		}
		if de.IsDir() && len(p) == 3 {
			return nil
		}
		if len(p) < 4 || p[3] == chip {
			return fs.ErrInvalid
		}
		other, ok := boards.Lookup("esp32:esp32:" + p[3])
		if !ok || other.Chip != p[3] {
			return fs.ErrInvalid
		}
		if de.IsDir() && len(p) == 4 {
			return nil
		}
		if de.IsDir() || len(p) != 5 || p[4] != "lib"+p[1]+".a" {
			return fs.ErrInvalid
		}
		found = true
		return nil
	})
	return err == nil && found
}

// Use the exact archive linked by the audited default fast path. Keep its
// original cache key so CLI still decides whether it matches the build. Never
// change SDK files or publish user-built objects to the shared core directory.
func (r *Runner) stageCLICore(input *boards.NormalizedInput, platform, cache string) {
	spec := input.Spec
	if !spec.ArchPool.IsESP32() || input.FullFQBN != spec.BaseFQBN {
		return
	}
	if env, ok := r.environment.Load(spec.BaseFQBN); !ok || env == "" {
		return
	}
	prof, err := loadFastPathProfile(r.cfg.BaseDir, spec)
	if err != nil || prof.SchemaVersion != 2 || prof.FullFQBN != input.FullFQBN {
		return
	}
	root := filepath.Join(r.cfg.BaseDir, "precompiled-cores", "cores")
	prefix := strings.ReplaceAll(spec.BaseFQBN, ":", "_") + "_"
	var src string
	for _, arg := range prof.LinkArgs {
		if filepath.Base(arg) != "core.a" {
			continue
		}
		dir := filepath.Dir(arg)
		if src != "" || filepath.Dir(dir) != root || !strings.HasPrefix(filepath.Base(dir), prefix) {
			return
		}
		src = arg
	}
	st, err := os.Lstat(src)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > 8<<20 {
		return
	}
	if !onlyForeignArchivesNewer(platform, spec.Chip, st.ModTime()) {
		return
	}
	dst := filepath.Join(cache, "cores", filepath.Base(filepath.Dir(src)))
	if os.MkdirAll(dst, 0700) != nil {
		return
	}
	tmp := filepath.Join(dst, "core.tmp")
	if copyFileExact(src, tmp) == nil {
		_ = os.Rename(tmp, filepath.Join(dst, "core.a"))
	}
}
