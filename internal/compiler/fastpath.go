package compiler

import (
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/buildtrace"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

// FastPathProfile holds an offline-captured (or dynamically materialized), BoM-v3-audited
// direct compilation recipe for a board target.
//   - SchemaVersion 1: legacy A6.1 fixed-allowlist profile (single .ino, default options)
//   - SchemaVersion 2: A7 universal profile (C++/C/ASM, bundled & 3rd-party precompiled libs,
//     multi-file .ino/.cpp/.c, arduino-ctags prototypes, multi-tier PCH, custom BoardOptions)
type FastPathProfile struct {
	SchemaVersion            int                            `json:"schema_version"`
	Chip                     string                         `json:"chip"`
	BaseFQBN                 string                         `json:"base_fqbn"`
	FullFQBN                 string                         `json:"full_fqbn,omitempty"`
	CompilerBin              string                         `json:"compiler_bin"`
	CompileArgs              []string                       `json:"compile_args"`
	CCompilerBin             string                         `json:"c_compiler_bin,omitempty"`
	CCompileArgs             []string                       `json:"c_compile_args,omitempty"`
	SCompilerBin             string                         `json:"s_compiler_bin,omitempty"`
	SCompileArgs             []string                       `json:"s_compile_args,omitempty"`
	ARBin                    string                         `json:"ar_bin,omitempty"`
	CTagsBin                 string                         `json:"ctags_bin,omitempty"`
	CorePCHHeader            string                         `json:"core_pch_header,omitempty"`
	PCHHeader                string                         `json:"pch_header,omitempty"`
	PCHTriggerHeaders        []string                       `json:"pch_trigger_headers,omitempty"`
	IOTFullPCHHeader         string                         `json:"iot_full_pch_header,omitempty"`
	IOTFullPCHTriggerHeaders []string                       `json:"iot_full_pch_trigger_headers,omitempty"`
	LinkerBin                string                         `json:"linker_bin"`
	LinkArgs                 []string                       `json:"link_args"`
	ObjcopyBin               string                         `json:"objcopy_bin,omitempty"`
	ObjcopyArgs              []string                       `json:"objcopy_args,omitempty"`
	BootloaderPath           string                         `json:"bootloader_path,omitempty"`
	BootloaderOffset         int                            `json:"bootloader_offset,omitempty"`
	PartitionsPath           string                         `json:"partitions_path,omitempty"`
	PartitionsOffset         int                            `json:"partitions_offset,omitempty"`
	BootApp0Path             string                         `json:"boot_app0_path,omitempty"`
	BootApp0Offset           int                            `json:"boot_app0_offset,omitempty"`
	AppOffset                int                            `json:"app_offset,omitempty"`
	SDKDir                   string                         `json:"sdk_dir,omitempty"`
	PartitionsDir            string                         `json:"partitions_dir,omitempty"`
	BootMode                 string                         `json:"boot_mode,omitempty"`
	BootFreq                 string                         `json:"boot_freq,omitempty"`
	FlashMode                string                         `json:"flash_mode,omitempty"`
	FlashFreq                string                         `json:"flash_freq,omitempty"`
	FlashSize                string                         `json:"flash_size,omitempty"`
	FlashMaxBytes            int64                          `json:"flash_max_bytes,omitempty"`
	RAMMaxBytes              int64                          `json:"ram_max_bytes,omitempty"`
	SystemIncludeDirs        []string                       `json:"system_include_dirs,omitempty"`
	Defines                  []string                       `json:"defines,omitempty"`
	AllowedAngleHeaders      []string                       `json:"allowed_angle_headers,omitempty"`
	PrecompiledLibs          map[string]PrecompiledLibEntry `json:"precompiled_libs,omitempty"`
}

func loadFastPathProfile(baseDir string, spec boards.Spec) (*FastPathProfile, error) {
	profPath := filepath.Join(baseDir, "precompiled-cores", "fastpath", spec.ProfileKey(), "profile.json")
	p, err := loadFastPathProfileFromPath(profPath, spec.Chip)
	if err == nil && p.BaseFQBN != spec.BaseFQBN {
		return nil, fmt.Errorf("fastpath profile %s belongs to %q, expected %q", profPath, p.BaseFQBN, spec.BaseFQBN)
	}
	return p, err
}

func loadFastPathProfileFromPath(profPath, chip string) (*FastPathProfile, error) {
	raw, err := os.ReadFile(profPath)
	if err != nil {
		return nil, err
	}
	var p FastPathProfile
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("parse fastpath profile %s: %w", profPath, err)
	}
	if (p.SchemaVersion != 1 && p.SchemaVersion != 2) || p.Chip != chip || p.CompilerBin == "" || p.LinkerBin == "" {
		return nil, fmt.Errorf("incomplete fastpath profile %s", profPath)
	}
	return &p, nil
}

var includeDirectiveRe = regexp.MustCompile(`(?m)^\s*#\s*include\s*([<"])([^>"]+)[>"]`)

var safeSDKHeaderPrefixes = []string{
	"avr/", "util/", "sys/",
	"esp_", "freertos/", "driver/", "soc/", "hal/", "lwip/", "mbedtls/", "rom/",
}

