package compiler

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

const (
	acbeUserHeaderMagic       = 0x41434245 // "ACBE"
	acbeUserHeaderPlaceholder = 0xDEADBEEF
	acbeUserHeaderSize        = 32
)

// SplitLinkSegmentDesc describes one pre-merged logical segment stored in base_segments.bin.
type SplitLinkSegmentDesc struct {
	Addr    uint32 `json:"addr"`
	Offset  int    `json:"offset"`
	Length  int    `json:"length"`
	HasDesc bool   `json:"has_desc,omitempty"`
}

// SplitLinkBaseMeta describes an offline pre-linked Base Runtime image for one ESP32 chip & tier.
type SplitLinkBaseMeta struct {
	SchemaVersion int                    `json:"schema_version"`
	Chip          string                 `json:"chip"`
	Tier          string                 `json:"tier"` // "core" | "wifi"
	Entry         uint32                 `json:"entry"`
	LDBin         string                 `json:"ld_bin"`
	CoreAPath     string                 `json:"core_a_path"`
	LibStdCPPPath string                 `json:"libstdcpp_path,omitempty"`
	LibMPath      string                 `json:"libm_path,omitempty"`
	LibCPath      string                 `json:"libc_path,omitempty"`
	LibGCCPath    string                 `json:"libgcc_path,omitempty"`
	SymELFPath    string                 `json:"sym_elf_path"`
	OverlayLDPath string                 `json:"overlay_ld_path"`
	OverlayObj    string                 `json:"overlay_entry_obj"`
	BaseSegsPath  string                 `json:"base_segments_path"`
	BaseSegsSHA   string                 `json:"base_segments_sha256"`
	BaseFlashB    int64                  `json:"base_flash_bytes"`
	BaseRAMB      int64                  `json:"base_ram_bytes"`
	DROMSegIdx    int                    `json:"drom_seg_idx"`
	IROMSegIdx    int                    `json:"irom_seg_idx"`
	UserDROMVMA   uint32                 `json:"user_drom_vma"`
	UserDROMMax   uint32                 `json:"user_drom_max"`
	UserIROMVMA   uint32                 `json:"user_irom_vma"`
	UserIROMMax   uint32                 `json:"user_irom_max"`
	UserIRAMAddr  uint32                 `json:"user_iram_addr,omitempty"`
	UserIRAMMax   uint32                 `json:"user_iram_max,omitempty"`
	UserRAMAddr   uint32                 `json:"user_ram_addr"`
	UserRAMMax    uint32                 `json:"user_ram_max"`
	HdrPtrVMA     uint32                 `json:"hdr_ptr_vma"`
	BakedLibs     []string               `json:"baked_libs"`
	Segments      []SplitLinkSegmentDesc `json:"segments"`
}

type cachedSplitBase struct {
	checksum     string
	meta         *SplitLinkBaseMeta
	blob         []byte
	providedOnce sync.Once
	providedSyms map[string]struct{}
}

type elfSymbolSummary struct {
	defined     map[string]struct{}
	undefStrong map[string]struct{}
}

type cachedELFSymEntry struct {
	size      int64
	mtimeNano int64
	summary   *elfSymbolSummary
}

var (
	splitBaseCacheMu sync.RWMutex
	splitBaseCache   = make(map[string]*cachedSplitBase)

	splitTierListCacheMu sync.RWMutex
	splitTierListCache   = make(map[string][]string)

	elfSymCacheMu sync.RWMutex
	elfSymCache   = make(map[string]*cachedELFSymEntry)
)

const splitLinkHeavyCoreLibBytes int64 = 96 * 1024

// splitLinkProvidedBuiltins lists linker-script and runtime symbols provided directly
// by overlay.ld or overlay_entry.o during Split-Link overlay linking.
var splitLinkProvidedBuiltins = map[string]struct{}{
	"__acbe_user_hdr":   {},
	"__acbe_data_load":  {},
	"__acbe_data_start": {},
	"__acbe_data_end":   {},
	"__acbe_init_start": {},
	"__acbe_init_end":   {},
	"_Z5setupv":         {},
	"_Z4loopv":          {},
}

func collectELFSymbols(ef *elf.File, defined, undefStrong map[string]struct{}) {
	syms, err := ef.Symbols()
	if err != nil {
		return
	}
	for _, sym := range syms {
		if sym.Name == "" {
			continue
		}
		bind := elf.ST_BIND(sym.Info)
		typ := elf.ST_TYPE(sym.Info)
		if bind == elf.STB_LOCAL || typ == elf.STT_SECTION || typ == elf.STT_FILE {
			continue
		}
		if sym.Section == elf.SHN_UNDEF {
			if undefStrong != nil && bind == elf.STB_GLOBAL {
				undefStrong[sym.Name] = struct{}{}
			}
		} else if defined != nil {
			defined[sym.Name] = struct{}{}
		}
	}
}

