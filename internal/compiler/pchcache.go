package compiler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

const (
	// heavyPCHHeaderThreshold marks a third-party library as worth dynamic precompiled-header
	// caching when its non-font header tree is at least 64 KiB (e.g. U8g2 3.1 MiB, NimBLE 1.5 MiB,
	// IRremote 709 KiB, ArduinoJson 328 KiB, Adafruit_GFX 72 KiB, MD_Parola 88 KiB).
	heavyPCHHeaderThreshold int64 = 64 * 1024

	// avrHeavyPCHHeaderThreshold raises the bar to 512 KiB on AVR so lightweight AVR sketches
	// stay ~0.3s without .gch overhead, while multi-megabyte headers like U8g2 (3.1 MiB) and
	// IRremote (709 KiB) drop from ~8-11s to ~1-3s via dynamic AVR .gch caching.
	avrHeavyPCHHeaderThreshold int64 = 512 * 1024

	// defaultMaxPCHCacheBytes bounds persistent dynamic .gch storage under fastpath-runtime/pch/
	// to 3 GiB by default (override via ACBE_MAX_PCH_CACHE_MB; set 0 to disable dynamic PCH).
	defaultMaxPCHCacheBytes int64 = 3 * 1024 * 1024 * 1024

	maxDynamicPCHHeaders          = 10
	maxPCHWarmupQueue             = 64
	crossTierSubsetMinHeaderBytes = 192 * 1024
	minPCHEvictAge                = 5 * time.Minute
	pchTouchInterval              = 60 * time.Second
)

// staticBasePCHCoreDirs are lightweight/networking platform libraries already covered by
// the offline static PCH tiers (core.h.gch, wifi_http.h.gch, iot_full.h.gch).
var staticBasePCHCoreDirs = map[string]bool{
	"Wire":                true,
	"SPI":                 true,
	"Preferences":         true,
	"WiFi":                true,
	"Network":             true,
	"HTTPClient":          true,
	"NetworkClientSecure": true,
	"WebServer":           true,
	"FS":                  true,
}

func heavyPCHThresholdForSpec(spec boards.Spec) int64 {
	if boards.IsAVRChip(spec.Chip) {
		return avrHeavyPCHHeaderThreshold
	}
	return heavyPCHHeaderThreshold
}

func isDynamicHeavyPCHCandidateLib(lib *LibraryInfo) bool {
	if lib == nil {
		return false
	}
	if lib.Scope == "user" {
		return true
	}
	return lib.Scope == "core" && !staticBasePCHCoreDirs[lib.DirName]
}

type dynamicPCHMeta struct {
	SchemaVersion int               `json:"schema_version"`
	Chip          string            `json:"chip"`
	Tier          string            `json:"tier"`
	ProfileSig    string            `json:"profile_sig,omitempty"`
	Headers       []string          `json:"headers"`
	DepDigest     string            `json:"dep_digest"`
	LibHashes     map[string]string `json:"lib_hashes,omitempty"`
	HeaderPath    string            `json:"header_path"`
	GCHPath       string            `json:"gch_path"`
	SizeBytes     int64             `json:"size_bytes"`
}

type dynamicPCHPlan struct {
	Tier             string
	ProfileSig       string
	CacheKey         string
	DepDigest        string
	Headers          []string
	HeavyHeaders     []string
	HeavyHeaderBytes map[string]int64
	DepMap           map[string]string
	IncludeFlags     []string
	HeavyLibs        []string
}

type pchFlightCall struct {
	wg         sync.WaitGroup
	headerPath string
	extraBind  string
}

type pchWarmupTask struct {
	unpin     func()
	runner    *Runner
	prof      *FastPathProfile
	spec      boards.Spec
	plan      *dynamicPCHPlan
	pchParent string
	finalDir  string
	bindDir   string
}

type pchDirMetaCache struct {
	entries map[string]*dynamicPCHMeta
	loaded  bool
}

var (
	pchFlightMu    sync.Mutex
	pchFlightCalls = make(map[string]*pchFlightCall)
	pchFailedKeys  = make(map[string]bool)
	pchLastTouchMu sync.Mutex
	pchLastTouch   = make(map[string]time.Time)

	// Process-wide serialization lock shared across Dynamic Split-Link and Dynamic PCH
	// background warmups so at most ONE background compiler/linker runs at a time on 4C4G hosts.
	bgWarmupExecMu sync.Mutex

	// Bounded deduplicated FIFO background warmup queue drained by strictly ONE goroutine
	// at a time across the process so concurrent misses are NEVER silently dropped while
	// keeping 4C4G RAM bounded to a single PCH compiler process.
	pchQueueMu       sync.Mutex
	pchQueue         []*pchWarmupTask
	pchQueuedKeys    = make(map[string]bool)
	pchWorkerRunning bool
	// Test hook to inspect/intercept background PCH build execution deterministically.
	pchWarmupExecFunc func(task *pchWarmupTask)

	// In-memory index of cached dynamicPCHMeta per pchParent directory for <0.1ms subset lookup.
	pchMetaIndexMu sync.RWMutex
	pchMetaIndex   = make(map[string]*pchDirMetaCache)

	headerBytesMu    sync.RWMutex
	headerBytesCache = make(map[string]int64) // key: rootDir + "|" + contentHash

	guardOnceRe   = regexp.MustCompile(`^\s*#\s*pragma\s+once\b`)
	guardIfndefRe = regexp.MustCompile(`^\s*#\s*ifndef\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
	guardIfNdefRe = regexp.MustCompile(`^\s*#\s*if\s+!\s*defined\s*(?:\(\s*([A-Za-z_][A-Za-z0-9_]*)\s*\)|\s+([A-Za-z_][A-Za-z0-9_]*)\b)`)
	guardDefineRe = regexp.MustCompile(`^\s*#\s*define\s+([A-Za-z_][A-Za-z0-9_]*)\b`)
)

func configuredMaxPCHCacheBytes() int64 {
	raw := strings.TrimSpace(os.Getenv("ACBE_MAX_PCH_CACHE_MB"))
	if raw == "" {
		return defaultMaxPCHCacheBytes
	}
	mb, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return defaultMaxPCHCacheBytes
	}
	if mb <= 0 {
		return 0
	}
	return mb * 1024 * 1024
}

// libraryNonFontHeaderBytes measures total header bytes under lib.IncludeDir,
// excluding examples/extras/docs/tests and bitmap font directories (Fonts/).
func libraryNonFontHeaderBytes(lib *LibraryInfo) int64 {
	if lib == nil || lib.IncludeDir == "" {
		return 0
	}
	ck := lib.IncludeDir + "|" + lib.ContentHash
	headerBytesMu.RLock()
	if v, ok := headerBytesCache[ck]; ok {
		headerBytesMu.RUnlock()
		return v
	}
	headerBytesMu.RUnlock()

	var total int64
	_ = filepath.WalkDir(lib.IncludeDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if path == lib.IncludeDir {
				return nil
			}
			low := strings.ToLower(d.Name())
			if strings.HasPrefix(low, ".") || low == "examples" || low == "extras" ||
				low == "docs" || low == "test" || low == "tests" || low == "fonts" {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		switch ext {
		case ".h", ".hpp", ".hh", ".hxx", ".ipp", ".tpp", ".inl":
			if fi, err := d.Info(); err == nil {
				total += fi.Size()
			}
		}
		return nil
	})

	headerBytesMu.Lock()
	headerBytesCache[ck] = total
	headerBytesMu.Unlock()
	return total
}

