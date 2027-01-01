package compiler

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// compileUnitCmd describes one independent C/C++/asm compilation command that can
// be scheduled inside a sandboxed parallel worker pool.
type compileUnitCmd struct {
	SourcePath string
	Command    string
	SizeHint   int64 // optional precomputed byte size; falls back to os.Stat(SourcePath)
}

// parallelCompileBudget chooses a load-aware worker count and cgroup CPU quota for
// multi-file compilations (cold libraries, incremental derivations, sketch-overridden
// libraries like TFT_eSPI, and multi-file user projects).
//   - Solo build on 4C4G: bursts to 4 workers (380% CPU quota) for fastest latency.
//   - Concurrent classroom load: scales down cleanly so sibling builds never thrash or OOM.
//   - Background warmup: stays polite (<=2 workers, <=200% quota).
func (r *Runner) parallelCompileBudget(unitCount int) (workers int, cpuQuotaPct int) {
	if unitCount <= 1 {
		return 1, 0
	}
	ncpu := runtime.NumCPU()
	if ncpu < 2 {
		ncpu = 2
	}
	maxW := ncpu
	if maxW > 4 {
		maxW = 4
	}

	if r != nil && r.cfg.Sandbox.Background {
		if maxW > 2 {
			maxW = 2
		}
	} else {
		load := 1
		if r != nil && r.cfg.Load != nil {
			if l := r.cfg.Load(); l > load {
				load = l
			}
		}
		if load >= 2 {
			scaled := ncpu / load
			if scaled < 1 {
				scaled = 1
			}
			if load == 2 && scaled < 2 && ncpu >= 4 {
				scaled = 2
			}
			if scaled < maxW {
				maxW = scaled
			}
		}
		if r != nil {
			if sub := int(r.activeSubBuilds.Load()); sub > 1 {
				maxW = min(maxW, max(1, min(4, ncpu)/sub))
			}
		}
	}

	if maxW > unitCount {
		maxW = unitCount
	}
	if maxW <= 1 {
		return 1, 0
	}
	switch maxW {
	case 2:
		return 2, 200
	case 3:
		return 3, 300
	default:
		// Leave small OS/DB/NATS headroom on 4-core hosts while saturating all 4 cores.
		return maxW, maxW*100 - 20
	}
}

// Reserve the sketch's workers before admitting small independent libraries.
// No speculative work on busy runners, on small sketches or in background jobs.
func (r *Runner) lightOverlap(sketchBytes, userWorkers, libraries, sources int) int {
	if sketchBytes < minSoloBytes || userWorkers > 2 || libraries < 1 || libraries > 3 || sources > 12 ||
		r.cfg.Sandbox.Background || r.cfg.Load == nil || r.cfg.Load() > 1 || r.activeSubBuilds.Load() != 0 {
		return 0
	}
	// One or two multi-source libraries normally use all four workers.
	// Don't serialize their sources for a possibly cached sketch.
	if libraries < 3 && sources > libraries {
		return 0
	}
	total, _ := r.parallelCompileBudget(4)
	if total < 4 {
		return 0
	}
	return min(2, libraries, total-userWorkers)
}

// Reserve the whole group before starting any goroutine, so nested source
// pools see the same budget even if the first library starts immediately.
func (r *Runner) startLightLibraries(ctx context.Context, indices []int, workers int, compile func(int)) func() {
	var wg sync.WaitGroup
	queue := make(chan int, len(indices))
	for _, idx := range indices {
		queue <- idx
	}
	close(queue)
	r.activeSubBuilds.Add(int32(workers))
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer r.activeSubBuilds.Add(-1)
			for idx := range queue {
				if ctx.Err() != nil {
					return
				}
				compile(idx)
			}
		}()
	}
	return wg.Wait
}

// Small C++ wrappers can dominate a mixed library's critical path. Give
// their front end a head start and count the companion header, without
// parsing includes or changing the actual compiler inputs.
func libraryUnitWeight(path string, size int64) int64 {
	ext := filepath.Ext(path)
	switch strings.ToLower(ext) {
	case ".cpp", ".cxx", ".cc":
	default:
		return size
	}
	size += 128 << 10
	base := strings.TrimSuffix(path, ext)
	for _, suffix := range []string{".h", ".hpp"} {
		if st, err := os.Lstat(base + suffix); err == nil && st.Mode().IsRegular() {
			size += st.Size()
			break
		}
	}
	return size
}