// readArchiveDefinedSymbols extracts global defined symbol names from a GNU ar (.a) archive
// in <1ms by reading its "/" or "/SYM64/" symbol index member directly, falling back to
// scanning ELF members if no symbol index is present.
func readArchiveDefinedSymbols(path string, out map[string]struct{}) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	var magic [8]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return err
	}
	if string(magic[:]) != "!<arch>\n" {
		return fmt.Errorf("not a GNU ar archive")
	}

	var hdr [60]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return err
	}
	if hdr[58] != '`' || hdr[59] != '\n' {
		return fmt.Errorf("invalid ar member header")
	}
	name := strings.TrimSpace(string(hdr[0:16]))
	sz, err := strconv.ParseInt(strings.TrimSpace(string(hdr[48:58])), 10, 64)
	if err != nil || sz < 0 || sz > 64*1024*1024 {
		return fmt.Errorf("invalid ar member size")
	}

	if name == "/" || name == "/SYM64/" {
		buf := make([]byte, sz)
		if _, err := io.ReadFull(f, buf); err != nil {
			return err
		}
		var n uint64
		var off int
		if name == "/" {
			if len(buf) < 4 {
				return nil
			}
			n = uint64(binary.BigEndian.Uint32(buf[0:4]))
			off = 4 + int(n)*4
		} else {
			if len(buf) < 8 {
				return nil
			}
			n = binary.BigEndian.Uint64(buf[0:8])
			off = 8 + int(n)*8
		}
		if off < 0 || off > len(buf) {
			return nil
		}
		strtab := buf[off:]
		for len(strtab) > 0 {
			idx := bytes.IndexByte(strtab, 0)
			if idx < 0 {
				if len(strtab) > 0 {
					out[string(strtab)] = struct{}{}
				}
				break
			}
			if idx > 0 {
				out[string(strtab[:idx])] = struct{}{}
			}
			strtab = strtab[idx+1:]
		}
		return nil
	}

	// No "/" symbol index: scan ELF members via full archive summary reader.
	if sum, err := readObjectOrArchiveSummary(path); err == nil && sum != nil {
		for s := range sum.defined {
			out[s] = struct{}{}
		}
	}
	return nil
}

