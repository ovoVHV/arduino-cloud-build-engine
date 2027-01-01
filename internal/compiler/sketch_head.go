package compiler

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

// A shared PCH cannot be moved ahead of a sketch-local include. Instead,
// snapshot exactly the leading includes, in order, in a private tmpfs entry.
const (
	headMaxBytes = 128 << 20
	headTTL      = 10 * time.Minute
	headCPP      = "/work/sketch/sketch.ino.cpp"
	headObject   = "/work/out/sketch.ino.cpp.o"
	headGCH      = "prefix.h.gch"
)

var literalHeadInclude = regexp.MustCompile(`^#[ \t]*include[ \t]*(<[-a-zA-Z0-9_./+]+>|"[-a-zA-Z0-9_./+]+")[ \t]*(//.*)?$`)

func sketchHead(src string) (string, string) {
	const start = "#line 1 \"sketch.ino\"\n"
	if !strings.HasPrefix(src, start) {
		return "", ""
	}
	end, line := len(start), 1
	for end < len(src) {
		raw, _, ok := strings.Cut(src[end:], "\n")
		if !ok {
			break
		}
		s := strings.Trim(raw, " \t\r")
		if strings.ContainsAny(s, "\\\x00\r") || strings.Contains(s, "??") ||
			strings.Contains(s, "../") || strings.Contains(s, "</") || strings.Contains(s, "\"/") ||
			(s != "" && !strings.HasPrefix(s, "//") && !literalHeadInclude.MatchString(s)) {
			break
		}
		end += len(raw) + 1
		line++
	}
	if end == len(start) || end >= len(src) {
		return "", ""
	}
	return src[:end], fmt.Sprintf("#line %d \"sketch.ino\"\n", line) + src[end:]
}

type headPlan struct {
	key     [32]byte
	bin     string
	args    []string
	prefix  string
	headers map[string]string
}

func planHead(scope [32]byte, bin string, args []string, src string, files map[string]string, libs []*LibraryInfo) (*headPlan, string) {
	if len(src) < minSoloBytes || configuredMaxPCHCacheBytes() <= 0 ||
		!slices.Contains(args, headCPP) || !slices.Contains(args, headObject) || !slices.Contains(args, "-w") {
		return nil, ""
	}
	prefix, rest := sketchHead(src)
	if len(prefix) > 32<<10 || strings.Contains(src, "__BASE_FILE__") || strings.Contains(src, "__has_include") ||
		strings.Contains(src, "include_next") || strings.Contains(src, "/work/") {
		return nil, ""
	}
	includes := make(map[string]bool)
	local := false
	for _, line := range strings.Split(prefix, "\n") {
		if m := literalHeadInclude.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			name := m[1][1 : len(m[1])-1]
			if _, ok := files[name]; ok {
				local = true
			} else {
				includes[name] = true
			}
		}
	}
	if !local {
		return nil, ""
	}
	p := &headPlan{bin: bin, args: slices.Clone(args), prefix: prefix, headers: map[string]string{}}
	h := sha256.New()
	fmt.Fprintf(h, "%x %q %q %q\n", scope, bin, args, prefix)
	heavy := false
	for _, lib := range libs {
		fmt.Fprintf(h, "%q %q\n", lib.Key, lib.ContentHash)
		if heavy || !isDynamicHeavyPCHCandidateLib(lib) {
			continue
		}
		for name := range includes {
			if lib.Headers[name] && libraryNonFontHeaderBytes(lib) >= avrHeavyPCHHeaderThreshold {
				heavy = true
				break
			}
		}
	}
	if !heavy {
		return nil, ""
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		fmt.Fprintf(h, "%q\n", name)
		if !libHeaderExts[strings.ToLower(filepath.Ext(name))] {
			continue
		}
		content := files[name]
		if strings.Contains(content, "__has_include") || strings.Contains(content, "include_next") || strings.Contains(content, "/work/") {
			return nil, ""
		}
		p.headers[name] = content
		fmt.Fprintf(h, "%x\n", sha256.Sum256([]byte(content)))
	}
	if len(p.headers) == 0 {
		return nil, ""
	}
	copy(p.key[:], h.Sum(nil))
	return p, rest
}

// At most two private snapshots per worker process (across all SDKs).
// A read-only hard-link lease survives TTL expiry without copying 100+ MiB
// for an object hit. No sandbox can see the cache directory or another key.
type headStore struct {
	mu      sync.Mutex
	entries map[[32]byte]string
	pending bool
}

var privateHeads headStore

func (s *headStore) reserve(key [32]byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending || s.entries[key] != "" || len(s.entries) >= 2 {
		return false
	}
	s.pending = true
	return true
}

func (s *headStore) finish(key [32]byte, dir string, ttl time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending = false
	if dir == "" {
		return
	}
	if s.entries == nil {
		s.entries = make(map[[32]byte]string)
	}
	s.entries[key] = dir
	time.AfterFunc(ttl, func() {
		s.mu.Lock()
		delete(s.entries, key)
		s.mu.Unlock()
		os.RemoveAll(dir)
	})
}

func (s *headStore) lease(key [32]byte, tmp string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	from := s.entries[key]
	if from == "" {
		return ""
	}
	dir, err := os.MkdirTemp(tmp, ".read-head-")
	if err != nil {
		return ""
	}
	if os.Link(filepath.Join(from, headGCH), filepath.Join(dir, headGCH)) != nil ||
		os.WriteFile(filepath.Join(dir, "prefix.h"), []byte("#error invalid_snapshot\n"), 0600) != nil {
		os.RemoveAll(dir)
		return ""
	}
	return dir
}