// hasIncludeGuard checks whether a header file uses `#pragma once` or a classic
// `#ifndef GUARD / #define GUARD` wrapper so force-including via PCH is idempotent.
func hasIncludeGuard(headerPath string) bool {
	f, err := os.Open(headerPath)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 8192)
	n, _ := f.Read(buf)
	if n == 0 {
		return false
	}
	cleaned := stripCComments(string(buf[:n]))
	lines := strings.Split(cleaned, "\n")
	wantGuard := ""
	checked := 0
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if trim == "" {
			continue
		}
		checked++
		if checked > 60 {
			break
		}
		if guardOnceRe.MatchString(trim) {
			return true
		}
		if wantGuard == "" {
			if m := guardIfndefRe.FindStringSubmatch(trim); len(m) == 2 {
				wantGuard = m[1]
				continue
			}
			if m := guardIfNdefRe.FindStringSubmatch(trim); len(m) == 3 {
				if m[1] != "" {
					wantGuard = m[1]
				} else {
					wantGuard = m[2]
				}
				continue
			}
			// Non-preprocessor code before any guard -> not safely guarded
			if !strings.HasPrefix(trim, "#") {
				return false
			}
		} else {
			if m := guardDefineRe.FindStringSubmatch(trim); len(m) == 2 && m[1] == wantGuard {
				return true
			}
		}
	}
	return false
}

// extractUnconditionalSystemIncludes returns top-level unconditional `#include <...>`
// header names appearing outside any `#if`/`#ifdef`/`#ifndef` block.
func extractUnconditionalSystemIncludes(src string) []string {
	cleaned := stripCComments(src)
	var out []string
	seen := make(map[string]bool)
	condDepth := 0
	for _, line := range strings.Split(cleaned, "\n") {
		trim := strings.TrimSpace(line)
		if !strings.HasPrefix(trim, "#") {
			continue
		}
		pm := ppDirectiveRe.FindStringSubmatch(trim)
		if len(pm) < 2 {
			continue
		}
		dir := pm[1]
		switch dir {
		case "if", "ifdef", "ifndef":
			condDepth++
		case "endif":
			if condDepth > 0 {
				condDepth--
			}
		case "include":
			if condDepth != 0 {
				continue
			}
			if im := firstIncludeRe.FindStringSubmatch(trim); len(im) == 3 && im[1] == "<" {
				hdr := strings.TrimSpace(im[2])
				if hdr != "" && !seen[hdr] {
					seen[hdr] = true
					out = append(out, hdr)
				}
			}
		}
	}
	return out
}

// extractHeaderDirectIncludes extracts unconditional `#include <...>` directives from a
// library header file, accounting for the file's own outer `#ifndef GUARD / #define GUARD`
// wrapper (which places top-level includes at condDepth == 1, as in Adafruit_SSD1306.h).
func extractHeaderDirectIncludes(src string) []string {
	cleaned := stripCComments(src)
	var out []string
	seen := make(map[string]bool)
	condDepth := 0
	topDepth := 0
	seenFirstPP := false
	for _, line := range strings.Split(cleaned, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || !strings.HasPrefix(trim, "#") {
			continue
		}
		pm := ppDirectiveRe.FindStringSubmatch(trim)
		if len(pm) < 2 {
			continue
		}
		dir := pm[1]
		switch dir {
		case "if", "ifdef", "ifndef":
			if !seenFirstPP && (guardIfndefRe.MatchString(trim) || guardIfNdefRe.MatchString(trim)) {
				topDepth = 1
			}
			seenFirstPP = true
			condDepth++
		case "endif":
			seenFirstPP = true
			if condDepth > 0 {
				condDepth--
			}
		case "include":
			seenFirstPP = true
			if condDepth > topDepth {
				continue
			}
			if im := firstIncludeRe.FindStringSubmatch(trim); len(im) == 3 && im[1] == "<" {
				hdr := strings.TrimSpace(im[2])
				if hdr != "" && !seen[hdr] {
					seen[hdr] = true
					out = append(out, hdr)
				}
			}
		default:
			seenFirstPP = true
		}
	}
	return out
}

// extractUnconditionalLibraryIncludes returns top-level unconditional `#include <...>`
// or non-local `#include "..."` header names appearing outside any `#if`/`#ifdef`/`#ifndef`.
func extractUnconditionalLibraryIncludes(src string, userFiles map[string]string) []string {
	cleaned := stripCComments(src)
	var out []string
	seen := make(map[string]bool)
	condDepth := 0
	for _, line := range strings.Split(cleaned, "\n") {
		trim := strings.TrimSpace(line)
		if !strings.HasPrefix(trim, "#") {
			continue
		}
		pm := ppDirectiveRe.FindStringSubmatch(trim)
		if len(pm) < 2 {
			continue
		}
		dir := pm[1]
		switch dir {
		case "if", "ifdef", "ifndef":
			condDepth++
		case "endif":
			if condDepth > 0 {
				condDepth--
			}
		case "include":
			if condDepth != 0 {
				continue
			}
			if im := firstIncludeRe.FindStringSubmatch(trim); len(im) == 3 {
				hdr := strings.TrimSpace(im[2])
				if hdr == "" {
					continue
				}
				if im[1] == `"` {
					if _, isLocal := userFiles[hdr]; isLocal {
						continue
					}
				}
				norm := filepath.ToSlash(hdr)
				if !seen[norm] {
					seen[norm] = true
					out = append(out, norm)
				}
			}
		}
	}
	return out
}

// planDynamicHeavyPCH inspects a sketch's resolved libraries and builds a canonical,
// superset PCH plan when at least one heavy third-party header is used.
func planDynamicHeavyPCH(
	prof *FastPathProfile,
	spec boards.Spec,
	files map[string]string,
	reg *LibraryRegistry,
	resolved *ResolvedLibraries,
	skipPCH bool,
) *dynamicPCHPlan {
	return planDynamicHeavyPCHWithExclusions(prof, spec, files, reg, resolved, skipPCH, nil)
}

