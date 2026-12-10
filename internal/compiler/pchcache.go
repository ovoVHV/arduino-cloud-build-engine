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

	// defaultMaxPCHCacheBytes bounds persistent dynamic .gch storage under fastpath-runtime/pch/
	// to 3 GiB by default (override via ACBE_MAX_PCH_CACHE_MB; set 0 to disable dynamic PCH).
	defaultMaxPCHCacheBytes int64 = 3 * 1024 * 1024 * 1024

	maxDynamicPCHHeaders = 10
	minPCHEvictAge       = 5 * time.Minute
	pchTouchInterval     = 60 * time.Second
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
	SchemaVersion int      `json:"schema_version"`
	Chip          string   `json:"chip"`
	Tier          string   `json:"tier"`
	Headers       []string `json:"headers"`
	DepDigest     string   `json:"dep_digest"`
	HeaderPath    string   `json:"header_path"`
	GCHPath       string   `json:"gch_path"`
	SizeBytes     int64    `json:"size_bytes"`
}

type dynamicPCHPlan struct {
	Tier         string
	CacheKey     string
	DepDigest    string
	Headers      []string
	IncludeFlags []string
	HeavyLibs    []string
}

type pchFlightCall struct {
	wg         sync.WaitGroup
	headerPath string
	extraBind  string
}