// readObjectOrArchiveSummary parses global defined and strong-undefined ELF symbols from
// a single .o/.elf file or all object members of a GNU ar .a archive, cached by (path, size, mtime).
func readObjectOrArchiveSummary(path string) (*elfSymbolSummary, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	size := st.Size()
	mtime := st.ModTime().UnixNano()

	elfSymCacheMu.RLock()
	if ent, ok := elfSymCache[path]; ok && ent.size == size && ent.mtimeNano == mtime {
		elfSymCacheMu.RUnlock()
		return ent.summary, nil
	}
	elfSymCacheMu.RUnlock()

	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	sum := &elfSymbolSummary{
		defined:     make(map[string]struct{}),
		undefStrong: make(map[string]struct{}),
	}

	switch {
	case len(raw) >= 4 && string(raw[:4]) == "\x7fELF":
		ef, err := elf.NewFile(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		collectELFSymbols(ef, sum.defined, sum.undefStrong)
		_ = ef.Close()
	case len(raw) >= 8 && string(raw[:8]) == "!<arch>\n":
		pos := 8
		for pos+60 <= len(raw) {
			hdr := raw[pos : pos+60]
			pos += 60
			if hdr[58] != '`' || hdr[59] != '\n' {
				break
			}
			name := strings.TrimSpace(string(hdr[0:16]))
			sz, perr := strconv.ParseInt(strings.TrimSpace(string(hdr[48:58])), 10, 64)
			if perr != nil || sz < 0 || pos+int(sz) > len(raw) {
				break
			}
			member := raw[pos : pos+int(sz)]
			pos += int(sz)
			if sz%2 == 1 && pos < len(raw) {
				pos++
			}
			if name == "/" || name == "//" || name == "/SYM64/" || strings.HasPrefix(name, "__.SYMDEF") {
				continue
			}
			if len(member) >= 4 && string(member[:4]) == "\x7fELF" {
				if ef, eerr := elf.NewFile(bytes.NewReader(member)); eerr == nil {
					collectELFSymbols(ef, sum.defined, sum.undefStrong)
					_ = ef.Close()
				}
			}
		}
	default:
		// Non-ELF placeholder (e.g. unit test fixtures): cache empty summary.
	}

	for s := range sum.defined {
		delete(sum.undefStrong, s)
	}

	elfSymCacheMu.Lock()
	elfSymCache[path] = &cachedELFSymEntry{
		size:      size,
		mtimeNano: mtime,
		summary:   sum,
	}
	elfSymCacheMu.Unlock()
	return sum, nil
}

func (c *cachedSplitBase) getProvidedSyms() map[string]struct{} {
	if c == nil || c.meta == nil {
		return nil
	}
	c.providedOnce.Do(func() {
		ef, err := elf.Open(c.meta.SymELFPath)
		if err != nil {
			return
		}
		syms := make(map[string]struct{}, 4096)
		collectELFSymbols(ef, syms, nil)
		_ = ef.Close()
		if len(syms) == 0 {
			return
		}
		for b := range splitLinkProvidedBuiltins {
			syms[b] = struct{}{}
		}
		for _, arc := range []string{
			c.meta.CoreAPath,
			c.meta.LibStdCPPPath,
			c.meta.LibMPath,
			c.meta.LibCPath,
			c.meta.LibGCCPath,
		} {
			if arc != "" {
				_ = readArchiveDefinedSymbols(arc, syms)
			}
		}
		c.providedSyms = syms
	})
	return c.providedSyms
}

// discoverSplitLinkTiers returns all pre-linked Split-Link bases present under
// <baseDir>/precompiled-cores/fastpath/<chip>/split/*/meta.json (e.g. core, wifi, ble).
func discoverSplitLinkTiers(baseDir, chip string) []*cachedSplitBase {
	splitRoot := filepath.Join(baseDir, "precompiled-cores", "fastpath", chip, "split")
	return discoverSplitLinkTiersInDir(splitRoot, chip)
}

func invalidateSplitTierListCache(splitRoot string) {
	splitTierListCacheMu.Lock()
	delete(splitTierListCache, splitRoot)
	splitTierListCacheMu.Unlock()
}

func discoverSplitLinkTiersInDir(splitRoot, chip string) []*cachedSplitBase {
	splitTierListCacheMu.RLock()
	tiers, ok := splitTierListCache[splitRoot]
	splitTierListCacheMu.RUnlock()
	if !ok {
		entries, err := os.ReadDir(splitRoot)
		if err != nil {
			return nil
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			if _, statErr := os.Stat(filepath.Join(splitRoot, e.Name(), "meta.json")); statErr == nil {
				tiers = append(tiers, e.Name())
			}
		}
		sort.Strings(tiers)
		if len(tiers) > 0 {
			splitTierListCacheMu.Lock()
			splitTierListCache[splitRoot] = tiers
			splitTierListCacheMu.Unlock()
		}
	}
	out := make([]*cachedSplitBase, 0, len(tiers))
	for _, tier := range tiers {
		if cb, err := loadSplitLinkBaseEntryFromDir(splitRoot, chip, tier); err == nil && cb != nil {
			out = append(out, cb)
		}
	}
	return out
}

func compiledLibTotalBytes(art *CompiledLibraryArtifact) int64 {
	if art == nil {
		return 0
	}
	var total int64
	if art.ArchivePath != "" {
		if st, err := os.Stat(art.ArchivePath); err == nil {
			total += st.Size()
		}
	}
	for _, p := range art.ObjFiles {
		if st, err := os.Stat(p); err == nil {
			total += st.Size()
		}
	}
	return total
}

func collectArtifactSymbolSummary(art *CompiledLibraryArtifact) *elfSymbolSummary {
	if art == nil {
		return nil
	}
	// Fast path: 99% of cached libraries are a single .a archive; return the immutable
	// cached elfSymbolSummary directly instead of copying 10,000+ symbols on every build.
	if art.ArchivePath != "" && len(art.ObjFiles) == 0 {
		sum, err := readObjectOrArchiveSummary(art.ArchivePath)
		if err != nil || sum == nil || (len(sum.defined) == 0 && len(sum.undefStrong) == 0) {
			return nil
		}
		return sum
	}
	if art.ArchivePath == "" && len(art.ObjFiles) == 1 {
		sum, err := readObjectOrArchiveSummary(art.ObjFiles[0])
		if err != nil || sum == nil || (len(sum.defined) == 0 && len(sum.undefStrong) == 0) {
			return nil
		}
		return sum
	}
	combined := &elfSymbolSummary{
		defined:     make(map[string]struct{}),
		undefStrong: make(map[string]struct{}),
	}
	addFile := func(p string) {
		if p == "" {
			return
		}
		sum, err := readObjectOrArchiveSummary(p)
		if err != nil || sum == nil {
			return
		}
		for s := range sum.defined {
			combined.defined[s] = struct{}{}
		}
		for s := range sum.undefStrong {
			combined.undefStrong[s] = struct{}{}
		}
	}
	addFile(art.ArchivePath)
	for _, p := range art.ObjFiles {
		addFile(p)
	}
	for s := range combined.defined {
		delete(combined.undefStrong, s)
	}
	if len(combined.defined) == 0 && len(combined.undefStrong) == 0 {
		return nil
	}
	return combined
}

// selectBestSplitLinkBase uses exact ELF symbol-closure analysis across all discovered
// split/<tier>/meta.json bases (with zero hardcoded library names or size heuristics when real
// ELFs are present):
//  1. Automatically promotes third-party networking libraries (e.g. AsyncTCP, WebSockets,
//     Painless_Mesh) from split/core to split/wifi when split/wifi closes their undefined symbols.
//  2. Skips Split-Link at <1ms (`skip:undef(<sym>)` / `skip:uncovered(...)`) whenever any
//     non-baked core library has unresolved SDK symbols across EVERY available tier (e.g.
//     Ethernet, LittleFS, Matter, Zigbee, WiFi+BLE combined).
//  3. Among all core-satisfied tiers, picks the tier with minimum user-library missing symbols,
//     then smallest BaseFlashB, then most baked core libraries.
func selectBestSplitLinkBase(
	baseDir, chip string,
	resolved *ResolvedLibraries,
	libArts map[string]*CompiledLibraryArtifact,
) (*SplitLinkBaseMeta, []byte, string) {
	splitRoot := filepath.Join(baseDir, "precompiled-cores", "fastpath", chip, "split")
	return selectBestSplitLinkBaseInDir(splitRoot, chip, resolved, libArts)
}

func selectBestSplitLinkBaseInDir(
	splitRoot, chip string,
	resolved *ResolvedLibraries,
	libArts map[string]*CompiledLibraryArtifact,
) (*SplitLinkBaseMeta, []byte, string) {
	candidates := discoverSplitLinkTiersInDir(splitRoot, chip)
	if len(candidates) == 0 {
		return nil, nil, "skip:no_base"
	}

	var heavyCoreLibs []string
	var precompiledFullCoreLibs []string
	allCoreLibs := make(map[string]bool)
	libSummaries := make(map[string]*elfSymbolSummary)
	if resolved != nil {
		for _, lib := range resolved.Libs {
			if lib == nil {
				continue
			}
			art := libArts[lib.Key]
			if sum := collectArtifactSymbolSummary(art); sum != nil {
				libSummaries[lib.Key] = sum
			}
			if lib.Scope != "core" {
				continue
			}
			allCoreLibs[lib.DirName] = true
			if lib.PrecompiledFull {
				precompiledFullCoreLibs = append(precompiledFullCoreLibs, lib.DirName)
				heavyCoreLibs = append(heavyCoreLibs, lib.DirName)
			} else if compiledLibTotalBytes(art) >= splitLinkHeavyCoreLibBytes {
				heavyCoreLibs = append(heavyCoreLibs, lib.DirName)
			}
		}
	}
	sort.Strings(heavyCoreLibs)
	sort.Strings(precompiledFullCoreLibs)

	type tierScore struct {
		cand        *cachedSplitBase
		userMissing int
		coveredCore int
	}

	var best *tierScore
	bestRejectedCoreMiss := int(^uint(0) >> 1)
	bestRejectedCoreSym := ""

	for _, cand := range candidates {
		baked := make(map[string]bool, len(cand.meta.BakedLibs))
		for _, b := range cand.meta.BakedLibs {
			baked[b] = true
		}
		// PrecompiledFull vendor SDK core archives cannot be linked into an overlay; they MUST be baked.
		missingPreFull := false
		for _, pf := range precompiledFullCoreLibs {
			if !baked[pf] {
				missingPreFull = true
				break
			}
		}
		if missingPreFull {
			continue
		}

		provided := cand.getProvidedSyms()
		useELFClosure := len(provided) > 0

		// Gather all symbols defined by non-baked libraries entering this overlay so cross-library
		// calls (e.g. SSD1306 -> GFX, ESPAsyncWebServer -> AsyncTCP) count as resolved.
		var overlayDefined map[string]struct{}
		if useELFClosure && resolved != nil {
			overlayDefined = make(map[string]struct{}, 256)
			for _, lib := range resolved.Libs {
				if lib == nil || (lib.Scope == "core" && baked[lib.DirName]) {
					continue
				}
				if sum := libSummaries[lib.Key]; sum != nil {
					for s := range sum.defined {
						overlayDefined[s] = struct{}{}
					}
				}
			}
		}

		coreMissing := 0
		firstCoreMissingSym := ""
		userMissing := 0
		ineligibleFallback := false

		if resolved != nil {
			for _, lib := range resolved.Libs {
				if lib == nil {
					continue
				}
				if lib.Scope == "core" && baked[lib.DirName] {
					continue
				}
				sum := libSummaries[lib.Key]
				if !useELFClosure || sum == nil {
					// Fallback for non-ELF test fixtures or libraries without ELF symbol tables:
					// apply heavy-core set-cover rule.
					if lib.Scope == "core" && compiledLibTotalBytes(libArts[lib.Key]) >= splitLinkHeavyCoreLibBytes {
						ineligibleFallback = true
						break
					}
					continue
				}
				for sym := range sum.undefStrong {
					if _, ok := provided[sym]; ok {
						continue
					}
					if _, ok := overlayDefined[sym]; ok {
						continue
					}
					if lib.Scope == "core" {
						coreMissing++
						if firstCoreMissingSym == "" || sym < firstCoreMissingSym {
							firstCoreMissingSym = sym
						}
					} else {
						userMissing++
					}
				}
			}
		}

		if ineligibleFallback {
			continue
		}
		if coreMissing > 0 {
			if coreMissing < bestRejectedCoreMiss || (coreMissing == bestRejectedCoreMiss && firstCoreMissingSym < bestRejectedCoreSym) {
				bestRejectedCoreMiss = coreMissing
				bestRejectedCoreSym = firstCoreMissingSym
			}
			continue
		}

		coveredCore := 0
		for cn := range allCoreLibs {
			if baked[cn] {
				coveredCore++
			}
		}
		sc := &tierScore{
			cand:        cand,
			userMissing: userMissing,
			coveredCore: coveredCore,
		}
		if best == nil ||
			sc.userMissing < best.userMissing ||
			(sc.userMissing == best.userMissing && sc.cand.meta.BaseFlashB < best.cand.meta.BaseFlashB) ||
			(sc.userMissing == best.userMissing && sc.cand.meta.BaseFlashB == best.cand.meta.BaseFlashB && sc.coveredCore > best.coveredCore) ||
			(sc.userMissing == best.userMissing && sc.cand.meta.BaseFlashB == best.cand.meta.BaseFlashB && sc.coveredCore == best.coveredCore && sc.cand.meta.Tier < best.cand.meta.Tier) {
			best = sc
		}
	}

	if best != nil {
		return best.cand.meta, best.cand.blob, ""
	}

	if bestRejectedCoreSym != "" {
		if len(bestRejectedCoreSym) > 52 {
			bestRejectedCoreSym = bestRejectedCoreSym[:49] + "..."
		}
		return nil, nil, "skip:undef(" + bestRejectedCoreSym + ")"
	}

	// Report uncovered heavy core libraries deterministically.
	var missing []string
	for _, h := range heavyCoreLibs {
		coveredByAny := false
		for _, cand := range candidates {
			for _, b := range cand.meta.BakedLibs {
				if b == h {
					coveredByAny = true
					break
				}
			}
			if coveredByAny {
				break
			}
		}
		if !coveredByAny {
			missing = append(missing, h)
		}
	}
	if len(missing) == 0 {
		missing = heavyCoreLibs
	}
	return nil, nil, "skip:uncovered(" + strings.Join(missing, "+") + ")"
}

func loadSplitLinkBase(baseDir, chip, tier string) (*SplitLinkBaseMeta, []byte, error) {
	c, err := loadSplitLinkBaseEntry(baseDir, chip, tier)
	if err != nil {
		return nil, nil, err
	}
	return c.meta, c.blob, nil
}

func loadSplitLinkBaseEntry(baseDir, chip, tier string) (*cachedSplitBase, error) {
	splitRoot := filepath.Join(baseDir, "precompiled-cores", "fastpath", chip, "split")
	return loadSplitLinkBaseEntryFromDir(splitRoot, chip, tier)
}

func loadSplitLinkBaseEntryFromDir(splitRoot, chip, tier string) (*cachedSplitBase, error) {
	metaPath := filepath.Join(splitRoot, tier, "meta.json")
	raw, blob, digest, err := readSplitBase(splitRoot, tier)
	if err != nil {
		return nil, err
	}
	splitBaseCacheMu.RLock()
	cached := splitBaseCache[metaPath]
	splitBaseCacheMu.RUnlock()
	if cached != nil && cached.checksum == digest && cached.meta.Chip == chip && cached.meta.Tier == tier {
		return cached, nil
	}
	var m SplitLinkBaseMeta
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("splitlink: parse %s: %w", metaPath, err)
	}
	if m.SchemaVersion != 1 || m.Chip != chip || m.Tier != tier || len(m.Segments) < 2 {
		return nil, fmt.Errorf("splitlink: invalid meta %s", metaPath)
	}
	if m.DROMSegIdx < 0 || m.DROMSegIdx >= len(m.Segments) || m.IROMSegIdx < 0 || m.IROMSegIdx >= len(m.Segments) || m.DROMSegIdx == m.IROMSegIdx {
		return nil, fmt.Errorf("splitlink: invalid drom/irom indices in %s", metaPath)
	}
	dir := filepath.Dir(metaPath)
	for i, path := range []string{m.SymELFPath, m.BaseSegsPath, m.OverlayLDPath, m.OverlayObj} {
		if filepath.Clean(path) != filepath.Join(dir, splitAssets[i+1]) {
			return nil, fmt.Errorf("split asset outside tier: %s", path)
		}
	}
	if m.BaseSegsSHA != fmt.Sprintf("%x", sha256.Sum256(blob)) {
		return nil, fmt.Errorf("split image digest mismatch")
	}
	for _, seg := range m.Segments {
		if seg.Offset < 0 || seg.Length <= 0 || seg.Offset > len(blob)-seg.Length {
			return nil, fmt.Errorf("invalid split segment bounds")
		}
	}
	// Auto-discover sibling libstdc++.a and libc.a next to libm.a when loading existing meta.json
	// so every C/C++ stdlib symbol not already in base.sym.elf links directly into the overlay!
	if m.LibMPath != "" {
		libDir := filepath.Dir(m.LibMPath)
		if m.LibStdCPPPath == "" {
			cand := filepath.Join(libDir, "libstdc++.a")
			if st, serr := os.Stat(cand); serr == nil && !st.IsDir() {
				m.LibStdCPPPath = cand
			}
		}
		if m.LibCPath == "" {
			cand := filepath.Join(libDir, "libc.a")
			if st, serr := os.Stat(cand); serr == nil && !st.IsDir() {
				m.LibCPath = cand
			}
		}
	}

	entry := &cachedSplitBase{meta: &m, blob: blob, checksum: digest}
	splitBaseCacheMu.Lock()
	if existing, ok := splitBaseCache[metaPath]; ok && existing.checksum == digest {
		splitBaseCacheMu.Unlock()
		return existing, nil
	}
	if len(splitBaseCache) >= 64 {
		clear(splitBaseCache)
	}
	splitBaseCache[metaPath] = entry
	splitBaseCacheMu.Unlock()
	return entry, nil
}

