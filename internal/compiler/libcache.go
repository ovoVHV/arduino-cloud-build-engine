package compiler

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

// LibraryInfo describes a discovered Arduino library (platform-bundled or user/libraries).
type LibraryInfo struct {
	Key                 string // "core:<dir>" or "user:<dir>"
	Scope               string // "core" or "user"
	DirName             string
	Name                string
	RootDir             string
	IncludeDir          string
	HasUtilityDir       bool
	ArchScore           int // 2 = exact arch match, 1 = wildcard "*" or empty
	DotALinkage         bool
	PrecompiledFull     bool
	PrecompiledLibDir   string
	PrecompiledLibNames []string
	LDFlags             []string
	Depends             []string
	Headers             map[string]bool // top-level header filenames and relative paths under IncludeDir
	SourceFiles         []string        // sorted .c/.cpp/.cc/.cxx/.S/.s files to compile
	AllScanFiles        []string        // headers + sources scanned for transitive #include deps
	ContentHash         string          // fail-closed SHA-256 over all BoM-relevant files
}

// ResolvedLibraries holds the full transitive set of libraries required by a sketch.
type ResolvedLibraries struct {
	Libs                  []*LibraryInfo
	IncludeFlags          []string
	UnresolvedIncludes    []string
	HasUnconditionalMiss  bool
	HasConditionalUnknown bool
}

// CompiledLibraryArtifact describes linker inputs for one precompiled or on-demand compiled library.
type CompiledLibraryArtifact struct {
	Library             *LibraryInfo
	ObjFiles            []string
	ArchivePath         string
	PrecompiledLinkArgs []string
	ExtraROBind         string
	FromCache           bool
}

// PrecompiledLibEntry records an offline-precompiled bundled library inside profile.json.
type PrecompiledLibEntry struct {
	Artifacts    []libraryFileDigest `json:"artifacts,omitempty"`
	Scope        string              `json:"scope"`
	DirName      string              `json:"dir_name"`
	ContentHash  string              `json:"content_hash"`
	DotALinkage  bool                `json:"dot_a_linkage,omitempty"`
	ObjFiles     []string            `json:"obj_files,omitempty"`
	ArchivePath  string              `json:"archive_path,omitempty"`
	Incompatible bool                `json:"incompatible,omitempty"`
}

type includeRef struct {
	Delim       string // "<" or `"`
	Header      string
	Conditional bool
}

var (
	ppDirectiveRe = regexp.MustCompile(`^\s*#\s*([a-zA-Z_]+)\s*(.*)$`)
	definedExprRe = regexp.MustCompile(`(!)?\s*defined\s*(?:\(\s*([A-Za-z_][A-Za-z0-9_]*)\s*\)|\s+([A-Za-z_][A-Za-z0-9_]*))`)
	identRe       = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// extractActiveIncludes parses #include directives from C/C++ source while respecting
// comments and basic preprocessor conditionals (#ifdef/#ifndef/#if defined/#if 0/#else/#endif)
// evaluated against initialDefines (board/profile -D macros).
func extractActiveIncludes(src string, initialDefines map[string]bool) []includeRef {
	refs, _ := extractActiveIncludesWithDefs(src, initialDefines, false)
	return refs
}

func extractActiveIncludesWithDefs(src string, initialDefines map[string]bool, collectDefs bool) ([]includeRef, []string) {
	if strings.IndexByte(src, '#') < 0 {
		return nil, nil
	}
	cleaned := stripCComments(src)
	defines := make(map[string]bool, len(initialDefines)+16)
	for k, v := range initialDefines {
		if v {
			defines[k] = true
		}
	}
	var addedDefsMap map[string]bool
	if collectDefs {
		addedDefsMap = make(map[string]bool)
	}

	type condFrame struct {
		parentActive bool
		active       bool
		branchTaken  bool
		unknown      bool
	}
	var stack []condFrame
	isActive := func() (bool, bool) {
		if len(stack) == 0 {
			return true, false
		}
		top := stack[len(stack)-1]
		if !top.parentActive {
			return false, false
		}
		if top.unknown {
			return true, true
		}
		return top.active, false
	}

	var refs []includeRef
	pos := 0
	for pos < len(cleaned) {
		nl := strings.IndexByte(cleaned[pos:], '\n')
		var line string
		if nl < 0 {
			line = cleaned[pos:]
			pos = len(cleaned)
		} else {
			line = cleaned[pos : pos+nl]
			pos += nl + 1
		}
		// Zero-regex fast skip for the ~99.9% of non-preprocessor lines (e.g. 38 MB u8g2_fonts.c).
		i := 0
		for i < len(line) && (line[i] == ' ' || line[i] == '\t' || line[i] == '\r') {
			i++
		}
		if i >= len(line) || line[i] != '#' {
			continue
		}
		m := ppDirectiveRe.FindStringSubmatch(line[i:])
		if len(m) != 3 {
			continue
		}
		dir := m[1]
		rest := strings.TrimSpace(m[2])
		parentAct, parentUnk := isActive()

		switch dir {
		case "define":
			if parentAct && !parentUnk {
				fields := strings.Fields(rest)
				if len(fields) > 0 {
					name := fields[0]
					isFuncMacro := false
					if idx := strings.IndexByte(name, '('); idx > 0 {
						name = name[:idx]
						isFuncMacro = true
					}
					if identRe.MatchString(name) {
						defines[name] = true
						if collectDefs && !isFuncMacro && !initialDefines[name] && !looksLikeIncludeGuardMacro(name) {
							addedDefsMap[name] = true
						}
					}
				}
			}
		case "undef":
			if parentAct && !parentUnk {
				fields := strings.Fields(rest)
				if len(fields) > 0 && identRe.MatchString(fields[0]) {
					delete(defines, fields[0])
					if collectDefs {
						delete(addedDefsMap, fields[0])
					}
				}
			}
		case "ifdef":
			sym := firstToken(rest)
			if !parentAct {
				stack = append(stack, condFrame{parentActive: false})
			} else if parentUnk || sym == "" {
				stack = append(stack, condFrame{parentActive: true, active: true, unknown: true})
			} else {
				v := defines[sym]
				stack = append(stack, condFrame{parentActive: true, active: v, branchTaken: v})
			}
		case "ifndef":
			sym := firstToken(rest)
			if !parentAct {
				stack = append(stack, condFrame{parentActive: false})
			} else if parentUnk || sym == "" {
				stack = append(stack, condFrame{parentActive: true, active: true, unknown: true})
			} else {
				v := !defines[sym]
				stack = append(stack, condFrame{parentActive: true, active: v, branchTaken: v})
			}
		case "if":
			if !parentAct {
				stack = append(stack, condFrame{parentActive: false})
			} else if parentUnk {
				stack = append(stack, condFrame{parentActive: true, active: true, unknown: true})
			} else if val, ok := evalSimplePPExpr(rest, defines); ok {
				stack = append(stack, condFrame{parentActive: true, active: val, branchTaken: val})
			} else {
				stack = append(stack, condFrame{parentActive: true, active: true, unknown: true})
			}
		case "elif":
			if len(stack) > 0 {
				top := &stack[len(stack)-1]
				if !top.parentActive {
					top.active = false
				} else if top.unknown {
					top.active = true
				} else if top.branchTaken {
					top.active = false
				} else if val, ok := evalSimplePPExpr(rest, defines); ok {
					top.active = val
					if val {
						top.branchTaken = true
					}
				} else {
					top.unknown = true
					top.active = true
				}
			}
		case "else":
			if len(stack) > 0 {
				top := &stack[len(stack)-1]
				if !top.parentActive {
					top.active = false
				} else if top.unknown {
					top.active = true
				} else {
					top.active = !top.branchTaken
					top.branchTaken = true
				}
			}
		case "endif":
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case "include":
			if !parentAct {
				continue
			}
			im := includeDirectiveRe.FindStringSubmatch(line)
			if len(im) == 3 {
				hdr := strings.TrimSpace(im[2])
				if hdr != "" {
					refs = append(refs, includeRef{
						Delim:       im[1],
						Header:      hdr,
						Conditional: parentUnk || len(stack) > 0,
					})
				}
			}
		}
	}
	var addedDefs []string
	if len(addedDefsMap) > 0 {
		addedDefs = make([]string, 0, len(addedDefsMap))
		for k := range addedDefsMap {
			addedDefs = append(addedDefs, k)
		}
		sort.Strings(addedDefs)
	}
	return refs, addedDefs
}

func looksLikeIncludeGuardMacro(name string) bool {
	up := strings.ToUpper(name)
	for _, sfx := range []string{"_H", "_H_", "_HH", "_HH_", "_HPP", "_HPP_", "_INCLUDED", "_INCLUDED_"} {
		if strings.HasSuffix(up, sfx) {
			return true
		}
	}
	return false
}

type cachedFileScanEntry struct {
	size      int64
	modTimeNS int64
	refs      []includeRef
	addedDefs []string
}

type cachedFileSHAEntry struct {
	size      int64
	modTimeNS int64
	shaHex    string
}

type scannedFileRefs struct {
	path string
	refs []includeRef
}

var (
	fileScanCacheMu sync.RWMutex
	fileScanCache   = make(map[string]cachedFileScanEntry)

	fileSHACacheMu sync.RWMutex
	fileSHACache   = make(map[string]cachedFileSHAEntry)

	sdkMacroCacheMu sync.RWMutex
	sdkMacroCache   = make(map[string]cachedSDKMacrosEntry)

	sysHeaderCacheMu sync.RWMutex
	sysHeaderCache   = make(map[string]*cachedSysHeaderSet)

	sdkHeaderPathCacheMu sync.RWMutex
	sdkHeaderPathCache   = make(map[string]string)

	profileDefinesCacheMu sync.RWMutex
	profileDefinesCache   = make(map[string]cachedProfileDefines)
)

type cachedSysHeaderSet struct {
	anchorDir   string
	anchorMtime int64
	mu          sync.RWMutex
	headers     map[string]bool
}

type cachedProfileDefines struct {
	defines map[string]bool
	sig     string
}

type cachedSDKMacrosEntry struct {
	size      int64
	modTimeNS int64
	macros    []string
}

const fileStatCacheMinAge = 2 * time.Second

func hashDefinesMap(defines map[string]bool) string {
	keys := make([]string, 0, len(defines))
	for k, v := range defines {
		if v {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func cachedScanFile(path, defsSig string, defines map[string]bool, collectDefs bool) ([]includeRef, []string) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, nil
	}
	cacheable := time.Since(fi.ModTime()) > fileStatCacheMinAge
	ck := path + "|" + defsSig
	if collectDefs {
		ck += "|d"
	}
	if cacheable {
		fileScanCacheMu.RLock()
		if ent, ok := fileScanCache[ck]; ok && ent.size == fi.Size() && ent.modTimeNS == fi.ModTime().UnixNano() {
			fileScanCacheMu.RUnlock()
			return ent.refs, ent.addedDefs
		}
		fileScanCacheMu.RUnlock()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil
	}
	refs, added := extractActiveIncludesWithDefs(string(raw), defines, collectDefs)
	if cacheable {
		fileScanCacheMu.Lock()
		fileScanCache[ck] = cachedFileScanEntry{
			size:      fi.Size(),
			modTimeNS: fi.ModTime().UnixNano(),
			refs:      refs,
			addedDefs: added,
		}
		fileScanCacheMu.Unlock()
	}
	return refs, added
}

// resolveLocalLibInclude resolves an #include directive inside a library file to an existing
// header/source file beneath lib.IncludeDir (excluding Fonts/ bitmap data tables).
func resolveLocalLibInclude(lib *LibraryInfo, fromPath string, ref includeRef) (string, bool) {
	if lib == nil || lib.IncludeDir == "" {
		return "", false
	}
	hdr := filepath.ToSlash(strings.TrimSpace(ref.Header))
	if hdr == "" || strings.Contains(hdr, "..") {
		return "", false
	}
	lowHdr := strings.ToLower(hdr)
	if strings.HasPrefix(lowHdr, "fonts/") {
		return "", false
	}
	ext := strings.ToLower(filepath.Ext(hdr))
	if !libHeaderExts[ext] && !libSourceExts[ext] {
		return "", false
	}
	relPath := filepath.FromSlash(hdr)
	cands := make([]string, 0, 3)
	if ref.Delim == `"` && fromPath != "" {
		cands = append(cands, filepath.Join(filepath.Dir(fromPath), relPath))
	}
	cands = append(cands, filepath.Join(lib.IncludeDir, relPath))
	if lib.HasUtilityDir {
		cands = append(cands, filepath.Join(lib.IncludeDir, "utility", relPath))
	}
	for _, cand := range cands {
		clean := filepath.Clean(cand)
		rel, err := filepath.Rel(lib.IncludeDir, clean)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if st, err := os.Stat(clean); err == nil && !st.IsDir() {
			return clean, true
		}
	}
	return "", false
}

// scanLibraryAllFiles scans a library's headers first so active capability macros defined in
// library headers (e.g. U8x8lib.h's U8X8_HAVE_HW_SPI / U8X8_HAVE_HW_I2C or TFT_eSPI's
// User_Setup.h SMOOTH_FONT) propagate when scanning nested local headers (e.g.
// Processors/TFT_eSPI_ESP32_S3.h -> FS.h + SPIFFS.h) and .c/.cpp translation units.
// Results are cached per (file, size, mtime, definesSig) for <1ms hits.
func scanLibraryAllFiles(lib *LibraryInfo, baseDefsSig string, baseDefines map[string]bool) []scannedFileRefs {
	if lib == nil || len(lib.AllScanFiles) == 0 {
		return nil
	}
	var hdrFiles, srcFiles []string
	scanned := make(map[string]bool, len(lib.AllScanFiles)+8)
	for _, p := range lib.AllScanFiles {
		scanned[filepath.Clean(p)] = true
		if libHeaderExts[strings.ToLower(filepath.Ext(p))] {
			hdrFiles = append(hdrFiles, p)
		} else {
			srcFiles = append(srcFiles, p)
		}
	}
	out := make([]scannedFileRefs, 0, len(lib.AllScanFiles)+8)
	var libAdded []string
	seenAdded := make(map[string]bool)
	for _, p := range hdrFiles {
		refs, added := cachedScanFile(p, baseDefsSig, baseDefines, true)
		if len(refs) > 0 {
			out = append(out, scannedFileRefs{path: p, refs: refs})
		}
		for _, d := range added {
			if !seenAdded[d] {
				seenAdded[d] = true
				libAdded = append(libAdded, d)
			}
		}
	}

	buildMergedDefs := func() (map[string]bool, string) {
		if len(libAdded) == 0 {
			return baseDefines, baseDefsSig
		}
		sort.Strings(libAdded)
		merged := make(map[string]bool, len(baseDefines)+len(libAdded))
		for k, v := range baseDefines {
			if v {
				merged[k] = true
			}
		}
		h := sha256.New()
		h.Write([]byte(baseDefsSig))
		for _, d := range libAdded {
			merged[d] = true
			h.Write([]byte{'|'})
			h.Write([]byte(d))
		}
		return merged, hex.EncodeToString(h.Sum(nil))[:16]
	}

	curDefs, curDefsSig := buildMergedDefs()

	const maxNestedLocalFiles = 64
	nestedCount := 0
	var localQueue []string
	enqueueNested := func(fromPath string, refs []includeRef) {
		for _, ref := range refs {
			if nestedCount+len(localQueue) >= maxNestedLocalFiles {
				return
			}
			if lp, ok := resolveLocalLibInclude(lib, fromPath, ref); ok && !scanned[lp] {
				scanned[lp] = true
				localQueue = append(localQueue, lp)
			}
		}
	}
	for _, sf := range out {
		enqueueNested(sf.path, sf.refs)
	}
	drainNested := func(collectDefs bool) {
		for len(localQueue) > 0 && nestedCount < maxNestedLocalFiles {
			lp := localQueue[0]
			localQueue = localQueue[1:]
			nestedCount++
			refs, added := cachedScanFile(lp, curDefsSig, curDefs, collectDefs)
			if len(refs) > 0 {
				out = append(out, scannedFileRefs{path: lp, refs: refs})
				enqueueNested(lp, refs)
			}
			if collectDefs && len(added) > 0 {
				changed := false
				for _, d := range added {
					if !seenAdded[d] {
						seenAdded[d] = true
						libAdded = append(libAdded, d)
						changed = true
					}
				}
				if changed {
					curDefs, curDefsSig = buildMergedDefs()
				}
			}
		}
	}

	// Follow nested local headers (e.g. Processors/TFT_eSPI_ESP32*.h, Extensions/*.h) with header defs active.
	drainNested(true)

	for _, p := range srcFiles {
		refs, _ := cachedScanFile(p, curDefsSig, curDefs, false)
		if len(refs) > 0 {
			out = append(out, scannedFileRefs{path: p, refs: refs})
			enqueueNested(p, refs)
		}
	}
	// Follow any nested local implementation files #include'd by .c/.cpp sources (e.g. Processors/*.c).
	drainNested(false)
	return out
}

func firstToken(s string) string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// evalSimplePPExpr evaluates common Arduino preprocessor expressions such as
// "0", "1", "defined(ESP32)", "!defined(ARDUINO_ARCH_AVR)", and "||"/"&&" chains.
func evalSimplePPExpr(expr string, defines map[string]bool) (bool, bool) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return false, false
	}
	if expr == "0" {
		return false, true
	}
	if expr == "1" {
		return true, true
	}
	// Split on || first (lowest precedence)
	if strings.Contains(expr, "||") {
		parts := strings.Split(expr, "||")
		anyUnknown := false
		for _, p := range parts {
			v, ok := evalSimplePPExpr(p, defines)
			if !ok {
				anyUnknown = true
				continue
			}
			if v {
				return true, true
			}
		}
		if anyUnknown {
			return false, false
		}
		return false, true
	}
	// Split on && next
	if strings.Contains(expr, "&&") {
		parts := strings.Split(expr, "&&")
		anyUnknown := false
		for _, p := range parts {
			v, ok := evalSimplePPExpr(p, defines)
			if !ok {
				anyUnknown = true
				continue
			}
			if !v {
				return false, true
			}
		}
		if anyUnknown {
			return false, false
		}
		return true, true
	}
	// Strip outer balanced parentheses if wrapping whole expression
	for strings.HasPrefix(expr, "(") && strings.HasSuffix(expr, ")") && isBalancedOuterParens(expr) {
		expr = strings.TrimSpace(expr[1 : len(expr)-1])
	}
	if m := definedExprRe.FindStringSubmatch(expr); len(m) == 4 && strings.TrimSpace(m[0]) == expr {
		sym := m[2]
		if sym == "" {
			sym = m[3]
		}
		v := defines[sym]
		if m[1] == "!" {
			v = !v
		}
		return v, true
	}
	if strings.HasPrefix(expr, "!") {
		inner := strings.TrimSpace(expr[1:])
		if identRe.MatchString(inner) {
			return !defines[inner], true
		}
	}
	if identRe.MatchString(expr) {
		// Bare macro name in #if FOO: only definitely false if known undefined? No, could be 0 or 1;
		// treat as unknown unless explicitly present in defines with non-zero truthiness.
		return false, false
	}
	return false, false
}