// planDynamicHeavyPCHWithExclusions builds a canonical superset PCH plan while excluding
// any libraries in excludedLibs (e.g. libraries affected by pre-include config macros) as
// well as any heavy library whose transitive own-dependencies overlap excludedLibs.
// Lightweight sensor headers (e.g. DHT, BME280, Servo, OneWire) are intentionally
// excluded from the PCH key so dozens of sketches sharing e.g. U8g2lib.h or
// ArduinoJson.h + WiFi all reuse the exact same .gch file!
func planDynamicHeavyPCHWithExclusions(
	prof *FastPathProfile,
	spec boards.Spec,
	files map[string]string,
	reg *LibraryRegistry,
	resolved *ResolvedLibraries,
	skipPCH bool,
	excludedLibs map[string]bool,
) *dynamicPCHPlan {
	if skipPCH || prof == nil || reg == nil || resolved == nil {
		return nil
	}
	if resolved.HasUnconditionalMiss || resolved.HasConditionalUnknown {
		return nil
	}
	if configuredMaxPCHCacheBytes() <= 0 {
		return nil
	}

	threshold := heavyPCHThresholdForSpec(spec)
	resolvedSet := make(map[string]*LibraryInfo, len(resolved.Libs))
	hasHeavyCandidate := false
	for _, lib := range resolved.Libs {
		resolvedSet[lib.Key] = lib
		if !excludedLibs[lib.Key] && isDynamicHeavyPCHCandidateLib(lib) && libraryNonFontHeaderBytes(lib) >= threshold {
			hasHeavyCandidate = true
		}
	}
	if !hasHeavyCandidate {
		return nil
	}

	// Collect unconditional #include <...> / non-local "..." from all .ino tabs in canonical order.
	var inoNames []string
	for name := range files {
		if strings.EqualFold(filepath.Ext(name), ".ino") {
			inoNames = append(inoNames, name)
		}
	}
	sort.Strings(inoNames)
	var directHeaders []string
	seenDirect := make(map[string]bool)
	for _, name := range inoNames {
		for _, hdr := range extractUnconditionalLibraryIncludes(files[name], files) {
			if !seenDirect[hdr] {
				seenDirect[hdr] = true
				directHeaders = append(directHeaders, hdr)
			}
		}
	}

	lookupResolvedCandidateLib := func(hdr string) (*LibraryInfo, string) {
		for _, cand := range reg.ByHeader[hdr] {
			if excludedLibs[cand.Key] || !isDynamicHeavyPCHCandidateLib(cand) {
				continue
			}
			if _, ok := resolvedSet[cand.Key]; !ok {
				continue
			}
			fullPath := filepath.Join(cand.IncludeDir, filepath.FromSlash(hdr))
			if st, err := os.Stat(fullPath); err == nil && !st.IsDir() {
				return cand, fullPath
			}
		}
		return nil, ""
	}

	// Pick heavy headers referenced directly by the sketch OR 1-hop unconditionally included
	// by a lightweight wrapper header (e.g. Adafruit_SSD1306.h -> Adafruit_GFX.h so
	// SSD1306, ST7735, ILI9341, and SH110X all share a single GFX .gch!).
	heavyHeaderSet := make(map[string]bool)
	heavyHeaderOwner := make(map[string]string)
	heavyHeaderBytes := make(map[string]int64)
	heavyLibMap := make(map[string]*LibraryInfo)
	tryAddHeavy := func(hdr string) bool {
		if heavyHeaderSet[hdr] {
			return true
		}
		lib, fullPath := lookupResolvedCandidateLib(hdr)
		hdrBytes := libraryNonFontHeaderBytes(lib)
		if lib == nil || hdrBytes < threshold {
			return false
		}
		if !hasIncludeGuard(fullPath) {
			return false
		}
		heavyHeaderSet[hdr] = true
		heavyHeaderOwner[hdr] = lib.Key
		heavyHeaderBytes[hdr] = hdrBytes
		heavyLibMap[lib.Key] = lib
		return true
	}

	for _, hdr := range directHeaders {
		if tryAddHeavy(hdr) {
			continue
		}
		// 1-hop promotion: inspect direct lightweight header for unconditional heavy deps.
		lib, fullPath := lookupResolvedCandidateLib(hdr)
		if lib == nil {
			continue
		}
		if raw, err := os.ReadFile(fullPath); err == nil && len(raw) <= 128*1024 {
			for _, sub := range extractHeaderDirectIncludes(string(raw)) {
				tryAddHeavy(sub)
			}
		}
	}

	if len(heavyHeaderSet) == 0 || len(heavyHeaderSet) > maxDynamicPCHHeaders {
		return nil
	}

	var excludedIncDirs map[string]bool
	if len(excludedLibs) > 0 {
		excludedIncDirs = make(map[string]bool, len(excludedLibs))
		for k := range excludedLibs {
			if el := resolvedSet[k]; el != nil && el.IncludeDir != "" {
				excludedIncDirs[el.IncludeDir] = true
			}
		}
	}

	tier := selectSplitLinkTier(resolved)
	if boards.IsAVRChip(spec.Chip) {
		tier = "core"
	}
	baseCoreDirs := []string{"Wire", "SPI", "Preferences"}
	baseHeaders := []string{"Arduino.h"}
	baseHeaderPairs := []struct{ dir, hdr string }{
		{"Wire", "Wire.h"},
		{"SPI", "SPI.h"},
		{"Preferences", "Preferences.h"},
	}
	if tier == "wifi" {
		baseCoreDirs = append(baseCoreDirs, "WiFi", "Network", "HTTPClient", "NetworkClientSecure", "WebServer", "FS")
		baseHeaderPairs = append(baseHeaderPairs,
			struct{ dir, hdr string }{"WiFi", "WiFi.h"},
			struct{ dir, hdr string }{"HTTPClient", "HTTPClient.h"},
			struct{ dir, hdr string }{"WebServer", "WebServer.h"},
		)
	}

	seenInc := make(map[string]bool)
	var incFlags []string
	addInc := func(flag string) {
		if flag != "" && !seenInc[flag] {
			seenInc[flag] = true
			incFlags = append(incFlags, flag)
		}
	}
	depMap := make(map[string]string)

	for _, dir := range baseCoreDirs {
		if cl := reg.ByKey["core:"+dir]; cl != nil {
			_, _ = ComputeLibraryContentHash(cl)
			addInc("-I" + cl.IncludeDir)
			if cl.HasUtilityDir {
				addInc("-I" + filepath.Join(cl.IncludeDir, "utility"))
			}
			depMap[cl.Key] = cl.ContentHash
		}
	}
	for _, p := range baseHeaderPairs {
		if reg.ByKey["core:"+p.dir] != nil {
			baseHeaders = append(baseHeaders, p.hdr)
		}
	}

	var heavyLibKeys []string
	for k := range heavyLibMap {
		heavyLibKeys = append(heavyLibKeys, k)
	}
	sort.Strings(heavyLibKeys)

	droppedLibs := make(map[string]bool)
	var heavyDirTokens []string
	for _, k := range heavyLibKeys {
		lib := heavyLibMap[k]
		ownInc, ownDepHash, err := ResolveLibraryOwnDeps(lib, prof, spec, reg)
		if len(excludedIncDirs) > 0 {
			if err != nil {
				droppedLibs[k] = true
				continue
			}
			tainted := false
			for _, f := range ownInc {
				if strings.HasPrefix(f, "-I") && excludedIncDirs[f[2:]] {
					tainted = true
					break
				}
			}
			if tainted {
				droppedLibs[k] = true
				continue
			}
		}
		_, _ = ComputeLibraryContentHash(lib)
		heavyDirTokens = append(heavyDirTokens, sanitizeCacheToken(lib.DirName))
		depMap[lib.Key] = lib.ContentHash
		if err == nil {
			for _, f := range ownInc {
				addInc(f)
			}
			depMap["own:"+lib.Key] = ownDepHash
		} else {
			addInc("-I" + lib.IncludeDir)
			if lib.HasUtilityDir {
				addInc("-I" + filepath.Join(lib.IncludeDir, "utility"))
			}
			for _, f := range resolved.IncludeFlags {
				addInc(f)
			}
		}
	}

	if len(droppedLibs) > 0 {
		for h, owner := range heavyHeaderOwner {
			if droppedLibs[owner] {
				delete(heavyHeaderSet, h)
				delete(heavyHeaderBytes, h)
			}
		}
		if len(heavyHeaderSet) == 0 {
			return nil
		}
	}

	heavyHeaders := make([]string, 0, len(heavyHeaderSet))
	for h := range heavyHeaderSet {
		heavyHeaders = append(heavyHeaders, h)
	}
	sort.Strings(heavyHeaders)

	comboHeaders := append(baseHeaders, heavyHeaders...)
	depKeys := make([]string, 0, len(depMap))
	for k := range depMap {
		depKeys = append(depKeys, k)
	}
	sort.Strings(depKeys)

	dh := sha256.New()
	fmt.Fprintf(dh, "pch_v1|%s|%s\n", prof.Chip, tier)
	for _, h := range comboHeaders {
		fmt.Fprintf(dh, "hdr=%s\n", h)
	}
	for _, k := range depKeys {
		fmt.Fprintf(dh, "dep=%s:%s\n", k, depMap[k])
	}
	depDigest := hex.EncodeToString(dh.Sum(nil))

	profSig := profileCompileSignature(prof)
	kh := sha256.Sum256([]byte(profSig + "|" + depDigest))
	tag := strings.Join(heavyDirTokens, "_")
	if len(tag) > 36 {
		tag = tag[:36]
		tag = strings.TrimRight(tag, "_-.")
	}
	cacheKey := fmt.Sprintf("%s_%s_%s_%s", prof.Chip, tier, tag, hex.EncodeToString(kh[:])[:16])

	return &dynamicPCHPlan{
		Tier:             tier,
		ProfileSig:       profSig,
		CacheKey:         cacheKey,
		DepDigest:        depDigest,
		Headers:          comboHeaders,
		HeavyHeaders:     heavyHeaders,
		HeavyHeaderBytes: heavyHeaderBytes,
		DepMap:           depMap,
		IncludeFlags:     incFlags,
		HeavyLibs:        heavyDirTokens,
	}
}

