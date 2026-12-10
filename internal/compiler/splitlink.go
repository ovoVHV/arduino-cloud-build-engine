package compiler

import (
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

const (
	acbeUserHeaderMagic      = 0x41434245 // "ACBE"
	acbeUserHeaderPlaceholder = 0xDEADBEEF
	acbeUserHeaderSize       = 32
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
	meta *SplitLinkBaseMeta
	blob []byte
}

var (
	splitBaseCacheMu sync.RWMutex
	splitBaseCache   = make(map[string]*cachedSplitBase)

	splitTierListCacheMu sync.RWMutex
	splitTierListCache   = make(map[string][]string)
)

const splitLinkHeavyCoreLibBytes int64 = 96 * 1024

// discoverSplitLinkTiers returns all pre-linked Split-Link bases present under
// <baseDir>/precompiled-cores/fastpath/<chip>/split/*/meta.json (e.g. core, wifi, ble).
func discoverSplitLinkTiers(baseDir, chip string) []*cachedSplitBase {
	splitRoot := filepath.Join(baseDir, "precompiled-cores", "fastpath", chip, "split")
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
		if m, b, err := loadSplitLinkBase(baseDir, chip, tier); err == nil && m != nil {
			out = append(out, &cachedSplitBase{meta: m, blob: b})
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

// selectBestSplitLinkBase picks the smallest pre-linked Split-Link base whose BakedLibs
// covers every heavy SDK-backed core library required by the sketch (general set-cover over
// discovered split/<tier>/meta.json files, with zero hardcoded library names).
// When no tier covers all heavy core libraries (e.g. WiFi+BLE combined, Matter, Zigbee),
// returns nil with a diagnostic skip reason so Fast-Path goes straight to standard link at 0ms cost.
func selectBestSplitLinkBase(
	baseDir, chip string,
	resolved *ResolvedLibraries,
	libArts map[string]*CompiledLibraryArtifact,
) (*SplitLinkBaseMeta, []byte, string) {
	candidates := discoverSplitLinkTiers(baseDir, chip)
	if len(candidates) == 0 {
		return nil, nil, "skip:no_base"
	}

	var heavyCoreLibs []string
	allCoreLibs := make(map[string]bool)
	if resolved != nil {
		for _, lib := range resolved.Libs {
			if lib == nil || lib.Scope != "core" {
				continue
			}
			allCoreLibs[lib.DirName] = true
			art := libArts[lib.Key]
			if lib.PrecompiledFull || compiledLibTotalBytes(art) >= splitLinkHeavyCoreLibBytes {
				heavyCoreLibs = append(heavyCoreLibs, lib.DirName)
			}
		}
	}
	sort.Strings(heavyCoreLibs)

	var best *cachedSplitBase
	bestCoveredCore := -1
	for _, cand := range candidates {
		baked := make(map[string]bool, len(cand.meta.BakedLibs))
		for _, b := range cand.meta.BakedLibs {
			baked[b] = true
		}
		coversAllHeavy := true
		for _, h := range heavyCoreLibs {
			if !baked[h] {
				coversAllHeavy = false
				break
			}
		}
		if !coversAllHeavy {
			continue
		}
		coveredCore := 0
		for cn := range allCoreLibs {
			if baked[cn] {
				coveredCore++
			}
		}
		if best == nil ||
			cand.meta.BaseFlashB < best.meta.BaseFlashB ||
			(cand.meta.BaseFlashB == best.meta.BaseFlashB && coveredCore > bestCoveredCore) ||
			(cand.meta.BaseFlashB == best.meta.BaseFlashB && coveredCore == bestCoveredCore && cand.meta.Tier < best.meta.Tier) {
			best = cand
			bestCoveredCore = coveredCore
		}
	}
	if best != nil {
		return best.meta, best.blob, ""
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
	metaPath := filepath.Join(baseDir, "precompiled-cores", "fastpath", chip, "split", tier, "meta.json")
	splitBaseCacheMu.RLock()
	if c, ok := splitBaseCache[metaPath]; ok {
		splitBaseCacheMu.RUnlock()
		return c.meta, c.blob, nil
	}
	splitBaseCacheMu.RUnlock()

	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return nil, nil, err
	}
	var m SplitLinkBaseMeta
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, nil, fmt.Errorf("splitlink: parse %s: %w", metaPath, err)
	}
	if m.SchemaVersion != 1 || m.Chip != chip || m.Tier != tier || len(m.Segments) < 2 {
		return nil, nil, fmt.Errorf("splitlink: invalid meta %s", metaPath)
	}
	if m.DROMSegIdx < 0 || m.DROMSegIdx >= len(m.Segments) || m.IROMSegIdx < 0 || m.IROMSegIdx >= len(m.Segments) || m.DROMSegIdx == m.IROMSegIdx {
		return nil, nil, fmt.Errorf("splitlink: invalid drom/irom indices in %s", metaPath)
	}
	for _, req := range []string{m.SymELFPath, m.OverlayLDPath, m.OverlayObj, m.BaseSegsPath} {
		if _, err := os.Stat(req); err != nil {
			return nil, nil, fmt.Errorf("splitlink: missing artifact %s: %w", req, err)
		}
	}
	blob, err := os.ReadFile(m.BaseSegsPath)
	if err != nil {
		return nil, nil, fmt.Errorf("splitlink: read %s: %w", m.BaseSegsPath, err)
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

	splitBaseCacheMu.Lock()
	splitBaseCache[metaPath] = &cachedSplitBase{meta: &m, blob: blob}
	splitBaseCacheMu.Unlock()
	return &m, blob, nil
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
	var userRAMBytes int64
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
		if inRAM || inIRAM {
			userRAMBytes += int64(sec.Size)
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
		RAMBytes:      meta.BaseRAMB + userRAMBytes,
		RAMMaxBytes:   ramMax,
	}
	return appBin, usage, nil
}