func isBalancedOuterParens(s string) bool {
	depth := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '(' {
			depth++
		} else if s[i] == ')' {
			depth--
			if depth == 0 && i < len(s)-1 {
				return false
			}
		}
	}
	return depth == 0
}

// getProfileDefinesCached returns (defines, baseDefsSig) for (prof, spec), caching the
// immutable 2,000+ ESP-IDF sdkconfig/soc_caps macro map when all located SDK headers are mature.
// Callers MUST treat the returned map as read-only.
func getProfileDefinesCached(prof *FastPathProfile, spec boards.Spec) (map[string]bool, string) {
	if prof == nil {
		defs := buildProfileDefines(prof, spec)
		return defs, hashDefinesMap(defs)
	}
	sysKey := hashSysIncludeDirs(prof.SystemIncludeDirs)
	var kh strings.Builder
	kh.WriteString(string(spec.ArchPool))
	kh.WriteByte('|')
	kh.WriteString(spec.Chip)
	kh.WriteByte('|')
	kh.WriteString(sysKey)
	for _, d := range prof.Defines {
		kh.WriteByte('|')
		kh.WriteString(d)
	}
	for _, a := range prof.CompileArgs {
		if strings.HasPrefix(a, "-D") || strings.HasPrefix(a, "-mmcu=") {
			kh.WriteByte('|')
			kh.WriteString(a)
		}
	}

	cacheable := true
	if spec.ArchPool != boards.PoolAVR && len(prof.SystemIncludeDirs) > 0 {
		for _, hdr := range []string{"sdkconfig.h", "soc/soc_caps.h", "esp_arduino_version.h"} {
			p, fi, ok := locateSDKHeaderCached(sysKey, prof.SystemIncludeDirs, hdr)
			if !ok {
				kh.WriteString("|missing:" + hdr)
				continue
			}
			if time.Since(fi.ModTime()) <= fileStatCacheMinAge {
				cacheable = false
			}
			fmt.Fprintf(&kh, "|%s:%d:%d", p, fi.Size(), fi.ModTime().UnixNano())
		}
	}

	ck := kh.String()
	if cacheable {
		profileDefinesCacheMu.RLock()
		if ent, ok := profileDefinesCache[ck]; ok {
			profileDefinesCacheMu.RUnlock()
			return ent.defines, ent.sig
		}
		profileDefinesCacheMu.RUnlock()
	}

	defs := buildProfileDefinesWithSysKey(prof, spec, sysKey)
	sig := hashDefinesMap(defs)
	if cacheable {
		profileDefinesCacheMu.Lock()
		if len(profileDefinesCache) > 256 {
			profileDefinesCache = make(map[string]cachedProfileDefines, 64)
		}
		profileDefinesCache[ck] = cachedProfileDefines{defines: defs, sig: sig}
		profileDefinesCacheMu.Unlock()
	}
	return defs, sig
}

func locateSDKHeaderCached(sysKey string, sysDirs []string, relHeader string) (string, os.FileInfo, bool) {
	pk := sysKey + "|" + relHeader
	sdkHeaderPathCacheMu.RLock()
	cachedPath, hasCached := sdkHeaderPathCache[pk]
	sdkHeaderPathCacheMu.RUnlock()
	if hasCached {
		if cachedPath == "" {
			return "", nil, false
		}
		if fi, err := os.Stat(cachedPath); err == nil && !fi.IsDir() {
			return cachedPath, fi, true
		}
	}
	relFS := filepath.FromSlash(relHeader)
	for _, dir := range sysDirs {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, relFS)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			if time.Since(fi.ModTime()) > fileStatCacheMinAge {
				sdkHeaderPathCacheMu.Lock()
				sdkHeaderPathCache[pk] = p
				sdkHeaderPathCacheMu.Unlock()
			}
			return p, fi, true
		}
	}
	return "", nil, false
}

// buildProfileDefines extracts active macro names from profile compile args + profile Defines + target arch.
func buildProfileDefines(prof *FastPathProfile, spec boards.Spec) map[string]bool {
	sysKey := ""
	if prof != nil {
		sysKey = hashSysIncludeDirs(prof.SystemIncludeDirs)
	}
	return buildProfileDefinesWithSysKey(prof, spec, sysKey)
}

