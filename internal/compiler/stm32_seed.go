package compiler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// Adding Wire changes the CLI's include search path, invalidating even the
// SrcWrapper objects. Keep each profile's objects and discovery indexes together.
type bluePillSeeds struct {
	base, wire *bluePillSeed
	sdkNames   map[string]string
}

// STM32duino searches the sketch directory before its own include paths.
// Index the audited SDK once, including toolchain headers omitted by -MMD.
// Optional hooks don't necessarily exist in the SDK tree.
func bluePillSDKNames(base string) map[string]string {
	root, err := filepath.EvalSymlinks(filepath.Join(base, "data", "packages", "STMicroelectronics"))
	if err != nil {
		return nil
	}
	// Empty spellings reserve every case variant of hooks and ambiguous names.
	names := map[string]string{
		"hal_conf_extra.h": "", "hal_conf_custom.h": "", "pinnamesvar.h": "",
		"requiredlibraries.cpp": "", "build_opt.h": "", "sketch.ino.cpp": "",
	}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			// WalkDir won't visit headers below a directory symlink.
			if target, err := os.Stat(path); err != nil || !target.Mode().IsRegular() {
				return errors.New("incomplete STM32 SDK index")
			}
		}
		switch strings.ToLower(filepath.Ext(d.Name())) {
		case ".h", ".hpp", ".c", ".cpp":
			key := strings.ToLower(d.Name())
			if old, ok := names[key]; ok && old != d.Name() {
				names[key] = ""
			} else {
				names[key] = d.Name()
			}
		}
		return nil
	})
	if err != nil {
		return nil
	}
	for _, key := range []string{"arduino.h", "wire.h", "stm32f1xx_hal_conf.h"} {
		if _, found := names[key]; !found {
			return nil
		}
		names[key] = ""
	}
	return names
}

func (seeds *bluePillSeeds) compatible(files map[string]string, sketchDir string) bool {
	for name := range files {
		if strings.EqualFold(filepath.Ext(name), ".ino") {
			continue
		}
		if seeds.sdkNames == nil {
			return false
		}
		sdk, found := seeds.sdkNames[strings.ToLower(name)]
		if !found {
			continue
		}
		if sdk == "" || sdk == name || sketchDir == "" {
			return false
		}
		// Config.h cannot shadow config.h if the actual sketch directory
		// distinguishes them. Fail closed on missing sources or lookup errors.
		if st, err := os.Lstat(filepath.Join(sketchDir, name)); err != nil || !st.Mode().IsRegular() {
			return false
		}
		if _, err := os.Lstat(filepath.Join(sketchDir, sdk)); !errors.Is(err, fs.ErrNotExist) {
			return false
		}
	}
	return true
}

// Ignore only a conventional outer header guard for seed selection. Leave
// nested feature tests conditional and never modify the source given to CLI.
func bluePillHeaderBody(src string) string {
	clean := strings.TrimSpace(stripCComments(src))
	first, rest, ok := strings.Cut(clean, "\n")
	if !ok {
		return src
	}
	guard := ppDirectiveRe.FindStringSubmatch(first)
	if len(guard) != 3 || guard[1] != "ifndef" {
		return src
	}
	macro := strings.TrimSpace(guard[2])
	if !identRe.MatchString(macro) || !looksLikeIncludeGuardMacro(macro) {
		return src
	}
	second, body, _ := strings.Cut(strings.TrimSpace(rest), "\n")
	define := ppDirectiveRe.FindStringSubmatch(second)
	if len(define) != 3 || define[1] != "define" || firstToken(define[2]) != macro {
		return src
	}
	depth := 1
	for remaining := body; remaining != ""; {
		var line string
		line, remaining, _ = strings.Cut(remaining, "\n")
		d := ppDirectiveRe.FindStringSubmatch(line)
		if len(d) != 3 {
			continue
		}
		switch d[1] {
		case "ifdef", "ifndef", "if":
			depth++
		case "elif", "else":
			if depth == 1 {
				return src
			}
		case "endif":
			depth--
			if depth == 0 {
				if strings.TrimSpace(remaining) != "" {
					return src
				}
				return body
			}
		}
	}
	return src
}