// selectSplitLinkTier selects "wifi" if any resolved library belongs to the networking/WiFi stack,
// or "core" for leaner non-WiFi sketches (~400 KB base including Wire/SPI/FS/SPIFFS/spi_master).
func selectSplitLinkTier(resolved *ResolvedLibraries) string {
	if resolved == nil {
		return "core"
	}
	for _, lib := range resolved.Libs {
		switch lib.DirName {
		case "WiFi", "Network", "HTTPClient", "NetworkClientSecure", "WebServer",
			"AsyncUDP", "DNSServer", "ESPmDNS", "Update", "Ethernet", "PPP":
			return "wifi"
		}
	}
	return "core"
}

// filterOverlayExtraLibs returns only library objects/archives that are NOT already baked into the
// selected split-link base image, so overlay linking only pulls in extra libraries (e.g. LittleFS,
// third-party user libraries) while skipping the ~1,100 pre-linked SDK/core/WiFi objects.
func filterOverlayExtraLibs(meta *SplitLinkBaseMeta, libs []*LibraryInfo, libArts map[string]*CompiledLibraryArtifact) []string {
	baked := make(map[string]bool, len(meta.BakedLibs))
	for _, b := range meta.BakedLibs {
		baked[b] = true
	}
	var out []string
	for _, lib := range libs {
		if lib.Scope == "core" && baked[lib.DirName] {
			continue
		}
		art := libArts[lib.Key]
		if art == nil {
			continue
		}
		if art.ArchivePath != "" {
			out = append(out, art.ArchivePath)
		}
		out = append(out, art.ObjFiles...)
	}
	return out
}

