package compiler

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// Keep only ccache result records, never manifests or input files. Each
// invocation gets a private copy under /work. No shared writable sandbox mount.
const (
	unitLimit  = 4 << 20
	unitBudget = 32 << 20
	// A default ESP32 CLI rebuild alone can produce 62 core objects. Leave
	// room for the sketch, libraries and edits without raising byte budgets.
	unitRecords  = 128
	minSoloBytes = 8 << 10
)

var recordName = regexp.MustCompile(`^(?:[0-9a-f]/){1,7}[a-z0-9]{12,64}R$`)

type unitRecord struct {
	data   []byte
	digest [32]byte
}
type unitEntry struct {
	files   map[string]unitRecord
	used    map[string]time.Time // ccache result mtimes, not the time of the sandbox copy
	sources map[string][32]byte  // STM32 source fingerprints, never source contents
	bytes   int
	last    time.Time
}
type unitStore struct {
	mu      sync.Mutex
	entries map[[32]byte]*unitEntry
	bytes   int
}
type unitSession struct {
	store *unitStore
	scope [32]byte
	dir   string
	seq   int
}

func (s *unitStore) load(key [32]byte) *unitEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.entries {
		if time.Since(v.last) > 20*time.Minute {
			s.bytes -= v.bytes
			delete(s.entries, k)
		}
	}
	v := s.entries[key]
	if v != nil {
		v.last = time.Now()
	}
	return v
}
func (s *unitStore) put(key [32]byte, e *unitEntry) {
	s.putBounded(key, e, unitLimit)
}