// CLI visits the combined .ino first, then individual units in name order.
// An unused header must not select the Wire profile.
func bluePillUnits(files map[string]string) (units []string, wireUnit string) {
	seen := make(map[string]bool)
	var visit func(string) bool
	visit = func(name string) bool {
		if seen[name] {
			return false
		}
		seen[name] = true
		src := files[name]
		switch strings.ToLower(filepath.Ext(name)) {
		case ".h", ".hpp":
			src = bluePillHeaderBody(src)
		}
		for _, ref := range extractActiveIncludes(src, nil) {
			if ref.Conditional {
				continue
			}
			if ref.Header == "Wire.h" {
				return true
			}
			if _, local := files[ref.Header]; local && visit(ref.Header) {
				return true
			}
		}
		return false
	}
	units = []string{"sketch.ino.cpp", "requiredLibraries.cpp"}
	for name := range files {
		switch strings.ToLower(filepath.Ext(name)) {
		case ".ino":
			if wireUnit == "" && visit(name) {
				wireUnit = units[0]
			}
		case ".c", ".cpp":
			units = append(units, name)
		}
	}
	sort.Strings(units[1:])
	for _, name := range units[1:] {
		if wireUnit == "" && visit(name) {
			wireUnit = name
		}
	}
	return units, wireUnit
}

// An immutable snapshot, populated only by a fixed, trusted sketch. No job
// ever gets a writable mapping or link to another job's compiler cache.
type bluePillSeed struct {
	digest, fqbn string
	wire         bool
	lateWire     bool // SrcWrapper precedes Wire in the CLI include path
	files        map[string][]byte
}

const (
	bluePillSeedBytes = 32 << 20
	bluePillSeedFiles = 4096
	bluePillAsmDeps   = "compiler.S.extra_flags=-MMD"
)

// STM32duino collects C/C++ dependencies but omits them for startup .S,
// forcing a variant rebuild and re-archive. Keep the original CLI flags on
// old presets: a change in customBuildProperties would erase the entire seed.
func bluePillCLIArgs(args []string, cache string) []string {
	options, err := fs.Glob(os.DirFS(cache), "sketches/*/build.options.json")
	if err != nil || len(options) > 1 {
		return args
	}
	if len(options) == 1 {
		raw, err := os.ReadFile(filepath.Join(cache, options[0]))
		var stored map[string]string
		if err != nil || json.Unmarshal(raw, &stored) != nil || stored["customBuildProperties"] != bluePillAsmDeps {
			return args
		}
	}
	return append(args, "--build-property", bluePillAsmDeps)
}

func (r *Runner) bluePillDigest() (string, error) {
	value, _ := r.environment.Load(boards.BluePillF103C8)
	digest, _ := value.(string)
	if !r.cfg.Sandbox.EnableBwrap || digest == "" {
		return "", errors.New("Blue Pill prewarm requires an audited bwrap environment")
	}
	return digest, nil
}

func (r *Runner) PrepareBluePill(ctx context.Context) error {
	digest, err := r.bluePillDigest()
	if err != nil {
		return err
	}
	base := &bluePillSeed{digest: digest}
	if err := r.prepareBluePillSeed(ctx, base, nil, false); err != nil {
		return fmt.Errorf("base: %w", err)
	}
	seeds := &bluePillSeeds{base: base, sdkNames: bluePillSDKNames(r.cfg.BaseDir)}
	wire := &bluePillSeed{digest: digest, wire: true}
	if err := r.prepareBluePillSeed(ctx, wire, nil, false); err != nil {
		r.bluePill.Store(seeds)
		return fmt.Errorf("Wire (base still available): %w", err)
	}
	seeds.wire = wire
	r.bluePill.Store(seeds)
	return nil
}

func (r *Runner) prepareBluePillSeed(ctx context.Context, seed *bluePillSeed, opts map[string]string, persist bool) error {
	id, code := "bluepill-prewarm", "void setup() {}\nvoid loop() {}\n"
	var files map[string]string
	if seed.lateWire {
		id = "bluepill-late-wire-prewarm"
		files = map[string]string{"sketch.ino": code, "zz.cpp": "#include <Wire.h>\nvoid startWire(){Wire.begin();}\n"}
		code = ""
	} else if seed.wire {
		id, code = "bluepill-wire-prewarm", "#include <Wire.h>\nvoid setup(){Wire.begin();}\nvoid loop(){}\n"
	}
	input, err := boards.ValidateAndNormalize(boards.BluePillF103C8, opts, code, files)
	if err != nil {
		return err
	}
	seed.fqbn = input.FullFQBN
	if r.loadBluePillSeed(seed) {
		return nil
	}
	_, err = r.compile(ctx, CompileInput{JobID: id, Input: input}, seed)
	if err == nil && persist {
		return r.saveBluePillSeed(seed)
	}
	return err
}