func buildProfileDefinesWithSysKey(prof *FastPathProfile, spec boards.Spec, sysKey string) map[string]bool {
	defs := map[string]bool{
		"__cplusplus": true,
	}
	if spec.ArchPool == boards.PoolAVR {
		defs["__AVR__"] = true
		defs["ARDUINO_ARCH_AVR"] = true
		mcu := ""
		if prof != nil {
			for _, a := range prof.CompileArgs {
				if strings.HasPrefix(a, "-mmcu=") {
					mcu = strings.ToLower(strings.TrimPrefix(a, "-mmcu="))
					break
				}
			}
		}
		switch mcu {
		case "atmega2560":
			defs["__AVR_ATmega2560__"] = true
		case "atmega1280":
			defs["__AVR_ATmega1280__"] = true
		case "atmega168":
			defs["__AVR_ATmega168__"] = true
		default:
			if spec.Chip == "avr_mega" {
				defs["__AVR_ATmega2560__"] = true
			} else {
				defs["__AVR_ATmega328P__"] = true
			}
		}
	} else {
		defs["ESP32"] = true
		defs["ARDUINO_ARCH_ESP32"] = true
		defs["ESP_PLATFORM"] = true
		switch spec.Chip {
		case "esp32":
			defs["CONFIG_IDF_TARGET_ESP32"] = true
		case "esp32s2":
			defs["CONFIG_IDF_TARGET_ESP32S2"] = true
		case "esp32s3":
			defs["CONFIG_IDF_TARGET_ESP32S3"] = true
		case "esp32c3":
			defs["CONFIG_IDF_TARGET_ESP32C3"] = true
		case "esp32c5":
			defs["CONFIG_IDF_TARGET_ESP32C5"] = true
		case "esp32c6":
			defs["CONFIG_IDF_TARGET_ESP32C6"] = true
		}
	}
	if prof == nil {
		return defs
	}
	for _, d := range prof.Defines {
		addDefineToken(defs, d)
	}
	for _, a := range prof.CompileArgs {
		if strings.HasPrefix(a, "-D") {
			addDefineToken(defs, a[2:])
		}
	}
	// Load real ESP-IDF / platform capability headers from prof.SystemIncludeDirs so
	// libraries gating transitive #includes on CONFIG_* / SOC_* / ESP_ARDUINO_VERSION_*
	// (e.g. BLE2902.cpp -> #if defined(SOC_BLE_SUPPORTED) && defined(CONFIG_BLUEDROID_ENABLED) -> <Preferences.h>)
	// resolve identically to the real compiler preprocessor across all chips and core versions.
	if spec.ArchPool != boards.PoolAVR && len(prof.SystemIncludeDirs) > 0 {
		for _, hdr := range []string{"sdkconfig.h", "soc/soc_caps.h", "esp_arduino_version.h"} {
			for _, m := range loadSDKHeaderMacrosCached(sysKey, prof.SystemIncludeDirs, hdr) {
				defs[m] = true
			}
		}
	}
	return defs
}

// loadSDKHeaderMacros resolves relHeader across sysDirs (matching C preprocessor search order)
// and returns all non-function, non-include-guard #define names, cached by (path, size, mtime).
func loadSDKHeaderMacros(sysDirs []string, relHeader string) []string {
	return loadSDKHeaderMacrosCached(hashSysIncludeDirs(sysDirs), sysDirs, relHeader)
}

func loadSDKHeaderMacrosCached(sysKey string, sysDirs []string, relHeader string) []string {
	p, fi, ok := locateSDKHeaderCached(sysKey, sysDirs, relHeader)
	if !ok {
		return nil
	}
	cacheable := time.Since(fi.ModTime()) > fileStatCacheMinAge
	if cacheable {
		sdkMacroCacheMu.RLock()
		if ent, ok := sdkMacroCache[p]; ok && ent.size == fi.Size() && ent.modTimeNS == fi.ModTime().UnixNano() {
			sdkMacroCacheMu.RUnlock()
			return ent.macros
		}
		sdkMacroCacheMu.RUnlock()
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	cleaned := stripCComments(string(raw))
	seen := make(map[string]bool, 256)
	macros := make([]string, 0, 256)
	pos := 0
	for pos < len(cleaned) {
		nl := strings.IndexByte(cleaned[pos:], '\n')
		var line string
		if nl < 0 {
			line = cleaned[pos:]
			pos = len(cleaned)
		} else {
			line = cleaned[pos : pos+nl]
			pos += nl + 1
		}
		s := strings.TrimSpace(line)
		if len(s) < 8 || s[0] != '#' {
			continue
		}
		s = strings.TrimSpace(s[1:])
		if !strings.HasPrefix(s, "define") {
			continue
		}
		if len(s) == 6 || (s[6] != ' ' && s[6] != '\t') {
			continue
		}
		rest := strings.TrimSpace(s[6:])
		if rest == "" {
			continue
		}
		// Extract token up to whitespace or '('; skip function-like macros FOO(...)
		end := 0
		for end < len(rest) && rest[end] != ' ' && rest[end] != '\t' && rest[end] != '(' {
			end++
		}
		if end == 0 || (end < len(rest) && rest[end] == '(') {
			continue
		}
		name := rest[:end]
		if !identRe.MatchString(name) || looksLikeIncludeGuardMacro(name) || seen[name] {
			continue
		}
		seen[name] = true
		macros = append(macros, name)
	}
	if cacheable {
		sdkMacroCacheMu.Lock()
		sdkMacroCache[p] = cachedSDKMacrosEntry{
			size:      fi.Size(),
			modTimeNS: fi.ModTime().UnixNano(),
			macros:    macros,
		}
		sdkMacroCacheMu.Unlock()
	}
	return macros
}

func addDefineToken(defs map[string]bool, tok string) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return
	}
	name := tok
	val := "1"
	if eq := strings.IndexByte(tok, '='); eq > 0 {
		name = tok[:eq]
		val = strings.TrimSpace(tok[eq+1:])
	}
	if !identRe.MatchString(name) {
		return
	}
	if val == "0" {
		// Still "defined" for #ifdef, wait: #ifdef FOO is true even for -DFOO=0!
		defs[name] = true
		return
	}
	defs[name] = true
}

var libSourceExts = map[string]bool{
	".c":   true,
	".cpp": true,
	".cc":  true,
	".cxx": true,
	".s":   true,
}

var libHeaderExts = map[string]bool{
	".h":   true,
	".hpp": true,
	".hh":  true,
	".hxx": true,
}

var bomLibHashExts = map[string]bool{
	".h": true, ".hpp": true, ".hh": true, ".hxx": true,
	".c": true, ".cpp": true, ".cc": true, ".cxx": true,
	".s": true, ".inc": true, ".tpp": true, ".inl": true, ".a": true,
}

// LibraryRegistry holds all compatible platform-bundled and user third-party libraries for a board.
type LibraryRegistry struct {
	TargetArch string
	Chip       string
	Libs       []*LibraryInfo
	ByKey      map[string]*LibraryInfo
	ByName     map[string][]*LibraryInfo
	ByHeader   map[string][]*LibraryInfo
}

func targetArchForSpec(spec boards.Spec) string {
	if spec.ArchPool == boards.PoolAVR {
		return "avr"
	}
	return "esp32"
}

type cachedLibRegistryEntry struct {
	coreRoot  string
	coreMtime int64
	userRoot  string
	userMtime int64
	reg       *LibraryRegistry
}

var (
	libRegCacheMu sync.RWMutex
	libRegCache   = make(map[string]cachedLibRegistryEntry)
)

func cloneRegistryFreshHashes(src *LibraryRegistry) *LibraryRegistry {
	dst := &LibraryRegistry{
		TargetArch: src.TargetArch,
		Chip:       src.Chip,
		Libs:       make([]*LibraryInfo, len(src.Libs)),
		ByKey:      make(map[string]*LibraryInfo, len(src.ByKey)),
		ByName:     make(map[string][]*LibraryInfo, len(src.ByName)),
		ByHeader:   make(map[string][]*LibraryInfo, len(src.ByHeader)),
	}
	for i, orig := range src.Libs {
		cp := *orig
		cp.ContentHash = "" // Always verify resolved library files via fileSHACache (fail-closed)
		dst.Libs[i] = &cp
		dst.ByKey[cp.Key] = &cp
		lowName := strings.ToLower(cp.Name)
		dst.ByName[lowName] = append(dst.ByName[lowName], &cp)
		lowDir := strings.ToLower(cp.DirName)
		if lowDir != lowName {
			dst.ByName[lowDir] = append(dst.ByName[lowDir], &cp)
		}
		for hdr := range cp.Headers {
			dst.ByHeader[hdr] = append(dst.ByHeader[hdr], &cp)
		}
	}
	return dst
}

// DiscoverLibraries scans both platform-bundled libraries and user/libraries according to
// Arduino Library Specification 1.5. Mature library directories (mtime > 2s) are cached in
// memory and automatically invalidated whenever core or user library directories change.
func DiscoverLibraries(baseDir string, spec boards.Spec) (*LibraryRegistry, error) {
	arch := targetArchForSpec(spec)

	// Determine core & user library roots + directory mtimes first (2 fast stat calls).
	coreLibRoot := ""
	var coreMtime int64
	coreCacheable := true
	platParent := filepath.Join(baseDir, spec.PlatSubdir)
	if entries, err := os.ReadDir(platParent); err == nil {
		var verDirs []string
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				verDirs = append(verDirs, e.Name())
			}
		}
		sort.Strings(verDirs)
		if len(verDirs) == 1 {
			coreLibRoot = filepath.Join(platParent, verDirs[0], "libraries")
			if fi, err := os.Stat(coreLibRoot); err == nil && fi.IsDir() {
				coreMtime = fi.ModTime().UnixNano()
				if time.Since(fi.ModTime()) <= fileStatCacheMinAge {
					coreCacheable = false
				}
			}
		}
	}

	userLibRoot := filepath.Join(baseDir, "user", "libraries")
	var userMtime int64
	userExists := false
	userCacheable := true
	if fi, err := os.Stat(userLibRoot); err == nil && fi.IsDir() {
		userExists = true
		userMtime = fi.ModTime().UnixNano()
		if time.Since(fi.ModTime()) <= fileStatCacheMinAge {
			userCacheable = false
		}
	}

	cacheKey := baseDir + "|" + spec.PlatSubdir + "|" + arch + "|" + spec.Chip
	if coreCacheable && userCacheable {
		libRegCacheMu.RLock()
		if ent, ok := libRegCache[cacheKey]; ok &&
			ent.coreRoot == coreLibRoot && ent.coreMtime == coreMtime &&
			ent.userRoot == userLibRoot && ent.userMtime == userMtime {
			libRegCacheMu.RUnlock()
			return cloneRegistryFreshHashes(ent.reg), nil
		}
		libRegCacheMu.RUnlock()
	}

	reg := &LibraryRegistry{
		TargetArch: arch,
		Chip:       spec.Chip,
		ByKey:      make(map[string]*LibraryInfo),
		ByName:     make(map[string][]*LibraryInfo),
		ByHeader:   make(map[string][]*LibraryInfo),
	}

	// 1. Platform bundled libraries
	if coreLibRoot != "" {
		if err := scanLibraryRoot(coreLibRoot, "core", arch, spec.Chip, reg); err != nil {
			return nil, err
		}
	}

	// 2. User / third-party libraries
	if userExists {
		if err := scanLibraryRoot(userLibRoot, "user", arch, spec.Chip, reg); err != nil {
			return nil, err
		}
	}

	if coreCacheable && userCacheable {
		libRegCacheMu.Lock()
		libRegCache[cacheKey] = cachedLibRegistryEntry{
			coreRoot:  coreLibRoot,
			coreMtime: coreMtime,
			userRoot:  userLibRoot,
			userMtime: userMtime,
			reg:       reg,
		}
		libRegCacheMu.Unlock()
		return cloneRegistryFreshHashes(reg), nil
	}
	return reg, nil
}