func enqueueDynamicPCHWarmup(task *pchWarmupTask) bool {
	if task == nil || task.plan == nil || task.runner == nil {
		return false
	}
	queueKey := task.pchParent + "|" + task.plan.CacheKey
	pchQueueMu.Lock()
	if pchQueuedKeys[queueKey] || len(pchQueue) >= maxPCHWarmupQueue {
		pchQueueMu.Unlock()
		return false
	}
	if pchWarmupExecFunc == nil {
		unlock, ok := task.runner.pinWarmup()
		if !ok {
			pchQueueMu.Unlock()
			return false
		}
		task.unpin = unlock
	}
	pchQueuedKeys[queueKey] = true
	task.runner.bgWG.Add(1)
	pchQueue = append(pchQueue, task)
	if !pchWorkerRunning {
		pchWorkerRunning = true
		go drainDynamicPCHWarmupQueue()
	}
	pchQueueMu.Unlock()
	return true
}

func drainDynamicPCHWarmupQueue() {
	for {
		pchQueueMu.Lock()
		if len(pchQueue) == 0 {
			pchWorkerRunning = false
			pchQueueMu.Unlock()
			return
		}
		task := pchQueue[0]
		pchQueue[0] = nil
		pchQueue = pchQueue[1:]
		if len(pchQueue) == 0 {
			pchQueue = nil
		}
		execFn := pchWarmupExecFunc
		pchQueueMu.Unlock()

		func() {
			defer func() {
				queueKey := task.pchParent + "|" + task.plan.CacheKey
				pchQueueMu.Lock()
				delete(pchQueuedKeys, queueKey)
				pchQueueMu.Unlock()
				if task.unpin != nil {
					task.unpin()
				}
				task.runner.bgWG.Done()
			}()
			if execFn != nil {
				execFn(task)
				return
			}
			bgWarmupExecMu.Lock()
			defer bgWarmupExecMu.Unlock()
			if !task.runner.waitForIdle() {
				return
			}
			task.runner.buildDynamicPCHSingleflight(
				context.Background(),
				task.prof,
				task.spec,
				task.plan,
				task.pchParent,
				task.finalDir,
				task.bindDir,
				true,
			)
		}()
	}
}

func invalidatePCHMetaIndex(pchParent string) {
	pchMetaIndexMu.Lock()
	delete(pchMetaIndex, pchParent)
	pchMetaIndexMu.Unlock()
}

func putPCHMetaIndexEntry(pchParent, dirName string, meta *dynamicPCHMeta) {
	if meta == nil {
		return
	}
	pchMetaIndexMu.Lock()
	idx, ok := pchMetaIndex[pchParent]
	if ok && idx.loaded {
		cp := *meta
		idx.entries[dirName] = &cp
	}
	pchMetaIndexMu.Unlock()
}

func loadPCHMetaIndex(pchParent string) []*dynamicPCHMeta {
	pchMetaIndexMu.RLock()
	if idx, ok := pchMetaIndex[pchParent]; ok && idx.loaded {
		out := make([]*dynamicPCHMeta, 0, len(idx.entries))
		for _, m := range idx.entries {
			out = append(out, m)
		}
		pchMetaIndexMu.RUnlock()
		return out
	}
	pchMetaIndexMu.RUnlock()

	entries, err := os.ReadDir(pchParent)
	if err != nil {
		return nil
	}
	loaded := make(map[string]*dynamicPCHMeta, len(entries))
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		raw, rerr := os.ReadFile(filepath.Join(pchParent, e.Name(), "meta.json"))
		if rerr != nil {
			continue
		}
		var meta dynamicPCHMeta
		if err := json.Unmarshal(raw, &meta); err != nil || meta.SchemaVersion < 2 {
			continue
		}
		if meta.HeaderPath == "" || meta.GCHPath == "" || len(meta.Headers) == 0 || len(meta.LibHashes) == 0 {
			continue
		}
		mCopy := meta
		loaded[e.Name()] = &mCopy
	}
	pchMetaIndexMu.Lock()
	pchMetaIndex[pchParent] = &pchDirMetaCache{entries: loaded, loaded: true}
	out := make([]*dynamicPCHMeta, 0, len(loaded))
	for _, m := range loaded {
		out = append(out, m)
	}
	pchMetaIndexMu.Unlock()
	return out
}