// CCACHE_PREFIX is invoked only on a miss. ccache still preprocesses the
// complete original .ino.cpp, with no timestamp or definition exceptions.
// Keep the original basename (ESP includes an ELF hash in the firmware).
func (p *headPlan) command(jobDir, bind, rest, original string) string {
	dir := filepath.Join(jobDir, ".tail")
	if os.Mkdir(dir, 0700) != nil || os.WriteFile(filepath.Join(dir, "sketch.ino.cpp"), []byte(rest), 0600) != nil {
		return original
	}
	args := []string{"-include", filepath.Join(bind, "prefix.h"), "-Werror=invalid-pch", "-iquote", "/work/sketch"}
	for _, arg := range p.args {
		if arg == headCPP {
			arg = "/work/.tail/sketch.ino.cpp"
		}
		args = append(args, arg)
	}
	// A rejected PCH or a diagnostic must be settled by the unmodified
	// compiler command. Never cache a failed attempt or leak its diagnostics.
	script := "if " + formatShellCmd(p.bin, args) + " 2>/dev/null; then\n : > /work/.head-used\n exit 0\nfi\nexec \"$@\"\n"
	if os.WriteFile(filepath.Join(dir, "compile"), []byte(script), 0600) != nil {
		return original
	}
	return "CCACHE_PREFIX='/bin/sh /work/.tail/compile' " + original
}

// The dependency list is compiler-generated. Reject unfamiliar makefile
// syntax and all inputs except this SDK and the exact local header set.
func (p *headPlan) validDeps(data []byte, base string) bool {
	fields := strings.Fields(strings.ReplaceAll(string(data), "\\\n", " "))
	if len(fields) < 3 || fields[0] != "head:" || fields[1] != "/work/sketch/.prefix.h" {
		return false
	}
	for _, name := range fields[2:] {
		if strings.ContainsAny(name, "\\$") {
			return false
		}
		// Cross-GCC system paths include lib/gcc/.../../../../../avr/include.
		// Both spellings must stay inside the read-only SDK tree.
		root := base + "/data/"
		if strings.HasPrefix(name, base+"/user/") {
			root = base + "/user/"
		}
		if strings.HasPrefix(name, root) && strings.HasPrefix(filepath.Clean(name), root) {
			continue
		}
		header, ok := strings.CutPrefix(name, "/work/sketch/")
		if _, exists := p.headers[header]; !ok || !exists {
			return false
		}
	}
	return true
}

func (r *Runner) warmHead(p *headPlan) {
	if !privateHeads.reserve(p.key) {
		return
	}
	r.bgWG.Add(1)
	go func() {
		defer r.bgWG.Done()
		var dir string
		defer func() { privateHeads.finish(p.key, dir, headTTL) }()
		if !r.waitForIdle() || !bgWarmupExecMu.TryLock() {
			return
		}
		defer bgWarmupExecMu.Unlock()
		if !r.cfg.Idle() || !headRoom(r.cfg.TmpBase) {
			return
		}
		release, ok := r.pinWarmup()
		if !ok {
			return
		}
		defer release()
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		go func() {
			tick := time.NewTicker(100 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-r.cfg.Stopping:
					cancel()
					return
				case <-tick.C:
					if !r.cfg.Idle() {
						cancel()
						return
					}
				}
			}
		}()
		dir = r.buildHead(ctx, p)
	}()
}

func (r *Runner) buildHead(ctx context.Context, p *headPlan) string {
	job, err := os.MkdirTemp(r.cfg.TmpBase, ".build-head-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(job)
	sketch := filepath.Join(job, "sketch")
	if os.Mkdir(sketch, 0700) != nil {
		return ""
	}
	for name, body := range p.headers {
		if os.WriteFile(filepath.Join(sketch, name), []byte(body), 0600) != nil {
			return ""
		}
	}
	// Never freeze time-dependent expansions or expose a synthetic base
	// filename. GCC rejects both direct uses and macro definitions here.
	const guard = "#pragma GCC poison __TIMESTAMP__ __DATE__ __TIME__ __BASE_FILE__\n"
	if os.WriteFile(filepath.Join(sketch, ".prefix.h"), []byte(guard+p.prefix), 0600) != nil {
		return ""
	}
	args := []string{"-x", "c++-header", "-MD", "-MF", "/work/deps", "-MT", "head"}
	for _, arg := range p.args {
		switch arg {
		case headCPP:
			arg = "/work/sketch/.prefix.h"
		case headObject:
			arg = "/work/" + headGCH
		}
		args = append(args, arg)
	}
	sb := r.cfg.Sandbox
	sb.Background = true
	res := sb.Run(ctx, sandbox.ExecRequest{
		JobID: "warm-head-" + randomHex(6), JobDir: job, Binary: "/bin/sh",
		Args:   []string{"-ec", "ulimit -f 262144; exec " + formatShellCmd(p.bin, args)},
		Limits: sandbox.Limits{MemoryMaxMB: 768, TasksMax: 32, MaxLogBytes: 4096, Timeout: 45 * time.Second},
	})
	if res.Err != nil || ctx.Err() != nil {
		return ""
	}
	deps, err := limitedRead(filepath.Join(job, "deps"), 1<<20)
	if err != nil || !p.validDeps(deps, r.cfg.BaseDir) {
		return ""
	}
	out := filepath.Join(job, headGCH)
	fi, err := os.Lstat(out)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() > headMaxBytes {
		return ""
	}
	dir, err := os.MkdirTemp(r.cfg.TmpBase, ".head-")
	if err != nil {
		return ""
	}
	if os.Rename(out, filepath.Join(dir, headGCH)) != nil {
		os.RemoveAll(dir)
		return ""
	}
	return dir
}