func scanLibraryRoot(rootDir, scope, targetArch, chip string, reg *LibraryRegistry) error {
	entries, err := os.ReadDir(rootDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read library root %s: %w", rootDir, err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		libDir := filepath.Join(rootDir, e.Name())
		info, ok := inspectSingleLibrary(libDir, e.Name(), scope, targetArch, chip)
		if !ok {
			continue
		}
		reg.Libs = append(reg.Libs, info)
		reg.ByKey[info.Key] = info
		lowName := strings.ToLower(info.Name)
		reg.ByName[lowName] = append(reg.ByName[lowName], info)
		lowDir := strings.ToLower(info.DirName)
		if lowDir != lowName {
			reg.ByName[lowDir] = append(reg.ByName[lowDir], info)
		}
		for hdr := range info.Headers {
			reg.ByHeader[hdr] = append(reg.ByHeader[hdr], info)
		}
	}
	return nil
}

func inspectSingleLibrary(libDir, dirName, scope, targetArch, chip string) (*LibraryInfo, bool) {
	props := parseLibProperties(filepath.Join(libDir, "library.properties"))
	archScore := matchLibArch(props["architectures"], targetArch)
	// Match Arduino CLI behavior: keep user libraries with non-matching architectures
	// at lowest priority (ArchScore=0) so widely used legacy libraries like LiquidCrystal_I2C
	// still resolve on ESP32 when no architecture-compatible alternative provides the header.
	if archScore == 0 && scope != "user" {
		return nil, false
	}

	name := strings.TrimSpace(props["name"])
	if name == "" {
		name = dirName
	}

	srcSub := filepath.Join(libDir, "src")
	isV15 := false
	incDir := libDir
	if st, err := os.Stat(srcSub); err == nil && st.IsDir() {
		isV15 = true
		incDir = srcSub
	}
	hasUtil := false
	if st, err := os.Stat(filepath.Join(incDir, "utility")); err == nil && st.IsDir() {
		hasUtil = true
	}

	info := &LibraryInfo{
		Key:           scope + ":" + dirName,
		Scope:         scope,
		DirName:       dirName,
		Name:          name,
		RootDir:       libDir,
		IncludeDir:    incDir,
		HasUtilityDir: hasUtil,
		ArchScore:     archScore,
		DotALinkage:   strings.EqualFold(strings.TrimSpace(props["dot_a_linkage"]), "true"),
		Headers:       make(map[string]bool),
	}

	if depsRaw := strings.TrimSpace(props["depends"]); depsRaw != "" {
		for _, dep := range strings.Split(depsRaw, ",") {
			dep = strings.TrimSpace(dep)
			if idx := strings.IndexByte(dep, '('); idx > 0 {
				dep = strings.TrimSpace(dep[:idx])
			}
			if dep != "" {
				info.Depends = append(info.Depends, dep)
			}
		}
	}

	// Check vendor precompiled=full / precompiled=true archives under IncludeDir/<chip>/
	preVal := strings.ToLower(strings.TrimSpace(props["precompiled"]))
	if preVal == "full" || preVal == "true" {
		archArchiveDir := filepath.Join(incDir, chip)
		if st, err := os.Stat(archArchiveDir); err == nil && st.IsDir() {
			if aEntries, err := os.ReadDir(archArchiveDir); err == nil {
				for _, ae := range aEntries {
					if !ae.IsDir() && strings.HasPrefix(ae.Name(), "lib") && strings.HasSuffix(ae.Name(), ".a") {
						libStem := strings.TrimSuffix(strings.TrimPrefix(ae.Name(), "lib"), ".a")
						if libStem != "" {
							info.PrecompiledLibNames = append(info.PrecompiledLibNames, libStem)
						}
					}
				}
				sort.Strings(info.PrecompiledLibNames)
			}
			if len(info.PrecompiledLibNames) > 0 {
				info.PrecompiledLibDir = archArchiveDir
				if preVal == "full" {
					info.PrecompiledFull = true
				}
			}
		}
	}
	if ldRaw := strings.TrimSpace(props["ldflags"]); ldRaw != "" {
		for _, tok := range strings.Fields(ldRaw) {
			// Accept only safe linker flags like -lFoo, -lm, -Wl,...
			if strings.HasPrefix(tok, "-l") || strings.HasPrefix(tok, "-L") || strings.HasPrefix(tok, "-Wl,") {
				info.LDFlags = append(info.LDFlags, tok)
			}
		}
	}

	// Walk IncludeDir for headers and source files
	_ = filepath.WalkDir(incDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if path == incDir {
				return nil
			}
			base := d.Name()
			if strings.HasPrefix(base, ".") || base == "examples" || base == "extras" || base == "src_cpp_backup" {
				return filepath.SkipDir
			}
			if !isV15 {
				// Arduino Library Spec 1.0 compiles root/ and direct files inside utility/ ONLY
				// (non-recursive — skipping platform subdirs like RF24/utility/wiringPi, RPi, MRAA).
				rel, _ := filepath.Rel(incDir, path)
				slashRel := filepath.ToSlash(rel)
				if slashRel != "utility" {
					return filepath.SkipDir
				}
			}
			return nil
		}
		rel, err := filepath.Rel(incDir, path)
		if err != nil {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		name := d.Name()
		if strings.HasSuffix(name, ".orig") || strings.Contains(name, ".bak") {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(name))
		if libHeaderExts[ext] {
			info.Headers[slashRel] = true
			if !strings.Contains(slashRel, "/") {
				info.Headers[name] = true
			}
			info.AllScanFiles = append(info.AllScanFiles, path)
		} else if libSourceExts[ext] {
			if !info.PrecompiledFull {
				info.SourceFiles = append(info.SourceFiles, path)
			}
			info.AllScanFiles = append(info.AllScanFiles, path)
		}
		return nil
	})

	// Only register includes= entries from library.properties that ACTUALLY exist inside incDir!
	// Libraries like MD_MAX72XX declare `includes=MD_MAX72xx.h,SPI.h` (for Arduino IDE's menu);
	// registering non-existent external headers like SPI.h into info.Headers falsely marks them
	// as self-owned and hijacks reg.ByHeader["SPI.h"] away from core:SPI!
	if incProp := strings.TrimSpace(props["includes"]); incProp != "" {
		for _, h := range strings.Split(incProp, ",") {
			h = filepath.ToSlash(strings.TrimSpace(h))
			if h == "" || strings.Contains(h, "..") {
				continue
			}
			if st, err := os.Stat(filepath.Join(incDir, filepath.FromSlash(h))); err == nil && !st.IsDir() {
				info.Headers[h] = true
			}
		}
	}

	sort.Strings(info.SourceFiles)
	sort.Strings(info.AllScanFiles)
	if len(info.Headers) == 0 && len(info.SourceFiles) == 0 && !info.PrecompiledFull {
		return nil, false
	}
	return info, true
}

func parseLibProperties(path string) map[string]string {
	out := make(map[string]string)
	raw, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if idx := strings.IndexByte(line, '='); idx > 0 {
			k := strings.TrimSpace(line[:idx])
			v := strings.TrimSpace(line[idx+1:])
			out[k] = v
		}
	}
	return out
}

func matchLibArch(archProp, targetArch string) int {
	archProp = strings.TrimSpace(archProp)
	if archProp == "" {
		return 1
	}
	best := 0
	for _, part := range strings.Split(archProp, ",") {
		p := strings.ToLower(strings.TrimSpace(part))
		if p == targetArch {
			return 2
		}
		if p == "*" {
			best = 1
		}
	}
	return best
}

// ComputeLibraryContentHash computes a strict fail-closed SHA-256 over all BoM-relevant files
// in lib.RootDir (matching internal/bom exclusion policy: .*, examples, src_cpp_backup).
func ComputeLibraryContentHash(lib *LibraryInfo) (string, error) {
	if lib.ContentHash != "" {
		return lib.ContentHash, nil
	}
	type fileRec struct {
		rel  string
		path string
	}
	var recs []fileRec
	err := filepath.WalkDir(lib.RootDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path == lib.RootDir {
				return nil
			}
			base := d.Name()
			if base == "examples" || base == "src_cpp_backup" || strings.HasPrefix(base, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if strings.HasSuffix(name, ".orig") || strings.Contains(name, ".bak") {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(name))
		if name != "library.properties" && !bomLibHashExts[ext] {
			return nil
		}
		rel, err := filepath.Rel(lib.RootDir, path)
		if err != nil {
			return err
		}
		recs = append(recs, fileRec{rel: filepath.ToSlash(rel), path: path})
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("walk library %s for hash: %w", lib.DirName, err)
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].rel < recs[j].rel })

	h := sha256.New()
	for _, r := range recs {
		fi, err := os.Stat(r.path)
		if err != nil {
			return "", fmt.Errorf("stat library file %s: %w", r.path, err)
		}
		cacheable := time.Since(fi.ModTime()) > fileStatCacheMinAge
		if cacheable {
			fileSHACacheMu.RLock()
			if ent, ok := fileSHACache[r.path]; ok && ent.size == fi.Size() && ent.modTimeNS == fi.ModTime().UnixNano() {
				fileSHACacheMu.RUnlock()
				fmt.Fprintf(h, "%s:%d:%s\n", r.rel, ent.size, ent.shaHex)
				continue
			}
			fileSHACacheMu.RUnlock()
		}
		f, err := os.Open(r.path)
		if err != nil {
			return "", fmt.Errorf("open library file %s: %w", r.path, err)
		}
		fh := sha256.New()
		n, copyErr := io.Copy(fh, f)
		_ = f.Close()
		if copyErr != nil {
			return "", fmt.Errorf("hash library file %s: %w", r.path, copyErr)
		}
		sumHex := hex.EncodeToString(fh.Sum(nil))
		if cacheable && n == fi.Size() {
			fileSHACacheMu.Lock()
			fileSHACache[r.path] = cachedFileSHAEntry{
				size:      fi.Size(),
				modTimeNS: fi.ModTime().UnixNano(),
				shaHex:    sumHex,
			}
			fileSHACacheMu.Unlock()
		}
		fmt.Fprintf(h, "%s:%d:%s\n", r.rel, n, sumHex)
	}
	lib.ContentHash = hex.EncodeToString(h.Sum(nil))
	return lib.ContentHash, nil
}

// pickBestLibrary selects the highest-priority library providing hdr following Arduino CLI rules:
// 1. Exact stem match with library folder/name
// 2. Exact architecture match over wildcard "*"
// 3. User library ("user") over platform bundled ("core")
// 4. Deterministic lexicographic DirName tie-breaker.
func (reg *LibraryRegistry) pickBestLibrary(hdr string) *LibraryInfo {
	cands := reg.ByHeader[hdr]
	if len(cands) == 0 {
		return nil
	}
	if len(cands) == 1 {
		return cands[0]
	}
	stem := strings.TrimSuffix(filepath.Base(hdr), filepath.Ext(hdr))
	best := cands[0]
	for _, c := range cands[1:] {
		if compareLibCandidate(c, best, stem) > 0 {
			best = c
		}
	}
	return best
}

func compareLibCandidate(a, b *LibraryInfo, headerStem string) int {
	// 0. Architecture-compatible libraries (ArchScore > 0) always beat incompatible fallbacks (ArchScore == 0).
	aCompat := a.ArchScore > 0
	bCompat := b.ArchScore > 0
	if aCompat != bCompat {
		if aCompat {
			return 1
		}
		return -1
	}
	aExact := strings.EqualFold(a.DirName, headerStem) || strings.EqualFold(a.Name, headerStem)
	bExact := strings.EqualFold(b.DirName, headerStem) || strings.EqualFold(b.Name, headerStem)
	if aExact != bExact {
		if aExact {
			return 1
		}
		return -1
	}
	if a.ArchScore != b.ArchScore {
		if a.ArchScore > b.ArchScore {
			return 1
		}
		return -1
	}
	if a.Scope != b.Scope {
		if a.Scope == "user" {
			return 1
		}
		return -1
	}
	if a.DirName < b.DirName {
		return 1
	}
	return -1
}