// lookupBestSubsetDynamicPCH finds the highest-leverage cached dynamic .gch whose header list
// is a STRICT SUBSET of plan.Headers with identical compiler profile signature and exact
// library content-hash matches. For example, an unseen U8g2+WiFi+ArduinoJson sketch immediately
// reuses a cached U8g2 .gch on Request #1 (~15s saved!) while exact warmup runs in background.
func lookupBestSubsetDynamicPCH(pchParent string, prof *FastPathProfile, plan *dynamicPCHPlan) (headerPath, dirPath string) {
	if prof == nil || plan == nil || len(plan.Headers) <= 1 || len(plan.HeavyHeaderBytes) == 0 {
		return "", ""
	}
	candidates := loadPCHMetaIndex(pchParent)
	if len(candidates) == 0 {
		return "", ""
	}

	planHeaderSet := make(map[string]bool, len(plan.Headers))
	for _, h := range plan.Headers {
		planHeaderSet[h] = true
	}
	hasStaticWiFiPCH := plan.Tier == "wifi" && ((prof.IOTFullPCHHeader != "" && fileNonEmpty(prof.IOTFullPCHHeader+".gch")) ||
		(prof.PCHHeader != "" && fileNonEmpty(prof.PCHHeader+".gch")))

	var best *dynamicPCHMeta
	var bestHeavyBytes int64
	var bestSameTier bool

	for _, cand := range candidates {
		if cand.SchemaVersion < 2 || cand.Chip != prof.Chip || cand.ProfileSig != plan.ProfileSig {
			continue
		}
		if len(cand.Headers) == 0 || len(cand.Headers) >= len(plan.Headers) || len(cand.LibHashes) == 0 {
			continue
		}
		sameTier := cand.Tier == plan.Tier
		if !sameTier && !(cand.Tier == "core" && plan.Tier == "wifi") {
			continue
		}

		// Every header in candidate MUST be unconditionally included by this sketch.
		isSubset := true
		var coveredHeavyBytes int64
		for _, h := range cand.Headers {
			if !planHeaderSet[h] {
				isSubset = false
				break
			}
			if hb, ok := plan.HeavyHeaderBytes[h]; ok {
				coveredHeavyBytes += hb
			}
		}
		if !isSubset || coveredHeavyBytes == 0 {
			continue
		}
		// When static iot_full/wifi_http PCH already covers WiFi+WebServer (~1.5s parse),
		// only prefer a cross-tier core dynamic PCH if it avoids parsing a genuinely massive
		// heavy header tree (>= 192 KiB, e.g. U8g2, ArduinoJson, IRremote, TFT_eSPI, BLE).
		if !sameTier && hasStaticWiFiPCH && coveredHeavyBytes < crossTierSubsetMinHeaderBytes {
			continue
		}

		// Fail-closed content-hash verification for every library baked into candidate.
		hashesMatch := true
		for k, wantHash := range cand.LibHashes {
			if wantHash == "" || plan.DepMap[k] != wantHash {
				hashesMatch = false
				break
			}
		}
		if !hashesMatch {
			continue
		}
		if !fileNonEmpty(cand.HeaderPath) || !fileNonEmpty(cand.GCHPath) {
			continue
		}

		if best == nil ||
			coveredHeavyBytes > bestHeavyBytes ||
			(coveredHeavyBytes == bestHeavyBytes && sameTier && !bestSameTier) ||
			(coveredHeavyBytes == bestHeavyBytes && sameTier == bestSameTier && cand.SizeBytes > best.SizeBytes) ||
			(coveredHeavyBytes == bestHeavyBytes && sameTier == bestSameTier && cand.SizeBytes == best.SizeBytes && cand.HeaderPath < best.HeaderPath) {
			best = cand
			bestHeavyBytes = coveredHeavyBytes
			bestSameTier = sameTier
		}
	}

	if best == nil {
		return "", ""
	}
	return best.HeaderPath, filepath.Dir(best.HeaderPath)
}

func fileNonEmpty(path string) bool {
	if path == "" {
		return false
	}
	st, err := os.Stat(path)
	return err == nil && !st.IsDir() && st.Size() > 0
}

// EnsureDynamicHeavyPCH returns a ready-to-use `-include <headerPath>` path (with adjacent
// `<headerPath>.gch`) plus any extra read-only sandbox bind mount needed, or ("", "") if
// no heavy third-party headers are present or PCH generation is skipped/fails safely.
// On exact cache miss under asyncOnMiss:
//  1. Enqueues the exact combo into the bounded FIFO background warmup queue (zero drops, 1 active build).
//  2. Immediately returns the best verified strict-subset cached .gch (if any) so unseen combos
//     like U8g2+WiFi+ArduinoJson get accelerated on Request #1!
func (r *Runner) EnsureDynamicHeavyPCH(
	ctx context.Context,
	prof *FastPathProfile,
	spec boards.Spec,
	files map[string]string,
	reg *LibraryRegistry,
	resolved *ResolvedLibraries,
	skipPCH bool,
	asyncOnMiss bool,
) (headerPath string, extraBind string) {
	hdr, bind, _ := r.ensureDynamicHeavyPCH(ctx, prof, spec, files, reg, resolved, skipPCH, nil, asyncOnMiss, nil)
	return hdr, bind
}

// EnsureDynamicHeavyPCHDeferred behaves like EnsureDynamicHeavyPCH with asyncOnMiss=true,
// except that on a cache miss it passes the warmup enqueue closure to deferEnqueue instead
// of starting a background compiler immediately — keeping foreground builds free of CPU/IO
// contention until the foreground compile completes.
func (r *Runner) EnsureDynamicHeavyPCHDeferred(
	ctx context.Context,
	prof *FastPathProfile,
	spec boards.Spec,
	files map[string]string,
	reg *LibraryRegistry,
	resolved *ResolvedLibraries,
	skipPCH bool,
	deferEnqueue func(func()),
) (headerPath string, extraBind string, warmupScheduled bool) {
	return r.ensureDynamicHeavyPCH(ctx, prof, spec, files, reg, resolved, skipPCH, nil, true, deferEnqueue)
}

// EnsureDynamicHeavyPCHDeferredFiltered behaves like EnsureDynamicHeavyPCHDeferred while
// excluding any libraries in excludedLibs (such as libraries preceded by config macros) from
// the dynamic PCH plan so unrelated heavy libraries stay accelerated.
func (r *Runner) EnsureDynamicHeavyPCHDeferredFiltered(
	ctx context.Context,
	prof *FastPathProfile,
	spec boards.Spec,
	files map[string]string,
	reg *LibraryRegistry,
	resolved *ResolvedLibraries,
	skipPCH bool,
	excludedLibs map[string]bool,
	deferEnqueue func(func()),
) (headerPath string, extraBind string, warmupScheduled bool) {
	return r.ensureDynamicHeavyPCH(ctx, prof, spec, files, reg, resolved, skipPCH, excludedLibs, true, deferEnqueue)
}