// stripCComments removes // and /* */ comments while preserving newlines so commented-out
// #include lines do not trigger false fast-path rejections.
func stripCComments(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	n := len(src)
	inStr := byte(0)
	for i := 0; i < n; i++ {
		c := src[i]
		if inStr != 0 {
			b.WriteByte(c)
			if c == '\\' && i+1 < n {
				i++
				b.WriteByte(src[i])
			} else if c == inStr {
				inStr = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inStr = c
			b.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < n && src[i+1] == '/' {
			for i < n && src[i] != '\n' {
				i++
			}
			if i < n {
				b.WriteByte('\n')
			}
			continue
		}
		if c == '/' && i+1 < n && src[i+1] == '*' {
			i += 2
			for i+1 < n && !(src[i] == '*' && src[i+1] == '/') {
				if src[i] == '\n' {
					b.WriteByte('\n')
				}
				i++
			}
			i++
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// checkFastPathEligibility evaluates legacy Schema v1 fast-path eligibility.
func checkFastPathEligibility(in *boards.NormalizedInput, prof *FastPathProfile) (eligible bool, usePCH bool) {
	if in == nil || prof == nil || len(in.BoardOptions) > 0 {
		return false, false
	}
	if in.Spec.BaseFQBN != prof.BaseFQBN {
		return false, false
	}

	for name := range in.Files {
		if name == "sketch.ino" {
			continue
		}
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".h" && ext != ".hpp" {
			return false, false
		}
	}

	allowed := make(map[string]bool, len(prof.AllowedAngleHeaders))
	for _, h := range prof.AllowedAngleHeaders {
		allowed[h] = true
	}
	pchTriggers := make(map[string]bool, len(prof.PCHTriggerHeaders))
	for _, h := range prof.PCHTriggerHeaders {
		pchTriggers[h] = true
	}

	for _, content := range in.Files {
		cleaned := stripCComments(content)
		matches := includeDirectiveRe.FindAllStringSubmatch(cleaned, -1)
		for _, m := range matches {
			delim, hdr := m[1], strings.TrimSpace(m[2])
			if delim == `"` {
				if _, isLocal := in.Files[hdr]; isLocal {
					continue
				}
			}
			if pchTriggers[hdr] {
				usePCH = true
			}
			if allowed[hdr] {
				continue
			}
			prefixOK := false
			for _, pfx := range safeSDKHeaderPrefixes {
				if strings.HasPrefix(hdr, pfx) {
					prefixOK = true
					break
				}
			}
			if !prefixOK {
				return false, false
			}
		}
	}
	return true, usePCH
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func formatShellCmd(bin string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, shellSingleQuote(bin))
	for _, a := range args {
		parts = append(parts, shellSingleQuote(a))
	}
	return strings.Join(parts, " ")
}

func expandProfileArgs(args []string, repl map[string]string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		v := a
		for k, val := range repl {
			if strings.Contains(v, k) {
				v = strings.ReplaceAll(v, k, val)
			}
		}
		out[i] = v
	}
	return out
}

func expandLinkArgs(args []string, scalarRepl map[string]string, sliceRepl map[string][]string) []string {
	out := make([]string, 0, len(args)+16)
	for _, a := range args {
		if items, ok := sliceRepl[a]; ok {
			out = append(out, items...)
			continue
		}
		v := a
		for k, val := range scalarRepl {
			if strings.Contains(v, k) {
				v = strings.ReplaceAll(v, k, val)
			}
		}
		out = append(out, v)
	}
	return out
}

// buildOverriddenLibIncludeFlags constructs deduplicated -I flags for compiling a library
// customized by sketch-local config headers (e.g. TFT_eSPI + User_Setup.h / tft_setup.h),
// placing -I<workSketchDir> strictly ahead of -I<lib.IncludeDir> and transitive library dirs.
func buildOverriddenLibIncludeFlags(workSketchDir string, lib *LibraryInfo, ownIncFlags, resolvedIncFlags []string) []string {
	out := make([]string, 0, 2+len(ownIncFlags)+len(resolvedIncFlags))
	seen := make(map[string]bool)
	add := func(flag string) {
		if flag != "" && !seen[flag] {
			seen[flag] = true
			out = append(out, flag)
		}
	}
	add("-I" + workSketchDir)
	if lib != nil && lib.IncludeDir != "" {
		add("-I" + lib.IncludeDir)
		if lib.HasUtilityDir {
			add("-I" + filepath.Join(lib.IncludeDir, "utility"))
		}
	}
	for _, f := range ownIncFlags {
		add(f)
	}
	for _, f := range resolvedIncFlags {
		add(f)
	}
	return out
}

// prependPipeFlag inserts GCC's -pipe option (streams assembly in memory between cc1/cc1plus
// and as instead of writing temporary .s files, overlapping frontend + assembler across cores).
func prependPipeFlag(args []string) []string {
	for _, a := range args {
		if a == "-pipe" {
			return args
		}
	}
	out := make([]string, 0, len(args)+1)
	out = append(out, "-pipe")
	out = append(out, args...)
	return out
}

// ensureSketchDirFirst guarantees -I<workSketchDir> appears at index 0 of compiler args so
// sketch-local config headers (e.g. User_Setup.h / User_Setup_Select.h / tft_setup.h) shadow
// library defaults identically in both library and sketch translation units.
func ensureSketchDirFirst(args []string, workSketchDir string) []string {
	want := "-I" + workSketchDir
	if len(args) > 0 && args[0] == want {
		return args
	}
	out := make([]string, 0, len(args)+1)
	out = append(out, want)
	for _, a := range args {
		if a == want {
			continue
		}
		out = append(out, a)
	}
	return out
}

func prepareSketchCPP(sketchCode string) string {
	cleaned := stripCComments(sketchCode)
	hasArduinoH := false
	for _, m := range includeDirectiveRe.FindAllStringSubmatch(cleaned, -1) {
		if strings.TrimSpace(m[2]) == "Arduino.h" {
			hasArduinoH = true
			break
		}
	}
	if hasArduinoH {
		return sketchCode
	}
	return "#include <Arduino.h>\n#line 1 \"sketch.ino\"\n" + sketchCode
}

var undeclaredScopeRe = regexp.MustCompile(`error:\s+['` + "`" + `\x{2018}]([A-Za-z_][A-Za-z0-9_]*)['` + "`" + `\x{2019}]\s+was not declared in this scope`)
var userLibPathRe = regexp.MustCompile(`/user/libraries/([^/\s:]+)/`)

// isDefinitiveCrossLibraryConflict detects unambiguous mutually-exclusive third-party library
// header collisions (e.g. #include <U8g2_for_Adafruit_GFX.h> + #include <U8g2lib.h>), where
// two DISTINCT /user/libraries/<LibA> and /user/libraries/<LibB> headers directly collide on
// struct/class/enum redefinition or conflicting C/C++ linkage. Full arduino-cli can never resolve
// this and would waste 30-60s recompiling heavy libraries from scratch before failing identically.
func isDefinitiveCrossLibraryConflict(logs string) bool {
	if !strings.Contains(logs, "note: previous definition of") &&
		!strings.Contains(logs, "note: previous declaration") {
		return false
	}
	hasCollisionErr := strings.Contains(logs, "error: redefinition of 'struct ") ||
		strings.Contains(logs, "error: redefinition of 'class ") ||
		strings.Contains(logs, "error: redefinition of 'enum ") ||
		strings.Contains(logs, "error: conflicting declaration of ")
	if !hasCollisionErr {
		return false
	}
	errLibs := map[string]bool{}
	noteLibs := map[string]bool{}
	for _, line := range strings.Split(logs, "\n") {
		if strings.Contains(line, ": error:") {
			if m := userLibPathRe.FindStringSubmatch(line); len(m) == 2 {
				errLibs[m[1]] = true
			}
		} else if strings.Contains(line, ": note: previous ") {
			if m := userLibPathRe.FindStringSubmatch(line); len(m) == 2 {
				noteLibs[m[1]] = true
			}
		}
	}
	for el := range errLibs {
		for nl := range noteLibs {
			if el != nl {
				return true
			}
		}
	}
	return false
}

// allCompileErrorsInUserFiles reports whether logs contains at least one GCC `error:`
// diagnostic and EVERY `error:` line originates inside one of userFiles (never inside
// core or third-party library headers).
func allCompileErrorsInUserFiles(logs string, userFiles map[string]string) bool {
	errLines := 0
	for _, line := range strings.Split(logs, "\n") {
		if !strings.Contains(line, ": error:") && !strings.Contains(line, ": fatal error:") {
			continue
		}
		errLines++
		// #line uses bare tab names; other user units are passed to GCC
		// under /work/sketch. A library may have the same basename.
		path, _, _ := strings.Cut(line, ":")
		if _, ok := userFiles[strings.TrimPrefix(path, "/work/sketch/")]; !ok {
			return false
		}
	}
	return errLines > 0
}

// isSymbolDefinedInUserFiles conservatively reports whether ident appears as a function
// definition, #define macro, or type declaration anywhere in userFiles. Used fail-closed
// so any potential missed forward prototype still falls back to full arduino-cli.
func isSymbolDefinedInUserFiles(ident string, userFiles map[string]string) bool {
	q := regexp.QuoteMeta(ident)
	funcDefRe := regexp.MustCompile(`(?m)\b` + q + `\s*\([^;{}]*\)\s*(?:const\s*)?(?:noexcept\s*)?\{`)
	macroDefRe := regexp.MustCompile(`(?m)^\s*#\s*define\s+` + q + `\b`)
	typeDefRe := regexp.MustCompile(`(?m)\b(?:struct|class|enum(?:\s+class)?|union|using)\s+` + q + `\b|\btypedef\b[^;]*\b` + q + `\s*;`)
	for _, content := range userFiles {
		cleaned := stripCComments(content)
		if funcDefRe.MatchString(cleaned) || macroDefRe.MatchString(cleaned) || typeDefRe.MatchString(cleaned) {
			return true
		}
	}
	return false
}

// hasSafeUndeclaredIdentifierError returns true when EVERY "was not declared in this scope"
// diagnostic in logs refers to a simple identifier inside userFiles that is NOT defined as a
// function, macro, or type anywhere in userFiles (e.g. LED_BUILTIN on ESP32 Dev Module or a
// misspelled variable name), proving arduino-cli would emit the identical error.
func hasSafeUndeclaredIdentifierError(logs string, userFiles map[string]string) bool {
	if !allCompileErrorsInUserFiles(logs, userFiles) {
		return false
	}
	undeclaredLines := 0
	var syms []string
	seen := make(map[string]bool)
	for _, line := range strings.Split(logs, "\n") {
		if !strings.Contains(line, "was not declared in this scope") {
			continue
		}
		undeclaredLines++
		m := undeclaredScopeRe.FindStringSubmatch(line)
		if len(m) != 2 {
			return false
		}
		if !seen[m[1]] {
			seen[m[1]] = true
			syms = append(syms, m[1])
		}
	}
	if undeclaredLines == 0 || len(syms) == 0 {
		return false
	}
	for _, sym := range syms {
		if isSymbolDefinedInUserFiles(sym, userFiles) {
			return false
		}
	}
	return true
}

const sketchLocation = `^(?:/work/sketch/)?([^/\\:\s]+\.(?i:ino)):([1-9][0-9]*):(?:[0-9]+:)? `
const entrySignature = `['\x{2018}]void (setup|loop)\(\)['\x{2019}]`

var (
	entryRedefinition = regexp.MustCompile(sketchLocation + "error: redefinition of " + entrySignature + "$")
	entryPrevious     = regexp.MustCompile(sketchLocation + "note: " + entrySignature + " previously defined here$")
	entryBody         = regexp.MustCompile(`^[ \t]*void[ \t]+(setup|loop)\s*\(\s*(?:void\s*)?\)\s*\{`)
)

func matchesEntryBody(src, line, name string) bool {
	n, err := strconv.Atoi(line)
	lines := strings.Split(stripCComments(src), "\n")
	if err != nil || n < 1 || n > len(lines) || isInsidePreprocessorBlock(lines, n-1) {
		return false
	}
	body := entryBody.FindStringSubmatch(strings.Join(lines[n-1:], "\n"))
	return body != nil && body[1] == name
}

// Unlike generated prototypes, two unconditional entry-point bodies cannot be
// fixed by removing a PCH. Check GCC's paired locations against the original tabs.
func hasDuplicateSketchEntry(logs string, files map[string]string) bool {
	if !allCompileErrorsInUserFiles(logs, files) {
		return false
	}
	var current []string
	for _, line := range strings.Split(logs, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.Contains(line, ": error:") {
			current = entryRedefinition.FindStringSubmatch(line)
			continue
		}
		if current == nil {
			continue
		}
		prev := entryPrevious.FindStringSubmatch(line)
		if prev == nil || prev[3] != current[3] || (prev[1] == current[1] && prev[2] == current[2]) {
			continue
		}
		return matchesEntryBody(files[current[1]], current[2], current[3]) &&
			matchesEntryBody(files[prev[1]], prev[2], prev[3])
	}
	return false
}

// isDefinitiveUserCompileError returns true ONLY when compiler diagnostics from a clean
// v2 fast-path compile phase unambiguously indicate a genuine user C/C++ syntax, type,
// or undeclared-identifier error (never a missing header, missing prototype, PCH issue,
// library-header error, or linker error).
func isDefinitiveUserCompileError(logs string, userFiles map[string]string, allowUndeclared bool) bool {
	if !strings.Contains(logs, "error:") {
		return false
	}
	mentionsUserFile := false
	for fn := range userFiles {
		if strings.Contains(logs, fn+":") {
			mentionsUserFile = true
			break
		}
	}
	if !mentionsUserFile {
		return false
	}

	// Hard fallback signals that full arduino-cli might resolve -> ALWAYS fall back!
	hardFallbackSignals := []string{
		"No such file or directory",
		"invalid-pch",
		"precompiled header",
		"undefined reference",
		"collect2:",
		"ld returned",
	}
	for _, sig := range hardFallbackSignals {
		if strings.Contains(logs, sig) {
			return false
		}
	}

	// Mutually exclusive third-party library header collision (e.g. U8g2 + U8g2_for_Adafruit_GFX)
	// fails identically in arduino-cli after wasting 30-60s recompiling libraries from scratch.
	if allowUndeclared && isDefinitiveCrossLibraryConflict(logs) {
		return true
	}

	if strings.Contains(logs, "error: redefinition of ") && hasDuplicateSketchEntry(logs, userFiles) {
		return true
	}

	// Remaining ambiguous diagnostics (e.g. ctags forward-prototype clashes or missing types) -> fall back!
	fallbackSignals := []string{
		"default argument given for parameter",
		"redefinition of default argument",
		"redefinition of ",
		"conflicting declaration",
		"does not name a type",
	}
	for _, sig := range fallbackSignals {
		if strings.Contains(logs, sig) {
			return false
		}
	}

	// Handle `'X' was not declared in this scope` fail-closed: return immediately (<1s) ONLY when
	// all compile errors are inside user files and none of the undeclared identifiers could be a
	// missed forward function prototype, macro, or type defined elsewhere in the sketch.
	if strings.Contains(logs, "was not declared in this scope") {
		if !allowUndeclared {
			return false
		}
		return hasSafeUndeclaredIdentifierError(logs, userFiles)
	}

	// When allowUndeclared is true (no PCH active, clean direct g++ pass) and EVERY GCC error
	// originates strictly inside user files with zero missing-header/linker/ctags-ambiguous signals
	// above, any remaining C/C++ error (overload mismatch, wrong member, invalid types, break outside
	// loop, void value not ignored, etc.) is guaranteed to fail identically in arduino-cli.
	if !allCompileErrorsInUserFiles(logs, userFiles) {
		return false
	}
	if allowUndeclared {
		return true
	}

	// Under PCH (allowUndeclared=false), only fast-fail on unmistakable syntax errors so any
	// PCH-sensitive type/overload diagnostic still gets a clean non-PCH retry pass first.
	definitiveSignals := []string{
		"expected '",
		"expected ",
		"stray '",
		"unterminated ",
		"expected primary-expression",
		"expected unqualified-id",
		"missing terminating",
	}
	for _, sig := range definitiveSignals {
		if strings.Contains(logs, sig) {
			return true
		}
	}
	return false
}

// parseELFMemoryUsage computes flash and static RAM usage directly from the compiled ELF
// without spawning an external avr-size or esptool process.
func parseELFMemoryUsage(chip, elfPath string, flashMax, ramMax int64) MemoryUsage {
	u := MemoryUsage{
		FlashMaxBytes: flashMax,
		RAMMaxBytes:   ramMax,
	}
	ef, err := elf.Open(elfPath)
	if err != nil {
		return u
	}
	defer ef.Close()

	if boards.IsAVRChip(chip) {
		for _, sec := range ef.Sections {
			if (sec.Flags & elf.SHF_ALLOC) == 0 {
				continue
			}
			switch sec.Name {
			case ".text", ".data", ".bootloader":
				u.FlashBytes += int64(sec.Size)
			}
			switch sec.Name {
			case ".data", ".bss", ".noinit":
				u.RAMBytes += int64(sec.Size)
			}
		}
		return u
	}

	// ESP32 / S3 / C3: sum flash-mapped + IRAM/DRAM allocatable sections
	spec, ok := espChipImageSpecs[chip]
	if !ok {
		return u
	}
	for _, sec := range ef.Sections {
		if (sec.Flags&elf.SHF_ALLOC) == 0 || sec.Size == 0 {
			continue
		}
		addr := uint32(sec.Addr)
		if sec.Type != elf.SHT_NOBITS {
			u.FlashBytes += int64(sec.Size)
		}
		if !spec.isFlashMapped(addr) && (addr < 0x40000000 || ((chip == "esp32c6" || chip == "esp32c5") && addr >= 0x40800000 && addr < 0x40900000)) {
			u.RAMBytes += int64(sec.Size)
		}
	}
	return u
}

// A local header may configure every later library. Only reuse the Arduino-only
// prefix if the generated translation unit already starts with that include.
func localHeaderCorePCH(prof *FastPathProfile, src string, files map[string]string) string {
	if prof.CorePCHHeader == "" || !fileNonEmpty(prof.CorePCHHeader+".gch") {
		return ""
	}
	src = strings.TrimPrefix(src, "#line 1 \"sketch.ino\"\n")
	first, _, _ := strings.Cut(strings.TrimSpace(src), "\n")
	if strings.TrimSpace(first) != "#include <Arduino.h>" {
		return ""
	}
	for name := range files {
		if strings.EqualFold(name, "Arduino.h") || isSystemHeader(name, prof.SystemIncludeDirs) {
			return ""
		}
	}
	return prof.CorePCHHeader
}

func selectBestPCH(prof *FastPathProfile, files map[string]string, resolved *ResolvedLibraries, skipPCH bool) string {
	if skipPCH || prof == nil {
		return ""
	}
	includedHeaders := make(map[string]bool)
	// Only the merged .ino gets a forced PCH. Libraries used by a separate
	// .cpp must still be linked, but must not inject headers into the sketch.
	if len(files) > 1 {
		resolved = nil
	}
	for name, content := range files {
		if !strings.EqualFold(filepath.Ext(name), ".ino") {
			continue
		}
		for _, ref := range extractActiveIncludes(content, nil) {
			if !ref.Conditional {
				includedHeaders[ref.Header] = true
			}
		}
	}
	// Tier 3: Super IoT PCH (Arduino + WiFi + HTTP + WebServer + Wire + SPI + Preferences)
	if prof.IOTFullPCHHeader != "" {
		if _, err := os.Stat(prof.IOTFullPCHHeader + ".gch"); err == nil {
			triggered := false
			for _, h := range prof.IOTFullPCHTriggerHeaders {
				if includedHeaders[h] {
					triggered = true
					break
				}
			}
			if !triggered && resolved != nil {
				for _, lib := range resolved.Libs {
					switch lib.DirName {
					case "WebServer", "Wire", "SPI", "Preferences", "FS":
						triggered = true
					}
					if triggered {
						break
					}
				}
			}
			if triggered {
				return prof.IOTFullPCHHeader
			}
		}
	}
	// Tier 2: Composite WiFi+HTTP PCH
	if prof.PCHHeader != "" {
		if _, err := os.Stat(prof.PCHHeader + ".gch"); err == nil {
			triggered := false
			for _, h := range prof.PCHTriggerHeaders {
				if includedHeaders[h] {
					triggered = true
					break
				}
			}
			if !triggered && resolved != nil {
				for _, lib := range resolved.Libs {
					if lib.DirName == "WiFi" || lib.DirName == "HTTPClient" || lib.DirName == "WebServer" {
						triggered = true
						break
					}
				}
			}
			if triggered {
				return prof.PCHHeader
			}
		}
	}
	// Tier 1: Base core.h.gch (Arduino.h)
	if prof.CorePCHHeader != "" {
		if _, err := os.Stat(prof.CorePCHHeader + ".gch"); err == nil {
			return prof.CorePCHHeader
		}
	}
	return ""
}

// splitBoardOptions separates packaging-only options (FlashSize, FlashFreq, PartitionScheme,
// and FlashMode on non-S3 chips) from compile-affecting options (CPUFreq, PSRAM, CDCOnBoot,
// DebugLevel, LoopCore, EventsCore, USBMode, S3 FlashMode, etc.), while stripping upload-only
// options (UploadSpeed, UploadMode, EraseFlash, JTAGAdapter) and default-value no-ops so
// full Arduino IDE option strings hit A10 Split-Link with ZERO cold start!
func splitBoardOptions(chip string, opts map[string]string) (compileOpts, packOpts map[string]string) {
	if len(opts) == 0 {
		return nil, nil
	}
	compileOpts = make(map[string]string)
	packOpts = make(map[string]string)
	for k, v := range opts {
		if boards.IsUploadOnlyOption(k) {
			continue
		}
		if defVal := boards.DefaultBoardOptionValue(chip, k); defVal != "" && v == defVal {
			continue
		}
		if chip == "avr_nano" && k == "cpu" && v == "atmega328old" {
			// Arduino Nano Old Bootloader shares identical -mmcu=atmega328p, AVR_NANO define,
			// 30720B flash & 2048B RAM with atmega328; only upload.speed (57600 vs 115200) differs.
			continue
		}
		switch k {
		case "FlashSize", "FlashFreq", "PartitionScheme":
			packOpts[k] = v
		case "FlashMode":
			if chip == "esp32s3" && strings.ToLower(v) != "qio120" {
				// On ESP32-S3, dio / opi switch SDK memory_type (dio_qspi / opi_*);
				// qio120 keeps build.boot=qio (identical memory_type, compile flags, and core.a)
				// and only selects bootloader_qio_120m.elf at packaging time.
				compileOpts[k] = v
			} else {
				packOpts[k] = v
			}
		default:
			compileOpts[k] = v
		}
	}
	return compileOpts, packOpts
}

// resolveESPPackagingParams maps boards.txt FlashMode/FlashFreq/FlashSize overrides onto
// exact bootloader ELF selection (bootMode/bootFreq) and esptool elf2image header parameters.
func resolveESPPackagingParams(prof *FastPathProfile, packOpts map[string]string) (bootMode, bootFreq, flashMode, flashFreq, flashSize string) {
	bootMode = prof.BootMode
	if bootMode == "" {
		bootMode = "qio"
	}
	flashMode = prof.FlashMode
	if flashMode == "" {
		flashMode = "dio"
	}
	flashFreq = prof.FlashFreq
	if flashFreq == "" {
		flashFreq = "80m"
	}
	bootFreq = prof.BootFreq
	if bootFreq == "" {
		bootFreq = flashFreq
	}
	flashSize = prof.FlashSize
	if flashSize == "" {
		flashSize = "4MB"
	}

	if v, ok := packOpts["FlashMode"]; ok && v != "" {
		switch strings.ToLower(v) {
		case "qio":
			bootMode = "qio"
			flashMode = "dio"
		case "qio120":
			bootMode = "qio"
			bootFreq = "120m"
			flashMode = "dio"
			flashFreq = "80m"
		case "dio":
			bootMode = "dio"
			flashMode = "dio"
		case "qout":
			bootMode = "qio"
			flashMode = "qout"
		case "dout":
			bootMode = "dio"
			flashMode = "dout"
		case "opi":
			bootMode = "opi"
			flashMode = "dout"
		}
	}
	if v, ok := packOpts["FlashFreq"]; ok && v != "" {
		ff := strings.ToLower(strings.TrimSuffix(v, "m")) + "m"
		flashFreq = ff
		if strings.ToLower(packOpts["FlashMode"]) != "qio120" {
			bootFreq = ff
		}
	}
	if v, ok := packOpts["FlashSize"]; ok && v != "" {
		fs := strings.ToUpper(v)
		if strings.HasSuffix(fs, "M") {
			fs += "B"
		}
		flashSize = fs
	}
	return bootMode, bootFreq, flashMode, flashFreq, flashSize
}

type fpRetryReason uint8

const (
	fpRetryNone fpRetryReason = iota
	fpRetryFullLink
	fpRetryNoPCH
)

// AllowsSplitLink is also used before compilation to select the cache namespace.
func (r *Runner) AllowsSplitLink(fqbn string) bool {
	return r.cfg.EnableFastPath && r.cfg.EnableSplitLink && !boards.IsModelBoard(fqbn) &&
		(len(r.cfg.SplitLinkBoards) == 0 || r.cfg.SplitLinkBoards[fqbn])
}

// tryCompileFastPath attempts direct sandboxed compilation + linking + pure-Go image packing.
// Returns (output, true, err) when handled by fast-path (success, timeout/cancel, or unambiguous
// fast user syntax error). When not handled, the optional error is a sanitized
// reason to report only if the standard CLI fallback runs out of time.
func (r *Runner) tryCompileFastPath(ctx context.Context, in CompileInput, validated *boards.NormalizedInput, jobDir, sketchDir, outDir string) (*CompileOutput, bool, error) {
	overallT0 := time.Now()
	allowSplit := !in.StandardLink && r.AllowsSplitLink(validated.Spec.BaseFQBN)
	allowPCH := true
	for attempt := 0; attempt < 3; attempt++ {
		out, handled, retry, err := r.tryCompileFastPathMode(ctx, in, validated, jobDir, sketchDir, outDir, overallT0, allowSplit, allowPCH)
		if handled {
			return out, true, err
		}
		if retry == fpRetryNone {
			return nil, false, err
		}
		switch retry {
		case fpRetryFullLink:
			if !allowSplit {
				return nil, false, nil
			}
			allowSplit = false
		case fpRetryNoPCH:
			if !allowPCH {
				return nil, false, nil
			}
			allowPCH = false
		}
		_ = os.RemoveAll(outDir)
		if mkErr := os.MkdirAll(outDir, 0o755); mkErr != nil {
			return nil, false, nil
		}
	}
	return nil, false, nil
}

func (r *Runner) tryCompileFastPathMode(ctx context.Context, in CompileInput, validated *boards.NormalizedInput, jobDir, sketchDir, outDir string, t0 time.Time, allowSplitLink, allowPCH bool) (*CompileOutput, bool, fpRetryReason, error) {
	attemptStart := time.Now()
	stages := &buildtrace.Stages{PriorMS: attemptStart.Sub(t0).Milliseconds()}
	baseProf, err := loadFastPathProfile(r.cfg.BaseDir, validated.Spec)
	if err != nil {
		return nil, false, fpRetryNone, nil
	}

	compileOpts, packOpts := splitBoardOptions(validated.Spec.Chip, validated.BoardOptions)

	prof := baseProf
	var extraROBinds []string
	seenBind := make(map[string]bool)
	addROBind := func(dir string) {
		if dir != "" && !seenBind[dir] {
			seenBind[dir] = true
			extraROBinds = append(extraROBinds, dir)
		}
	}

	// Only genuine non-default compile-affecting BoardOptions (CPUFreq, PSRAM, CDCOnBoot, DebugLevel,
	// S3 non-qio FlashMode, etc.) require a separate dynamic FastPathProfile; singleflight ensures
	// concurrent requests for the same custom config materialize core.a ONCE instead of stampeding!
	if len(compileOpts) > 0 {
		compileOnlyInput, cerr := boards.ValidateAndNormalize(validated.Spec.BaseFQBN, compileOpts, "", validated.Files)
		if cerr != nil {
			return nil, false, fpRetryNone, nil
		}
		dpT0 := time.Now()
		dynProf, dynBind, ok := r.EnsureDynamicFastPathProfile(ctx, baseProf, compileOnlyInput)
		if !ok {
			return nil, false, fpRetryNone, nil
		}
		if dpElapsed := time.Since(dpT0); dpElapsed >= 500*time.Millisecond && in.OnLogLine != nil {
			in.OnLogLine(fmt.Sprintf("Fast-path: dynamic profile ready for %s (%dms)", compileOnlyInput.FullFQBN, dpElapsed.Milliseconds()))
		}
		prof = dynProf
		addROBind(dynBind)
	} else if len(packOpts) > 0 && baseProf.SchemaVersion < 2 {
		return nil, false, fpRetryNone, nil
	}

	// Dispatch legacy Schema v1 profiles cleanly
	if prof.SchemaVersion == 1 {
		o, h, e := r.tryCompileFastPathV1(ctx, in, validated, prof, jobDir, sketchDir, outDir)
		return o, h, fpRetryNone, e
	}

	// --- Schema v2: A7/A9/A10 Universal Precompiled + Split-Link Fast-Path Engine ---
	// Note: t0 starts at tryCompileFastPath entry so compile_ms accurately includes cold dynamic
	// profile materialization and any internal Split-Link / PCH fallback retries.

	resolveStart := time.Now()
	stages.ProfileMS = resolveStart.Sub(attemptStart).Milliseconds()
	// 1. Discover and resolve platform and installed library dependencies.
	reg, err := DiscoverLibraries(r.cfg.BaseDir, validated.Spec)
	if err != nil {
		return nil, false, fpRetryNone, nil
	}
	resolved, err := ResolveSketchLibraries(validated.Files, prof, validated.Spec, reg)
	if err != nil {
		return nil, false, fpRetryNone, nil
	}
	if resolved.HasUnconditionalMiss {
		return nil, false, fpRetryNone, nil
	}
	// Safety check: ESP_SR is the only bundled library reading ARDUINO_PARTITION_esp_sr_* macros;
	// if both PartitionScheme and ESP_SR are used, fall back to arduino-cli for exact macro parity.
	if packOpts["PartitionScheme"] != "" {
		for _, lib := range resolved.Libs {
			if lib.DirName == "ESP_SR" {
				return nil, false, fpRetryNone, nil
			}
		}
	}

	// 2. Ensure every resolved library has verified precompiled artifacts (0ms on hit; compiles once on miss).
	// Key each library strictly by its OWN transitive dependency closure so arbitrary combinations
	// of libraries across students (e.g. SSD1306+DHT+WiFi vs SSD1306+NeoPixel) always hit cache at 0ms.
	sketchDepHasher := sha256.New()
	for _, lib := range resolved.Libs {
		fmt.Fprintf(sketchDepHasher, "%s=%s\n", lib.Key, lib.ContentHash)
	}
	sketchDepHash := hex.EncodeToString(sketchDepHasher.Sum(nil))[:16]

	var libObjs []string
	var precompiledLinkArgs []string
	var overriddenLibs []*LibraryInfo
	var overrideCacheHits int
	var pendingOverrideSaves []pendingOverrideCacheSave
	sketchHdrHash := ""
	hasAnyOverriddenLib := false
	libsCached := 0
	libsInherited := 0
	libsCold := 0
	libsOverridden := 0
	isDynProfile := len(compileOpts) > 0 && prof != baseProf
	allowIncrementalLibDerive := isDynProfile && canIncrementalDeriveLibraries(validated.Spec, compileOpts)
	libArts := make(map[string]*CompiledLibraryArtifact, len(resolved.Libs))

	type libBuildSlot struct {
		idx         int
		lib         *LibraryInfo
		ownInc      []string
		ownDepHash  string
		depErr      error
		art         *CompiledLibraryArtifact
		inherited   bool
		err         error
		overridden  bool
		overrideHit bool
		planHit     bool
		workMS      int64
	}
	slots := make([]libBuildSlot, len(resolved.Libs))
	var lightCold []int
	var heavyCold []int

	// Pass 1 (synchronous, <1ms): classify overrides and instant cache hits without spawning goroutines.
	for i, lib := range resolved.Libs {
		slots[i] = libBuildSlot{idx: i, lib: lib}
		// Libraries customized via sketch-local config headers (e.g. TFT_eSPI + User_Setup.h /
		// User_Setup_Select.h / tft_setup.h) must NOT reuse the shared default precompiled cache.
		// Check content-addressed per-config override cache first (0ms hit when only sketch.ino
		// changed!); on miss, compile inside this sandbox with -I<sketchDir> preceding -I<lib.IncludeDir>.
		if len(sketchLibraryOverrideFiles(validated.Files, lib)) > 0 && len(lib.SourceFiles) > 0 && !lib.PrecompiledFull {
			hasAnyOverriddenLib = true
			if sketchHdrHash == "" {
				sketchHdrHash = computeSketchHeadersHash(validated.Files)
			}
			if art, hit := r.lookupOverrideLibCache(prof, lib, sketchDepHash, sketchHdrHash); hit {
				slots[i].art = art
				slots[i].overrideHit = true
				continue
			}
			slots[i].overridden = true
			continue
		}
		if lib.PrecompiledFull || len(lib.SourceFiles) == 0 {
			art, err := r.EnsureLibraryCompiled(ctx, prof, validated.Spec, lib, nil, "")
			slots[i].art = art
			slots[i].err = err
			continue
		}
		ownInc, ownDepHash, depErr := ResolveLibraryOwnDeps(lib, prof, validated.Spec, reg)
		slots[i].ownInc = ownInc
		slots[i].ownDepHash = ownDepHash
		slots[i].depErr = depErr
		if depErr == nil {
			if allowIncrementalLibDerive {
				if art, ok := r.lookupCachedLibraryArtifact(prof, lib, ownDepHash); ok {
					slots[i].art = art
					continue
				}
				// An audited, unchanged plan can skip the second sandbox on
				// repeat builds. Still verify the base archive on every use.
				_, plan, hit := r.reusePlan(baseProf, prof, validated.Spec, compileOpts, lib, ownInc, ownDepHash, reg)
				slots[i].planHit = hit
				if hit && len(plan) == 0 && !boards.IsAVRChip(validated.Spec.Chip) {
					if art, ok := r.lookupCachedLibraryArtifact(baseProf, lib, ownDepHash); ok {
						slots[i].art, slots[i].inherited = art, true
						continue
					}
				}
			} else {
				targetProf := prof
				inherited := false
				if r.cfg.EnableHeuristicLibInherit && isDynProfile && canInheritBaseThirdPartyLib(baseProf, prof, validated.Spec, compileOpts, lib, ownInc, reg) {
					targetProf = baseProf
					inherited = true
				}
				if art, ok := r.lookupCachedLibraryArtifact(targetProf, lib, ownDepHash); ok {
					slots[i].art = art
					slots[i].inherited = inherited
					continue
				}
			}
		}
		if len(lib.SourceFiles) <= 8 {
			lightCold = append(lightCold, i)
		} else {
			heavyCold = append(heavyCold, i)
		}
	}

	setupStart := time.Now()
	stages.ResolveMS = setupStart.Sub(resolveStart).Milliseconds()
	// Collect asynchronous background warmups (Dynamic Split-Link first, then Dynamic PCH) and
	// trigger them ONLY AFTER the foreground compile+pack succeeds so background compilers never
	// compete with the user's own Request #1 for CPU/RAM/IO (and syntax errors never waste CPU).
	var splitWarmup func()
	var postSuccessWarmups []func()
	addPostWarmup := func(fn func()) {
		if fn != nil {
			postSuccessWarmups = append(postSuccessWarmups, fn)
		}
	}
	firePostSuccessWarmups := func() {
		if splitWarmup != nil {
			splitWarmup()
		}
		for _, fn := range postSuccessWarmups {
			fn()
		}
	}

	// Preprocess multi-.ino concatenation + arduino-ctags forward prototypes (~5ms)
	prep, err := PreprocessSketchFiles(ctx, validated.Files, prof.CTagsBin, jobDir)
	if err != nil {
		return nil, false, fpRetryNone, nil
	}
	cppHostPath := filepath.Join(sketchDir, "sketch.ino.cpp")
	if err := os.WriteFile(cppHostPath, []byte(prep.SketchCPPContent), 0o644); err != nil {
		return nil, false, fpRetryNone, nil
	}

	workRoot := r.cfg.Sandbox.WorkRoot(jobDir)
	workSketchDir := filepath.ToSlash(filepath.Join(workRoot, "sketch"))
	workOutDir := filepath.ToSlash(filepath.Join(workRoot, "out"))
	phaseFileWork := filepath.ToSlash(filepath.Join(workRoot, ".fp_phase"))

	var script strings.Builder
	startScript := func() {
		script.Reset()
		script.WriteString("#!/bin/sh\nset -e\n")
		fmt.Fprintf(&script, "echo compile > %s\n", shellSingleQuote(phaseFileWork))
	}
	startScript()

	var sketchObjs []string
	var userUnits []compileUnitCmd

	// Compile sketch.ino.cpp
	sketchObjWork := workOutDir + "/sketch.ino.cpp.o"
	sketchObjs = append(sketchObjs, sketchObjWork)
	sketchRepl := map[string]string{
		"{{SKETCH_DIR}}": workSketchDir,
		"{{OUT_DIR}}":    workOutDir,
		"{{SKETCH_CPP}}": workSketchDir + "/sketch.ino.cpp",
		"{{SRC_FILE}}":   workSketchDir + "/sketch.ino.cpp",
		"{{SKETCH_OBJ}}": sketchObjWork,
		"{{OBJ_FILE}}":   sketchObjWork,
	}
	compArgs := expandProfileArgs(prof.CompileArgs, sketchRepl)
	compArgs = append(compArgs, resolved.IncludeFlags...)
	if hasAnyOverriddenLib {
		compArgs = ensureSketchDirFirst(compArgs, workSketchDir)
	}
	compArgs = prependPipeFlag(compArgs)
	skipPCH, pchSkipReason, pchExcludedLibs := analyzePreIncludePCHConflicts(prep, reg, resolved)
	extraUnits := len(prep.ExtraCPPFiles) + len(prep.ExtraCFiles)
	units := r.beginUnits(in, jobDir, extraUnits)
	if !allowPCH {
		skipPCH = true
		if pchSkipReason == "" {
			pchSkipReason = "retry_no_pch"
		}
	}
	pchHdr := ""
	// Keep ccache for multi-unit builds; forcing a PCH would bypass its
	// preprocessor checks and lose hits when only a .cpp file changes.
	if allowPCH && prep.HasLocalHeaderBeforeInclude && units == nil && !hasAnyOverriddenLib {
		pchHdr = localHeaderCorePCH(prof, prep.SketchCPPContent, validated.Files)
	}
	usedDynPCH := false
	heavyPCHWarmupScheduled := false
	// Never force-include a shared dynamic heavy PCH when a library is overridden by sketch-local
	// config headers (e.g. User_Setup.h), because the shared .gch baked in default library config.
	if !skipPCH && !hasAnyOverriddenLib {
		var dynHdr, dynBind string
		dynHdr, dynBind, heavyPCHWarmupScheduled = r.EnsureDynamicHeavyPCHDeferredFiltered(ctx, prof, validated.Spec, validated.Files, reg, resolved, false, pchExcludedLibs, addPostWarmup)
		if dynHdr != "" {
			pchHdr = dynHdr
			usedDynPCH = true
			addROBind(dynBind)
		}
	}
	if !skipPCH && pchHdr == "" {
		pchHdr = selectBestPCH(prof, validated.Files, resolved, false)
	}
	if !skipPCH && pchHdr == "" && prof.CorePCHHeader == "" && !hasAnyOverriddenLib && !boards.IsAVRChip(validated.Spec.Chip) {
		if dynBaseHdr, dynBaseBind := r.EnsureDynamicBasePCHDeferred(ctx, prof, validated.Spec, validated.Files, reg, resolved, false, heavyPCHWarmupScheduled, addPostWarmup); dynBaseHdr != "" {
			pchHdr = dynBaseHdr
			usedDynPCH = true
			addROBind(dynBaseBind)
		}
	}
	if pchHdr != "" {
		compArgs = append([]string{"-include", pchHdr}, compArgs...)
	}
	if extraUnits == 0 && cacheSoloSketch(validated.Files, pchHdr) {
		units = r.beginUnits(in, jobDir, 1)
	}
	pchDiagReason := ""
	if skipPCH {
		pchDiagReason = pchSkipReason
	} else if pchHdr == "" {
		if heavyPCHWarmupScheduled {
			pchDiagReason = "warming"
		} else if len(pchExcludedLibs) > 0 && pchSkipReason != "" {
			pchDiagReason = pchSkipReason
		}
	}
	pchDiag := shortPCHLabel(pchHdr, usedDynPCH, pchDiagReason)
	sketchCmd := units.sketchCommand(prof.CompilerBin, compArgs, pchHdr)
	if allowPCH && pchHdr == "" && prep.HasLocalHeaderBeforeInclude && units != nil &&
		!isDynProfile && !hasAnyOverriddenLib && !resolved.HasConditionalUnknown &&
		r.cfg.RequireTmpfs && r.cfg.Sandbox.EnableCgroupV2 && !r.cfg.Sandbox.Background && r.cfg.Idle != nil {
		if plan, rest := planHead(units.scope, prof.CompilerBin, compArgs, prep.SketchCPPContent, validated.Files, resolved.Libs); plan != nil {
			if bind := privateHeads.lease(plan.key, r.cfg.TmpBase); bind != "" {
				defer os.RemoveAll(bind)
				addROBind(bind)
				sketchCmd = plan.command(jobDir, bind, rest, sketchCmd)
			} else {
				addPostWarmup(func() { r.warmHead(plan) })
			}
		}
	}
	userUnits = append(userUnits, compileUnitCmd{
		SourcePath: cppHostPath,
		Command:    sketchCmd,
	})

	// Compile extra user .cpp files
	for _, cppName := range prep.ExtraCPPFiles {
		objWork := workOutDir + "/" + cppName + ".o"
		sketchObjs = append(sketchObjs, objWork)
		repl := map[string]string{
			"{{SKETCH_DIR}}": workSketchDir,
			"{{OUT_DIR}}":    workOutDir,
			"{{SKETCH_CPP}}": workSketchDir + "/" + cppName,
			"{{SRC_FILE}}":   workSketchDir + "/" + cppName,
			"{{SKETCH_OBJ}}": objWork,
			"{{OBJ_FILE}}":   objWork,
		}
		args := expandProfileArgs(prof.CompileArgs, repl)
		args = append(args, resolved.IncludeFlags...)
		if hasAnyOverriddenLib {
			args = ensureSketchDirFirst(args, workSketchDir)
		}
		args = prependPipeFlag(args)
		userUnits = append(userUnits, compileUnitCmd{
			SourcePath: filepath.Join(sketchDir, cppName),
			Command:    units.command(prof.CompilerBin, args),
		})
	}

	// Compile extra user .c files
	for _, cName := range prep.ExtraCFiles {
		if prof.CCompilerBin == "" || len(prof.CCompileArgs) == 0 {
			return nil, false, fpRetryNone, nil
		}
		objWork := workOutDir + "/" + cName + ".o"
		sketchObjs = append(sketchObjs, objWork)
		repl := map[string]string{
			"{{SKETCH_DIR}}": workSketchDir,
			"{{OUT_DIR}}":    workOutDir,
			"{{SKETCH_CPP}}": workSketchDir + "/" + cName,
			"{{SRC_FILE}}":   workSketchDir + "/" + cName,
			"{{SKETCH_OBJ}}": objWork,
			"{{OBJ_FILE}}":   objWork,
		}
		args := expandProfileArgs(prof.CCompileArgs, repl)
		args = append(args, resolved.IncludeFlags...)
		if hasAnyOverriddenLib {
			args = ensureSketchDirFirst(args, workSketchDir)
		}
		args = prependPipeFlag(args)
		userUnits = append(userUnits, compileUnitCmd{
			SourcePath: filepath.Join(sketchDir, cName),
			Command:    units.command(prof.CCompilerBin, args),
		})
	}

	userWorkers, userCPU := r.parallelCompileBudget(len(userUnits))
	limits := resolveLimits(validated.Spec, in.Limits, r.cfg.MaxLogBytes)
	if usedDynPCH && boards.IsAVRChip(validated.Spec.Chip) && in.Limits.MemoryMaxMB <= 0 && limits.MemoryMaxMB < 1024 {
		// AVR dynamic .gch (e.g. U8g2lib.h ~113 MiB) mmaps larger compiler working sets than the 512 MiB AVR default cap.
		limits.MemoryMaxMB = 1024
	}
	limits.CPUQuotaPct = max(limits.CPUQuotaPct, userCPU)
	if err := emitParallelCompileCommands(&script, jobDir, workRoot, "user", userUnits, userWorkers); err != nil {
		return nil, false, fpRetryNone, nil
	}
	// Shell builtins preserve the single-sandbox warm path.
	mark := func(name string) {
		fmt.Fprintf(&script, ": > %s\n", shellSingleQuote(filepath.Join(workRoot, name)))
	}
	mark(".fp_user_done")
	var userStart time.Time
	var libWait time.Duration

	runScript := func(id string) (sandbox.ExecResult, error) {
		if err := os.WriteFile(filepath.Join(jobDir, "fastpath.sh"), []byte(script.String()), 0o755); err != nil {
			return sandbox.ExecResult{}, err
		}
		if userStart.IsZero() {
			userStart = time.Now()
			stages.SetupMS = userStart.Sub(setupStart).Milliseconds()
		}
		return r.cfg.Sandbox.Run(ctx, sandbox.ExecRequest{
			JobID:        id,
			JobDir:       jobDir,
			Binary:       "/bin/sh",
			Args:         []string{filepath.ToSlash(filepath.Join(workRoot, "fastpath.sh"))},
			ExtraROBinds: extraROBinds,
			Limits:       limits,
			OnLogLine:    in.OnLogLine,
		}), nil
	}
	failure := func(res sandbox.ExecResult) (*CompileOutput, bool, fpRetryReason, error) {
		phaseRaw, _ := os.ReadFile(filepath.Join(jobDir, ".fp_phase"))
		phase := strings.TrimSpace(string(phaseRaw))
		knownCompile := phase == "compile" && !resolved.HasUnconditionalMiss && !resolved.HasConditionalUnknown
		sensitivePCH := pchHdr != "" && (usedDynPCH || len(prep.PreIncludeMacros) > 0 || prep.HasLocalHeaderBeforeInclude)
		terminal := res.TimedOut || ctx.Err() != nil ||
			(knownCompile && !res.LogTruncated && isDefinitiveUserCompileError(res.Logs, validated.Files, !sensitivePCH))
		// Skip a second PCH variant: only a clean compile can settle a PCH-sensitive error.
		if !terminal && phase == "compile" && (sensitivePCH || (pchHdr != "" && hasAnyOverriddenLib)) {
			return nil, false, fpRetryNoPCH, nil
		}
		// Stock CLI ignores sketch-local library overrides. Preserve their direct diagnostics.
		if !terminal && !(knownCompile && hasAnyOverriddenLib) {
			if in.OnLogLine != nil {
				in.OnLogLine(fmt.Sprintf("Fast-path note: fallback to arduino-cli (phase=%s)", phase))
			}
			if phase == "link" {
				return nil, false, fpRetryNone, linkFallbackReason(res.Logs)
			}
			return nil, false, fpRetryNone, nil
		}
		return &CompileOutput{
			JobID:         in.JobID,
			FQBN:          validated.FullFQBN,
			CompileTime:   time.Since(t0),
			Logs:          res.Logs,
			LogTotalBytes: res.LogTotalBytes,
			LogTruncated:  res.LogTruncated,
			FastPath:      true,
		}, true, fpRetryNone, res.Err
	}

	// The sketch needs library headers, not compiled library objects. Keep
	// successful user objects for linking; on a warm hit use one sandbox as usual.
	var userResult sandbox.ExecResult
	if len(lightCold) > 0 || len(heavyCold) > 0 {
		libCtx, cancelLibs := context.WithCancel(ctx)
		defer cancelLibs()

		compileSlot := func(idx int) {
			sl := &slots[idx]
			start := time.Now()
			defer func() { sl.workMS = time.Since(start).Milliseconds() }()
			if libCtx.Err() != nil {
				sl.err = libCtx.Err()
				return
			}
			lib := sl.lib
			var art *CompiledLibraryArtifact
			var err error
			inherited := false
			if sl.depErr == nil {
				if allowIncrementalLibDerive {
					art, inherited, err = r.EnsureLibraryCompiledIncremental(libCtx, baseProf, prof, validated.Spec, compileOpts, lib, sl.ownInc, sl.ownDepHash, reg)
					if err != nil && inherited && libCtx.Err() == nil {
						inherited = false
						art, err = r.EnsureLibraryCompiled(libCtx, prof, validated.Spec, lib, sl.ownInc, sl.ownDepHash)
					}
				} else {
					targetProf := prof
					if r.cfg.EnableHeuristicLibInherit && isDynProfile && canInheritBaseThirdPartyLib(baseProf, prof, validated.Spec, compileOpts, lib, sl.ownInc, reg) {
						targetProf = baseProf
						inherited = true
					}
					art, err = r.EnsureLibraryCompiled(libCtx, targetProf, validated.Spec, lib, sl.ownInc, sl.ownDepHash)
					if err != nil && inherited && libCtx.Err() == nil {
						// Fail-closed retry with the exact dynamic profile flags if base inheritance failed.
						inherited = false
						art, err = r.EnsureLibraryCompiled(libCtx, prof, validated.Spec, lib, sl.ownInc, sl.ownDepHash)
					}
				}
			} else {
				err = sl.depErr
			}
			if err != nil && libCtx.Err() == nil {
				// Fallback for exotic libraries that implicitly rely on headers from another sketch-level library
				inherited = false
				art, err = r.EnsureLibraryCompiled(libCtx, prof, validated.Spec, lib, resolved.IncludeFlags, sketchDepHash)
			}
			sl.art = art
			sl.inherited = inherited
			sl.err = err
			if err != nil {
				cancelLibs()
			}
		}

		// Only overlap independently resolved SDK libraries. User code keeps
		// its own sandbox and diagnostics; the link order is unchanged.
		var waitEarly func()
		if !isDynProfile && !hasAnyOverriddenLib && !resolved.HasUnconditionalMiss && !resolved.HasConditionalUnknown {
			sources := 0
			independent := true
			for _, idx := range lightCold {
				sources += len(slots[idx].lib.SourceFiles)
				independent = independent && slots[idx].depErr == nil
			}
			if n := r.lightOverlap(len(prep.SketchCPPContent), userWorkers, len(lightCold), sources); independent && n > 0 {
				sort.SliceStable(lightCold, func(i, j int) bool {
					return len(slots[lightCold[i]].lib.SourceFiles) > len(slots[lightCold[j]].lib.SourceFiles)
				})
				r.activeSubBuilds.Add(int32(userWorkers))
				waitEarly = r.startLightLibraries(libCtx, lightCold, n, compileSlot)
			}
		}

		userResult, err = runScript("user-" + in.JobID)
		waitStart := time.Now()
		if waitEarly != nil {
			r.activeSubBuilds.Add(-int32(userWorkers))
			if err != nil || userResult.Err != nil {
				cancelLibs()
			}
			waitEarly()
		}
		if err != nil {
			return nil, false, fpRetryNone, nil
		}
		if userResult.Err != nil {
			return failure(userResult)
		}
		limits.Timeout = max(time.Nanosecond, limits.Timeout-userResult.Duration)
		startScript()

		if waitEarly == nil && len(lightCold) > 0 {
			conc, _ := r.parallelCompileBudget(len(lightCold))
			wait := r.startLightLibraries(libCtx, lightCold, min(3, conc), compileSlot)
			wait()
		}
		// Heavy libraries always wait for a successful sketch.
		for _, idx := range heavyCold {
			if libCtx.Err() != nil {
				break
			}
			compileSlot(idx)
		}
		libWait = time.Since(waitStart)
		if ctx.Err() != nil {
			return nil, true, fpRetryNone, ctx.Err()
		}
	}

	// Pass 3 (synchronous deterministic assembly in exact resolved.Libs order for bit-exact link parity).
	for i := range slots {
		sl := &slots[i]
		lib := sl.lib
		if sl.err != nil || (!sl.overridden && sl.art == nil) {
			// Library incompatible for chip or compile error -> transparent arduino-cli fallback
			if in.OnLogLine != nil {
				in.OnLogLine(fmt.Sprintf("Fast-path note: fallback to arduino-cli (lib=%s)", lib.DirName))
			}
			return nil, false, fpRetryNone, nil
		}
		if len(stages.Libraries) < 32 {
			status := "cold"
			switch {
			case sl.overridden:
				status = "override"
			case sl.overrideHit:
				status = "override_hit"
			case lib.PrecompiledFull:
				status = "vendor"
			case len(lib.SourceFiles) == 0:
				status = "header"
			case sl.inherited && sl.art.FromCache:
				status = "inherited"
			case sl.art.FromCache:
				status = "hit"
			}
			stages.Libraries = append(stages.Libraries, buildtrace.Library{Status: status, WorkMS: sl.workMS, PlanHit: sl.planHit})
		}
		if sl.overridden {
			overriddenLibs = append(overriddenLibs, lib)
			libsOverridden++
			continue
		}
		art := sl.art
		if sl.overrideHit {
			overrideCacheHits++
			libsCached++
		} else if sl.inherited {
			libsInherited++
		} else if art.FromCache {
			libsCached++
		} else {
			libsCold++
		}
		libArts[lib.Key] = art
		addROBind(art.ExtraROBind)
		if art.ArchivePath != "" {
			libObjs = append(libObjs, art.ArchivePath)
		}
		libObjs = append(libObjs, art.ObjFiles...)
		precompiledLinkArgs = append(precompiledLinkArgs, art.PrecompiledLinkArgs...)
	}

	libsDiag := fmt.Sprintf("%d(cache:%d,inherit:%d,cold:%d)", len(resolved.Libs), libsCached, libsInherited, libsCold)
	if libsOverridden > 0 || overrideCacheHits > 0 {
		libsDiag = fmt.Sprintf("%d(cache:%d,inherit:%d,cold:%d,override:%d,ovcache:%d)", len(resolved.Libs), libsCached, libsInherited, libsCold, libsOverridden, overrideCacheHits)
	}

	// Check if A10 Split-Link Base+Overlay is enabled and covers all heavy core libs
	// (supports both offline default bases AND asynchronously-materialized dynamic profile bases!).
	var splitMeta *SplitLinkBaseMeta
	var splitBlob []byte
	splitSkipReason := ""
	if allowSplitLink && !boards.IsAVRChip(validated.Spec.Chip) {
		if len(compileOpts) == 0 {
			splitMeta, splitBlob, splitSkipReason = selectBestSplitLinkBase(r.cfg.BaseDir, validated.Spec.Chip, resolved, libArts)
		} else if dynSplitRoot := dynamicProfileSplitRoot(prof); dynSplitRoot != "" {
			splitMeta, splitBlob, splitSkipReason = selectBestSplitLinkBaseInDir(dynSplitRoot, validated.Spec.Chip, resolved, libArts)
			if splitMeta == nil {
				desiredTier := desiredDynamicSplitTier(resolved)
				if canBuildDynamicSplitLink(validated.Spec, compileOpts, desiredTier) {
					if _, statErr := loadSplitLinkBaseEntryFromDir(dynSplitRoot, validated.Spec.Chip, desiredTier); statErr != nil {
						tierCopy := desiredTier
						splitWarmup = func() {
							r.TriggerDynamicSplitLinkWarmup(baseProf, prof, validated.Spec, compileOpts, tierCopy, reg)
						}
						splitSkipReason = "warmup:dyn:" + desiredTier
					}
				}
			}
		}
	}

	// Compile any sketch-customized libraries (e.g. TFT_eSPI with sketch User_Setup.h /
	// User_Setup_Select.h / tft_setup.h) directly inside this job sandbox with -I<workSketchDir>
	// placed strictly ahead of -I<lib.IncludeDir> so both library and sketch share exact ABI/macros.
	var overrideUnits []compileUnitCmd
	for _, lib := range overriddenLibs {
		ownInc, _, _ := ResolveLibraryOwnDeps(lib, prof, validated.Spec, reg)
		incFlags := buildOverriddenLibIncludeFlags(workSketchDir, lib, ownInc, resolved.IncludeFlags)
		var overrideObjs []string
		var hostObjs []string
		var relObjNames []string
		for idx, srcPath := range lib.SourceFiles {
			ext := strings.ToLower(filepath.Ext(srcPath))
			var bin string
			var templateArgs []string
			switch ext {
			case ".c":
				bin = prof.CCompilerBin
				templateArgs = prof.CCompileArgs
			case ".s":
				bin = prof.SCompilerBin
				templateArgs = prof.SCompileArgs
			default:
				bin = prof.CompilerBin
				templateArgs = prof.CompileArgs
			}
			if bin == "" || len(templateArgs) == 0 {
				return nil, false, fpRetryNone, nil
			}
			relName := fmt.Sprintf("override_%s_%03d_%s.o",
				sanitizeCacheToken(lib.DirName), idx, sanitizeCacheToken(filepath.Base(srcPath)))
			objWork := workOutDir + "/" + relName
			overrideObjs = append(overrideObjs, objWork)
			hostObjs = append(hostObjs, filepath.Join(outDir, relName))
			relObjNames = append(relObjNames, relName)
			repl := map[string]string{
				"{{SKETCH_DIR}}": workSketchDir,
				"{{OUT_DIR}}":    workOutDir,
				"{{SKETCH_CPP}}": srcPath,
				"{{SRC_FILE}}":   srcPath,
				"{{SKETCH_OBJ}}": objWork,
				"{{OBJ_FILE}}":   objWork,
			}
			args := expandProfileArgs(templateArgs, repl)
			cleanedArgs := make([]string, 0, len(args)+len(incFlags))
			for _, a := range args {
				if a == "-I"+workSketchDir || a == "-I"+lib.IncludeDir {
					continue
				}
				cleanedArgs = append(cleanedArgs, a)
			}
			cleanedArgs = append(incFlags, cleanedArgs...)
			if ext != ".s" {
				cleanedArgs = prependPipeFlag(cleanedArgs)
			}
			overrideUnits = append(overrideUnits, compileUnitCmd{
				SourcePath: srcPath,
				Command:    formatShellCmd(bin, cleanedArgs),
			})
		}
		art := &CompiledLibraryArtifact{
			Library:             lib,
			ObjFiles:            overrideObjs,
			PrecompiledLinkArgs: append([]string(nil), lib.LDFlags...),
			FromCache:           false,
		}
		libArts[lib.Key] = art
		libObjs = append(libObjs, overrideObjs...)
		precompiledLinkArgs = append(precompiledLinkArgs, art.PrecompiledLinkArgs...)
		ovParent, ovFinalDir, ovKey, _ := r.overrideLibCacheLocation(prof, lib, sketchDepHash, sketchHdrHash)
		pendingOverrideSaves = append(pendingOverrideSaves, pendingOverrideCacheSave{
			lib:          lib,
			cacheParent:  ovParent,
			finalDir:     ovFinalDir,
			cacheKey:     ovKey,
			hostObjPaths: hostObjs,
			relObjNames:  relObjNames,
		})
	}
	if len(overrideUnits) > 0 {
		mark(".fp_override_start")
		ovWorkers, ovCPU := r.parallelCompileBudget(len(overrideUnits))
		limits.CPUQuotaPct = max(limits.CPUQuotaPct, ovCPU)
		if len(overrideUnits) > 2 {
			limits.MemoryMaxMB = max(limits.MemoryMaxMB, 2048)
		}
		if err := emitParallelCompileCommands(&script, jobDir, workRoot, "ov", overrideUnits, ovWorkers); err != nil {
			return nil, false, fpRetryNone, nil
		}
	}

	// Link: when A10 Split-Link is active, attempt ultra-fast (~20ms) overlay link first
	// inside the link sandbox; if any symbol is missing (e.g. BLE/Matter) or section is
	// disallowed (e.g. IRAM_ATTR), seamlessly run A9 full-link on the ALREADY-compiled .o files!
	mark(".fp_link_start")
	fmt.Fprintf(&script, "echo link > %s\n", shellSingleQuote(phaseFileWork))
	modeFileWork := filepath.ToSlash(filepath.Join(workRoot, ".fp_mode"))
	libObjLinkSlice := libObjs
	if len(libObjs) > 32 {
		rspHost := filepath.Join(jobDir, "lib_objs.rsp")
		var rspBuf strings.Builder
		for _, lo := range libObjs {
			rspBuf.WriteString(lo)
			rspBuf.WriteByte('\n')
		}
		if err := os.WriteFile(rspHost, []byte(rspBuf.String()), 0o644); err != nil {
			return nil, false, fpRetryNone, nil
		}
		libObjLinkSlice = []string{"@" + filepath.ToSlash(filepath.Join(workRoot, "lib_objs.rsp"))}
	}
	linkScalarRepl := map[string]string{
		"{{SKETCH_DIR}}": workSketchDir,
		"{{OUT_DIR}}":    workOutDir,
		"{{SKETCH_OBJ}}": sketchObjWork,
		"{{ELF}}":        workOutDir + "/sketch.ino.elf",
		"{{HEX}}":        workOutDir + "/sketch.ino.hex",
	}
	linkSliceRepl := map[string][]string{
		"{{SKETCH_OBJS}}":           sketchObjs,
		"{{LIB_OBJS}}":              libObjLinkSlice,
		"{{PRECOMPILED_LIB_FLAGS}}": precompiledLinkArgs,
	}
	linkArgs := expandLinkArgs(prof.LinkArgs, linkScalarRepl, linkSliceRepl)
	fullLinkCmd := formatShellCmd(prof.LinkerBin, linkArgs)

	if splitMeta != nil && splitMeta.LDBin != "" {
		extraOverlayLibs := filterOverlayExtraLibs(splitMeta, resolved.Libs, libArts)
		overlayELFWork := workOutDir + "/overlay.elf"
		ovArgs := []string{
			"-T", splitMeta.OverlayLDPath,
			"--just-symbols=" + splitMeta.SymELFPath,
			"--gc-sections",
			"-u", "__acbe_user_hdr",
			"--start-group",
			splitMeta.OverlayObj,
		}
		ovArgs = append(ovArgs, sketchObjs...)
		ovArgs = append(ovArgs, extraOverlayLibs...)
		if splitMeta.CoreAPath != "" {
			ovArgs = append(ovArgs, splitMeta.CoreAPath)
		}
		if splitMeta.LibStdCPPPath != "" {
			ovArgs = append(ovArgs, splitMeta.LibStdCPPPath)
		}
		if splitMeta.LibMPath != "" {
			ovArgs = append(ovArgs, splitMeta.LibMPath)
		}
		if splitMeta.LibCPath != "" {
			ovArgs = append(ovArgs, splitMeta.LibCPath)
		}
		if splitMeta.LibGCCPath != "" {
			ovArgs = append(ovArgs, splitMeta.LibGCCPath)
		}
		ovArgs = append(ovArgs, "--end-group", "-o", overlayELFWork)
		splitCmd := formatShellCmd(splitMeta.LDBin, ovArgs)
		splitErrWork := filepath.ToSlash(filepath.Join(workRoot, ".fp_split_err"))
		branch := "if"
		if guard := adcLinkGuard(validated.Spec.Chip, splitMeta.LDBin, validated.Files, sketchObjs); guard != "" {
			fmt.Fprintf(&script, "if %s; then\n  mode=adc\n", guard)
			branch = "elif"
		}
		fmt.Fprintf(&script, "%s %s >/dev/null 2>%s; then\n  mode=split\nelse\n  mode=full\nfi\n", branch, splitCmd, shellSingleQuote(splitErrWork))
		fmt.Fprintf(&script, "echo \"$mode\" > %s\nif [ \"$mode\" != split ]; then\n  %s\nfi\n", shellSingleQuote(modeFileWork), fullLinkCmd)
	} else {
		fmt.Fprintf(&script, "echo full > %s\n", shellSingleQuote(modeFileWork))
		script.WriteString(fullLinkCmd)
		script.WriteByte('\n')
	}

	mark(".fp_link_done")
	// AVR objcopy -> .hex
	if boards.IsAVRChip(validated.Spec.Chip) && prof.ObjcopyBin != "" {
		fmt.Fprintf(&script, "echo objcopy > %s\n", shellSingleQuote(phaseFileWork))
		ocArgs := expandProfileArgs(prof.ObjcopyArgs, linkScalarRepl)
		script.WriteString(formatShellCmd(prof.ObjcopyBin, ocArgs))
		script.WriteByte('\n')
	}

	execRes, err := runScript(in.JobID)
	if err != nil {
		return nil, false, fpRetryNone, nil
	}
	if userResult.LogTotalBytes > 0 {
		room := max(0, limits.MaxLogBytes-len(userResult.Logs))
		execRes.LogTruncated = execRes.LogTruncated || userResult.LogTruncated || len(execRes.Logs) > room
		execRes.Logs = userResult.Logs + execRes.Logs[:min(room, len(execRes.Logs))]
		execRes.LogTotalBytes += userResult.LogTotalBytes
	}
	if execRes.Err != nil {
		return failure(execRes)
	}

	packStart := time.Now()
	// Promote any freshly compiled sketch-overridden library objects into the bounded LRU cache
	// so subsequent sketch.ino edits with the same User_Setup.h / tft_setup.h hit in 0ms!
	for _, pending := range pendingOverrideSaves {
		pending.managed = r.cfg.ManagedCache
		saveOverrideLibCache(pending)
	}

	if units != nil {
		stages.UnitHits, stages.Units = units.commit(), units.seq
		libsDiag += fmt.Sprintf(" units=%d/%d", stages.UnitHits, stages.Units)
	}
	if _, err := os.Stat(filepath.Join(jobDir, ".head-used")); err == nil {
		pchDiag = "private"
	}
	stages.WaitMS = libWait.Milliseconds()
	stages.SketchMS = markerMS(jobDir, userStart, packStart, "", ".fp_user_done")
	stages.LinkMS = markerMS(jobDir, userStart, packStart, ".fp_link_start", ".fp_link_done")
	if len(overrideUnits) > 0 {
		stages.OverrideMS = markerMS(jobDir, userStart, packStart, ".fp_override_start", ".fp_link_start")
	}
	if stages.SketchMS != nil && len(prep.SketchCPPContent) >= minSoloBytes {
		libsDiag += fmt.Sprintf(" sketch_ms=%d lib_wait_ms=%d", *stages.SketchMS, stages.WaitMS)
	}
	recordPlan := func(o *CompileOutput, reason string) {
		if o == nil {
			return
		}
		o.LinkReason = reason
		stages.PackMS = time.Since(packStart).Milliseconds()
		o.Stages = stages
		if usedDynPCH && pchHdr != "" {
			o.seedPCH = filepath.Dir(pchHdr)
		}
		for _, art := range libArts {
			if art != nil && (filepath.Base(art.ArchivePath) == "libAdafruit_NeoPixel.a" || filepath.Base(art.ArchivePath) == "libU8g2.a") {
				o.seedLib = filepath.Dir(art.ArchivePath)
			}
		}
		o.PCH = pchDiag
		if resolved != nil {
			for _, lib := range resolved.Libs {
				if lib != nil && len(o.Libraries) < 32 {
					o.Libraries = append(o.Libraries, lib.DirName)
				}
			}
		}
	}
	modeRaw, _ := os.ReadFile(filepath.Join(jobDir, ".fp_mode"))
	mode := strings.TrimSpace(string(modeRaw))
	if mode == "split" && splitMeta != nil {
		diagTag := fmt.Sprintf("[pch=%s libs=%s]", pchDiag, libsDiag)
		out, handled, serr := r.packSplitLinkFirmware(in, validated, prof, splitMeta, splitBlob, packOpts, outDir, t0, execRes, diagTag)
		if handled {
			if serr == nil {
				recordPlan(out, "split:"+splitMeta.Tier)
				firePostSuccessWarmups()
			}
			return out, true, fpRetryNone, serr
		}
		// Rare post-link rejection or tight-partition overflow -> retry A9 Full-Link FastPath directly!
		return nil, false, fpRetryFullLink, nil
	}
	splitDiag := "na"
	if !boards.IsAVRChip(validated.Spec.Chip) {
		switch {
		case !allowSplitLink:
			splitDiag = "fallback:post_link_check"
		case mode == "adc":
			splitDiag = "skip:adc"
		case splitMeta == nil:
			if splitSkipReason != "" {
				splitDiag = splitSkipReason
			} else if len(compileOpts) > 0 {
				splitDiag = "skip:compile_opts"
			} else {
				splitDiag = "skip:no_base"
			}
		default:
			splitDiag = summarizeSplitFallbackReason(filepath.Join(jobDir, ".fp_split_err"))
		}
	}
	diagTag := fmt.Sprintf("[pch=%s libs=%s split=%s]", pchDiag, libsDiag, splitDiag)
	o, h, e := r.packFastPathFirmware(in, validated, prof, packOpts, outDir, t0, execRes, diagTag)
	if h && e == nil {
		recordPlan(o, splitDiag)
		firePostSuccessWarmups()
	}
	return o, h, fpRetryNone, e
}

// Out-of-window filesystem timestamps are unavailable, not zero-duration stages.
func markerMS(dir string, start, end time.Time, from, to string) *int64 {
	begin := start
	if from != "" {
		fi, err := os.Stat(filepath.Join(dir, from))
		if err != nil || fi.ModTime().Before(start) {
			return nil
		}
		begin = fi.ModTime()
	}
	fi, err := os.Stat(filepath.Join(dir, to))
	if err != nil || fi.ModTime().Before(begin) || fi.ModTime().After(end) {
		return nil
	}
	ms := fi.ModTime().Sub(begin).Milliseconds()
	return &ms
}

// S3 and C6 bases intentionally omit ADC calibration (boot hang). Only pay
// for nm on candidate projects. Inspect actual references, not source text;
// a missing tool or unmatched symbol leaves the normal overlay fallback intact.
func adcLinkGuard(chip, ld string, files map[string]string, objs []string) string {
	if (chip != "esp32s3" && chip != "esp32c6") || !strings.HasSuffix(ld, "-ld") || len(objs) == 0 {
		return ""
	}
	for _, src := range files {
		if strings.Contains(src, "analogRead") || strings.Contains(src, "adc_oneshot_") {
			nm := strings.TrimSuffix(ld, "-ld") + "-nm"
			return formatShellCmd(nm, append([]string{"-u", "-j"}, objs...)) +
				" 2>/dev/null | LC_ALL=C grep -Eqx 'analogRead(MilliVolts)?|adc_oneshot_io_to_channel'"
		}
	}
	return ""
}

func linkFallbackReason(logs string) error {
	// Never expose symbol names, source fragments or host paths in the summary.
	switch {
	case strings.Contains(logs, "multiple definition of"):
		return fmt.Errorf("fast-path link failed: multiple definition")
	case strings.Contains(logs, "undefined reference to"):
		return fmt.Errorf("fast-path link failed: undefined reference")
	case strings.Contains(logs, "overflowed by"):
		return fmt.Errorf("fast-path link failed: region overflow")
	default:
		return fmt.Errorf("fast-path link failed")
	}
}

func (r *Runner) tryCompileFastPathV1(ctx context.Context, in CompileInput, validated *boards.NormalizedInput, prof *FastPathProfile, jobDir, sketchDir, outDir string) (*CompileOutput, bool, error) {
	eligible, usePCH := checkFastPathEligibility(validated, prof)
	if !eligible {
		return nil, false, nil
	}

	cppHostPath := filepath.Join(sketchDir, "sketch.ino.cpp")
	if err := os.WriteFile(cppHostPath, []byte(prepareSketchCPP(validated.Files["sketch.ino"])), 0o644); err != nil {
		return nil, false, nil
	}

	workRoot := r.cfg.Sandbox.WorkRoot(jobDir)
	workSketchDir := filepath.ToSlash(filepath.Join(workRoot, "sketch"))
	workOutDir := filepath.ToSlash(filepath.Join(workRoot, "out"))
	repl := map[string]string{
		"{{SKETCH_DIR}}": workSketchDir,
		"{{OUT_DIR}}":    workOutDir,
		"{{SKETCH_CPP}}": workSketchDir + "/sketch.ino.cpp",
		"{{SKETCH_OBJ}}": workOutDir + "/sketch.ino.cpp.o",
		"{{ELF}}":        workOutDir + "/sketch.ino.elf",
		"{{HEX}}":        workOutDir + "/sketch.ino.hex",
	}

	compArgs := prependPipeFlag(expandProfileArgs(prof.CompileArgs, repl))
	if usePCH && prof.PCHHeader != "" {
		if _, statErr := os.Stat(prof.PCHHeader + ".gch"); statErr == nil {
			compArgs = append([]string{"-include", prof.PCHHeader}, compArgs...)
		}
	}
	linkArgs := expandProfileArgs(prof.LinkArgs, repl)

	var script strings.Builder
	script.WriteString("#!/bin/sh\nset -e\n")
	script.WriteString(formatShellCmd(prof.CompilerBin, compArgs))
	script.WriteByte('\n')
	script.WriteString(formatShellCmd(prof.LinkerBin, linkArgs))
	script.WriteByte('\n')
	if boards.IsAVRChip(validated.Spec.Chip) && prof.ObjcopyBin != "" {
		ocArgs := expandProfileArgs(prof.ObjcopyArgs, repl)
		script.WriteString(formatShellCmd(prof.ObjcopyBin, ocArgs))
		script.WriteByte('\n')
	}

	scriptHostPath := filepath.Join(jobDir, "fastpath.sh")
	if err := os.WriteFile(scriptHostPath, []byte(script.String()), 0o755); err != nil {
		return nil, false, nil
	}

	t0 := time.Now()
	limits := resolveLimits(validated.Spec, in.Limits, r.cfg.MaxLogBytes)
	execRes := r.cfg.Sandbox.Run(ctx, sandbox.ExecRequest{
		JobID:     in.JobID,
		JobDir:    jobDir,
		Binary:    "/bin/sh",
		Args:      []string{filepath.ToSlash(filepath.Join(workRoot, "fastpath.sh"))},
		Limits:    limits,
		OnLogLine: in.OnLogLine,
	})
	if execRes.Err != nil {
		if execRes.TimedOut || ctx.Err() != nil {
			return &CompileOutput{
				JobID:         in.JobID,
				FQBN:          validated.FullFQBN,
				CompileTime:   time.Since(t0),
				Logs:          execRes.Logs,
				LogTotalBytes: execRes.LogTotalBytes,
				LogTruncated:  execRes.LogTruncated,
				FastPath:      true,
			}, true, execRes.Err
		}
		return nil, false, nil
	}

	return r.packFastPathFirmware(in, validated, prof, nil, outDir, t0, execRes, "[v1]")
}

func (r *Runner) packFastPathFirmware(in CompileInput, validated *boards.NormalizedInput, prof *FastPathProfile, packOpts map[string]string, outDir string, t0 time.Time, execRes sandbox.ExecResult, diagTag string) (*CompileOutput, bool, error) {
	elfHostPath := filepath.Join(outDir, "sketch.ino.elf")
	var fwBytes []byte
	var fwExt string
	flashMax := prof.FlashMaxBytes
	if boards.IsAVRChip(validated.Spec.Chip) {
		hexPath := filepath.Join(outDir, "sketch.ino.hex")
		b, err := os.ReadFile(hexPath)
		if err != nil || len(b) == 0 {
			return nil, false, nil
		}
		fwBytes = b
		fwExt = ".hex"
	} else {
		bootMode, bootFreq, flashMode, flashFreq, flashSize := resolveESPPackagingParams(prof, packOpts)
		imgOpts := ESPImageOptions{
			FlashMode: flashMode,
			FlashFreq: flashFreq,
			FlashSize: flashSize,
		}
		appBin, err := ConvertESP32ELFToAppBinWithOptions(validated.Spec.Chip, elfHostPath, imgOpts)
		if err != nil {
			return nil, false, nil
		}

		// Bootloader: reuse prebuilt bootloader.bin when no flash option changed, or generate
		// bit-exact bootloader.bin from SDK bootloader_{boot}_{freq}.elf in ~2ms purely in Go!
		var blBytes []byte
		needsCustomBL := packOpts["FlashMode"] != "" || packOpts["FlashFreq"] != "" || packOpts["FlashSize"] != ""
		if needsCustomBL && prof.SDKDir != "" {
			blElfPath := filepath.Join(prof.SDKDir, "bin", fmt.Sprintf("bootloader_%s_%s.elf", bootMode, bootFreq))
			if _, statErr := os.Stat(blElfPath); statErr != nil {
				return nil, false, nil // unsupported boot/freq combo -> safe fallback to arduino-cli
			}
			blBytes, err = ConvertESP32BootloaderELFToBin(validated.Spec.Chip, blElfPath, imgOpts)
			if err != nil {
				return nil, false, nil
			}
		} else {
			blBytes, err = os.ReadFile(prof.BootloaderPath)
			if err != nil {
				return nil, false, nil
			}
		}

		// Partitions: reuse prebuilt partitions.bin when default, or compile tools/partitions/<scheme>.csv
		// into bit-exact 3072B partitions.bin in <1ms purely in Go!
		var partBytes []byte
		appOffset := prof.AppOffset
		if scheme := packOpts["PartitionScheme"]; scheme != "" && scheme != "default" {
			if prof.PartitionsDir == "" {
				return nil, false, nil
			}
			csvPath, csvErr := ResolvePartitionCSVPath(prof.PartitionsDir, scheme)
			if csvErr != nil {
				return nil, false, nil // unknown partition scheme -> safe fallback to arduino-cli
			}
			partRes, partErr := CompilePartitionCSVFile(csvPath)
			if partErr != nil {
				return nil, false, nil
			}
			partBytes = partRes.Data
			appOffset = partRes.AppOffset
			if partRes.AppMaxBytes > 0 {
				flashMax = partRes.AppMaxBytes
			}
		} else {
			partBytes, err = os.ReadFile(prof.PartitionsPath)
			if err != nil {
				return nil, false, nil
			}
		}

		if flashMax > 0 && int64(len(appBin)) > flashMax {
			return &CompileOutput{
				JobID:         in.JobID,
				FQBN:          validated.FullFQBN,
				CompileTime:   time.Since(t0),
				Logs:          fmt.Sprintf("Sketch too big (%d bytes > maximum %d bytes for partition scheme)", len(appBin), flashMax),
				LogTotalBytes: 96,
				FastPath:      true,
			}, true, fmt.Errorf("sketch too big (%d bytes > max %d bytes)", len(appBin), flashMax)
		}

		app0Bytes, err := os.ReadFile(prof.BootApp0Path)
		if err != nil {
			return nil, false, nil
		}
		merged, err := MergeESP32Bin([]FlashSegment{
			{Offset: prof.BootloaderOffset, Data: blBytes},
			{Offset: prof.PartitionsOffset, Data: partBytes},
			{Offset: prof.BootApp0Offset, Data: app0Bytes},
			{Offset: appOffset, Data: appBin},
		})
		if err != nil {
			return nil, false, nil
		}
		fwBytes = merged
		fwExt = ".merged.bin"
	}

	sum := sha256.Sum256(fwBytes)
	usage := parseELFMemoryUsage(validated.Spec.Chip, elfHostPath, flashMax, prof.RAMMaxBytes)
	r.recordCompletion(in, &execRes, fmt.Sprintf("Fast-path compile+link+pack succeeded (%dms, %d bytes)", time.Since(t0).Milliseconds(), len(fwBytes)), diagTag)

	return &CompileOutput{
		JobID:         in.JobID,
		FQBN:          validated.FullFQBN,
		FirmwareName:  "firmware" + fwExt,
		FirmwareExt:   fwExt,
		FirmwareBytes: fwBytes,
		FirmwareSize:  int64(len(fwBytes)),
		SHA256:        hex.EncodeToString(sum[:]),
		CompileTime:   time.Since(t0),
		Usage:         usage,
		Logs:          execRes.Logs,
		LogTotalBytes: execRes.LogTotalBytes,
		LogTruncated:  execRes.LogTruncated,
		FastPath:      true,
	}, true, nil
}

func (r *Runner) packSplitLinkFirmware(
	in CompileInput,
	validated *boards.NormalizedInput,
	prof *FastPathProfile,
	splitMeta *SplitLinkBaseMeta,
	splitBlob []byte,
	packOpts map[string]string,
	outDir string,
	t0 time.Time,
	execRes sandbox.ExecResult,
	diagTag string,
) (*CompileOutput, bool, error) {
	overlayELFPath := filepath.Join(outDir, "overlay.elf")
	bootMode, bootFreq, flashMode, flashFreq, flashSize := resolveESPPackagingParams(prof, packOpts)
	imgOpts := ESPImageOptions{
		FlashMode: flashMode,
		FlashFreq: flashFreq,
		FlashSize: flashSize,
	}

	flashMax := prof.FlashMaxBytes
	var partBytes []byte
	var err error
	appOffset := prof.AppOffset
	if scheme := packOpts["PartitionScheme"]; scheme != "" && scheme != "default" {
		if prof.PartitionsDir == "" {
			return nil, false, nil
		}
		csvPath, csvErr := ResolvePartitionCSVPath(prof.PartitionsDir, scheme)
		if csvErr != nil {
			return nil, false, nil
		}
		partRes, partErr := CompilePartitionCSVFile(csvPath)
		if partErr != nil {
			return nil, false, nil
		}
		partBytes = partRes.Data
		appOffset = partRes.AppOffset
		if partRes.AppMaxBytes > 0 {
			flashMax = partRes.AppMaxBytes
		}
	} else {
		partBytes, err = os.ReadFile(prof.PartitionsPath)
		if err != nil {
			return nil, false, nil
		}
	}

	appBin, usage, err := SpliceSplitLinkAppBin(validated.Spec.Chip, splitMeta, splitBlob, overlayELFPath, imgOpts, flashMax, prof.RAMMaxBytes)
	if err != nil {
		return nil, false, nil
	}
	if flashMax > 0 && int64(len(appBin)) > flashMax {
		// If split-link base + user overlay exceeds partition max (e.g. tight default 1.25MB partition
		// with large extra libraries), fall back cleanly to full-link / arduino-cli where GC shrinks the app!
		return nil, false, nil
	}

	var blBytes []byte
	needsCustomBL := packOpts["FlashMode"] != "" || packOpts["FlashFreq"] != "" || packOpts["FlashSize"] != ""
	if needsCustomBL && prof.SDKDir != "" {
		blElfPath := filepath.Join(prof.SDKDir, "bin", fmt.Sprintf("bootloader_%s_%s.elf", bootMode, bootFreq))
		if _, statErr := os.Stat(blElfPath); statErr != nil {
			return nil, false, nil
		}
		blBytes, err = ConvertESP32BootloaderELFToBin(validated.Spec.Chip, blElfPath, imgOpts)
		if err != nil {
			return nil, false, nil
		}
	} else {
		blBytes, err = os.ReadFile(prof.BootloaderPath)
		if err != nil {
			return nil, false, nil
		}
	}

	app0Bytes, err := os.ReadFile(prof.BootApp0Path)
	if err != nil {
		return nil, false, nil
	}
	merged, err := MergeESP32Bin([]FlashSegment{
		{Offset: prof.BootloaderOffset, Data: blBytes},
		{Offset: prof.PartitionsOffset, Data: partBytes},
		{Offset: prof.BootApp0Offset, Data: app0Bytes},
		{Offset: appOffset, Data: appBin},
	})
	if err != nil {
		return nil, false, nil
	}

	sum := sha256.Sum256(merged)
	r.recordCompletion(in, &execRes, fmt.Sprintf("Split-Link (%s) compile+overlay+pack succeeded (%dms, %d bytes)", splitMeta.Tier, time.Since(t0).Milliseconds(), len(merged)), diagTag)
	return &CompileOutput{
		JobID:         in.JobID,
		FQBN:          validated.FullFQBN,
		FirmwareName:  "firmware.merged.bin",
		FirmwareExt:   ".merged.bin",
		FirmwareBytes: merged,
		FirmwareSize:  int64(len(merged)),
		SHA256:        hex.EncodeToString(sum[:]),
		CompileTime:   time.Since(t0),
		Usage:         usage,
		Logs:          execRes.Logs,
		LogTotalBytes: execRes.LogTotalBytes,
		LogTruncated:  execRes.LogTruncated,
		FastPath:      true,
		SplitLink:     true,
	}, true, nil
}

// Persist the same diagnostic line delivered over SSE so direct POST and
// status-only clients see the actual linker, PCH and library cache usage.
func (r *Runner) recordCompletion(in CompileInput, res *sandbox.ExecResult, line, tag string) {
	if tag != "" {
		line += " " + tag
	}
	if in.OnLogLine != nil {
		in.OnLogLine(line)
	}
	limit := in.Limits.MaxLogBytes
	if limit <= 0 {
		limit = r.cfg.MaxLogBytes
	}
	if limit <= 0 {
		limit = sandbox.DefaultMaxLogBytes
	}
	if res.Logs != "" && !strings.HasSuffix(res.Logs, "\n") {
		line = "\n" + line
	}
	line += "\n"
	res.LogTotalBytes += int64(len(line))
	if len(line) > limit-len(res.Logs) {
		res.LogTruncated = true
		return
	}
	res.Logs += line
}