func hashSysIncludeDirs(sysIncludeDirs []string) string {
	if len(sysIncludeDirs) == 0 {
		return ""
	}
	h := sha256.New()
	for _, d := range sysIncludeDirs {
		h.Write([]byte(d))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// newSysHeaderMatcher returns a memoized system-header predicate for sysIncludeDirs.
// For mature read-only SDK/toolchain directory trees (>2s old), lookups are cached across
// compilations in memory (turning ~334 os.Stat syscalls per header into an O(1) map lookup).
// For brand-new directories (e.g. unit test temp dirs), a per-call cache is used instead.
func newSysHeaderMatcher(sysIncludeDirs []string) func(string) bool {
	if len(sysIncludeDirs) == 0 {
		return func(string) bool { return false }
	}
	key := hashSysIncludeDirs(sysIncludeDirs)
	sysHeaderCacheMu.RLock()
	ent, ok := sysHeaderCache[key]
	sysHeaderCacheMu.RUnlock()
	if ok && ent != nil {
		if ent.anchorDir == "" {
			return ent.lookup(sysIncludeDirs)
		}
		if fi, err := os.Stat(ent.anchorDir); err == nil && fi.IsDir() && fi.ModTime().UnixNano() == ent.anchorMtime {
			return ent.lookup(sysIncludeDirs)
		}
	}

	allMature := true
	anchorDir := ""
	var anchorMtime int64
	for _, dir := range sysIncludeDirs {
		if dir == "" {
			continue
		}
		fi, err := os.Stat(dir)
		if err != nil || !fi.IsDir() {
			continue
		}
		if anchorDir == "" {
			anchorDir = dir
			anchorMtime = fi.ModTime().UnixNano()
		}
		if time.Since(fi.ModTime()) <= fileStatCacheMinAge {
			allMature = false
			break
		}
	}

	if allMature && anchorDir != "" {
		fresh := &cachedSysHeaderSet{
			anchorDir:   anchorDir,
			anchorMtime: anchorMtime,
			headers:     make(map[string]bool, 128),
		}
		sysHeaderCacheMu.Lock()
		if len(sysHeaderCache) > 64 {
			sysHeaderCache = make(map[string]*cachedSysHeaderSet, 16)
		}
		sysHeaderCache[key] = fresh
		sysHeaderCacheMu.Unlock()
		return fresh.lookup(sysIncludeDirs)
	}

	local := make(map[string]bool, 64)
	return func(hdr string) bool {
		if hdr == "" || strings.Contains(hdr, "..") {
			return false
		}
		if v, hit := local[hdr]; hit {
			return v
		}
		v := isSystemHeader(hdr, sysIncludeDirs)
		local[hdr] = v
		return v
	}
}

func (c *cachedSysHeaderSet) lookup(sysIncludeDirs []string) func(string) bool {
	return func(hdr string) bool {
		if hdr == "" || strings.Contains(hdr, "..") {
			return false
		}
		c.mu.RLock()
		v, hit := c.headers[hdr]
		c.mu.RUnlock()
		if hit {
			return v
		}
		v = isSystemHeader(hdr, sysIncludeDirs)
		c.mu.Lock()
		c.headers[hdr] = v
		c.mu.Unlock()
		return v
	}
}

// isSystemHeader checks whether hdr exists in any of the profile's core/SDK/toolchain include dirs
// or falls under well-known system header prefixes.
func isSystemHeader(hdr string, sysIncludeDirs []string) bool {
	if hdr == "" || strings.Contains(hdr, "..") {
		return false
	}
	for _, dir := range sysIncludeDirs {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, filepath.FromSlash(hdr))
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return true
		}
	}
	return false
}

// ResolveSketchLibraries transitively resolves all Arduino libraries required by sketch files.
func ResolveSketchLibraries(
	files map[string]string,
	prof *FastPathProfile,
	spec boards.Spec,
	reg *LibraryRegistry,
) (*ResolvedLibraries, error) {
	defines, baseDefsSig := getProfileDefinesCached(prof, spec)
	sysDirs := prof.SystemIncludeDirs
	isSysHdr := newSysHeaderMatcher(sysDirs)

	// Deterministic file iteration order
	fnames := make([]string, 0, len(files))
	for k := range files {
		fnames = append(fnames, k)
	}
	sort.Strings(fnames)

	res := &ResolvedLibraries{}
	seenLib := make(map[string]bool)
	// Track unresolved sketch includes as hdr -> isUnconditional (true if any non-conditional ref).
	unresolvedOrder := make([]string, 0)
	unresolvedUncond := make(map[string]bool)

	var visitLib func(lib *LibraryInfo)
	var resolveRef func(ref includeRef, localFiles map[string]bool, ownerLib *LibraryInfo)

	visitLib = func(lib *LibraryInfo) {
		if lib == nil || seenLib[lib.Key] {
			return
		}
		seenLib[lib.Key] = true
		res.Libs = append(res.Libs, lib)

		// Depth-first traversal matching arduino-cli's exact include/library link order!
		for _, depName := range lib.Depends {
			cands := reg.ByName[strings.ToLower(depName)]
			if len(cands) > 0 {
				best := cands[0]
				for _, c := range cands[1:] {
					if compareLibCandidate(c, best, depName) > 0 {
						best = c
					}
				}
				visitLib(best)
			}
		}

		seenExternal := make(map[string]bool, 32)
		for _, sf := range scanLibraryAllFiles(lib, baseDefsSig, defines) {
			fileDir := filepath.Dir(sf.path)
			for _, ref := range sf.refs {
				hdr := filepath.ToSlash(strings.TrimSpace(ref.Header))
				if hdr == "" || lib.Headers[hdr] {
					continue
				}
				if ref.Delim == `"` {
					relKey := fileDir + "|" + hdr
					if seenExternal[relKey] {
						continue
					}
					seenExternal[relKey] = true
					if _, err := os.Stat(filepath.Join(fileDir, filepath.FromSlash(hdr))); err == nil {
						continue
					}
				} else {
					sysKey := "<" + hdr
					if seenExternal[sysKey] {
						continue
					}
					seenExternal[sysKey] = true
				}
				resolveRef(ref, nil, lib)
			}
		}
	}

	resolveRef = func(ref includeRef, localFiles map[string]bool, ownerLib *LibraryInfo) {
		hdr := filepath.ToSlash(strings.TrimSpace(ref.Header))
		if hdr == "" {
			return
		}
		// Local file in sketch or owning library
		if ref.Delim == `"` {
			if localFiles != nil && localFiles[hdr] {
				return
			}
			if ownerLib != nil {
				if ownerLib.Headers[hdr] {
					return
				}
				if _, err := os.Stat(filepath.Join(ownerLib.IncludeDir, filepath.FromSlash(hdr))); err == nil {
					return
				}
				if ownerLib.HasUtilityDir {
					if _, err := os.Stat(filepath.Join(ownerLib.IncludeDir, "utility", filepath.FromSlash(hdr))); err == nil {
						return
					}
				}
			}
		}
		// Core / Variant / SDK / C/C++ stdlib header
		if isSysHdr(hdr) {
			return
		}
		// Check owning library headers even for <...>
		if ownerLib != nil && ownerLib.Headers[hdr] {
			return
		}
		// Match installed Arduino library (user or platform bundled)
		if lib := reg.pickBestLibrary(hdr); lib != nil {
			visitLib(lib)
			return
		}
		// Check well-known SDK/C++ headers as fallback when SystemIncludeDirs is empty (v1 profile)
		for _, pfx := range safeSDKHeaderPrefixes {
			if strings.HasPrefix(hdr, pfx) {
				return
			}
		}
		// Only record unresolved headers from user sketch files (libraries often have optional #ifdef includes)
		if ownerLib == nil {
			if _, exists := unresolvedUncond[hdr]; !exists {
				unresolvedOrder = append(unresolvedOrder, hdr)
				unresolvedUncond[hdr] = !ref.Conditional
			} else if !ref.Conditional {
				unresolvedUncond[hdr] = true
			}
		}
	}

	sketchLocalSet := make(map[string]bool, len(files))
	for k := range files {
		sketchLocalSet[k] = true
	}

	// Scan all user sketch files in deterministic order (sketch.ino first, then remaining sorted)
	if content, ok := files["sketch.ino"]; ok {
		for _, ref := range extractActiveIncludes(content, defines) {
			resolveRef(ref, sketchLocalSet, nil)
		}
	}
	for _, fn := range fnames {
		if fn == "sketch.ino" {
			continue
		}
		for _, ref := range extractActiveIncludes(files[fn], defines) {
			resolveRef(ref, sketchLocalSet, nil)
		}
	}

	// Second pass: headers included from sketch files (e.g. <User_Setups/Setup25_TTGO_T_Display.h>
	// inside a user's User_Setup_Select.h or User_Setup.h) may live in a subdirectory of an already
	// resolved v1.0 library such as TFT_eSPI. Resolve and scan them cleanly instead of flagging a miss!
	for _, hdr := range unresolvedOrder {
		matchedLib := (*LibraryInfo)(nil)
		matchedPath := ""
		if !strings.Contains(hdr, "..") {
			relPath := filepath.FromSlash(hdr)
			for _, lib := range res.Libs {
				cand := filepath.Clean(filepath.Join(lib.IncludeDir, relPath))
				rel, err := filepath.Rel(lib.IncludeDir, cand)
				if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					continue
				}
				if st, err := os.Stat(cand); err == nil && !st.IsDir() {
					matchedLib = lib
					matchedPath = cand
					break
				}
			}
		}
		if matchedLib != nil {
			refs, _ := cachedScanFile(matchedPath, baseDefsSig, defines, false)
			for _, ref := range refs {
				resolveRef(ref, nil, matchedLib)
			}
			continue
		}
		res.UnresolvedIncludes = append(res.UnresolvedIncludes, hdr)
		if unresolvedUncond[hdr] {
			res.HasUnconditionalMiss = true
		} else {
			res.HasConditionalUnknown = true
		}
	}

	// Compute fail-closed content SHA-256 for every resolved library & deduplicate -I flags
	seenInc := make(map[string]bool, len(res.Libs))
	for _, lib := range res.Libs {
		if _, err := ComputeLibraryContentHash(lib); err != nil {
			return nil, err
		}
		if !seenInc[lib.IncludeDir] {
			seenInc[lib.IncludeDir] = true
			res.IncludeFlags = append(res.IncludeFlags, "-I"+lib.IncludeDir)
		}
	}
	return res, nil
}

// sketchLibraryOverrideFiles returns the sorted sketch-local config header filenames present
// in files that customize a resolved third-party library's own compilation (not just sketch.ino).
// When non-empty, fast-path compiles the library per-job with -I<sketchDir> preceding
// -I<lib.IncludeDir> and skips shared library/dynamic-PCH caches for that library.
func sketchLibraryOverrideFiles(files map[string]string, lib *LibraryInfo) []string {
	if lib == nil || len(files) == 0 || lib.Scope != "user" {
		return nil
	}
	var candidates []string
	switch lib.DirName {
	case "TFT_eSPI":
		candidates = []string{"User_Setup.h", "User_Setup_Select.h", "tft_setup.h"}
	default:
		return nil
	}
	var matched []string
	for _, name := range candidates {
		if _, ok := files[name]; ok {
			matched = append(matched, name)
		}
	}
	return matched
}