func (r *Runner) ensureDynamicHeavyPCH(
	ctx context.Context,
	prof *FastPathProfile,
	spec boards.Spec,
	files map[string]string,
	reg *LibraryRegistry,
	resolved *ResolvedLibraries,
	skipPCH bool,
	excludedLibs map[string]bool,
	asyncOnMiss bool,
	deferEnqueue func(func()),
) (headerPath string, extraBind string, warmupScheduled bool) {
	plan := planDynamicHeavyPCHWithExclusions(prof, spec, files, reg, resolved, skipPCH, excludedLibs)
	if plan == nil {
		return "", "", false
	}

	pchFlightMu.Lock()
	if pchFailedKeys[plan.CacheKey] {
		pchFlightMu.Unlock()
		return "", "", false
	}
	pchFlightMu.Unlock()

	cacheRoot, needsExtraBind := r.resolveRuntimeCacheRoot()
	pchParent := filepath.Join(cacheRoot, "pch")
	finalDir := filepath.Join(pchParent, plan.CacheKey)
	bindDir := ""
	if needsExtraBind {
		bindDir = cacheRoot
	}

	if hp, ok := loadDynamicPCHArtifact(finalDir, plan.DepDigest); ok {
		touchDynamicPCHEntry(finalDir)
		return hp, bindDir, false
	}

	// Never stall a user's build for 10-20s synchronously compiling a 50-80 MiB dynamic .gch:
	// enqueue exact warmup in the bounded FIFO queue AND immediately reuse any verified
	// strict-subset dynamic .gch already on disk!
	if asyncOnMiss {
		pchFlightMu.Lock()
		_, alreadyRunning := pchFlightCalls[plan.CacheKey]
		pchFlightMu.Unlock()
		scheduled := false
		if !alreadyRunning {
			task := &pchWarmupTask{
				runner:    r,
				prof:      prof,
				spec:      spec,
				plan:      plan,
				pchParent: pchParent,
				finalDir:  finalDir,
				bindDir:   bindDir,
			}
			if deferEnqueue != nil {
				deferEnqueue(func() { enqueueDynamicPCHWarmup(task) })
			} else {
				enqueueDynamicPCHWarmup(task)
			}
			scheduled = true
		}
		if subHdr, subDir := lookupBestSubsetDynamicPCH(pchParent, prof, plan); subHdr != "" {
			touchDynamicPCHEntry(subDir)
			return subHdr, bindDir, scheduled
		}
		return "", "", scheduled
	}

	hp, bd := r.buildDynamicPCHSingleflight(ctx, prof, spec, plan, pchParent, finalDir, bindDir, false)
	return hp, bd, false
}

// planDynamicBasePCH plans a lightweight Arduino.h (or WiFi/WebServer) PCH for dynamic
// BoardOptions profiles that lack offline static core.h.gch, saving ~0.8-1.5s of header
// parsing on subsequent compiles without stalling Request #1.
func planDynamicBasePCH(
	prof *FastPathProfile,
	spec boards.Spec,
	files map[string]string,
	reg *LibraryRegistry,
	resolved *ResolvedLibraries,
	skipPCH bool,
) *dynamicPCHPlan {
	if skipPCH || prof == nil || reg == nil || resolved == nil || boards.IsAVRChip(spec.Chip) {
		return nil
	}
	if prof.CorePCHHeader != "" || prof.CompilerBin == "" || len(prof.CompileArgs) == 0 {
		return nil
	}
	if configuredMaxPCHCacheBytes() <= 0 {
		return nil
	}
	var inoNames []string
	for name := range files {
		if strings.EqualFold(filepath.Ext(name), ".ino") {
			inoNames = append(inoNames, name)
		}
	}
	sort.Strings(inoNames)
	tier := "core"
	for _, name := range inoNames {
		if hasDefineBeforeInclude(files[name], files) {
			return nil
		}
		for _, hdr := range extractUnconditionalSystemIncludes(files[name]) {
			if hdr == "WiFi.h" || hdr == "WebServer.h" || hdr == "HTTPClient.h" {
				tier = "wifi"
			}
		}
	}

	baseHeaders := []string{"Arduino.h"}
	var baseCoreDirs []string
	var baseHeaderPairs []struct{ dir, hdr string }
	if tier == "wifi" {
		baseCoreDirs = []string{"Wire", "SPI", "Preferences", "WiFi", "Network", "HTTPClient", "NetworkClientSecure", "WebServer", "FS"}
		baseHeaderPairs = []struct{ dir, hdr string }{
			{"Wire", "Wire.h"},
			{"SPI", "SPI.h"},
			{"Preferences", "Preferences.h"},
			{"WiFi", "WiFi.h"},
			{"HTTPClient", "HTTPClient.h"},
			{"WebServer", "WebServer.h"},
		}
	}

	seenInc := make(map[string]bool)
	var incFlags []string
	addInc := func(flag string) {
		if flag != "" && !seenInc[flag] {
			seenInc[flag] = true
			incFlags = append(incFlags, flag)
		}
	}
	depMap := make(map[string]string)
	for _, dir := range baseCoreDirs {
		if cl := reg.ByKey["core:"+dir]; cl != nil {
			_, _ = ComputeLibraryContentHash(cl)
			addInc("-I" + cl.IncludeDir)
			if cl.HasUtilityDir {
				addInc("-I" + filepath.Join(cl.IncludeDir, "utility"))
			}
			depMap[cl.Key] = cl.ContentHash
		}
	}
	for _, p := range baseHeaderPairs {
		if reg.ByKey["core:"+p.dir] != nil {
			baseHeaders = append(baseHeaders, p.hdr)
		}
	}

	depKeys := make([]string, 0, len(depMap))
	for k := range depMap {
		depKeys = append(depKeys, k)
	}
	sort.Strings(depKeys)

	dh := sha256.New()
	fmt.Fprintf(dh, "pch_base_v1|%s|%s\n", prof.Chip, tier)
	for _, h := range baseHeaders {
		fmt.Fprintf(dh, "hdr=%s\n", h)
	}
	for _, k := range depKeys {
		fmt.Fprintf(dh, "dep=%s:%s\n", k, depMap[k])
	}
	depDigest := hex.EncodeToString(dh.Sum(nil))
	profSig := profileCompileSignature(prof)
	kh := sha256.Sum256([]byte(profSig + "|" + depDigest))
	cacheKey := fmt.Sprintf("%s_base_%s_%s", prof.Chip, tier, hex.EncodeToString(kh[:])[:16])

	return &dynamicPCHPlan{
		Tier:         tier,
		ProfileSig:   profSig,
		CacheKey:     cacheKey,
		DepDigest:    depDigest,
		Headers:      baseHeaders,
		DepMap:       depMap,
		IncludeFlags: incFlags,
	}
}

// EnsureDynamicBasePCH returns a cached lightweight base PCH (Arduino.h or WiFi/WebServer)
// for dynamic BoardOptions profiles that don't have static core.h.gch.
func (r *Runner) EnsureDynamicBasePCH(
	ctx context.Context,
	prof *FastPathProfile,
	spec boards.Spec,
	files map[string]string,
	reg *LibraryRegistry,
	resolved *ResolvedLibraries,
	skipPCH bool,
	asyncOnMiss bool,
) (headerPath string, extraBind string) {
	return r.ensureDynamicBasePCH(ctx, prof, spec, files, reg, resolved, skipPCH, asyncOnMiss, nil)
}