// emitParallelCompileCommands appends POSIX shell commands to script that execute units
// using LPT (Longest Processing Time first, approximated by descending unit weight)
// inside a zero-bubble sliding worker pool (`xargs -0 -P <workers>`).
//
// Compared to lockstep N-way wave barriers, LPT + sliding pool prevents 2-3 CPU cores from
// idling behind one large translation unit (e.g. ESP8266Audio codecs, ESP32-audioI2S, U8g2,
// TFT_eSPI, FastLED) and fails fast via a sentinel file without emitting noisy xargs status
// warnings into user compiler diagnostics.
func emitParallelCompileCommands(
	script *strings.Builder,
	jobDir, workRoot, tag string,
	units []compileUnitCmd,
	workers int,
) error {
	if len(units) == 0 {
		return nil
	}
	if len(units) == 1 || workers <= 1 {
		for _, u := range units {
			script.WriteString(u.Command)
			script.WriteByte('\n')
		}
		return nil
	}
	if workers > len(units) {
		workers = len(units)
	}

	type sizedUnit struct {
		unit compileUnitCmd
		size int64
	}
	ordered := make([]sizedUnit, len(units))
	weightLibrary := len(units) > workers && (tag == "lib" || tag == "inc" || tag == "ov")
	for i, u := range units {
		sz := u.SizeHint
		if sz <= 0 && u.SourcePath != "" {
			if st, err := os.Stat(u.SourcePath); err == nil {
				sz = st.Size()
				if weightLibrary {
					sz = libraryUnitWeight(u.SourcePath, sz)
				}
			}
		}
		ordered[i] = sizedUnit{unit: u, size: sz}
	}
	// Sort the queue only. Object names and archive/link order stay unchanged.
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].size > ordered[j].size
	})

	safeTag := sanitizeCacheToken(tag)
	if safeTag == "" {
		safeTag = "pool"
	}
	cmdsHost := filepath.Join(jobDir, ".cmds_"+safeTag+".nul")
	cmdsWork := filepath.ToSlash(filepath.Join(workRoot, ".cmds_"+safeTag+".nul"))
	failWork := filepath.ToSlash(filepath.Join(workRoot, ".fail_"+safeTag))

	var buf bytes.Buffer
	for _, item := range ordered {
		buf.WriteString(item.unit.Command)
		buf.WriteByte(0)
	}
	if err := os.WriteFile(cmdsHost, buf.Bytes(), 0o644); err != nil {
		return fmt.Errorf("write parallel compile command queue: %w", err)
	}

	fmt.Fprintf(script, "rm -f %s\n", shellSingleQuote(failWork))
	script.WriteString("if command -v xargs >/dev/null 2>&1; then\n")
	// Inside /bin/sh -c '...' _ <failWork> <cmd>:
	//   $1 = fail sentinel path, $2 = command string supplied by xargs.
	// Using exit 1 (not 255) avoids spurious "xargs: exited with status 255; aborting" lines
	// in user compiler logs while still skipping all remaining queued files immediately.
	fmt.Fprintf(script,
		"  xargs -0 -P %d -n 1 /bin/sh -c '[ -f \"$1\" ] && exit 1; sh -e -c \"$2\" || { : > \"$1\"; exit 1; }' _ %s < %s\n",
		workers, shellSingleQuote(failWork), shellSingleQuote(cmdsWork))
	script.WriteString("else\n")
	// Portable fallback wave execution if xargs is somehow absent.
	for i := 0; i < len(ordered); i += workers {
		end := i + workers
		if end > len(ordered) {
			end = len(ordered)
		}
		batch := ordered[i:end]
		if len(batch) == 1 {
			script.WriteString("  ")
			script.WriteString(batch[0].unit.Command)
			script.WriteByte('\n')
			continue
		}
		script.WriteString("  FAIL=0\n")
		for bi, item := range batch {
			fmt.Fprintf(script, "  %s &\n  P%d=$!\n", item.unit.Command, bi)
		}
		for bi := range batch {
			fmt.Fprintf(script, "  wait \"$P%d\" || FAIL=1\n", bi)
		}
		script.WriteString("  [ \"$FAIL\" -eq 0 ]\n")
	}
	script.WriteString("fi\n")
	return nil
}