var (
	pchFlightMu    sync.Mutex
	pchFlightCalls = make(map[string]*pchFlightCall)
	pchFailedKeys  = make(map[string]bool)
	pchLastTouchMu sync.Mutex
	pchLastTouch   = make(map[string]time.Time)
	// Bound background dynamic PCH warm-ups to 1 concurrent sandbox so cold PCH
	// compilation never piles onto live user builds or causes 4C4G memory pressure.
	pchWarmupSem = make(chan struct{}, 1)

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

// planDynamicHeavyPCH inspects a sketch's resolved libraries and builds a canonical,
// superset PCH plan when at least one heavy third-party header (>= 64 KiB) is used.
// Lightweight sensor headers (e.g. DHT, BME280, Servo, OneWire) are intentionally
// excluded from the PCH key so dozens of sketches sharing e.g. U8g2lib.h or
// ArduinoJson.h + WiFi all reuse the exact same .gch file!
func planDynamicHeavyPCH(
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
	if resolved.HasUnconditionalMiss || resolved.HasConditionalUnknown {
		return nil
	}
	if configuredMaxPCHCacheBytes() <= 0 {
		return nil
	}

	resolvedSet := make(map[string]*LibraryInfo, len(resolved.Libs))
	hasHeavyCandidate := false
	for _, lib := range resolved.Libs {
		resolvedSet[lib.Key] = lib
		if isDynamicHeavyPCHCandidateLib(lib) && libraryNonFontHeaderBytes(lib) >= heavyPCHHeaderThreshold {
			hasHeavyCandidate = true
		}
	}
	if !hasHeavyCandidate {
		return nil
	}

	// Collect unconditional #include <...> from all .ino tabs in canonical order.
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
		for _, hdr := range extractUnconditionalSystemIncludes(files[name]) {
			if !seenDirect[hdr] {
				seenDirect[hdr] = true
				directHeaders = append(directHeaders, hdr)
			}
		}
	}

	lookupResolvedCandidateLib := func(hdr string) (*LibraryInfo, string) {
		for _, cand := range reg.ByHeader[hdr] {
			if !isDynamicHeavyPCHCandidateLib(cand) {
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
	heavyLibMap := make(map[string]*LibraryInfo)
	tryAddHeavy := func(hdr string) bool {
		if heavyHeaderSet[hdr] {
			return true
		}
		lib, fullPath := lookupResolvedCandidateLib(hdr)
		if lib == nil || libraryNonFontHeaderBytes(lib) < heavyPCHHeaderThreshold {
			return false
		}
		if !hasIncludeGuard(fullPath) {
			return false
		}
		heavyHeaderSet[hdr] = true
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

	heavyHeaders := make([]string, 0, len(heavyHeaderSet))
	for h := range heavyHeaderSet {
		heavyHeaders = append(heavyHeaders, h)
	}
	sort.Strings(heavyHeaders)

	tier := selectSplitLinkTier(resolved)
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

	var heavyDirTokens []string
	for _, k := range heavyLibKeys {
		lib := heavyLibMap[k]
		_, _ = ComputeLibraryContentHash(lib)
		heavyDirTokens = append(heavyDirTokens, sanitizeCacheToken(lib.DirName))
		depMap[lib.Key] = lib.ContentHash
		if ownInc, ownDepHash, err := ResolveLibraryOwnDeps(lib, prof, spec, reg); err == nil {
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

	kh := sha256.Sum256([]byte(profileCompileSignature(prof) + "|" + depDigest))
	tag := strings.Join(heavyDirTokens, "_")
	if len(tag) > 36 {
		tag = tag[:36]
		tag = strings.TrimRight(tag, "_-.")
	}
	cacheKey := fmt.Sprintf("%s_%s_%s_%s", prof.Chip, tier, tag, hex.EncodeToString(kh[:])[:16])

	return &dynamicPCHPlan{
		Tier:         tier,
		CacheKey:     cacheKey,
		DepDigest:    depDigest,
		Headers:      comboHeaders,
		IncludeFlags: incFlags,
		HeavyLibs:    heavyDirTokens,
	}
}

// EnsureDynamicHeavyPCH returns a ready-to-use `-include <headerPath>` path (with adjacent
// `<headerPath>.gch`) plus any extra read-only sandbox bind mount needed, or ("", "") if
// no heavy third-party headers are present or PCH generation is skipped/fails safely.
// Concurrent requests sharing the same heavy-header combo coalesce via singleflight so
// 100 simultaneous unique U8g2/WiFi/ArduinoJson builds generate the .gch exactly ONCE!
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
	plan := planDynamicHeavyPCH(prof, spec, files, reg, resolved, skipPCH)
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

	if hp, ok := loadDynamicPCHArtifact(finalDir, plan.DepDigest); ok {
		touchDynamicPCHEntry(finalDir)
		return hp, bindDir
	}

	// Never stall a user's build for 10-20s synchronously compiling a 50-80 MiB dynamic .gch
	// when a base static PCH (core/wifi) is already available: return immediately on miss and
	// run at most ONE bounded, WaitGroup-tracked background warm-up via singleflight.
	if asyncOnMiss {
		pchFlightMu.Lock()
		_, alreadyRunning := pchFlightCalls[plan.CacheKey]
		pchFlightMu.Unlock()
		if alreadyRunning {
			return "", ""
		}
		select {
		case pchWarmupSem <- struct{}{}:
		default:
			return "", ""
		}
		r.bgWG.Add(1)
		go func() {
			defer func() {
				<-pchWarmupSem
				r.bgWG.Done()
			}()
			r.buildDynamicPCHSingleflight(context.Background(), prof, spec, plan, pchParent, finalDir, bindDir, true)
		}()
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
	prunePCHCacheLRU(pchParent, configuredMaxPCHCacheBytes(), plan.CacheKey)
	return hp, bindDir
}

func loadDynamicPCHArtifact(dir, wantDepDigest string) (string, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return "", false
	}
	var meta dynamicPCHMeta
	if err := json.Unmarshal(raw, &meta); err != nil || meta.SchemaVersion != 1 || meta.DepDigest != wantDepDigest {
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

	execRes := r.cfg.Sandbox.Run(ctx, sandbox.ExecRequest{
		JobID:  workJobID,
		JobDir: workJobDir,
		Binary: "/bin/sh",
		Args:   []string{filepath.ToSlash(filepath.Join(workRoot, "buildpch.sh"))},
		Limits: limits,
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
		SchemaVersion: 1,
		Chip:          prof.Chip,
		Tier:          plan.Tier,
		Headers:       plan.Headers,
		DepDigest:     plan.DepDigest,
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
			return hp, nil
		}
		return "", err
	}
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