// EnsureDynamicBasePCHDeferred looks up any cached dynamic base PCH immediately (0ms hit),
// and on a miss optionally defers background warmup via deferEnqueue (or skips queueing if
// skipWarmup is true, e.g. when a heavy PCH warmup is already scheduled for this request).
func (r *Runner) EnsureDynamicBasePCHDeferred(
	ctx context.Context,
	prof *FastPathProfile,
	spec boards.Spec,
	files map[string]string,
	reg *LibraryRegistry,
	resolved *ResolvedLibraries,
	skipPCH bool,
	skipWarmup bool,
	deferEnqueue func(func()),
) (headerPath string, extraBind string) {
	if skipWarmup {
		return r.ensureDynamicBasePCH(ctx, prof, spec, files, reg, resolved, skipPCH, true, func(func()) {})
	}
	return r.ensureDynamicBasePCH(ctx, prof, spec, files, reg, resolved, skipPCH, true, deferEnqueue)
}

func (r *Runner) ensureDynamicBasePCH(
	ctx context.Context,
	prof *FastPathProfile,
	spec boards.Spec,
	files map[string]string,
	reg *LibraryRegistry,
	resolved *ResolvedLibraries,
	skipPCH bool,
	asyncOnMiss bool,
	deferEnqueue func(func()),
) (headerPath string, extraBind string) {
	plan := planDynamicBasePCH(prof, spec, files, reg, resolved, skipPCH)
	if plan == nil {
		return "", ""
	}
	pchFlightMu.Lock()
	if pchFailedKeys[plan.CacheKey] {
		pchFlightMu.Unlock()
		return "", ""
	}
	pchFlightMu.Unlock()

	cacheRoot, needsExtraBind := r.resolveRuntimeCacheRoot()
	pchParent := filepath.Join(cacheRoot, "pch")
	finalDir := filepath.Join(pchParent, plan.CacheKey)
	bindDir := ""
	if needsExtraBind {
		bindDir = cacheRoot
	}

	_ = r.auxSeed(spec.Chip, finalDir, false)
	if hp, ok := loadDynamicPCHArtifact(finalDir, plan.DepDigest); ok {
		touchDynamicPCHEntry(finalDir)
		return hp, bindDir
	}

	if asyncOnMiss {
		pchFlightMu.Lock()
		_, alreadyRunning := pchFlightCalls[plan.CacheKey]
		pchFlightMu.Unlock()
		if !alreadyRunning {
			task := &pchWarmupTask{
				runner:    r,
				prof:      prof,
				spec:      spec,
				plan:      plan,
				pchParent: pchParent,
				finalDir:  finalDir,
				bindDir:   bindDir,
			}
			if deferEnqueue != nil {
				deferEnqueue(func() { enqueueDynamicPCHWarmup(task) })
			} else {
				enqueueDynamicPCHWarmup(task)
			}
		}
		return "", ""
	}
	return r.buildDynamicPCHSingleflight(ctx, prof, spec, plan, pchParent, finalDir, bindDir, false)
}

func (r *Runner) buildDynamicPCHSingleflight(
	ctx context.Context,
	prof *FastPathProfile,
	spec boards.Spec,
	plan *dynamicPCHPlan,
	pchParent, finalDir, bindDir string,
	detached bool,
) (string, string) {
	if detached {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
	}

	// Singleflight coalesce concurrent heavy-header PCH generation.
	pchFlightMu.Lock()
	if pchFailedKeys[plan.CacheKey] {
		pchFlightMu.Unlock()
		return "", ""
	}
	if call, exists := pchFlightCalls[plan.CacheKey]; exists {
		pchFlightMu.Unlock()
		if detached {
			return "", ""
		}
		call.wg.Wait()
		if call.headerPath != "" {
			touchDynamicPCHEntry(finalDir)
		}
		return call.headerPath, call.extraBind
	}
	call := &pchFlightCall{}
	call.wg.Add(1)
	pchFlightCalls[plan.CacheKey] = call
	pchFlightMu.Unlock()

	defer func() {
		call.wg.Done()
		pchFlightMu.Lock()
		delete(pchFlightCalls, plan.CacheKey)
		pchFlightMu.Unlock()
	}()

	// Re-check disk inside singleflight.
	if hp, ok := loadDynamicPCHArtifact(finalDir, plan.DepDigest); ok {
		call.headerPath = hp
		call.extraBind = bindDir
		touchDynamicPCHEntry(finalDir)
		return hp, bindDir
	}

	hp, err := r.compileDynamicPCHToCache(ctx, prof, spec, plan, pchParent, finalDir)
	if err != nil {
		// Record negative cache only if not canceled by caller/timeout so transient cancellation can retry later.
		if ctx.Err() == nil {
			pchFlightMu.Lock()
			pchFailedKeys[plan.CacheKey] = true
			pchFlightMu.Unlock()
		}
		return "", ""
	}
	call.headerPath = hp
	call.extraBind = bindDir
	if !r.cfg.ManagedCache {
		prunePCHCacheLRU(pchParent, configuredMaxPCHCacheBytes(), plan.CacheKey)
	}
	return hp, bindDir
}

func loadDynamicPCHArtifact(dir, wantDepDigest string) (string, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return "", false
	}
	var meta dynamicPCHMeta
	if err := json.Unmarshal(raw, &meta); err != nil || (meta.SchemaVersion != 1 && meta.SchemaVersion != 2) || meta.DepDigest != wantDepDigest {
		return "", false
	}
	if meta.HeaderPath == "" || meta.GCHPath == "" {
		return "", false
	}
	if st, err := os.Stat(meta.HeaderPath); err != nil || st.Size() == 0 {
		return "", false
	}
	if st, err := os.Stat(meta.GCHPath); err != nil || st.Size() == 0 {
		return "", false
	}
	return meta.HeaderPath, true
}

func touchDynamicPCHEntry(dir string) {
	now := time.Now()
	pchLastTouchMu.Lock()
	if prev, ok := pchLastTouch[dir]; ok && now.Sub(prev) < pchTouchInterval {
		pchLastTouchMu.Unlock()
		return
	}
	pchLastTouch[dir] = now
	pchLastTouchMu.Unlock()
	_ = os.Chtimes(filepath.Join(dir, "meta.json"), now, now)
}