// SpliceSplitLinkAppBin validates a split-linked overlay ELF, splices its DROM (.acbe_hdr, .rodata,
// .init_array, .data LMA) onto the end of base DROM and its IROM (.text) onto the end of base IROM
// (maintaining EXACTLY ONE DROM + ONE IROM segment for stock ESP-IDF bootloader compatibility),
// patches __acbe_user_hdr_addr inside base DRAM, and packs the complete valid app.bin in pure Go.
func SpliceSplitLinkAppBin(chip string, meta *SplitLinkBaseMeta, baseSegBlob []byte, overlayELFPath string, opts ESPImageOptions, flashMax, ramMax int64) ([]byte, MemoryUsage, error) {
	if meta == nil {
		return nil, MemoryUsage{}, fmt.Errorf("splitlink: nil base meta")
	}
	rawOverlay, err := os.ReadFile(overlayELFPath)
	if err != nil {
		return nil, MemoryUsage{}, fmt.Errorf("splitlink: read overlay elf: %w", err)
	}
	ef, err := elf.Open(overlayELFPath)
	if err != nil {
		return nil, MemoryUsage{}, fmt.Errorf("splitlink: open overlay elf: %w", err)
	}
	defer ef.Close()

	// 1. Fail-closed section audit: allow reserved DROM, IROM, DRAM, and (when base has UserIRAM) IRAM;
	//    reject RTC sleep memory or any section outside reserved overlay windows -> A9 Full-Link fallback!
	for _, sec := range ef.Sections {
		if (sec.Flags&elf.SHF_ALLOC) == 0 || sec.Size == 0 {
			continue
		}
		if strings.HasPrefix(sec.Name, ".rtc") {
			return nil, MemoryUsage{}, fmt.Errorf("splitlink: section %s requires full-link fallback", sec.Name)
		}
		if strings.HasPrefix(sec.Name, ".iram") && meta.UserIRAMMax == 0 {
			return nil, MemoryUsage{}, fmt.Errorf("splitlink: section %s requires full-link fallback (base has no user_iram)", sec.Name)
		}
		start := uint32(sec.Addr)
		end := start + uint32(sec.Size)
		inDROM := start >= meta.UserDROMVMA && end <= meta.UserDROMVMA+meta.UserDROMMax
		inIROM := start >= meta.UserIROMVMA && end <= meta.UserIROMVMA+meta.UserIROMMax
		inIRAM := meta.UserIRAMMax > 0 && start >= meta.UserIRAMAddr && end <= meta.UserIRAMAddr+meta.UserIRAMMax
		inRAM := start >= meta.UserRAMAddr && end <= meta.UserRAMAddr+meta.UserRAMMax
		if !inDROM && !inIROM && !inIRAM && !inRAM {
			return nil, MemoryUsage{}, fmt.Errorf("splitlink: section %s [0x%x..0x%x) outside reserved overlay regions", sec.Name, start, end)
		}
	}

	// 2. Extract initialized overlay bytes per SHF_ALLOC non-NOBITS section using exact physical LMA
	//    computed from its containing PT_LOAD program header: LMA = prog.Paddr + (sec.Offset - prog.Off).
	//    This cleanly excludes GNU ld's page-aligned ELF header prefix while placing .data (VMA in user_ram,
	//    LMA at __acbe_data_load in user_drom) at the exact Flash address where base_stub.cpp's memcpy reads it!
	sectionLMA := func(sec *elf.Section) (uint32, bool) {
		for _, prog := range ef.Progs {
			if prog.Type != elf.PT_LOAD || prog.Filesz == 0 {
				continue
			}
			if sec.Offset >= prog.Off && sec.Offset+sec.Size <= prog.Off+prog.Filesz {
				return uint32(prog.Paddr + (sec.Offset - prog.Off)), true
			}
		}
		return 0, false
	}

	var dromEndOff, iromEndOff, iramEndOff uint32
	type chunkRegion int
	const (
		regionDROM chunkRegion = iota
		regionIROM
		regionIRAM
	)
	type loadChunk struct {
		region chunkRegion
		off    uint32
		data   []byte
	}
	var chunks []loadChunk

	for _, sec := range ef.Sections {
		if (sec.Flags&elf.SHF_ALLOC) == 0 || sec.Type == elf.SHT_NOBITS || sec.Size == 0 {
			continue
		}
		pStart, ok := sectionLMA(sec)
		if !ok {
			return nil, MemoryUsage{}, fmt.Errorf("splitlink: section %s has no containing PT_LOAD", sec.Name)
		}
		pEnd := pStart + uint32(sec.Size)
		chunkData, err := sec.Data()
		if err != nil {
			return nil, MemoryUsage{}, fmt.Errorf("splitlink: read section %s: %w", sec.Name, err)
		}

		switch {
		case pStart >= meta.UserDROMVMA && pEnd <= meta.UserDROMVMA+meta.UserDROMMax:
			off := pStart - meta.UserDROMVMA
			if off+uint32(len(chunkData)) > dromEndOff {
				dromEndOff = off + uint32(len(chunkData))
			}
			chunks = append(chunks, loadChunk{region: regionDROM, off: off, data: chunkData})
		case pStart >= meta.UserIROMVMA && pEnd <= meta.UserIROMVMA+meta.UserIROMMax:
			off := pStart - meta.UserIROMVMA
			if off+uint32(len(chunkData)) > iromEndOff {
				iromEndOff = off + uint32(len(chunkData))
			}
			chunks = append(chunks, loadChunk{region: regionIROM, off: off, data: chunkData})
		case meta.UserIRAMMax > 0 && pStart >= meta.UserIRAMAddr && pEnd <= meta.UserIRAMAddr+meta.UserIRAMMax:
			off := pStart - meta.UserIRAMAddr
			if off+uint32(len(chunkData)) > iramEndOff {
				iramEndOff = off + uint32(len(chunkData))
			}
			chunks = append(chunks, loadChunk{region: regionIRAM, off: off, data: chunkData})
		default:
			return nil, MemoryUsage{}, fmt.Errorf("splitlink: section %s LMA [0x%x..0x%x) outside user flash/iram windows", sec.Name, pStart, pEnd)
		}
	}

	if dromEndOff < acbeUserHeaderSize || (iromEndOff == 0 && iramEndOff == 0) {
		return nil, MemoryUsage{}, fmt.Errorf("splitlink: empty overlay DROM(%d) or code(irom=%d iram=%d)", dromEndOff, iromEndOff, iramEndOff)
	}

	// Pad user DROM, IROM, and optional IRAM buffers to 4-byte alignment
	dromLenAligned := (dromEndOff + 3) &^ 3
	iromLenAligned := (iromEndOff + 3) &^ 3
	iramLenAligned := (iramEndOff + 3) &^ 3
	if dromLenAligned > meta.UserDROMMax || iromLenAligned > meta.UserIROMMax || (meta.UserIRAMMax > 0 && iramLenAligned > meta.UserIRAMMax) {
		return nil, MemoryUsage{}, fmt.Errorf("splitlink: overlay exceeds reserved budget (drom=%d/%d irom=%d/%d iram=%d/%d)",
			dromLenAligned, meta.UserDROMMax, iromLenAligned, meta.UserIROMMax, iramLenAligned, meta.UserIRAMMax)
	}

	userDROM := make([]byte, dromLenAligned)
	userIROM := make([]byte, iromLenAligned)
	var userIRAM []byte
	if iramLenAligned > 0 {
		userIRAM = make([]byte, iramLenAligned)
	}
	for _, ch := range chunks {
		switch ch.region {
		case regionDROM:
			copy(userDROM[ch.off:], ch.data)
		case regionIROM:
			copy(userIROM[ch.off:], ch.data)
		case regionIRAM:
			copy(userIRAM[ch.off:], ch.data)
		}
	}

	// 3. Fail-closed verification of AcbeUserHeader at userDROM[0:32]!
	magic := binary.LittleEndian.Uint32(userDROM[0:4])
	setupFn := binary.LittleEndian.Uint32(userDROM[4:8])
	loopFn := binary.LittleEndian.Uint32(userDROM[8:12])
	dataLoad := binary.LittleEndian.Uint32(userDROM[12:16])
	dataStart := binary.LittleEndian.Uint32(userDROM[16:20])
	dataEnd := binary.LittleEndian.Uint32(userDROM[20:24])
	initStart := binary.LittleEndian.Uint32(userDROM[24:28])
	initEnd := binary.LittleEndian.Uint32(userDROM[28:32])

	if magic != acbeUserHeaderMagic {
		return nil, MemoryUsage{}, fmt.Errorf("splitlink: invalid AcbeUserHeader magic 0x%08x (want 0x%08x)", magic, acbeUserHeaderMagic)
	}
	inUserCode := func(a uint32) bool {
		if len(userIROM) > 0 && a >= meta.UserIROMVMA && a < meta.UserIROMVMA+uint32(len(userIROM)) {
			return true
		}
		if len(userIRAM) > 0 && a >= meta.UserIRAMAddr && a < meta.UserIRAMAddr+uint32(len(userIRAM)) {
			return true
		}
		return false
	}
	inUserDROMRange := func(s, e uint32) bool {
		return s <= e && s >= meta.UserDROMVMA && e <= meta.UserDROMVMA+uint32(len(userDROM))
	}
	if !inUserCode(setupFn) || !inUserCode(loopFn) {
		return nil, MemoryUsage{}, fmt.Errorf("splitlink: setup(0x%x)/loop(0x%x) outside user code regions", setupFn, loopFn)
	}
	if dataStart > dataEnd || dataStart < meta.UserRAMAddr || dataEnd > meta.UserRAMAddr+meta.UserRAMMax {
		return nil, MemoryUsage{}, fmt.Errorf("splitlink: .data RAM bounds [0x%x..0x%x) invalid", dataStart, dataEnd)
	}
	if dataEnd > dataStart {
		dlen := dataEnd - dataStart
		if !inUserDROMRange(dataLoad, dataLoad+dlen) {
			return nil, MemoryUsage{}, fmt.Errorf("splitlink: .data LMA [0x%x..0x%x) outside user DROM", dataLoad, dataLoad+dlen)
		}
	}
	if initEnd > initStart && !inUserDROMRange(initStart, initEnd) {
		return nil, MemoryUsage{}, fmt.Errorf("splitlink: .init_array [0x%x..0x%x) outside user DROM", initStart, initEnd)
	}

	// 4. Clone base logical segments, patch __acbe_user_hdr_addr -> meta.UserDROMVMA,
	//    and splice userDROM onto base DROM & userIROM onto base IROM (preserving 1 DROM + 1 IROM!).
	segs := make([]imageSegment, len(meta.Segments))
	patchedHdrPtr := false
	for i, sd := range meta.Segments {
		if sd.Offset < 0 || sd.Length < 0 || sd.Offset+sd.Length > len(baseSegBlob) {
			return nil, MemoryUsage{}, fmt.Errorf("splitlink: base segment %d out of bounds", i)
		}
		buf := make([]byte, sd.Length)
		copy(buf, baseSegBlob[sd.Offset:sd.Offset+sd.Length])

		// Patch __acbe_user_hdr_addr if it resides inside this base segment
		if meta.HdrPtrVMA >= sd.Addr && meta.HdrPtrVMA+4 <= sd.Addr+uint32(sd.Length) {
			off := meta.HdrPtrVMA - sd.Addr
			cur := binary.LittleEndian.Uint32(buf[off : off+4])
			if cur != acbeUserHeaderPlaceholder && cur != meta.UserDROMVMA {
				return nil, MemoryUsage{}, fmt.Errorf("splitlink: unexpected value 0x%08x at __acbe_user_hdr_addr (0x%x)", cur, meta.HdrPtrVMA)
			}
			binary.LittleEndian.PutUint32(buf[off:off+4], meta.UserDROMVMA)
			patchedHdrPtr = true
		}

		if i == meta.DROMSegIdx {
			baseEnd := sd.Addr + uint32(len(buf))
			if meta.UserDROMVMA < baseEnd {
				return nil, MemoryUsage{}, fmt.Errorf("splitlink: user_drom_vma 0x%x < base DROM end 0x%x", meta.UserDROMVMA, baseEnd)
			}
			gap := int(meta.UserDROMVMA - baseEnd)
			combined := make([]byte, len(buf)+gap+len(userDROM))
			copy(combined, buf)
			copy(combined[len(buf)+gap:], userDROM)
			buf = combined
		} else if i == meta.IROMSegIdx && len(userIROM) > 0 {
			baseEnd := sd.Addr + uint32(len(buf))
			if meta.UserIROMVMA < baseEnd {
				return nil, MemoryUsage{}, fmt.Errorf("splitlink: user_irom_vma 0x%x < base IROM end 0x%x", meta.UserIROMVMA, baseEnd)
			}
			gap := int(meta.UserIROMVMA - baseEnd)
			combined := make([]byte, len(buf)+gap+len(userIROM))
			copy(combined, buf)
			copy(combined[len(buf)+gap:], userIROM)
			buf = combined
		}

		segs[i] = imageSegment{
			addr:    sd.Addr,
			data:    buf,
			hasDesc: sd.HasDesc,
		}
	}
	if !patchedHdrPtr {
		return nil, MemoryUsage{}, fmt.Errorf("splitlink: failed to locate __acbe_user_hdr_addr 0x%x in base segments", meta.HdrPtrVMA)
	}
	if len(userIRAM) > 0 {
		// Append standard loadable internal IRAM segment (loaded into executable IRAM by stock ESP-IDF bootloader).
		segs = append(segs, imageSegment{
			addr: meta.UserIRAMAddr,
			data: userIRAM,
		})
	}

	// 5. Compute unique per-build app ELF SHA-256 (for --elf-sha256-offset 0xb0) and pack standard ESP-IDF app.bin!
	h := sha256.New()
	h.Write([]byte(meta.BaseSegsSHA))
	h.Write(rawOverlay)
	var elfSHA [32]byte
	copy(elfSHA[:], h.Sum(nil))

	appBin, err := packESPSegmentsToAppBin(chip, meta.Entry, segs, opts, &elfSHA)
	if err != nil {
		return nil, MemoryUsage{}, err
	}

	usage := MemoryUsage{
		FlashBytes:    int64(len(appBin)),
		FlashMaxBytes: flashMax,
		// BaseRAMB removes the entire .bss arena. Even unused overlay
		// space is unavailable to the heap; the IRAM window is not DRAM.
		RAMBytes:    meta.BaseRAMB + int64(meta.UserRAMMax),
		RAMMaxBytes: ramMax,
	}
	return appBin, usage, nil
}