func (s *unitStore) putBounded(key [32]byte, e *unitEntry, limit int) {
	if e.bytes <= 0 || e.bytes > limit || e.bytes > unitBudget {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries == nil {
		s.entries = make(map[[32]byte]*unitEntry)
	}
	if old := s.entries[key]; old != nil {
		s.bytes -= old.bytes
		delete(s.entries, key)
	}
	for s.bytes+e.bytes > unitBudget || len(s.entries) >= 64 {
		var oldest [32]byte
		var first time.Time
		for k, item := range s.entries {
			if first.IsZero() || item.last.Before(first) {
				oldest = k
				first = item.last
			}
		}
		s.bytes -= s.entries[oldest].bytes
		delete(s.entries, oldest)
	}
	e.last = time.Now()
	s.entries[key] = e
	s.bytes += e.bytes
}

// Follow the actual compiler profile. Upload and packaging options change
// neither the compiler input nor the objects, but must still affect packaging.
func unitScope(owner, env string, input *boards.NormalizedInput) [32]byte {
	opts, _ := splitBoardOptions(input.Spec.Chip, input.BoardOptions)
	return sha256.Sum256([]byte(fmt.Sprintf("units-v2|%q|%q|%q|%q", owner, env, input.Spec.BaseFQBN, opts)))
}

// Arduino merges all .ino tabs and includes local headers in one translation
// unit. A large project can therefore have no extra .c or .cpp files at all.
func cacheSoloSketch(files map[string]string, pch string) bool {
	if pch != "" {
		return false
	}
	size := 0
	for _, src := range files {
		size += len(src)
		if size >= minSoloBytes {
			return true
		}
	}
	return false
}

func (r *Runner) beginUnits(in CompileInput, jobDir string, count int) *unitSession {
	if !r.cfg.Incremental || !r.cfg.Sandbox.EnableBwrap || in.OwnerID == "" || count == 0 || in.StandardLink {
		return nil
	}
	value, _ := r.environment.Load(in.Input.Spec.BaseFQBN)
	env, ok := value.(string)
	if !ok || env == "" {
		return nil
	}
	if st, err := os.Stat("/usr/bin/ccache"); err != nil || !st.Mode().IsRegular() || st.Mode()&0111 == 0 {
		return nil
	}
	key := unitScope(in.OwnerID, env, in.Input)
	dir := filepath.Join(jobDir, ".units-"+randomHex(5))
	if os.Mkdir(dir, 0700) != nil {
		return nil
	}
	u := &unitSession{store: &r.units, scope: key, dir: dir}
	if e := u.store.load(key); e != nil {
		u.restoreEntry(e)
	} else if in.Input.Spec.ArchPool == boards.PoolExtended {
		u.restoreEntry(r.variantSeedFor(in.Input, env))
	}
	return u
}

func (u *unitSession) restore() {
	u.restoreEntry(u.store.load(u.scope))
}

func (u *unitSession) restoreEntry(e *unitEntry) {
	if e == nil {
		return
	}
	for name, v := range e.files {
		if !recordName.MatchString(name) || sha256.Sum256(v.data) != v.digest {
			continue
		}
		path := filepath.Join(u.dir, name)
		if os.MkdirAll(filepath.Dir(path), 0700) != nil || os.WriteFile(path, v.data, 0600) != nil {
			continue
		}
		if used := e.used[name]; !used.IsZero() {
			_ = os.Chtimes(path, used, used)
		}
	}
}

// Keep the direct compiler path for PCH builds. Caching a precompiled header
// would require relaxing ccache's checks on time macros and definitions.
func (u *unitSession) sketchCommand(bin string, args []string, pchHeader string) string {
	if pchHeader != "" {
		return formatShellCmd(bin, args)
	}
	return u.command(bin, args)
}

func (u *unitSession) command(bin string, args []string) string {
	raw := formatShellCmd(bin, args)
	if u == nil {
		return raw
	}
	// The fast path knows its commands in advance and can keep stats separate.
	u.seq++
	return u.prefix(fmt.Sprintf("hits.%d", u.seq)) + raw
}

func (u *unitSession) prefix(stats string) string {
	dir := "/work/" + filepath.Base(u.dir)
	// Force preprocessing on each lookup, including changes to transitive
	// headers and compiler-defined macros. Do not relax PCH or timestamp checks.
	return fmt.Sprintf("env -u CCACHE_DISABLE CCACHE_CONFIGPATH=/dev/null CCACHE_NODIRECT=1 CCACHE_DIR=%s CCACHE_TEMPDIR=/tmp CCACHE_STATSLOG=%s/%s /usr/bin/ccache ",
		dir, dir, stats)
}

func (u *unitSession) commit() int {
	if u == nil {
		return 0
	}
	// ccache touches hits. Prefer them and new results over stale revisions;
	// applying the budget in WalkDir order pins lexically early hashes forever.
	type candidate struct {
		name string
		used time.Time
		info os.FileInfo
	}
	var results []candidate
	now := time.Now()
	n := 0
	_ = filepath.WalkDir(u.dir, func(path string, de os.DirEntry, err error) error {
		n++
		if n > 8*unitRecords {
			return filepath.SkipAll
		}
		if err != nil || !de.Type().IsRegular() {
			return nil
		}
		name, err := filepath.Rel(u.dir, path)
		name = filepath.ToSlash(name)
		if err != nil || !recordName.MatchString(name) {
			return nil
		}
		if info, err := de.Info(); err == nil && info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= unitLimit {
			used := info.ModTime()
			if used.After(now) {
				used = now
			}
			results = append(results, candidate{name, used, info})
		}
		return nil
	})
	sort.SliceStable(results, func(i, j int) bool { return results[i].used.After(results[j].used) })
	e := &unitEntry{files: map[string]unitRecord{}, used: map[string]time.Time{}}
	for _, result := range results {
		if len(e.files) >= unitRecords || e.bytes == unitLimit {
			break
		}
		if result.info.Size() > int64(unitLimit-e.bytes) {
			continue
		}
		b, err := readSizedFile(filepath.Join(u.dir, result.name), result.info)
		if err == nil && len(b) > 0 {
			e.files[result.name] = unitRecord{b, sha256.Sum256(b)}
			e.used[result.name] = result.used
			e.bytes += len(b)
		}
	}
	u.store.put(u.scope, e)
	hits := 0
	if matches, _ := filepath.Glob(filepath.Join(u.dir, "hits.*")); len(matches) > 0 {
		for _, m := range matches {
			stats, _ := limitedRead(m, 65536)
			hits += strings.Count(string(stats), "preprocessed_cache_hit")
		}
	} else {
		// The CLI schedules its own commands; count only completed cache lookups.
		stats, _ := limitedRead(filepath.Join(u.dir, "hits"), 65536)
		for _, line := range strings.Split(string(stats), "\n") {
			switch line {
			case "preprocessed_cache_hit":
				hits++
				u.seq++
			case "cache_miss":
				u.seq++
			}
		}
	}
	return hits
}