// ResolveLibraryOwnDeps computes the isolated transitive dependency closure for a single library.
// Keying runtime library caches by ONLY lib's own real dependencies (rather than all unrelated
// libraries included by the user's sketch) guarantees 0ms cache hits across any arbitrary
// combination of libraries while remaining 100% fail-closed when any real dependency changes.
func ResolveLibraryOwnDeps(
	rootLib *LibraryInfo,
	prof *FastPathProfile,
	spec boards.Spec,
	reg *LibraryRegistry,
) ([]string, string, error) {
	if rootLib == nil {
		return nil, "", fmt.Errorf("nil library")
	}
	defines, baseDefsSig := getProfileDefinesCached(prof, spec)
	sysDirs := prof.SystemIncludeDirs
	isSysHdr := newSysHeaderMatcher(sysDirs)

	var closure []*LibraryInfo
	seen := make(map[string]bool)

	var visit func(lib *LibraryInfo)
	visit = func(lib *LibraryInfo) {
		if lib == nil || seen[lib.Key] {
			return
		}
		seen[lib.Key] = true
		closure = append(closure, lib)

		for _, depName := range lib.Depends {
			cands := reg.ByName[strings.ToLower(depName)]
			if len(cands) > 0 {
				best := cands[0]
				for _, c := range cands[1:] {
					if compareLibCandidate(c, best, depName) > 0 {
						best = c
					}
				}
				visit(best)
			}
		}

		seenExternal := make(map[string]bool, 32)
		for _, sf := range scanLibraryAllFiles(lib, baseDefsSig, defines) {
			fileDir := filepath.Dir(sf.path)
			for _, ref := range sf.refs {
				hdr := filepath.ToSlash(strings.TrimSpace(ref.Header))
				if hdr == "" || lib.Headers[hdr] {
					continue
				}
				if ref.Delim == `"` {
					relKey := fileDir + "|" + hdr
					if seenExternal[relKey] {
						continue
					}
					seenExternal[relKey] = true
					if _, err := os.Stat(filepath.Join(fileDir, filepath.FromSlash(hdr))); err == nil {
						continue
					}
					if _, err := os.Stat(filepath.Join(lib.IncludeDir, filepath.FromSlash(hdr))); err == nil {
						continue
					}
					if lib.HasUtilityDir {
						if _, err := os.Stat(filepath.Join(lib.IncludeDir, "utility", filepath.FromSlash(hdr))); err == nil {
							continue
						}
					}
				} else {
					sysKey := "<" + hdr
					if seenExternal[sysKey] {
						continue
					}
					seenExternal[sysKey] = true
				}
				if isSysHdr(hdr) {
					continue
				}
				if dep := reg.pickBestLibrary(hdr); dep != nil {
					visit(dep)
				}
			}
		}
	}

	visit(rootLib)

	var incFlags []string
	var deps []*LibraryInfo
	for _, lib := range closure {
		if _, err := ComputeLibraryContentHash(lib); err != nil {
			return nil, "", err
		}
		incFlags = append(incFlags, "-I"+lib.IncludeDir)
		if lib.HasUtilityDir {
			incFlags = append(incFlags, "-I"+filepath.Join(lib.IncludeDir, "utility"))
		}
		if lib.Key != rootLib.Key {
			deps = append(deps, lib)
		}
	}

	sort.Slice(deps, func(i, j int) bool { return deps[i].Key < deps[j].Key })
	h := sha256.New()
	for _, d := range deps {
		fmt.Fprintf(h, "%s=%s\n", d.Key, d.ContentHash)
	}
	return incFlags, hex.EncodeToString(h.Sum(nil))[:16], nil
}

// Singleflight group to deduplicate concurrent on-demand library compilations.
type libFlightCall struct {
	wg  sync.WaitGroup
	art *CompiledLibraryArtifact
	err error
}

var (
	libFlightMu    sync.Mutex
	libFlightCalls = make(map[string]*libFlightCall)
)

// resolveRuntimeCacheRoot chooses a writable persistent root for on-demand compiled libraries
// and dynamic FQBN profiles. Prefers BaseDir/precompiled-cores/fastpath-runtime (already
// mounted read-only inside bwrap); falls back to TmpBase/.fastpath-runtime if BaseDir is RO.
func (r *Runner) resolveRuntimeCacheRoot() (root string, needsExtraROBind bool) {
	preferred := filepath.Join(r.cfg.BaseDir, "precompiled-cores", "fastpath-runtime")
	if ensureWritableDir(preferred) {
		return preferred, false
	}
	fallback := filepath.Join(r.cfg.TmpBase, ".fastpath-runtime")
	_ = os.MkdirAll(fallback, 0o755)
	return fallback, true
}

func ensureWritableDir(dir string) bool {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	probe := filepath.Join(dir, ".acbe_write_probe")
	f, err := os.OpenFile(probe, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return false
	}
	_ = f.Close()
	_ = os.Remove(probe)
	return true
}

