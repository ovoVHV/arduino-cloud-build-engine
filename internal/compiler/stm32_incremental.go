package compiler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

const stm32EntryLimit = 12 << 20

// One private CLI workspace per invocation. Only successful builds may publish
// immutable objects, dependency indexes and fingerprints to the bounded LRU.
type stm32Session struct {
	store *unitStore
	key   [32]byte
	cache string
	files map[string]string
}

func (r *Runner) stm32Session(owner string, in *boards.NormalizedInput, cache string) *stm32Session {
	if !r.cfg.Incremental || !r.cfg.Sandbox.EnableBwrap || owner == "" || in.Spec.BaseFQBN != boards.BluePillF103C8 {
		return nil
	}
	env, ok := r.environment.Load(in.Spec.BaseFQBN)
	if !ok || env == "" {
		return nil
	}
	// Keep unrelated library graphs, menu choices, and header shadowing separate.
	// CLI re-runs discovery; this key is not a substitute for dependency checks.
	h := sha256.New()
	fmt.Fprintf(h, "stm32-cli-v1|%q|%q|%q", owner, env, in.FullFQBN)
	names := make([]string, 0, len(in.Files))
	for name := range in.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		src := in.Files[name]
		if strings.Contains(src, "__TIME__") || strings.Contains(src, "__DATE__") || strings.Contains(src, "__TIMESTAMP__") {
			return nil
		}
		fmt.Fprintf(h, "|file=%q", name)
		for _, match := range includeDirectiveRe.FindAllString(stripCComments(src), -1) {
			fmt.Fprintf(h, "|inc=%q", strings.TrimSpace(match))
		}
	}
	s := &stm32Session{store: &r.units, cache: cache, files: in.Files}
	copy(s.key[:], h.Sum(nil))
	return s
}

func (s *stm32Session) allowed(name string) bool {
	if !filepath.IsLocal(name) || filepath.Clean(name) != name {
		return false
	}
	parts := strings.Split(filepath.ToSlash(name), "/")
	if len(parts) < 3 {
		return false
	}
	if parts[0] == "cores" {
		return len(parts) == 3 && parts[2] == "core.a"
	}
	if parts[0] != "sketches" {
		return false
	}
	switch parts[2] {
	case "includes.cache", "libraries.cache", "build.options.json":
		return len(parts) == 3
	case "core", "libraries":
		if filepath.Base(name) == "objs.a" {
			// Only SDK archives, never the sketch or arbitrary third-party libraries.
			return (&bluePillSeed{wire: true}).sdkFile(name)
		}
		ext := filepath.Ext(name)
		return len(parts) >= 4 && (ext == ".o" || ext == ".d" || filepath.Base(name) == "core.a")
	case "sketch":
		if len(parts) != 4 {
			return false
		}
		src := stm32UnitName(parts[3])
		_, ok := s.files[src]
		return ok && (strings.HasSuffix(src, ".cpp") || strings.HasSuffix(src, ".c"))
	}
	return false
}

func stm32UnitName(base string) string {
	for _, suffix := range []string{".libsdetect.d", ".d", ".o"} {
		if strings.HasSuffix(base, suffix) {
			return strings.TrimSuffix(base, suffix)
		}
	}
	return ""
}

func (s *stm32Session) commit(ctx context.Context) {
	entry := &unitEntry{files: map[string]unitRecord{}, sources: map[string][32]byte{}}
	for name, src := range s.files {
		entry.sources[name] = sha256.Sum256([]byte(src))
	}
	count := 0
	err := filepath.WalkDir(s.cache, func(path string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		count++
		if count > 4096 {
			return fmt.Errorf("STM32 cache entry count exceeded")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if de.IsDir() {
			return nil
		}
		name, err := filepath.Rel(s.cache, path)
		if err != nil || !s.allowed(name) {
			return err
		}
		data, err := limitedRead(path, stm32EntryLimit-entry.bytes)
		if err != nil {
			return err
		}
		entry.files[name] = unitRecord{data, sha256.Sum256(data)}
		entry.bytes += len(data)
		return nil
	})
	if err == nil {
		s.store.putBounded(s.key, entry, stm32EntryLimit)
	}
}

func (s *stm32Session) restore() (bool, error) {
	if s == nil {
		return false, nil
	}
	entry := s.store.load(s.key)
	if entry == nil {
		return false, nil
	}
	var sketch string
	for name, record := range entry.files {
		if !s.allowed(name) || sha256.Sum256(record.data) != record.digest {
			return false, nil
		}
		if filepath.Base(name) == "build.options.json" {
			sketch = filepath.Join(filepath.Dir(name), "sketch")
		}
	}
	if sketch == "" {
		return false, nil
	}
	// SDK archives may bypass individual object checks. If a library or HAL
	// actually includes a changed project file, start with a clean workspace.
	var changed [][]byte
	for name, src := range s.files {
		if sha256.Sum256([]byte(src)) != entry.sources[name] {
			changed = append(changed, []byte("/"+name))
		}
	}
	for name, record := range entry.files {
		if filepath.Dir(name) != sketch && strings.HasSuffix(name, ".d") && mentionsChanged(record.data, changed) {
			return false, nil
		}
	}
	if err := s.materialize(entry, sketch, changed); err != nil {
		if err := os.RemoveAll(s.cache); err != nil {
			return false, err
		}
		return false, os.Mkdir(s.cache, 0755)
	}
	return true, nil
}

// Changed names start with '/'. A following filename character means a
// different dependency (e.g. Pulse.hpp vs Pulse.h). Keep other delimiters
// conservative, including continuations, CRLF and GCC phony targets.
func mentionsChanged(deps []byte, changed [][]byte) bool {
	for _, name := range changed {
		rest := deps
		for len(name) > 0 {
			i := bytes.Index(rest, name)
			if i < 0 {
				break
			}
			rest = rest[i+len(name):]
			if len(rest) == 0 || !(isIdentByte(rest[0]) || rest[0] == '.' || rest[0] == '-') {
				return true
			}
		}
	}
	return false
}

func (s *stm32Session) materialize(entry *unitEntry, sketch string, changed [][]byte) error {
	// CLI copies non-ino inputs with a #line prefix. Recreate only exact matches
	// from THIS request, before their objects. Changed files are created by CLI
	// afterwards, so their dependent objects are invalidated by GCC depfiles.
	unchanged := map[string]bool{}
	dir := filepath.Join(s.cache, sketch)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	for name, src := range s.files {
		if filepath.Ext(name) == ".ino" || sha256.Sum256([]byte(src)) != entry.sources[name] {
			continue
		}
		unchanged[name] = true
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#line 1 \"/work/sketch/"+name+"\"\n"+src), 0600); err != nil {
			return err
		}
	}
	for _, name := range stm32RestoreOrder(entry.files) {
		record := entry.files[name]
		if filepath.Dir(name) == sketch {
			src := stm32UnitName(filepath.Base(name))
			deps := entry.files[filepath.Join(sketch, src+".d")].data
			if !unchanged[src] || len(deps) == 0 || mentionsChanged(deps, changed) {
				continue
			}
		}
		dst := filepath.Join(s.cache, name)
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return err
		}
		if err := os.WriteFile(dst, record.data, 0600); err != nil {
			return err
		}
	}
	return nil
}
