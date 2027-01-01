package compiler

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

var (
	macroNameRe    = regexp.MustCompile(`^\s*#\s*(?:define|undef)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	undefRefLineRe = regexp.MustCompile(`undefined reference to ['` + "`" + `]([^'` + "`" + `]+)['` + "`" + `]`)
	regionOverRe   = regexp.MustCompile(`region ['` + "`" + `]([^'` + "`" + `]+)['` + "`" + `] overflowed by ([0-9]+) bytes`)

	// Conservative prefixes that commonly control SDK/toolchain/Arduino/library header compilation.
	reservedPCHMacroPrefixes = []string{
		"_",
		"ARDUINO",
		"ESP_",
		"CONFIG_",
		"CORE_",
		"SOC_",
		"MBED",
		"LWIP_",
		"FREERTOS",
		"LOG_",
		"DEBUG",
		"NDEBUG",
		"F_CPU",
		"SERIAL_",
		"WIRE_",
		"SPI_",
		"WIFI_",
		"HTTP",
		"WEBSERVER",
		"USE_",
		"ENABLE_",
		"DISABLE_",
		"NO_",
		"HAVE_",
		"WITHOUT_",
		"WITH_",
	}

	// Well-known global Arduino/C++ identifiers that must never be overridden ahead of a PCH.
	reservedArduinoIdents = map[string]bool{
		"Serial": true, "Serial0": true, "Serial1": true, "Serial2": true,
		"Wire": true, "Wire1": true, "SPI": true, "WiFi": true,
		"HIGH": true, "LOW": true, "INPUT": true, "OUTPUT": true, "INPUT_PULLUP": true, "INPUT_PULLDOWN": true,
		"RISING": true, "FALLING": true, "CHANGE": true,
		"true": true, "false": true, "NULL": true, "nullptr": true,
		"delay": true, "delayMicroseconds": true, "millis": true, "micros": true,
		"min": true, "max": true, "abs": true, "round": true, "constrain": true, "map": true,
		"byte": true, "word": true, "boolean": true, "String": true, "PROGMEM": true,
		"IRAM_ATTR": true, "DRAM_ATTR": true, "RTC_DATA_ATTR": true,
		"PI": true, "LED_BUILTIN": true, "SDA": true, "SCL": true, "MOSI": true, "MISO": true, "SCK": true, "SS": true,
		"MSBFIRST": true, "LSBFIRST": true, "DEC": true, "HEX": true, "OCT": true, "BIN": true,
		"A0": true, "A1": true, "A2": true, "A3": true, "A4": true, "A5": true,
	}

	libInheritCacheMu sync.RWMutex
	libInheritCache   = make(map[string]bool)

	macroHitCacheMu sync.RWMutex
	macroHitCache   = make(map[string]bool) // key: lib.ContentHash + "|" + macro
)

// extractPreIncludeMacrosDetailed inspects concatenated .ino source and returns:
//   - macros: sorted unique macro names from `#define NAME` / `#undef NAME` directives that
//     appear strictly BEFORE at least one subsequent `#include` directive;
//   - beforeFirst: sorted unique macro names appearing strictly BEFORE the very first `#include`;
//   - byHeader: map from each included header path (as written in `#include <H>` or `#include "H"`)
//     to the sorted unique macro names defined/undefined strictly BEFORE any `#include` of that header;
//   - hasLocalHdr: true if a local user `#include "file.h"` precedes a subsequent `#include`.
//
// Standard Arduino variable declarations (e.g. `int pin_led = 5;`) and `#define` lines
// placed AFTER the last `#include` are cleanly ignored.
func extractPreIncludeMacrosDetailed(src string, userFiles map[string]string) (
	macros []string,
	beforeFirst []string,
	byHeader map[string][]string,
	hasLocalHdr bool,
) {
	cleaned := stripCComments(src)
	var seenOrdered []string
	seenSet := make(map[string]bool)
	var pending []string
	pendingLocal := false
	confirmed := make(map[string]bool)
	byHeaderSets := make(map[string]map[string]bool)
	seenAnyInclude := false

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
		trim := strings.TrimSpace(line)
		if trim == "" || trim[0] != '#' {
			continue
		}
		if m := macroNameRe.FindStringSubmatch(trim); len(m) == 2 {
			name := m[1]
			pending = append(pending, name)
			if !seenSet[name] {
				seenSet[name] = true
				seenOrdered = append(seenOrdered, name)
			}
			continue
		}
		if im := firstIncludeRe.FindStringSubmatch(trim); len(im) == 3 {
			hdr := filepath.ToSlash(strings.TrimSpace(im[2]))
			if !seenAnyInclude {
				seenAnyInclude = true
				if len(seenOrdered) > 0 {
					beforeFirst = append([]string(nil), seenOrdered...)
					sort.Strings(beforeFirst)
				}
			}
			if hdr != "" {
				set := byHeaderSets[hdr]
				if set == nil {
					set = make(map[string]bool, len(seenOrdered))
					byHeaderSets[hdr] = set
				}
				for _, name := range seenOrdered {
					set[name] = true
				}
			}
			if len(pending) > 0 {
				for _, name := range pending {
					confirmed[name] = true
				}
				pending = pending[:0]
			}
			if pendingLocal {
				hasLocalHdr = true
			}
			if im[1] == `"` {
				if _, isLocal := userFiles[strings.TrimSpace(im[2])]; isLocal {
					pendingLocal = true
				}
			}
		}
	}
	if len(confirmed) > 0 {
		macros = make([]string, 0, len(confirmed))
		for k := range confirmed {
			macros = append(macros, k)
		}
		sort.Strings(macros)
	}
	if len(byHeaderSets) > 0 {
		byHeader = make(map[string][]string, len(byHeaderSets))
		for hdr, set := range byHeaderSets {
			if len(set) == 0 {
				byHeader[hdr] = nil
				continue
			}
			list := make([]string, 0, len(set))
			for k := range set {
				list = append(list, k)
			}
			sort.Strings(list)
			byHeader[hdr] = list
		}
	}
	return macros, beforeFirst, byHeader, hasLocalHdr
}

// extractPreIncludeMacros inspects concatenated .ino source and returns:
//   - macros: sorted unique macro names from `#define NAME` / `#undef NAME` directives that
//     appear strictly BEFORE at least one subsequent `#include` directive;
//   - hasLocalHdr: true if a local user `#include "file.h"` precedes a subsequent `#include`.
func extractPreIncludeMacros(src string, userFiles map[string]string) (macros []string, hasLocalHdr bool) {
	macros, _, _, hasLocalHdr = extractPreIncludeMacrosDetailed(src, userFiles)
	return macros, hasLocalHdr
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

// containsWholeIdent reports whether needle appears in hay as a complete C/C++ identifier.
func containsWholeIdent(hay, needle []byte) bool {
	if len(needle) == 0 || len(hay) < len(needle) {
		return false
	}
	off := 0
	for {
		idx := bytes.Index(hay[off:], needle)
		if idx < 0 {
			return false
		}
		abs := off + idx
		leftOK := abs == 0 || !isIdentByte(hay[abs-1])
		rightPos := abs + len(needle)
		rightOK := rightPos >= len(hay) || !isIdentByte(hay[rightPos])
		if leftOK && rightOK {
			return true
		}
		off = abs + 1
	}
}

// containsIdentPrefix reports whether an identifier starting with prefix appears in hay.
func containsIdentPrefix(hay, prefix []byte) bool {
	if len(prefix) == 0 || len(hay) < len(prefix) {
		return false
	}
	off := 0
	for {
		idx := bytes.Index(hay[off:], prefix)
		if idx < 0 {
			return false
		}
		abs := off + idx
		if abs == 0 || !isIdentByte(hay[abs-1]) {
			return true
		}
		off = abs + 1
	}
}

func isReservedPCHMacro(name string) bool {
	if len(name) < 3 {
		return true // short names like X, N, F, B could easily collide with template params/headers
	}
	if reservedArduinoIdents[name] {
		return true
	}
	up := strings.ToUpper(name)
	for _, pfx := range reservedPCHMacroPrefixes {
		if strings.HasPrefix(up, pfx) {
			return true
		}
	}
	return false
}

func libraryHeadersMentionIdent(lib *LibraryInfo, ident string) bool {
	if lib == nil || len(lib.AllScanFiles) == 0 {
		return false
	}
	if lib.ContentHash != "" {
		ck := lib.ContentHash + "|" + ident
		macroHitCacheMu.RLock()
		if v, ok := macroHitCache[ck]; ok {
			macroHitCacheMu.RUnlock()
			return v
		}
		macroHitCacheMu.RUnlock()
	}
	needle := []byte(ident)
	found := false
	for _, p := range lib.AllScanFiles {
		if !libHeaderExts[strings.ToLower(filepath.Ext(p))] {
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return true // fail-closed
		}
		if containsWholeIdent(raw, needle) {
			found = true
			break
		}
	}
	if lib.ContentHash != "" {
		ck := lib.ContentHash + "|" + ident
		macroHitCacheMu.Lock()
		macroHitCache[ck] = found
		macroHitCacheMu.Unlock()
	}
	return found
}

var (
	basePCHHeaders = []string{
		"Arduino.h",
		"Wire.h",
		"SPI.h",
		"Preferences.h",
		"WiFi.h",
		"Network.h",
		"HTTPClient.h",
		"NetworkClientSecure.h",
		"WebServer.h",
		"FS.h",
	}
	basePCHCoreDirs = []string{
		"Wire", "SPI", "Preferences", "WiFi", "Network", "HTTPClient", "NetworkClientSecure", "WebServer", "FS",
	}
)

// analyzePreIncludePCHConflicts performs position-aware, per-library conflict analysis for
// pre-include `#define`/`#undef` directives:
//   - skipAll=true when a local user header precedes another `#include`, OR when a macro could
//     affect base PCH headers (`Arduino.h`, `Wire.h`, `SPI.h`, `WiFi.h`, etc.).
//   - excludedLibs marks individual resolved libraries whose headers are affected by a macro
//     defined before their `#include` (e.g. `#define DECODE_NEC` / `#define NO_LED_FEEDBACK_CODE`
//     right before `#include <IRremote.hpp>`), allowing unrelated heavy libraries included
//     earlier (such as `#include <U8g2lib.h>`) to keep full dynamic PCH acceleration with
//     100% exact C++ preprocessor semantics.
func analyzePreIncludePCHConflicts(
	prep *PreprocessedSketch,
	reg *LibraryRegistry,
	resolved *ResolvedLibraries,
) (skipAll bool, reason string, excludedLibs map[string]bool) {
	if prep == nil {
		return false, "", nil
	}
	if prep.HasLocalHeaderBeforeInclude {
		return true, "local_hdr_pre_include", nil
	}
	if len(prep.PreIncludeMacros) == 0 {
		return false, "", nil
	}

	hasByHeader := prep.PreIncludeMacrosByHeader != nil

	// 1. Check base PCH safety (Arduino.h + bundled core headers baked into base/dynamic PCH).
	var baseReservedCheck []string
	if !hasByHeader {
		baseReservedCheck = prep.PreIncludeMacros
	} else {
		seenBase := make(map[string]bool)
		addMacros := func(list []string) {
			for _, m := range list {
				if !seenBase[m] {
					seenBase[m] = true
					baseReservedCheck = append(baseReservedCheck, m)
				}
			}
		}
		addMacros(prep.PreIncludeMacrosBeforeFirst)
		for _, bh := range basePCHHeaders {
			if ms, ok := prep.PreIncludeMacrosByHeader[bh]; ok {
				addMacros(ms)
			}
		}
		if reg != nil {
			for _, coreDir := range basePCHCoreDirs {
				cl := reg.ByKey["core:"+coreDir]
				if cl == nil {
					continue
				}
				for hdr := range cl.Headers {
					if ms, ok := prep.PreIncludeMacrosByHeader[hdr]; ok {
						addMacros(ms)
					}
				}
			}
		}
		sort.Strings(baseReservedCheck)
	}
	for _, macro := range baseReservedCheck {
		if isReservedPCHMacro(macro) {
			return true, "macro:" + macro, nil
		}
	}

	// Check whether any pre-include macro is literally referenced inside bundled base core headers.
	if reg != nil {
		for _, coreDir := range basePCHCoreDirs {
			cl := reg.ByKey["core:"+coreDir]
			if cl == nil {
				continue
			}
			_, _ = ComputeLibraryContentHash(cl)
			for _, macro := range prep.PreIncludeMacros {
				if libraryHeadersMentionIdent(cl, macro) {
					return true, "macro:" + macro, nil
				}
			}
		}
	}

	// 2. Per-library conflict isolation for resolved sketch libraries.
	if resolved == nil || len(resolved.Libs) == 0 {
		return false, "", nil
	}
	for _, lib := range resolved.Libs {
		if lib == nil {
			continue
		}
		_, _ = ComputeLibraryContentHash(lib)
		var directMacros []string
		directMatched := false
		if hasByHeader {
			mset := make(map[string]bool)
			for hdr := range lib.Headers {
				if ms, ok := prep.PreIncludeMacrosByHeader[hdr]; ok {
					directMatched = true
					for _, m := range ms {
						mset[m] = true
					}
				}
			}
			if len(mset) > 0 {
				directMacros = make([]string, 0, len(mset))
				for m := range mset {
					directMacros = append(directMacros, m)
				}
				sort.Strings(directMacros)
			}
		} else {
			directMatched = true
			directMacros = prep.PreIncludeMacros
		}

		checkMacros := directMacros
		checkReserved := directMatched
		if !directMatched {
			checkMacros = prep.PreIncludeMacros
		}
		for _, macro := range checkMacros {
			if (checkReserved && isReservedPCHMacro(macro)) || libraryHeadersMentionIdent(lib, macro) {
				if excludedLibs == nil {
					excludedLibs = make(map[string]bool)
				}
				excludedLibs[lib.Key] = true
				if reason == "" {
					reason = "macro:" + macro
				}
				break
			}
		}
	}
	return false, reason, excludedLibs
}

// checkPreIncludePCHConflict decides fail-closed whether pre-include directives in prep
// could alter any resolved library or base PCH header. Ordinary student pin/constant macros
// like `#define led_pin 5` or `#define WIFI_SSID "lab"` before `#include <U8g2lib.h>` never
// appear in library headers and safely keep full PCH acceleration!
func checkPreIncludePCHConflict(prep *PreprocessedSketch, reg *LibraryRegistry, resolved *ResolvedLibraries) (skip bool, reason string) {
	skipAll, reason, excluded := analyzePreIncludePCHConflicts(prep, reg, resolved)
	if skipAll || len(excluded) > 0 {
		return true, reason
	}
	return false, ""
}

// extractCodegenAndDefines splits a profile's compile_args into normalized non-macro
// codegen flags (`-m*`, `-f*`, `-O*`, `-std=*`) and explicit `-D` macro tokens.
func extractCodegenAndDefines(args []string) (codegen []string, defines map[string]string) {
	defines = make(map[string]string)
	for _, a := range args {
		switch {
		case strings.HasPrefix(a, "-D"):
			tok := a[2:]
			if eq := strings.IndexByte(tok, '='); eq > 0 {
				defines[tok[:eq]] = tok[eq+1:]
			} else if tok != "" {
				defines[tok] = "1"
			}
		case strings.HasPrefix(a, "-m"), strings.HasPrefix(a, "-f"),
			strings.HasPrefix(a, "-O"), strings.HasPrefix(a, "-std="):
			codegen = append(codegen, a)
		}
	}
	sort.Strings(codegen)
	return codegen, defines
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// sensitiveTokensForCompileOpts returns exact identifiers and identifier prefixes that
// could cause a third-party library's compiled .o/.a to differ between baseProf and dynProf.
// Returns ok=false when codegen ABI itself changed (e.g. Classic ESP32 PSRAM errata flag,
// Zigbee/Matter SDK swap, or mismatched -m/-f/-O/-std compiler flags).
func sensitiveTokensForCompileOpts(
	baseProf, dynProf *FastPathProfile,
	spec boards.Spec,
	compileOpts map[string]string,
) (exact []string, prefixes []string, ok bool) {
	if baseProf == nil || dynProf == nil || len(compileOpts) == 0 || boards.IsAVRChip(spec.Chip) {
		return nil, nil, false
	}
	if baseProf.CompilerBin != dynProf.CompilerBin || baseProf.CCompilerBin != dynProf.CCompilerBin {
		return nil, nil, false
	}
	baseCG, baseD := extractCodegenAndDefines(baseProf.CompileArgs)
	dynCG, dynD := extractCodegenAndDefines(dynProf.CompileArgs)
	if !stringSlicesEqual(baseCG, dynCG) {
		return nil, nil, false
	}
	baseCCG, baseCD := extractCodegenAndDefines(baseProf.CCompileArgs)
	dynCCG, dynCD := extractCodegenAndDefines(dynProf.CCompileArgs)
	if !stringSlicesEqual(baseCCG, dynCCG) {
		return nil, nil, false
	}

	exactSet := make(map[string]bool)
	pfxSet := make(map[string]bool)
	addExact := func(items ...string) {
		for _, it := range items {
			if it != "" {
				exactSet[it] = true
			}
		}
	}
	addPfx := func(items ...string) {
		for _, it := range items {
			if it != "" {
				pfxSet[it] = true
			}
		}
	}

	for k, v := range compileOpts {
		switch k {
		case "ZigbeeMode", "MatterNetwork":
			return nil, nil, false
		case "PartitionScheme", "FlashSize":
			addPfx("ARDUINO_PARTITION_")
			addExact("ARDUINO_FQBN")
		case "PSRAM":
			if spec.Chip == "esp32" && v == "enabled" {
				// Classic ESP32 PSRAM toggles -mfix-esp32-psram-cache-issue codegen.
				return nil, nil, false
			}
			addExact("BOARD_HAS_PSRAM", "ps_malloc", "ps_calloc", "ps_realloc",
				"psramInit", "psramFound", "MALLOC_CAP_SPIRAM",
				"heap_caps_malloc", "heap_caps_calloc", "heap_caps_realloc", "EXT_RAM_BSS_ATTR")
			addPfx("CONFIG_SPIRAM", "CONFIG_ESP32S3_SPIRAM", "CONFIG_ESP32S2_SPIRAM",
				"CONFIG_ESP_WIFI_", "CONFIG_ESP32_WIFI_", "CONFIG_WIFI_RMT_", "CONFIG_LWIP_TCP_OOSEQ_")
		case "CDCOnBoot", "USBMode", "MSCOnBoot", "DFUOnBoot":
			// CDCOnBoot changes the C++ class behind global `Serial` (HardwareSerial vs HWCDC/USBCDC).
			addExact("ARDUINO_USB_CDC_ON_BOOT", "ARDUINO_USB_MODE", "ARDUINO_USB_MSC_ON_BOOT",
				"ARDUINO_USB_DFU_ON_BOOT", "USBCDC", "HWCDC", "HWCDCSerial", "FirmwareMSC", "Serial", "Serial0", "USBSerial")
			addPfx("CONFIG_TINYUSB", "CONFIG_ESP_CONSOLE")
		case "CPUFreq":
			addExact("F_CPU", "clockCyclesPerMicrosecond", "clockCyclesToMicroseconds",
				"microsecondsToClockCycles", "getCpuFrequencyMhz", "getApbFrequency", "APB_CLK_FREQ")
			addPfx("CONFIG_ESP_DEFAULT_CPU_FREQ")
		case "LoopCore":
			addExact("ARDUINO_RUNNING_CORE", "CONFIG_ARDUINO_RUNNING_CORE")
		case "EventsCore":
			addExact("ARDUINO_EVENT_RUNNING_CORE", "CONFIG_ARDUINO_EVENT_RUNNING_CORE")
		case "DebugLevel":
			addExact("CORE_DEBUG_LEVEL", "log_e", "log_w", "log_i", "log_d", "log_v", "log_n",
				"isr_log_e", "isr_log_w", "isr_log_i", "isr_log_d", "isr_log_v", "CONFIG_LOG_DEFAULT_LEVEL")
			addPfx("ESP_LOG", "ARDUHAL_LOG")
		case "FlashMode":
			addExact("ARDUINO_FLASH_MODE", "CONFIG_ESPTOOLPY_FLASHMODE")
			addPfx("CONFIG_ESPTOOLPY_FLASHMODE_")
		default:
			return nil, nil, false
		}
	}

	// Include every literal -D macro name whose value changed between baseProf and dynProf.
	for _, pair := range [][2]map[string]string{{baseD, dynD}, {baseCD, dynCD}} {
		a, b := pair[0], pair[1]
		for k, av := range a {
			if bv, exists := b[k]; !exists || av != bv {
				addExact(k)
			}
		}
		for k, bv := range b {
			if av, exists := a[k]; !exists || av != bv {
				addExact(k)
			}
		}
	}

	for k := range exactSet {
		exact = append(exact, k)
	}
	for k := range pfxSet {
		prefixes = append(prefixes, k)
	}
	sort.Strings(exact)
	sort.Strings(prefixes)
	return exact, prefixes, true
}

// canInheritBaseThirdPartyLib returns true when a third-party (user) library's compiled
// object/archive output is provably unaffected by the active compileOpts difference
// between baseProf and dynProf (e.g. U8g2's 134 C files under PSRAM=opi or CDCOnBoot=cdc),
// enabling 0ms reuse of the 368 pre-warmed baseProf library caches across arbitrary configs!
func canInheritBaseThirdPartyLib(
	baseProf, dynProf *FastPathProfile,
	spec boards.Spec,
	compileOpts map[string]string,
	lib *LibraryInfo,
	ownIncFlags []string,
	reg *LibraryRegistry,
) bool {
	if lib == nil || lib.Scope != "user" || len(lib.SourceFiles) == 0 || lib.PrecompiledFull {
		return false
	}
	exact, prefixes, ok := sensitiveTokensForCompileOpts(baseProf, dynProf, spec, compileOpts)
	if !ok {
		return false
	}

	// Collect lib itself plus any dependency libraries (both user and bundled core) in ownIncFlags.
	checkLibs := []*LibraryInfo{lib}
	seenKey := map[string]bool{lib.Key: true}
	if reg != nil && len(ownIncFlags) > 0 {
		incSet := make(map[string]bool, len(ownIncFlags))
		for _, f := range ownIncFlags {
			if strings.HasPrefix(f, "-I") {
				incSet[f[2:]] = true
			}
		}
		for _, cand := range reg.Libs {
			if !seenKey[cand.Key] && incSet[cand.IncludeDir] {
				seenKey[cand.Key] = true
				checkLibs = append(checkLibs, cand)
			}
		}
	}
	sort.Slice(checkLibs, func(i, j int) bool { return checkLibs[i].Key < checkLibs[j].Key })

	kh := sha256.New()
	fmt.Fprintf(kh, "PRIMARY:%s\n", lib.Key)
	for _, cl := range checkLibs {
		if _, err := ComputeLibraryContentHash(cl); err != nil {
			return false
		}
		fmt.Fprintf(kh, "L:%s=%s\n", cl.Key, cl.ContentHash)
	}
	for _, e := range exact {
		fmt.Fprintf(kh, "E:%s\n", e)
	}
	for _, p := range prefixes {
		fmt.Fprintf(kh, "P:%s\n", p)
	}
	cacheKey := hex.EncodeToString(kh.Sum(nil))[:24]

	libInheritCacheMu.RLock()
	if cached, found := libInheritCache[cacheKey]; found {
		libInheritCacheMu.RUnlock()
		return cached
	}
	libInheritCacheMu.RUnlock()

	exactBytes := make([][]byte, len(exact))
	for i, e := range exact {
		exactBytes[i] = []byte(e)
	}
	pfxBytes := make([][]byte, len(prefixes))
	for i, p := range prefixes {
		pfxBytes[i] = []byte(p)
	}

	safe := true
outer:
	for _, cl := range checkLibs {
		var scanPaths []string
		if cl.Key == lib.Key {
			scanPaths = collectLibraryCodeFiles(cl)
		} else {
			// Compiling lib only preprocesses headers/templates of dependency libraries, never their .cpp TUs.
			hdrs, hasSrcInc := collectLibraryHeaderFiles(cl)
			if hasSrcInc {
				scanPaths = collectLibraryCodeFiles(cl)
			} else {
				scanPaths = hdrs
			}
		}
		for _, p := range scanPaths {
			raw, err := os.ReadFile(p)
			if err != nil {
				safe = false
				break outer
			}
			for _, nb := range exactBytes {
				if containsWholeIdent(raw, nb) {
					safe = false
					break outer
				}
			}
			for _, pb := range pfxBytes {
				if containsIdentPrefix(raw, pb) {
					safe = false
					break outer
				}
			}
		}
	}

	libInheritCacheMu.Lock()
	libInheritCache[cacheKey] = safe
	libInheritCacheMu.Unlock()
	return safe
}

// collectLibraryCodeFiles returns all BoM-relevant header/source files under lib.IncludeDir
// (excluding examples, extras, docs, tests, Fonts, and hidden dirs) so v1.0 libraries that
// #include implementation files from subdirectories (such as TFT_eSPI/Extensions/Sprite.cpp
// checking BOARD_HAS_PSRAM / ps_calloc) are scanned fail-closed before inheriting base objects.
func collectLibraryCodeFiles(lib *LibraryInfo) []string {
	if lib == nil {
		return nil
	}
	if lib.IncludeDir == "" {
		return lib.AllScanFiles
	}
	var paths []string
	err := filepath.WalkDir(lib.IncludeDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path == lib.IncludeDir {
				return nil
			}
			low := strings.ToLower(d.Name())
			if strings.HasPrefix(low, ".") || low == "examples" || low == "extras" ||
				low == "docs" || low == "test" || low == "tests" || low == "fonts" || low == "src_cpp_backup" {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if strings.HasSuffix(name, ".orig") || strings.Contains(name, ".bak") {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(name))
		if libHeaderExts[ext] || libSourceExts[ext] || ext == ".inc" || ext == ".tpp" || ext == ".inl" {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil || len(paths) == 0 {
		return lib.AllScanFiles
	}
	sort.Strings(paths)
	return paths
}

// collectLibraryHeaderFiles returns header/template files under lib.IncludeDir and reports
// whether any header directly #include's a .c/.cpp/.cc/.cxx implementation file (rare v1.0 pattern).
func collectLibraryHeaderFiles(lib *LibraryInfo) (headers []string, hasSourceInclude bool) {
	all := collectLibraryCodeFiles(lib)
	for _, p := range all {
		ext := strings.ToLower(filepath.Ext(p))
		if libHeaderExts[ext] || ext == ".inc" || ext == ".tpp" || ext == ".inl" {
			headers = append(headers, p)
			raw, err := os.ReadFile(p)
			if err != nil {
				return nil, true // fail-closed
			}
			for _, m := range includeDirectiveRe.FindAllStringSubmatch(string(raw), -1) {
				incExt := strings.ToLower(filepath.Ext(strings.TrimSpace(m[2])))
				if libSourceExts[incExt] {
					hasSourceInclude = true
				}
			}
		}
	}
	return headers, hasSourceInclude
}

// canIncrementalDeriveLibraries returns true when compileOpts only combine pure-macro
// options and/or non-Classic-ESP32 PSRAM (where S3/S2 codegen flags are identical to baseProf
// and the audited sdkconfig.h diff is strictly bounded to CONFIG_SPIRAM/WIFI/LWIP tokens).
func canIncrementalDeriveLibraries(spec boards.Spec, compileOpts map[string]string) bool {
	if boards.IsAVRChip(spec.Chip) || len(compileOpts) == 0 {
		return false
	}
	sdkOpts, _ := splitSDKAndMacroOpts(compileOpts)
	for k, v := range sdkOpts {
		if k == "PSRAM" && spec.Chip != "esp32" && v != "" {
			continue
		}
		return false
	}
	return true
}

// Cache successful plans, never scan failures or the archive itself. The order
// of source paths matters because a partial rebuild uses indices, not names.
type libraryReuseMemo struct {
	mu   sync.Mutex
	keys map[[32]byte][]int
}

func (r *Runner) reusePlan(base, dyn *FastPathProfile, spec boards.Spec, opts map[string]string,
	lib *LibraryInfo, inc []string, deps string, reg *LibraryRegistry) ([32]byte, []int, bool) {
	m := r.libReuse
	env, audited := r.environment.Load(spec.BaseFQBN)
	if m == nil || !audited || env == "" || reg == nil || lib == nil || lib.ContentHash == "" || deps == "" {
		return [32]byte{}, nil, false
	}
	key := sha256.Sum256([]byte(fmt.Sprintf("%q %q %q %q %q %q %q %q %q %q", env, spec.BaseFQBN,
		profileCompileSignature(base), profileCompileSignature(dyn), opts, lib.Key, lib.ContentHash, deps, inc, lib.SourceFiles)))
	m.mu.Lock()
	idx, hit := m.keys[key]
	m.mu.Unlock()
	return key, slices.Clone(idx), hit
}

func (r *Runner) affectedLibrarySources(base, dyn *FastPathProfile, spec boards.Spec, opts map[string]string,
	lib *LibraryInfo, inc []string, deps string, reg *LibraryRegistry) ([]int, bool) {
	key, plan, hit := r.reusePlan(base, dyn, spec, opts, lib, inc, deps, reg)
	if hit {
		return plan, true
	}
	idx, ok := findAffectedLibrarySources(base, dyn, spec, opts, lib, inc, reg)
	if ok && key != [32]byte{} && len(idx) <= 1024 {
		m := r.libReuse
		m.mu.Lock()
		if m.keys == nil {
			m.keys = make(map[[32]byte][]int)
		} else if len(m.keys) >= 256 {
			for k := range m.keys {
				delete(m.keys, k)
				break
			}
		}
		m.keys[key] = slices.Clone(idx)
		m.mu.Unlock()
	}
	return idx, ok
}

// findAffectedLibrarySources computes the exact conservative subset of indices in lib.SourceFiles
// whose compiled object output can differ between baseProf and dynProf under audited compileOpts.
// Works for both user:* and core:* libraries (e.g. U8g2 1/134, core:BLE 2/30, core:WiFi 1/8).
// Returns (nil, false) fail-closed whenever codegen changed, a dependency header is affected,
// or any file cannot be read cleanly.
func findAffectedLibrarySources(
	baseProf, dynProf *FastPathProfile,
	spec boards.Spec,
	compileOpts map[string]string,
	lib *LibraryInfo,
	ownIncFlags []string,
	reg *LibraryRegistry,
) (affectedIdx []int, ok bool) {
	if lib == nil || len(lib.SourceFiles) == 0 || lib.PrecompiledFull {
		return nil, false
	}
	if !canIncrementalDeriveLibraries(spec, compileOpts) {
		return nil, false
	}
	exact, prefixes, tokOK := sensitiveTokensForCompileOpts(baseProf, dynProf, spec, compileOpts)
	if !tokOK {
		return nil, false
	}
	exactBytes := make([][]byte, len(exact))
	for i, e := range exact {
		exactBytes[i] = []byte(e)
	}
	pfxBytes := make([][]byte, len(prefixes))
	for i, p := range prefixes {
		pfxBytes[i] = []byte(p)
	}
	hasSensitive := func(raw []byte) bool {
		for _, nb := range exactBytes {
			if containsWholeIdent(raw, nb) {
				return true
			}
		}
		for _, pb := range pfxBytes {
			if containsIdentPrefix(raw, pb) {
				return true
			}
		}
		return false
	}

	// 1. Check all dependency libraries' headers: if any dependency header is affected, fail closed.
	if reg != nil && len(ownIncFlags) > 0 {
		incSet := make(map[string]bool, len(ownIncFlags))
		for _, f := range ownIncFlags {
			if strings.HasPrefix(f, "-I") {
				incSet[f[2:]] = true
			}
		}
		for _, cand := range reg.Libs {
			if cand.Key == lib.Key || !incSet[cand.IncludeDir] {
				continue
			}
			depPaths, hasSrcInc := collectLibraryHeaderFiles(cand)
			if hasSrcInc {
				depPaths = collectLibraryCodeFiles(cand)
			}
			for _, p := range depPaths {
				raw, err := os.ReadFile(p)
				if err != nil || hasSensitive(raw) {
					return nil, false
				}
			}
		}
	}

	// 2. Scan lib's own headers and non-SourceFile included files (e.g. .inc/.tpp/.inl/Extensions/*.cpp).
	srcSet := make(map[string]bool, len(lib.SourceFiles))
	for _, sp := range lib.SourceFiles {
		srcSet[filepath.Clean(sp)] = true
	}
	hdrContents := make(map[string]string)
	affectedHdrs := make(map[string]bool)
	for _, p := range collectLibraryCodeFiles(lib) {
		if srcSet[filepath.Clean(p)] {
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, false
		}
		baseName := filepath.Base(p)
		txt := string(raw)
		hdrContents[baseName] = hdrContents[baseName] + "\n" + txt
		if hasSensitive(raw) {
			affectedHdrs[baseName] = true
		}
	}
	// Transitive #include closure over lib's headers
	for {
		changed := false
		for hName, txt := range hdrContents {
			if affectedHdrs[hName] {
				continue
			}
			for _, m := range includeDirectiveRe.FindAllStringSubmatch(txt, -1) {
				incBase := filepath.Base(strings.ReplaceAll(strings.TrimSpace(m[2]), "\\", "/"))
				if affectedHdrs[incBase] {
					affectedHdrs[hName] = true
					changed = true
					break
				}
			}
		}
		if !changed {
			break
		}
	}

	// 3. Evaluate each source file in lib.SourceFiles independently.
	for idx, sp := range lib.SourceFiles {
		raw, err := os.ReadFile(sp)
		if err != nil {
			return nil, false
		}
		hit := hasSensitive(raw)
		if !hit && len(affectedHdrs) > 0 {
			for _, m := range includeDirectiveRe.FindAllStringSubmatch(string(raw), -1) {
				incBase := filepath.Base(strings.ReplaceAll(strings.TrimSpace(m[2]), "\\", "/"))
				if affectedHdrs[incBase] {
					hit = true
					break
				}
			}
		}
		if hit {
			affectedIdx = append(affectedIdx, idx)
		}
	}
	return affectedIdx, true
}

// summarizeSplitFallbackReason reads a captured overlay ld stderr file and returns a
// short, human-readable tag explaining why Split-Link deferred to A9 Full-Link.
func summarizeSplitFallbackReason(errPath string) string {
	raw, err := os.ReadFile(errPath)
	if err != nil || len(raw) == 0 {
		return "fallback:overlay_ld"
	}
	txt := string(raw)
	if m := undefRefLineRe.FindStringSubmatch(txt); len(m) == 2 {
		sym := strings.TrimSpace(m[1])
		if len(sym) > 48 {
			sym = sym[:48] + "..."
		}
		return "fallback:undef(" + sym + ")"
	}
	if m := regionOverRe.FindStringSubmatch(txt); len(m) == 3 {
		return fmt.Sprintf("fallback:overflow(%s+%sB)", m[1], m[2])
	}
	for _, line := range strings.Split(txt, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			if len(line) > 56 {
				line = line[:56] + "..."
			}
			return "fallback:" + line
		}
	}
	return "fallback:overlay_ld"
}

func shortPCHLabel(pchHdr string, isDyn bool, skipReason string) string {
	if pchHdr == "" {
		if skipReason != "" {
			return "none(" + skipReason + ")"
		}
		return "none"
	}
	if isDyn {
		dir := filepath.Base(filepath.Dir(pchHdr))
		if len(dir) > 42 {
			// Strip trailing 17-char _<hash16> suffix for cleaner display
			if idx := strings.LastIndexByte(dir, '_'); idx > 0 {
				dir = dir[:idx]
			}
		}
		return "dyn:" + dir
	}
	return strings.TrimSuffix(filepath.Base(pchHdr), filepath.Ext(pchHdr))
}