func profileCompileSignature(prof *FastPathProfile) string {
	h := sha256.New()
	fmt.Fprintf(h, "v%d|%s|%s|%s|%s|%s\n",
		prof.SchemaVersion, prof.Chip, prof.BaseFQBN,
		prof.CompilerBin, prof.CCompilerBin, prof.SCompilerBin)
	for _, a := range prof.CompileArgs {
		h.Write([]byte(a))
		h.Write([]byte{0})
	}
	for _, a := range prof.CCompileArgs {
		h.Write([]byte(a))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

type runtimeLibMeta struct {
	Artifacts   []libraryFileDigest `json:"artifacts"`
	ContentHash string              `json:"content_hash"`
	DotALinkage bool                `json:"dot_a_linkage,omitempty"`
	ObjFiles    []string            `json:"obj_files,omitempty"`
	ArchivePath string              `json:"archive_path,omitempty"`
}

// EnsureLibraryCompiled returns precompiled linker artifacts for lib.
// Resolution order:
//  1. Header-only library -> no linker artifacts needed (0 ms).
//  2. Vendor precompiled=full library -> direct -L<dir> -l<name> + ldflags (0 ms).
//  3. Offline pre-warmed bundled library in profile.json whose ContentHash matches disk (0 ms).
//  4. Content-addressed runtime cache under fastpath-runtime/libs/<key>/ (0 ms).
//  5. On-demand sandboxed singleflight compilation into fastpath-runtime/libs/<key>/ (compiled ONCE, cached forever until source changes!).
func (r *Runner) EnsureLibraryCompiled(
	ctx context.Context,
	prof *FastPathProfile,
	spec boards.Spec,
	lib *LibraryInfo,
	allIncludeFlags []string,
	depContentHash string,
) (*CompiledLibraryArtifact, error) {
	// 1. Vendor precompiled=full
	if lib.PrecompiledFull {
		var args []string
		args = append(args, "-L"+lib.PrecompiledLibDir)
		for _, ln := range lib.PrecompiledLibNames {
			args = append(args, "-l"+ln)
		}
		args = append(args, lib.LDFlags...)
		return &CompiledLibraryArtifact{
			Library:             lib,
			PrecompiledLinkArgs: args,
			FromCache:           true,
		}, nil
	}

	// 2. Header-only library
	if len(lib.SourceFiles) == 0 {
		return &CompiledLibraryArtifact{
			Library:             lib,
			PrecompiledLinkArgs: append([]string(nil), lib.LDFlags...),
			FromCache:           true,
		}, nil
	}

	// Old profiles without per-output digests are cache misses, not trusted outputs.
	if pre, ok := prof.PrecompiledLibs[lib.Key]; ok && !pre.Incompatible && pre.ContentHash == lib.ContentHash {
		if validLibraryOutputs("", pre.DotALinkage, pre.ArchivePath, pre.ObjFiles, pre.Artifacts) {
			return &CompiledLibraryArtifact{
				Library:             lib,
				ArchivePath:         pre.ArchivePath,
				ObjFiles:            append([]string(nil), pre.ObjFiles...),
				PrecompiledLinkArgs: append([]string(nil), lib.LDFlags...),
				FromCache:           true,
			}, nil
		}
	}

	// 4. Content-addressed runtime cache (keyed by profile compile flags + lib content hash + dep header hash)
	cacheRoot, needsExtraBind := r.resolveRuntimeCacheRoot()
	keyHash := sha256.Sum256([]byte(profileCompileSignature(prof) + "|" + lib.Key + "|" + lib.ContentHash + "|" + depContentHash))
	safeName := sanitizeCacheToken(lib.DirName)
	cacheKey := fmt.Sprintf("%s_%s_%s", prof.Chip, safeName, hex.EncodeToString(keyHash[:])[:20])
	finalDir := filepath.Join(cacheRoot, "libs", cacheKey)
	if safeName == "Adafruit_NeoPixel" {
		_ = r.auxSeed(prof.Chip, finalDir, false)
	}
	extraBind := ""
	if needsExtraBind {
		extraBind = cacheRoot
	}

	if art, ok := loadRuntimeLibArtifact(finalDir, lib, extraBind); ok {
		return art, nil
	}

	// 5. On-demand singleflight compilation inside sandbox
	libFlightMu.Lock()
	if call, exists := libFlightCalls[cacheKey]; exists {
		libFlightMu.Unlock()
		call.wg.Wait()
		return call.art, call.err
	}
	call := &libFlightCall{}
	call.wg.Add(1)
	libFlightCalls[cacheKey] = call
	libFlightMu.Unlock()

	defer func() {
		call.wg.Done()
		libFlightMu.Lock()
		delete(libFlightCalls, cacheKey)
		libFlightMu.Unlock()
	}()

	// Re-check disk inside singleflight
	if art, ok := loadRuntimeLibArtifact(finalDir, lib, extraBind); ok {
		call.art = art
		return art, nil
	}

	art, err := r.compileLibraryToCache(ctx, prof, spec, lib, allIncludeFlags, cacheRoot, finalDir, extraBind)
	call.art = art
	call.err = err
	return art, err
}

// lookupCachedLibraryArtifact checks whether prof already has verified SHA-256 precompiled
// linker artifacts for lib (either in prof.PrecompiledLibs or fastpath-runtime/libs/), without
// triggering any compilation on miss.
func (r *Runner) lookupCachedLibraryArtifact(
	prof *FastPathProfile,
	lib *LibraryInfo,
	depContentHash string,
) (*CompiledLibraryArtifact, bool) {
	if prof == nil || lib == nil {
		return nil, false
	}
	if pre, ok := prof.PrecompiledLibs[lib.Key]; ok && !pre.Incompatible && pre.ContentHash == lib.ContentHash {
		if validLibraryOutputs("", pre.DotALinkage, pre.ArchivePath, pre.ObjFiles, pre.Artifacts) {
			return &CompiledLibraryArtifact{
				Library:             lib,
				ArchivePath:         pre.ArchivePath,
				ObjFiles:            append([]string(nil), pre.ObjFiles...),
				PrecompiledLinkArgs: append([]string(nil), lib.LDFlags...),
				FromCache:           true,
			}, true
		}
	}
	cacheRoot, needsExtraBind := r.resolveRuntimeCacheRoot()
	keyHash := sha256.Sum256([]byte(profileCompileSignature(prof) + "|" + lib.Key + "|" + lib.ContentHash + "|" + depContentHash))
	safeName := sanitizeCacheToken(lib.DirName)
	cacheKey := fmt.Sprintf("%s_%s_%s", prof.Chip, safeName, hex.EncodeToString(keyHash[:])[:20])
	finalDir := filepath.Join(cacheRoot, "libs", cacheKey)
	if safeName == "Adafruit_NeoPixel" {
		_ = r.auxSeed(prof.Chip, finalDir, false)
	}
	extraBind := ""
	if needsExtraBind {
		extraBind = cacheRoot
	}
	return loadRuntimeLibArtifact(finalDir, lib, extraBind)
}

var numberedObjPrefixRe = regexp.MustCompile(`^[0-9]+_(.+)$`)

// matchLibSourceToMember maps lib.SourceFiles[idx] to its unique corresponding member name
// inside a parent precompiled library archive or object list. Returns ("", false) on any ambiguity.
func matchLibSourceToMember(srcPath string, idx int, memberNames []string) (string, bool) {
	base := filepath.Base(srcPath)
	wantNumbered := fmt.Sprintf("%03d_%s.o", idx, sanitizeCacheToken(base))
	for _, m := range memberNames {
		if m == wantNumbered {
			return m, true
		}
	}
	wantPlain := base + ".o"
	wantSanitized := sanitizeCacheToken(base) + ".o"
	matched := ""
	for _, m := range memberNames {
		cand := m
		if sub := numberedObjPrefixRe.FindStringSubmatch(m); len(sub) == 2 {
			cand = sub[1]
		}
		if m == wantPlain || cand == wantPlain || cand == wantSanitized {
			if matched != "" && matched != m {
				return "", false // ambiguous duplicate basename
			}
			matched = m
		}
	}
	return matched, matched != ""
}

// EnsureLibraryCompiledIncremental accelerates dynamic pure-macro builds (e.g. CPUFreq=40 + U8g2,
// CDCOnBoot=cdc + WiFi/BLE, CPUFreq=80 + Adafruit_BusIO) by reusing verified baseProf object files
// and recompiling ONLY the 1-2 source files referencing changed macros, then publishing a full
// SHA-256-verified artifact for dynProf. Strictly fail-closed: falls through to EnsureLibraryCompiled.
func (r *Runner) EnsureLibraryCompiledIncremental(
	ctx context.Context,
	baseProf, dynProf *FastPathProfile,
	spec boards.Spec,
	compileOpts map[string]string,
	lib *LibraryInfo,
	ownIncFlags []string,
	ownDepHash string,
	reg *LibraryRegistry,
) (*CompiledLibraryArtifact, bool, error) {
	if lib == nil || lib.PrecompiledFull || len(lib.SourceFiles) == 0 {
		art, err := r.EnsureLibraryCompiled(ctx, dynProf, spec, lib, ownIncFlags, ownDepHash)
		return art, false, err
	}
	// 1. Fast 0ms hit if dynProf already has this library cached.
	if art, ok := r.lookupCachedLibraryArtifact(dynProf, lib, ownDepHash); ok {
		return art, false, nil
	}
	// 2. Check if baseProf already has a verified artifact AND we can safely derive incrementally.
	if baseProf != nil && dynProf != nil && baseProf != dynProf && !boards.IsAVRChip(spec.Chip) {
		if affectedIdx, ok := findAffectedLibrarySources(baseProf, dynProf, spec, compileOpts, lib, ownIncFlags, reg); ok {
			if len(affectedIdx) == 0 {
				if baseArt, hit := r.lookupCachedLibraryArtifact(baseProf, lib, ownDepHash); hit {
					return baseArt, true, nil
				}
				if lib.Scope == "user" {
					if baseArt, bErr := r.EnsureLibraryCompiled(ctx, baseProf, spec, lib, ownIncFlags, ownDepHash); bErr == nil && baseArt != nil {
						return baseArt, true, nil
					}
				}
			} else if len(lib.SourceFiles) >= 2 && len(affectedIdx) < len(lib.SourceFiles) &&
				(len(lib.SourceFiles) <= 4 || len(affectedIdx)*2 <= len(lib.SourceFiles)) {
				if baseArt, hit := r.lookupCachedLibraryArtifact(baseProf, lib, ownDepHash); hit {
					if art, incOK := r.deriveIncrementalLibrarySingleflight(ctx, dynProf, spec, lib, ownIncFlags, ownDepHash, baseArt, affectedIdx); incOK && art != nil {
						return art, false, nil
					}
				}
			}
		}
	}
	art, err := r.EnsureLibraryCompiled(ctx, dynProf, spec, lib, ownIncFlags, ownDepHash)
	return art, false, err
}

func (r *Runner) deriveIncrementalLibrarySingleflight(
	ctx context.Context,
	prof *FastPathProfile,
	spec boards.Spec,
	lib *LibraryInfo,
	allIncludeFlags []string,
	depContentHash string,
	baseArt *CompiledLibraryArtifact,
	affectedIdx []int,
) (*CompiledLibraryArtifact, bool) {
	cacheRoot, needsExtraBind := r.resolveRuntimeCacheRoot()
	keyHash := sha256.Sum256([]byte(profileCompileSignature(prof) + "|" + lib.Key + "|" + lib.ContentHash + "|" + depContentHash))
	safeName := sanitizeCacheToken(lib.DirName)
	cacheKey := fmt.Sprintf("%s_%s_%s", prof.Chip, safeName, hex.EncodeToString(keyHash[:])[:20])
	finalDir := filepath.Join(cacheRoot, "libs", cacheKey)
	extraBind := ""
	if needsExtraBind {
		extraBind = cacheRoot
	}

	if art, ok := loadRuntimeLibArtifact(finalDir, lib, extraBind); ok {
		return art, true
	}

	libFlightMu.Lock()
	if call, exists := libFlightCalls[cacheKey]; exists {
		libFlightMu.Unlock()
		call.wg.Wait()
		if call.err == nil && call.art != nil {
			return call.art, true
		}
		return nil, false
	}
	call := &libFlightCall{}
	call.wg.Add(1)
	libFlightCalls[cacheKey] = call
	libFlightMu.Unlock()

	defer func() {
		call.wg.Done()
		libFlightMu.Lock()
		delete(libFlightCalls, cacheKey)
		libFlightMu.Unlock()
	}()

	if art, ok := loadRuntimeLibArtifact(finalDir, lib, extraBind); ok {
		call.art = art
		return art, true
	}

	art, ok := r.deriveIncrementalLibraryToCache(ctx, prof, spec, lib, allIncludeFlags, cacheRoot, finalDir, extraBind, baseArt, affectedIdx)
	if !ok || art == nil {
		// Fall back to full compile inside the same singleflight call so waiting goroutines get the artifact cleanly.
		fullArt, fullErr := r.compileLibraryToCache(ctx, prof, spec, lib, allIncludeFlags, cacheRoot, finalDir, extraBind)
		call.art = fullArt
		call.err = fullErr
		return fullArt, fullErr == nil
	}
	call.art = art
	return art, true
}

func (r *Runner) deriveIncrementalLibraryToCache(
	ctx context.Context,
	prof *FastPathProfile,
	spec boards.Spec,
	lib *LibraryInfo,
	allIncludeFlags []string,
	cacheRoot, finalDir, extraBind string,
	baseArt *CompiledLibraryArtifact,
	affectedIdx []int,
) (*CompiledLibraryArtifact, bool) {
	if prof == nil || lib == nil || baseArt == nil || len(affectedIdx) == 0 {
		return nil, false
	}

	// Inspect parent member list (either .a archive members or loose .o files)
	var parentMembers []string
	parentObjByMember := make(map[string]string)
	isParentArchive := baseArt.ArchivePath != ""
	if isParentArchive {
		if prof.ARBin == "" {
			return nil, false
		}
		out, err := exec.CommandContext(ctx, prof.ARBin, "t", baseArt.ArchivePath).Output()
		if err != nil {
			return nil, false
		}
		for _, ln := range strings.Split(string(out), "\n") {
			m := strings.TrimSpace(ln)
			if m != "" {
				parentMembers = append(parentMembers, m)
			}
		}
	} else {
		for _, objP := range baseArt.ObjFiles {
			bn := filepath.Base(objP)
			parentMembers = append(parentMembers, bn)
			parentObjByMember[bn] = objP
		}
	}
	if len(parentMembers) != len(lib.SourceFiles) {
		return nil, false
	}

	// Map each affected source index to its unique parent member name
	rebuiltMemberSet := make(map[string]bool, len(affectedIdx))
	type rebuildTarget struct {
		srcPath    string
		memberName string
	}
	targets := make([]rebuildTarget, 0, len(affectedIdx))
	for _, idx := range affectedIdx {
		if idx < 0 || idx >= len(lib.SourceFiles) {
			return nil, false
		}
		srcPath := lib.SourceFiles[idx]
		member, ok := matchLibSourceToMember(srcPath, idx, parentMembers)
		if !ok || rebuiltMemberSet[member] {
			return nil, false
		}
		rebuiltMemberSet[member] = true
		targets = append(targets, rebuildTarget{srcPath: srcPath, memberName: member})
	}

	libsParent := filepath.Join(cacheRoot, "libs")
	if err := os.MkdirAll(libsParent, 0o755); err != nil {
		return nil, false
	}
	randID := randomHex(6)
	workJobID := fmt.Sprintf("libinc-%s-%s", sanitizeCacheToken(lib.DirName), randID)
	if len(workJobID) > 60 {
		workJobID = workJobID[:60]
	}
	absTmpBase, err := filepath.Abs(filepath.Clean(r.cfg.TmpBase))
	if err != nil {
		return nil, false
	}
	_ = os.MkdirAll(absTmpBase, 0o755)
	workJobDir := filepath.Join(absTmpBase, workJobID)
	if err := os.Mkdir(workJobDir, 0o755); err != nil {
		return nil, false
	}
	defer os.RemoveAll(workJobDir)

	outDir := filepath.Join(workJobDir, "out")
	if err := os.Mkdir(outDir, 0o755); err != nil {
		return nil, false
	}
	workRoot := r.cfg.Sandbox.WorkRoot(workJobDir)
	workOutDir := filepath.ToSlash(filepath.Join(workRoot, "out"))

	var incFlags []string
	seenInc := make(map[string]bool)
	addInc := func(flag string) {
		if !seenInc[flag] {
			seenInc[flag] = true
			incFlags = append(incFlags, flag)
		}
	}
	addInc("-I" + lib.IncludeDir)
	if lib.HasUtilityDir {
		addInc("-I" + filepath.Join(lib.IncludeDir, "utility"))
	}
	for _, f := range allIncludeFlags {
		addInc(f)
	}

	var compileUnits []compileUnitCmd
	var rebuiltWorkObjs []string
	for _, tgt := range targets {
		ext := strings.ToLower(filepath.Ext(tgt.srcPath))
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
			return nil, false
		}
		workObjPath := workOutDir + "/" + tgt.memberName
		rebuiltWorkObjs = append(rebuiltWorkObjs, workObjPath)
		repl := map[string]string{
			"{{SKETCH_DIR}}": lib.IncludeDir,
			"{{OUT_DIR}}":    workOutDir,
			"{{SKETCH_CPP}}": tgt.srcPath,
			"{{SRC_FILE}}":   tgt.srcPath,
			"{{SKETCH_OBJ}}": workObjPath,
			"{{OBJ_FILE}}":   workObjPath,
		}
		args := expandProfileArgs(templateArgs, repl)
		cleanedArgs := make([]string, 0, len(args)+len(incFlags))
		for _, a := range args {
			if a == "-I"+lib.IncludeDir {
				continue
			}
			cleanedArgs = append(cleanedArgs, a)
		}
		cleanedArgs = append(incFlags, cleanedArgs...)
		if ext != ".s" {
			cleanedArgs = prependPipeFlag(cleanedArgs)
		}
		compileUnits = append(compileUnits, compileUnitCmd{
			SourcePath: tgt.srcPath,
			Command:    formatShellCmd(bin, cleanedArgs),
		})
	}

	var script strings.Builder
	script.WriteString("#!/bin/sh\nset -e\n")
	incWorkers, incCPUQuota := r.parallelCompileBudget(len(compileUnits))
	if err := emitParallelCompileCommands(&script, workJobDir, workRoot, "inc", compileUnits, incWorkers); err != nil {
		return nil, false
	}

	useArchive := (isParentArchive || lib.DotALinkage || len(parentMembers) > 4) && prof.ARBin != ""
	archiveName := ""
	if useArchive {
		archiveName = "lib" + sanitizeCacheToken(lib.DirName) + ".a"
		workArchive := workOutDir + "/" + archiveName
		if isParentArchive {
			fmt.Fprintf(&script, "cp %s %s\nchmod 644 %s\n", shellSingleQuote(baseArt.ArchivePath), shellSingleQuote(workArchive), shellSingleQuote(workArchive))
			arArgs := append([]string{"rcs", workArchive}, rebuiltWorkObjs...)
			script.WriteString(formatShellCmd(prof.ARBin, arArgs))
			script.WriteByte('\n')
		} else {
			allObjs := make([]string, 0, len(parentMembers))
			for _, m := range parentMembers {
				if rebuiltMemberSet[m] {
					allObjs = append(allObjs, workOutDir+"/"+m)
				} else {
					allObjs = append(allObjs, parentObjByMember[m])
				}
			}
			arArgs := append([]string{"rcs", workArchive}, allObjs...)
			script.WriteString(formatShellCmd(prof.ARBin, arArgs))
			script.WriteByte('\n')
		}
	}

	scriptPath := filepath.Join(workJobDir, "buildlib_inc.sh")
	if err := os.WriteFile(scriptPath, []byte(script.String()), 0o755); err != nil {
		return nil, false
	}

	limits := resolveLimits(spec, sandbox.Limits{}, r.cfg.MaxLogBytes)
	if incCPUQuota > 0 && limits.CPUQuotaPct < incCPUQuota {
		limits.CPUQuotaPct = incCPUQuota
	}
	if len(compileUnits) > 2 && limits.MemoryMaxMB < 2048 {
		limits.MemoryMaxMB = 2048
	}
	var extraBinds []string
	seenB := make(map[string]bool)
	for _, b := range []string{extraBind, baseArt.ExtraROBind} {
		if b != "" && !seenB[b] {
			seenB[b] = true
			extraBinds = append(extraBinds, b)
		}
	}
	execRes := r.cfg.Sandbox.Run(ctx, sandbox.ExecRequest{
		JobID:        workJobID,
		JobDir:       workJobDir,
		Binary:       "/bin/sh",
		Args:         []string{filepath.ToSlash(filepath.Join(workRoot, "buildlib_inc.sh"))},
		ExtraROBinds: extraBinds,
		Limits:       limits,
	})
	if execRes.Err != nil {
		return nil, false
	}

	stageDir := filepath.Join(libsParent, ".stage_"+filepath.Base(finalDir)+"_"+randID)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return nil, false
	}
	defer os.RemoveAll(stageDir)

	meta := runtimeLibMeta{
		ContentHash: lib.ContentHash,
		DotALinkage: useArchive && archiveName != "",
	}
	if meta.DotALinkage {
		if err := copyFileExact(filepath.Join(outDir, archiveName), filepath.Join(stageDir, archiveName)); err != nil {
			return nil, false
		}
		meta.ArchivePath = filepath.Join(finalDir, archiveName)
	} else {
		for _, m := range parentMembers {
			src := parentObjByMember[m]
			if rebuiltMemberSet[m] {
				src = filepath.Join(outDir, m)
			}
			if err := copyFileExact(src, filepath.Join(stageDir, m)); err != nil {
				return nil, false
			}
			meta.ObjFiles = append(meta.ObjFiles, filepath.Join(finalDir, m))
		}
	}
	art, err := publishRuntimeLibrary(ctx, stageDir, finalDir, lib, meta, extraBind)
	if err != nil {
		return nil, false
	}
	return art, true
}