func (r *Runner) compileDynamicPCHToCache(
	ctx context.Context,
	prof *FastPathProfile,
	spec boards.Spec,
	plan *dynamicPCHPlan,
	pchParent, finalDir string,
) (string, error) {
	if prof.CompilerBin == "" || len(prof.CompileArgs) == 0 {
		return "", fmt.Errorf("profile missing C++ compiler recipe")
	}
	if err := os.MkdirAll(pchParent, 0o755); err != nil {
		return "", err
	}

	randID := randomHex(6)
	workJobID := fmt.Sprintf("pch-%s-%s", sanitizeCacheToken(prof.Chip), randID)
	absTmpBase, err := filepath.Abs(filepath.Clean(r.cfg.TmpBase))
	if err != nil {
		return "", err
	}
	_ = os.MkdirAll(absTmpBase, 0o755)
	workJobDir := filepath.Join(absTmpBase, workJobID)
	if err := os.Mkdir(workJobDir, 0o755); err != nil {
		return "", err
	}
	defer os.RemoveAll(workJobDir)

	outDir := filepath.Join(workJobDir, "out")
	if err := os.Mkdir(outDir, 0o755); err != nil {
		return "", err
	}

	var hdrBuf strings.Builder
	for _, h := range plan.Headers {
		fmt.Fprintf(&hdrBuf, "#include <%s>\n", h)
	}
	comboHostPath := filepath.Join(outDir, "combo.h")
	if err := os.WriteFile(comboHostPath, []byte(hdrBuf.String()), 0o644); err != nil {
		return "", err
	}

	workRoot := r.cfg.Sandbox.WorkRoot(workJobDir)
	workOutDir := filepath.ToSlash(filepath.Join(workRoot, "out"))
	workComboH := workOutDir + "/combo.h"
	workComboGCH := workOutDir + "/combo.h.gch"

	args := make([]string, 0, len(prof.CompileArgs)+len(plan.IncludeFlags)+4)
	for _, a := range prof.CompileArgs {
		switch a {
		case "{{SKETCH_CPP}}", "{{SRC_FILE}}":
			args = append(args, "-x", "c++-header", workComboH)
		case "{{SKETCH_OBJ}}", "{{OBJ_FILE}}":
			args = append(args, workComboGCH)
		case "-I{{SKETCH_DIR}}":
			continue
		default:
			v := strings.ReplaceAll(a, "{{SKETCH_DIR}}", workOutDir)
			v = strings.ReplaceAll(v, "{{OUT_DIR}}", workOutDir)
			args = append(args, v)
		}
	}
	args = append(args, plan.IncludeFlags...)

	script := "#!/bin/sh\nset -e\n" + formatShellCmd(prof.CompilerBin, args) + "\n"
	if err := os.WriteFile(filepath.Join(workJobDir, "buildpch.sh"), []byte(script), 0o755); err != nil {
		return "", err
	}

	limits := resolveLimits(spec, sandbox.Limits{}, r.cfg.MaxLogBytes)
	if limits.MemoryMaxMB < 1536 {
		limits.MemoryMaxMB = 1536
	}
	if limits.Timeout < 3*time.Minute {
		limits.Timeout = 3 * time.Minute
	}

	var extraBinds []string
	if cacheRoot, needsBind := r.resolveRuntimeCacheRoot(); needsBind && cacheRoot != "" {
		extraBinds = append(extraBinds, cacheRoot)
	}
	execRes := r.cfg.Sandbox.Run(ctx, sandbox.ExecRequest{
		JobID:        workJobID,
		JobDir:       workJobDir,
		Binary:       "/bin/sh",
		Args:         []string{filepath.ToSlash(filepath.Join(workRoot, "buildpch.sh"))},
		ExtraROBinds: extraBinds,
		Limits:       limits,
	})
	if execRes.Err != nil {
		return "", fmt.Errorf("dynamic pch compile %s failed: %w", plan.CacheKey, execRes.Err)
	}

	gchHostPath := filepath.Join(outDir, "combo.h.gch")
	st, err := os.Stat(gchHostPath)
	if err != nil || st.Size() == 0 {
		return "", fmt.Errorf("dynamic pch %s produced empty .gch", plan.CacheKey)
	}

	stageDir := filepath.Join(pchParent, ".stage_"+plan.CacheKey+"_"+randID)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return "", err
	}
	defer os.RemoveAll(stageDir)

	if err := copyFileExact(comboHostPath, filepath.Join(stageDir, "combo.h")); err != nil {
		return "", err
	}
	if err := copyFileExact(gchHostPath, filepath.Join(stageDir, "combo.h.gch")); err != nil {
		return "", err
	}

	finalHeader := filepath.Join(finalDir, "combo.h")
	finalGCH := filepath.Join(finalDir, "combo.h.gch")
	meta := dynamicPCHMeta{
		SchemaVersion: 2,
		Chip:          prof.Chip,
		Tier:          plan.Tier,
		ProfileSig:    plan.ProfileSig,
		Headers:       plan.Headers,
		DepDigest:     plan.DepDigest,
		LibHashes:     plan.DepMap,
		HeaderPath:    finalHeader,
		GCHPath:       finalGCH,
		SizeBytes:     st.Size(),
	}
	metaBytes, err := json.MarshalIndent(&meta, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(stageDir, "meta.json"), metaBytes, 0o644); err != nil {
		return "", err
	}

	if err := os.Rename(stageDir, finalDir); err != nil {
		if hp, ok := loadDynamicPCHArtifact(finalDir, plan.DepDigest); ok {
			putPCHMetaIndexEntry(pchParent, filepath.Base(finalDir), &meta)
			return hp, nil
		}
		return "", err
	}
	putPCHMetaIndexEntry(pchParent, filepath.Base(finalDir), &meta)
	return finalHeader, nil
}

// prunePCHCacheLRU removes least-recently-used dynamic PCH directories (strictly older
// than minPCHEvictAge so in-flight sandboxed builds are never disturbed) until total
// size under pchParent is at or below maxBytes.
func prunePCHCacheLRU(pchParent string, maxBytes int64, keepDirName string) {
	if maxBytes <= 0 {
		return
	}
	entries, err := os.ReadDir(pchParent)
	if err != nil {
		return
	}
	type pchDiskEntry struct {
		name  string
		path  string
		size  int64
		mtime time.Time
	}
	var items []pchDiskEntry
	var total int64
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dir := filepath.Join(pchParent, e.Name())
		var sz int64
		var mt time.Time
		if st, err := os.Stat(filepath.Join(dir, "combo.h.gch")); err == nil {
			sz += st.Size()
			mt = st.ModTime()
		}
		if st, err := os.Stat(filepath.Join(dir, "meta.json")); err == nil {
			sz += st.Size()
			if st.ModTime().After(mt) {
				mt = st.ModTime()
			}
		}
		total += sz
		items = append(items, pchDiskEntry{name: e.Name(), path: dir, size: sz, mtime: mt})
	}
	if total <= maxBytes {
		return
	}
	sort.Slice(items, func(i, j int) bool { return items[i].mtime.Before(items[j].mtime) })
	cutoff := time.Now().Add(-minPCHEvictAge)
	evicted := false
	for _, it := range items {
		if total <= maxBytes {
			break
		}
		if it.name == keepDirName || it.mtime.After(cutoff) {
			continue
		}
		if err := os.RemoveAll(it.path); err == nil {
			total -= it.size
			evicted = true
		}
	}
	if evicted {
		invalidatePCHMetaIndex(pchParent)
	}
}