// CLI dependency indexes use stable /work paths inside bwrap. Preserve the
// indexes alongside the SDK objects, never the sketch or its build products.
func (s *bluePillSeed) sdkFile(name string) bool {
	if !filepath.IsLocal(name) || filepath.Clean(name) != filepath.FromSlash(name) {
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
		if parts[2] == "libraries" {
			if len(parts) < 5 || !(parts[3] == "SrcWrapper" || s.wire && parts[3] == "Wire") {
				return false
			}
		}
		ext := filepath.Ext(name)
		return ext == ".o" || ext == ".d" || filepath.Base(name) == "core.a" || filepath.Base(name) == "objs.a"
	}
	return false
}

func (s *bluePillSeed) collect(cache string) error {
	s.files = make(map[string][]byte)
	var size int64
	err := filepath.WalkDir(cache, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		name, err := filepath.Rel(cache, path)
		if err != nil || !s.sdkFile(name) {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		size += info.Size()
		if !info.Mode().IsRegular() || size > bluePillSeedBytes || len(s.files) >= bluePillSeedFiles {
			return errors.New("invalid STM32 SDK cache")
		}
		s.files[name], err = readSizedFile(path, info)
		return err
	})
	if err == nil && len(s.files) == 0 {
		return errors.New("empty STM32 SDK cache")
	}
	return err
}

// Arduino CLI 1.4.1 records a relative path from each additional file to
// the sketch's parent (not the other way around). All accepted files are
// flat. Adapt only this field on a private copy; CLI must still compare the
// FQBN, compiler settings and platform timestamps before reusing objects.
func bluePillBuildOptions(raw []byte, in *boards.NormalizedInput) []byte {
	var extra []string
	for name := range in.Files {
		if !strings.EqualFold(filepath.Ext(name), ".ino") {
			extra = append(extra, filepath.Join("..", ".."))
		}
	}
	if len(extra) == 0 {
		return raw
	}
	var options map[string]string
	if json.Unmarshal(raw, &options) != nil || options["fqbn"] != in.FullFQBN {
		return raw
	}
	if old, ok := options["additionalFiles"]; !ok || (old != "" && old != filepath.Join("..", "..")) {
		return raw
	}
	options["additionalFiles"] = strings.Join(extra, ",")
	out, err := json.Marshal(options)
	if err != nil {
		return raw
	}
	return out
}

// CLI re-archives every member if even one object is newer than its archive.
// Restore in dependency order, without changing timestamps on the SDK itself.
func stm32RestoreOrder[T any](files map[string]T) []string {
	ordered := make([]string, 0, len(files))
	var archives, cores []string
	for name := range files {
		switch filepath.Base(name) {
		case "core.a":
			cores = append(cores, name)
		case "objs.a":
			archives = append(archives, name)
		default:
			ordered = append(ordered, name)
		}
	}
	ordered = append(ordered, archives...)
	return append(ordered, cores...)
}

func (r *Runner) restoreBluePill(in *boards.NormalizedInput, cache string) error {
	seeds := r.bluePill.Load()
	if seeds == nil || !r.cfg.Sandbox.EnableBwrap || !seeds.compatible(in.Files, filepath.Join(filepath.Dir(cache), "sketch")) {
		return nil
	}
	s := seeds.base
	// A hint only: CLI still resolves all includes and builds the sketch afresh.
	units, wireUnit := bluePillUnits(in.Files)
	if seeds.wire != nil && wireUnit != "" {
		s = seeds.wire
	}
	if s == nil {
		return nil
	}
	if digest, _ := r.environment.Load(in.Spec.BaseFQBN); digest != s.digest {
		return nil
	}
	// Only the two defaults stay resident. Other exact menu combinations are
	// loaded on demand, never generated on the request path.
	late := lateWireUnit(wireUnit)
	if late && !s.wire {
		return nil
	}
	if in.FullFQBN != s.fqbn || late {
		s = &bluePillSeed{digest: s.digest, fqbn: in.FullFQBN, wire: s.wire, lateWire: late}
		if !r.loadBluePillSeed(s) {
			return nil
		}
	}
	for _, name := range stm32RestoreOrder(s.files) {
		data := s.files[name]
		switch filepath.Base(name) {
		case "build.options.json":
			data = bluePillBuildOptions(data, in)
		case "includes.cache":
			if len(units) > 2 && s.wire == (wireUnit != "") {
				data = bluePillDiscovery(data, units, wireUnit)
			}
		}
		dst := filepath.Join(cache, name)
		if os.MkdirAll(filepath.Dir(dst), 0755) != nil || os.WriteFile(dst, data, 0644) != nil {
			// A partial seed must never be consumed.
			if err := os.RemoveAll(cache); err != nil {
				return err
			}
			return os.Mkdir(cache, 0755)
		}
	}
	return nil
}