func loadRuntimeLibArtifact(dir string, lib *LibraryInfo, extraBind string) (*CompiledLibraryArtifact, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	var meta runtimeLibMeta
	if err != nil || json.Unmarshal(raw, &meta) != nil || meta.ContentHash != lib.ContentHash ||
		!validLibraryOutputs(dir, meta.DotALinkage, meta.ArchivePath, meta.ObjFiles, meta.Artifacts) {
		return nil, false
	}
	touchCache(filepath.Join(dir, "meta.json"))
	return &CompiledLibraryArtifact{
		Library:             lib,
		ArchivePath:         meta.ArchivePath,
		ObjFiles:            meta.ObjFiles,
		PrecompiledLinkArgs: append([]string(nil), lib.LDFlags...),
		ExtraROBind:         extraBind,
		FromCache:           true,
	}, true
}

func (r *Runner) compileLibraryToCache(
	ctx context.Context,
	prof *FastPathProfile,
	spec boards.Spec,
	lib *LibraryInfo,
	allIncludeFlags []string,
	cacheRoot, finalDir, extraBind string,
) (*CompiledLibraryArtifact, error) {
	libsParent := filepath.Join(cacheRoot, "libs")
	if err := os.MkdirAll(libsParent, 0o755); err != nil {
		return nil, fmt.Errorf("create runtime libs dir: %w", err)
	}

	// Ephemeral sandbox work directory inside TmpBase
	randID := randomHex(6)
	workJobID := fmt.Sprintf("libbuild-%s-%s", sanitizeCacheToken(lib.DirName), randID)
	if len(workJobID) > 60 {
		workJobID = workJobID[:60]
	}
	absTmpBase, err := filepath.Abs(filepath.Clean(r.cfg.TmpBase))
	if err != nil {
		return nil, err
	}
	_ = os.MkdirAll(absTmpBase, 0o755)
	workJobDir := filepath.Join(absTmpBase, workJobID)
	if err := os.Mkdir(workJobDir, 0o755); err != nil {
		return nil, fmt.Errorf("create lib build work dir: %w", err)
	}
	defer os.RemoveAll(workJobDir)

	outDir := filepath.Join(workJobDir, "out")
	if err := os.Mkdir(outDir, 0o755); err != nil {
		return nil, err
	}

	workRoot := r.cfg.Sandbox.WorkRoot(workJobDir)
	workOutDir := filepath.ToSlash(filepath.Join(workRoot, "out"))

	// Build include flags for this library (own IncludeDir + utility/ + all resolved library include dirs)
	var incFlags []string
	seenInc := make(map[string]bool)
	addInc := func(flag string) {
		if !seenInc[flag] {
			seenInc[flag] = true
			incFlags = append(incFlags, flag)
		}
	}
	addInc("-I" + lib.IncludeDir)
	if lib.HasUtilityDir {
		addInc("-I" + filepath.Join(lib.IncludeDir, "utility"))
	}
	for _, f := range allIncludeFlags {
		addInc(f)
	}

	var script strings.Builder
	script.WriteString("#!/bin/sh\nset -e\n")
	var relObjNames []string
	var workObjPaths []string
	var compileUnits []compileUnitCmd

	for idx, srcPath := range lib.SourceFiles {
		ext := strings.ToLower(filepath.Ext(srcPath))
		objName := fmt.Sprintf("%03d_%s.o", idx, sanitizeCacheToken(filepath.Base(srcPath)))
		relObjNames = append(relObjNames, objName)
		workObjPath := workOutDir + "/" + objName
		workObjPaths = append(workObjPaths, workObjPath)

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
			return nil, fmt.Errorf("profile missing compiler recipe for extension %s", ext)
		}

		repl := map[string]string{
			"{{SKETCH_DIR}}": lib.IncludeDir,
			"{{OUT_DIR}}":    workOutDir,
			"{{SKETCH_CPP}}": srcPath,
			"{{SRC_FILE}}":   srcPath,
			"{{SKETCH_OBJ}}": workObjPath,
			"{{OBJ_FILE}}":   workObjPath,
		}
		args := expandProfileArgs(templateArgs, repl)
		// Strip -I{{SKETCH_DIR}} duplicate and append library include flags cleanly
		cleanedArgs := make([]string, 0, len(args)+len(incFlags))
		for _, a := range args {
			if a == "-I"+lib.IncludeDir {
				continue
			}
			cleanedArgs = append(cleanedArgs, a)
		}
		cleanedArgs = append(incFlags, cleanedArgs...)
		if ext != ".s" {
			cleanedArgs = prependPipeFlag(cleanedArgs)
		}
		compileUnits = append(compileUnits, compileUnitCmd{
			SourcePath: srcPath,
			Command:    formatShellCmd(bin, cleanedArgs),
		})
	}

	// Schedule third-party library units in LPT order (largest translation units first) across
	// a load-aware zero-bubble sliding worker pool so cold compilations saturate available cores
	// without wave-barrier stalls or OOM under concurrent classroom traffic.
	libWorkers, libCPUQuota := r.parallelCompileBudget(len(compileUnits))
	if err := emitParallelCompileCommands(&script, workJobDir, workRoot, "lib", compileUnits, libWorkers); err != nil {
		return nil, err
	}

	// Automatically pack large multi-object third-party libraries (e.g. U8g2 with 134 drivers/fonts,
	// NimBLE, IRremote, Adafruit_GFX) into a static archive (.a) even if library.properties omits
	// dot_a_linkage=true, so GNU ld only pulls in referenced .o members (~40x faster link + smaller overlay).
	useArchive := (lib.DotALinkage || len(relObjNames) > 4) && prof.ARBin != ""
	archiveName := ""
	if useArchive {
		archiveName = "lib" + sanitizeCacheToken(lib.DirName) + ".a"
		arArgs := append([]string{"rcs", workOutDir + "/" + archiveName}, workObjPaths...)
		script.WriteString(formatShellCmd(prof.ARBin, arArgs))
		script.WriteByte('\n')
	}

	scriptPath := filepath.Join(workJobDir, "buildlib.sh")
	if err := os.WriteFile(scriptPath, []byte(script.String()), 0o755); err != nil {
		return nil, err
	}

	limits := resolveLimits(spec, sandbox.Limits{}, r.cfg.MaxLogBytes)
	if libCPUQuota > 0 && limits.CPUQuotaPct < libCPUQuota {
		limits.CPUQuotaPct = libCPUQuota
	}
	if len(compileUnits) > 2 {
		if limits.MemoryMaxMB < 2048 {
			limits.MemoryMaxMB = 2048
		}
		if limits.Timeout < 3*time.Minute {
			limits.Timeout = 3 * time.Minute
		}
	}
	var extraBinds []string
	if extraBind != "" {
		extraBinds = append(extraBinds, extraBind)
	}
	execRes := r.cfg.Sandbox.Run(ctx, sandbox.ExecRequest{
		JobID:        workJobID,
		JobDir:       workJobDir,
		Binary:       "/bin/sh",
		Args:         []string{filepath.ToSlash(filepath.Join(workRoot, "buildlib.sh"))},
		ExtraROBinds: extraBinds,
		Limits:       limits,
	})
	if execRes.Err != nil {
		return nil, fmt.Errorf("on-demand precompile library %s failed: %w\n%s", lib.Name, execRes.Err, execRes.Logs)
	}

	// Atomically copy compiled artifacts from tmpfs workJobDir into persistent finalDir
	stageDir := filepath.Join(libsParent, ".stage_"+filepath.Base(finalDir)+"_"+randID)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return nil, err
	}
	defer os.RemoveAll(stageDir)

	meta := runtimeLibMeta{
		ContentHash: lib.ContentHash,
		DotALinkage: useArchive && archiveName != "",
	}
	if meta.DotALinkage {
		if err := copyFileExact(filepath.Join(outDir, archiveName), filepath.Join(stageDir, archiveName)); err != nil {
			return nil, err
		}
		meta.ArchivePath = filepath.Join(finalDir, archiveName)
	} else {
		for _, objName := range relObjNames {
			if err := copyFileExact(filepath.Join(outDir, objName), filepath.Join(stageDir, objName)); err != nil {
				return nil, err
			}
			meta.ObjFiles = append(meta.ObjFiles, filepath.Join(finalDir, objName))
		}
	}
	return publishRuntimeLibrary(ctx, stageDir, finalDir, lib, meta, extraBind)
}

func copyFileExact(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

var unsafeCacheTokenRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func sanitizeCacheToken(s string) string {
	c := unsafeCacheTokenRe.ReplaceAllString(s, "_")
	c = strings.Trim(c, "._-")
	if c == "" {
		return "lib"
	}
	if len(c) > 32 {
		c = c[:32]
	}
	return c
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
