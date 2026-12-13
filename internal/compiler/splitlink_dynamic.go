package compiler

import (
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

type dynSplitWarmupTask struct {
	runner      *Runner
	baseProf    *FastPathProfile
	prof        *FastPathProfile
	spec        boards.Spec
	compileOpts map[string]string
	tier        string
	reg         *LibraryRegistry
}

var (
	dynSplitFlightMu   sync.Mutex
	dynSplitInFlight   = make(map[string]bool)
	dynSplitFailedKeys = make(map[string]bool)

	dynSplitWarmupOnce sync.Once
	dynSplitWarmupCh   chan *dynSplitWarmupTask

	iramTextEndAnchorRe = regexp.MustCompile(`\.iram0\.text_end\s*\(NOLOAD\)\s*:\s*\{`)
)

func dynamicProfileSplitRoot(prof *FastPathProfile) string {
	if prof == nil || prof.BootloaderPath == "" {
		return ""
	}
	dir := filepath.Dir(prof.BootloaderPath)
	if dir == "" || dir == "." {
		return ""
	}
	return filepath.Join(dir, "split")
}

func canBuildDynamicSplitLink(spec boards.Spec, compileOpts map[string]string, tier string) bool {
	if boards.IsAVRChip(spec.Chip) {
		return false
	}
	if tier != "core" && tier != "wifi" && tier != "ble" {
		return false
	}
	if tier == "ble" && spec.Chip == "esp32s2" {
		return false
	}
	for k := range compileOpts {
		switch k {
		case "ZigbeeMode", "MatterNetwork":
			return false
		}
	}
	return true
}

func desiredDynamicSplitTier(resolved *ResolvedLibraries) string {
	if resolved == nil {
		return "core"
	}
	hasBLE := false
	for _, lib := range resolved.Libs {
		if lib != nil && lib.Scope == "core" && lib.DirName == "BLE" {
			hasBLE = true
			break
		}
	}
	baseTier := selectSplitLinkTier(resolved)
	if hasBLE && baseTier != "wifi" {
		return "ble"
	}
	return baseTier
}

func enqueueDynamicSplitWarmup(task *dynSplitWarmupTask) bool {
	if task == nil || task.runner == nil {
		return false
	}
	dynSplitWarmupOnce.Do(func() {
		dynSplitWarmupCh = make(chan *dynSplitWarmupTask, 16)
		go func() {
			for t := range dynSplitWarmupCh {
				func() {
					defer t.runner.bgWG.Done()
					bgWarmupExecMu.Lock()
					defer bgWarmupExecMu.Unlock()
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
					defer cancel()
					_ = t.runner.BuildDynamicSplitLinkBase(ctx, t.baseProf, t.prof, t.spec, t.compileOpts, t.tier, t.reg)
				}()
			}
		}()
	})
	task.runner.bgWG.Add(1)
	select {
	case dynSplitWarmupCh <- task:
		return true
	default:
		task.runner.bgWG.Done()
		return false
	}
}

// TriggerDynamicSplitLinkWarmup schedules an asynchronous, bounded single-worker build of
// <dynProfDir>/split/<tier>/ so subsequent compiles under this dynamic hardware configuration
// (e.g. PSRAM=opi, CDCOnBoot=cdc, CPUFreq=80, LoopCore=0) execute on 30ms Split-Link overlay
// linking instead of 2-13s full GNU ld linking, with zero latency added to Request #1.
func (r *Runner) TriggerDynamicSplitLinkWarmup(
	baseProf, prof *FastPathProfile,
	spec boards.Spec,
	compileOpts map[string]string,
	tier string,
	reg *LibraryRegistry,
) {
	if r == nil || !r.AllowsSplitLink(spec.BaseFQBN) || !canBuildDynamicSplitLink(spec, compileOpts, tier) {
		return
	}
	splitRoot := dynamicProfileSplitRoot(prof)
	if splitRoot == "" {
		return
	}
	if _, err := os.Stat(filepath.Join(splitRoot, tier, "meta.json")); err == nil {
		return
	}
	key := splitRoot + "|" + tier
	dynSplitFlightMu.Lock()
	if dynSplitInFlight[key] || dynSplitFailedKeys[key] {
		dynSplitFlightMu.Unlock()
		return
	}
	dynSplitInFlight[key] = true
	dynSplitFlightMu.Unlock()

	if !enqueueDynamicSplitWarmup(&dynSplitWarmupTask{
		runner:      r,
		baseProf:    baseProf,
		prof:        prof,
		spec:        spec,
		compileOpts: compileOpts,
		tier:        tier,
		reg:         reg,
	}) {
		dynSplitFlightMu.Lock()
		delete(dynSplitInFlight, key)
		dynSplitFlightMu.Unlock()
	}
}

func locateStockSectionsLD(prof *FastPathProfile) string {
	if prof == nil {
		return ""
	}
	for _, a := range prof.LinkArgs {
		if strings.HasPrefix(a, "-L") && len(a) > 2 {
			cand := filepath.Join(a[2:], "sections.ld")
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand
			}
		}
	}
	if prof.SDKDir != "" {
		for _, sub := range []string{"ld", "qio_qspi"} {
			cand := filepath.Join(prof.SDKDir, sub, "sections.ld")
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand
			}
		}
	}
	return ""
}

func patchSplitSectionsLD(raw, chip string, iramBytes uint32) (string, error) {
	p := strings.Replace(raw,
		"_instruction_reserved_end = ABSOLUTE(.);",
		"_instruction_reserved_end = ABSOLUTE(. + 0x30000);", 1)
	p = strings.Replace(p,
		". = ALIGN(ALIGNOF(.flash.text)) + SIZEOF(.flash.text);",
		". = ALIGN(ALIGNOF(.flash.text)) + SIZEOF(.flash.text) + 0x30000;", 1)
	if strings.Contains(p, "_rodata_reserved_end = ABSOLUTE(.);") {
		p = strings.Replace(p,
			"_rodata_reserved_end = ABSOLUTE(.);",
			"_rodata_reserved_end = ABSOLUTE(. + 0x20000);", 1)
	} else {
		p = strings.Replace(p,
			"_rodata_reserved_end = .;",
			"_rodata_reserved_end = ABSOLUTE(. + 0x20000);", 1)
	}
	iramSnippet := fmt.Sprintf("\n    . = ALIGN(16);\n    __acbe_user_iram_start = ABSOLUTE(.);\n    . += 0x%x;\n    __acbe_user_iram_end = ABSOLUTE(.);\n", iramBytes)
	if chip == "esp32s2" {
		const s2Anchor = "    /* Padding for possible CPU prefetch + alignment for PMS split lines */"
		if !strings.Contains(p, s2Anchor) {
			return "", fmt.Errorf("esp32s2 sections.ld missing PMS padding anchor")
		}
		p = strings.Replace(p, s2Anchor, "  } > iram0_0_seg\n  .acbe.user_iram (NOLOAD) :\n  {"+iramSnippet+s2Anchor, 1)
		return p, nil
	}
	loc := iramTextEndAnchorRe.FindStringIndex(p)
	if loc == nil {
		return "", fmt.Errorf("%s sections.ld missing .iram0.text_end (NOLOAD) anchor", chip)
	}
	p = p[:loc[1]] + iramSnippet + p[loc[1]:]
	return p, nil
}

type dynSplitTierSpec struct {
	stubBody    string
	objLibs     []string
	preLibs     []string
	keepSymLibs []string
	keepExclude []string
	iramMax     uint32
}

func getDynSplitTierSpec(tier string) (dynSplitTierSpec, bool) {
	switch tier {
	case "core":
		return dynSplitTierSpec{
			stubBody:    dynSplitCoreStubBody,
			objLibs:     []string{"Wire", "SPI", "FS", "SPIFFS", "Preferences", "EEPROM", "Hash"},
			keepSymLibs: []string{"Preferences", "FS", "Wire", "SPI", "EEPROM", "Hash"},
			keepExclude: []string{"HMAC", "PBKDF2", "SHA2", "SHA3"},
			iramMax:     0x2000,
		}, true
	case "wifi":
		return dynSplitTierSpec{
			stubBody:    dynSplitWiFiStubBody,
			objLibs:     []string{"WebServer", "FS", "Wire", "SPI", "Preferences", "Hash"},
			preLibs:     []string{"WiFi", "Network", "HTTPClient", "NetworkClientSecure"},
			keepSymLibs: []string{"Preferences", "FS", "Wire", "SPI", "Hash", "Network"},
			keepExclude: []string{"HMAC", "PBKDF2", "SHA2", "SHA3", "NetworkManager"},
			iramMax:     0x2000,
		}, true
	case "ble":
		return dynSplitTierSpec{
			stubBody:    dynSplitBLEStubBody,
			objLibs:     []string{"Wire", "SPI", "Preferences", "BLE"},
			keepSymLibs: []string{"Preferences", "BLE"},
			keepExclude: []string{"BLEClient", "BLERemote", "BLEScan", "BLEAdvertisedDevice", "BLEHID", "BLEBeacon", "BLEEddystone", "BLEIso", "BLEL2CAP", "BLEStream", "BLESecurity", "BLE2904"},
			iramMax:     0x1000,
		}, true
	default:
		return dynSplitTierSpec{}, false
	}
}

// BuildDynamicSplitLinkBase synchronously builds and atomically persists <profDir>/split/<tier>
// for a dynamic FastPathProfile, applying the exact same MMU, RMT, IRAM, and placeholder
// fail-closed proofs as deploy/scripts/prepare-fastpath.sh.
func (r *Runner) BuildDynamicSplitLinkBase(
	ctx context.Context,
	baseProf, prof *FastPathProfile,
	spec boards.Spec,
	compileOpts map[string]string,
	tier string,
	reg *LibraryRegistry,
) (retErr error) {
	splitRoot := dynamicProfileSplitRoot(prof)
	key := splitRoot + "|" + tier
	defer func() {
		dynSplitFlightMu.Lock()
		delete(dynSplitInFlight, key)
		if retErr != nil && ctx.Err() == nil {
			dynSplitFailedKeys[key] = true
		}
		dynSplitFlightMu.Unlock()
	}()

	if !canBuildDynamicSplitLink(spec, compileOpts, tier) || splitRoot == "" || prof == nil || baseProf == nil {
		return fmt.Errorf("dynamic splitlink ineligible for %s/%s", spec.Chip, tier)
	}
	finalDir := filepath.Join(splitRoot, tier)
	if _, err := os.Stat(filepath.Join(finalDir, "meta.json")); err == nil {
		return nil
	}
	tierSpec, ok := getDynSplitTierSpec(tier)
	if !ok {
		return fmt.Errorf("unknown splitlink tier %s", tier)
	}

	// Inherit verified toolchain paths (ld, libstdc++, libm, libc, libgcc) from base profile's split/<tier>.
	baseMeta, _, err := loadSplitLinkBase(r.cfg.BaseDir, spec.Chip, tier)
	if err != nil || baseMeta == nil || baseMeta.LDBin == "" {
		return fmt.Errorf("base split/%s unavailable for %s: %w", tier, spec.Chip, err)
	}
	objcopyBin := strings.TrimSuffix(baseMeta.LDBin, "-ld") + "-objcopy"
	if _, err := os.Stat(objcopyBin); err != nil {
		return fmt.Errorf("objcopy missing next to ld (%s): %w", objcopyBin, err)
	}
	stockSectionsLD := locateStockSectionsLD(prof)
	if stockSectionsLD == "" {
		return fmt.Errorf("sections.ld not found for dynamic profile %s", prof.FullFQBN)
	}
	rawSecLD, err := os.ReadFile(stockSectionsLD)
	if err != nil {
		return err
	}
	patchedSecLD, err := patchSplitSectionsLD(string(rawSecLD), spec.Chip, tierSpec.iramMax)
	if err != nil {
		return err
	}
	coreAPath := ""
	for _, a := range prof.LinkArgs {
		if strings.HasSuffix(filepath.ToSlash(a), "/core.a") && !strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "@") {
			coreAPath = a
			break
		}
	}
	if coreAPath == "" {
		return fmt.Errorf("dynamic profile missing core.a")
	}

	if reg == nil {
		reg, err = DiscoverLibraries(r.cfg.BaseDir, spec)
		if err != nil {
			return err
		}
	}

	// Resolve and ensure bundled libraries required for this tier under prof.
	sdkOpts, _ := splitSDKAndMacroOpts(compileOpts)
	useInc := len(sdkOpts) == 0
	var extraBinds []string
	seenBind := make(map[string]bool)
	addBind := func(b string) {
		if b != "" && !seenBind[b] {
			seenBind[b] = true
			extraBinds = append(extraBinds, b)
		}
	}
	if cacheRoot, needsBind := r.resolveRuntimeCacheRoot(); needsBind && cacheRoot != "" {
		addBind(cacheRoot)
	}

	var tierIncs []string
	var tierLibObjs []string
	var tierPreFlags []string
	tierArtByName := make(map[string]*CompiledLibraryArtifact)
	tierLibByName := make(map[string]*LibraryInfo)
	seenInc := make(map[string]bool)
	ensureTierLib := func(dirName string, preferPreFull bool) error {
		lib := reg.ByKey["core:"+dirName]
		if lib == nil {
			return nil
		}
		tierLibByName[dirName] = lib
		if !seenInc[lib.IncludeDir] {
			seenInc[lib.IncludeDir] = true
			tierIncs = append(tierIncs, "-I"+lib.IncludeDir)
		}
		if preferPreFull && lib.PrecompiledFull && lib.PrecompiledLibDir != "" {
			tierPreFlags = append(tierPreFlags, "-L"+lib.PrecompiledLibDir)
			for _, ln := range lib.PrecompiledLibNames {
				tierPreFlags = append(tierPreFlags, "-l"+ln, "-l"+ln)
			}
			return nil
		}
		ownInc, ownDepHash, derr := ResolveLibraryOwnDeps(lib, prof, spec, reg)
		if derr != nil {
			return derr
		}
		var art *CompiledLibraryArtifact
		var cerr error
		if useInc {
			art, _, cerr = r.EnsureLibraryCompiledIncremental(ctx, baseProf, prof, spec, compileOpts, lib, ownInc, ownDepHash, reg)
		} else {
			art, cerr = r.EnsureLibraryCompiled(ctx, prof, spec, lib, ownInc, ownDepHash)
		}
		if cerr != nil {
			return cerr
		}
		tierArtByName[dirName] = art
		addBind(art.ExtraROBind)
		if art.ArchivePath != "" {
			tierLibObjs = append(tierLibObjs, art.ArchivePath)
		}
		tierLibObjs = append(tierLibObjs, art.ObjFiles...)
		tierPreFlags = append(tierPreFlags, art.PrecompiledLinkArgs...)
		return nil
	}

	for _, ln := range tierSpec.objLibs {
		if err := ensureTierLib(ln, false); err != nil {
			return fmt.Errorf("dynamic split/%s ensure lib %s: %w", tier, ln, err)
		}
	}
	for _, ln := range tierSpec.preLibs {
		if err := ensureTierLib(ln, true); err != nil {
			return fmt.Errorf("dynamic split/%s ensure prelib %s: %w", tier, ln, err)
		}
	}

	// Collect keep symbols purely in Go via readObjectOrArchiveSummary (<3ms).
	keepSymSet := make(map[string]struct{}, 1024)
	collectSymsFromPath := func(p string, filterSubstrs []string) {
		if p == "" {
			return
		}
		sum, serr := readObjectOrArchiveSummary(p)
		if serr != nil || sum == nil {
			return
		}
		for sym := range sum.defined {
			if sym == "" || strings.HasPrefix(sym, ".") || strings.HasPrefix(sym, "_GLOBAL__sub_I_") ||
				strings.Contains(sym, "WhiteList") || strings.Contains(sym, "whiteList") {
				continue
			}
			excluded := false
			for _, sub := range filterSubstrs {
				if strings.Contains(sym, sub) {
					excluded = true
					break
				}
			}
			if excluded {
				continue
			}
			keepSymSet[sym] = struct{}{}
		}
	}
	if prof.SDKDir != "" {
		pthr := filepath.Join(prof.SDKDir, "lib", "libpthread.a")
		if _, err := os.Stat(pthr); err == nil {
			collectSymsFromPath(pthr, nil)
		}
	}
	for _, ln := range tierSpec.keepSymLibs {
		if art := tierArtByName[ln]; art != nil {
			if art.ArchivePath != "" {
				collectSymsFromPath(art.ArchivePath, tierSpec.keepExclude)
			}
			for _, of := range art.ObjFiles {
				bn := filepath.Base(of)
				excluded := false
				for _, sub := range tierSpec.keepExclude {
					if strings.Contains(bn, sub) {
						excluded = true
						break
					}
				}
				if !excluded {
					collectSymsFromPath(of, nil)
				}
			}
		} else if lib := tierLibByName[ln]; lib != nil && lib.PrecompiledFull && lib.PrecompiledLibDir != "" {
			for _, libN := range lib.PrecompiledLibNames {
				collectSymsFromPath(filepath.Join(lib.PrecompiledLibDir, "lib"+libN+".a"), tierSpec.keepExclude)
			}
		}
	}
	keepSyms := make([]string, 0, len(keepSymSet))
	for s := range keepSymSet {
		keepSyms = append(keepSyms, s)
	}
	sort.Strings(keepSyms)

	// Prepare ephemeral sandbox workspace
	randID := randomHex(6)
	workJobID := fmt.Sprintf("dynsplit-%s-%s", tier, randID)
	absTmpBase, err := filepath.Abs(filepath.Clean(r.cfg.TmpBase))
	if err != nil {
		return err
	}
	_ = os.MkdirAll(absTmpBase, 0o755)
	workJobDir := filepath.Join(absTmpBase, workJobID)
	if err := os.Mkdir(workJobDir, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(workJobDir)

	outDir := filepath.Join(workJobDir, "out")
	ldOverrideDir := filepath.Join(workJobDir, "split_ld_override")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(ldOverrideDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(ldOverrideDir, "sections.ld"), []byte(patchedSecLD), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(workJobDir, "base_stub.cpp"), []byte(tierSpec.stubBody), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(workJobDir, "overlay_entry.cpp"), []byte(dynSplitOverlayEntrySrc), 0o644); err != nil {
		return err
	}

	workRoot := r.cfg.Sandbox.WorkRoot(workJobDir)
	workOutDir := filepath.ToSlash(filepath.Join(workRoot, "out"))
	workLDOverride := filepath.ToSlash(filepath.Join(workRoot, "split_ld_override"))

	keepRSPWork := ""
	if len(keepSyms) > 0 {
		var kb strings.Builder
		for _, s := range keepSyms {
			kb.WriteString("-u\n")
			kb.WriteString(s)
			kb.WriteByte('\n')
		}
		if err := os.WriteFile(filepath.Join(workJobDir, "keep_syms.rsp"), []byte(kb.String()), 0o644); err != nil {
			return err
		}
		keepRSPWork = filepath.ToSlash(filepath.Join(workRoot, "keep_syms.rsp"))
	}

	buildCompArgs := func(srcWork, objWork string, extraIncs []string) []string {
		repl := map[string]string{
			"{{SKETCH_DIR}}": workRoot,
			"{{OUT_DIR}}":    workOutDir,
			"{{SKETCH_CPP}}": srcWork,
			"{{SRC_FILE}}":   srcWork,
			"{{SKETCH_OBJ}}": objWork,
			"{{OBJ_FILE}}":   objWork,
		}
		args := expandProfileArgs(prof.CompileArgs, repl)
		args = append(args, extraIncs...)
		return prependPipeFlag(args)
	}
	stubObjWork := workOutDir + "/base_stub.o"
	entryObjWork := workOutDir + "/overlay_entry.o"
	baseELFWork := workOutDir + "/base.elf"
	symELFWork := workOutDir + "/base.sym.elf"

	stubCompCmd := formatShellCmd(prof.CompilerBin, buildCompArgs(workRoot+"/base_stub.cpp", stubObjWork, tierIncs))
	entryCompCmd := formatShellCmd(prof.CompilerBin, buildCompArgs(workRoot+"/overlay_entry.cpp", entryObjWork, nil))

	linkScalarRepl := map[string]string{
		"{{SKETCH_DIR}}": workRoot,
		"{{OUT_DIR}}":    workOutDir,
		"{{SKETCH_OBJ}}": stubObjWork,
		"{{ELF}}":        baseELFWork,
	}
	linkSliceRepl := map[string][]string{
		"{{SKETCH_OBJS}}":           {stubObjWork},
		"{{LIB_OBJS}}":              tierLibObjs,
		"{{PRECOMPILED_LIB_FLAGS}}": tierPreFlags,
	}
	linkArgs := append([]string{"-L" + workLDOverride}, expandLinkArgs(prof.LinkArgs, linkScalarRepl, linkSliceRepl)...)
	linkArgs = append(linkArgs, "-Wl,-u,__acbe_user_ram", "-Wl,-u,__acbe_user_hdr_addr")
	if keepRSPWork != "" {
		linkArgs = append(linkArgs, "-Wl,@"+keepRSPWork)
	}
	linkCmd := formatShellCmd(prof.LinkerBin, linkArgs)
	ocCmd := formatShellCmd(objcopyBin, []string{"--strip-symbol=_Z5setupv", "--strip-symbol=_Z4loopv", baseELFWork, symELFWork})

	var script strings.Builder
	script.WriteString("#!/bin/sh\nset -e\nFAIL=0\n")
	fmt.Fprintf(&script, "%s &\nP0=$!\n%s &\nP1=$!\nwait \"$P0\" || FAIL=1\nwait \"$P1\" || FAIL=1\n[ \"$FAIL\" -eq 0 ]\n", stubCompCmd, entryCompCmd)
	script.WriteString(linkCmd + "\n")
	script.WriteString(ocCmd + "\n")
	if err := os.WriteFile(filepath.Join(workJobDir, "build_dynsplit.sh"), []byte(script.String()), 0o755); err != nil {
		return err
	}

	limits := resolveLimits(spec, sandbox.Limits{
		CPUQuotaPct: 200,
		MemoryMaxMB: 1536,
		Timeout:     90 * time.Second,
		MaxLogBytes: 512 * 1024,
	}, 512*1024)
	execRes := r.cfg.Sandbox.Run(ctx, sandbox.ExecRequest{
		JobID:        workJobID,
		JobDir:       workJobDir,
		Binary:       "/bin/sh",
		Args:         []string{filepath.ToSlash(filepath.Join(workRoot, "build_dynsplit.sh"))},
		ExtraROBinds: extraBinds,
		Limits:       limits,
	})
	if execRes.Err != nil {
		return fmt.Errorf("dynamic split/%s build failed: %w", tier, execRes.Err)
	}

	// Parse & audit base.elf purely in Go
	parsed, err := parseDynamicSplitBaseELF(filepath.Join(outDir, "base.elf"), spec.Chip, tierSpec.iramMax)
	if err != nil {
		return fmt.Errorf("dynamic split/%s audit failed: %w", tier, err)
	}

	if err := os.MkdirAll(splitRoot, 0o755); err != nil {
		return err
	}
	stageDir := filepath.Join(splitRoot, ".stage_"+tier+"_"+randID)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(stageDir)

	if err := copyFileExact(filepath.Join(outDir, "overlay_entry.o"), filepath.Join(stageDir, "overlay_entry.o")); err != nil {
		return err
	}
	if err := copyFileExact(filepath.Join(outDir, "base.sym.elf"), filepath.Join(stageDir, "base.sym.elf")); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stageDir, "base_segments.bin"), parsed.baseSegsBlob, 0o644); err != nil {
		return err
	}

	const (
		userDROMMax = uint32(0x1E000)
		userIROMMax = uint32(0x28000)
		userRAMMax  = uint32(32768)
	)
	overlayLD := fmt.Sprintf(`MEMORY {
  user_drom (R)  : ORIGIN = 0x%08x, LENGTH = 0x%x
  user_irom (RX) : ORIGIN = 0x%08x, LENGTH = 0x%x
  user_iram (RX) : ORIGIN = 0x%08x, LENGTH = 0x%x
  user_ram  (RW) : ORIGIN = 0x%08x, LENGTH = 0x%x
}
SECTIONS {
  .acbe_hdr : { KEEP(*(.acbe_hdr)) } > user_drom
  .rodata : ALIGN(16) {
    *(.rodata .rodata.* .srodata .srodata.* .gnu.linkonce.r.* .rodata1 .gcc_except_table .gcc_except_table.*)
  } > user_drom
  .init_array : ALIGN(4) {
    __acbe_init_start = .;
    KEEP(*(SORT_BY_INIT_PRIORITY(.init_array.*) SORT_BY_INIT_PRIORITY(.ctors.*)))
    KEEP(*(.init_array .ctors))
    __acbe_init_end = .;
  } > user_drom
  .eh_frame : ALIGN(4) { KEEP(*(.eh_frame*)) } > user_drom
  __acbe_data_load = ALIGN(16);
  .data : AT(__acbe_data_load) {
    __acbe_data_start = .;
    *(.data .data.* .sdata .sdata.* .dram1 .dram1.* .dram0.data .dram0.data.* .gnu.linkonce.d.* .data1)
    __acbe_data_end = .;
  } > user_ram
  .iram1 : ALIGN(16) {
    *(.iram1.literal .iram1.*.literal .iram1 .iram1.* .iram0.text .iram0.text.*)
  } > user_iram
  .text : ALIGN(16) {
    *(.literal .literal.* .text .text.* .stub .gnu.warning .gnu.linkonce.literal.* .gnu.linkonce.t.*)
  } > user_irom
  .bss (NOLOAD) : ALIGN(16) {
    *(.bss .bss.* .sbss .sbss.* .gnu.linkonce.b.* COMMON)
  } > user_ram
  /DISCARD/ : { *(.comment .note* .xtensa* .riscv.attributes .eh_frame_hdr .fini_array* .dtors*) }
}
`, parsed.userDROMVMA, userDROMMax, parsed.userIROMVMA, userIROMMax, parsed.userIRAMAddr, parsed.userIRAMMax, parsed.userRAMAddr, userRAMMax)
	if err := os.WriteFile(filepath.Join(stageDir, "overlay.ld"), []byte(overlayLD), 0o644); err != nil {
		return err
	}

	baked := make([]string, 0, len(tierSpec.objLibs)+len(tierSpec.preLibs))
	baked = append(baked, tierSpec.objLibs...)
	baked = append(baked, tierSpec.preLibs...)
	sort.Strings(baked)

	baseRAM := parsed.ramTotal - int64(userRAMMax)
	if baseRAM < 0 {
		baseRAM = 0
	}
	meta := &SplitLinkBaseMeta{
		SchemaVersion: 1,
		Chip:          spec.Chip,
		Tier:          tier,
		Entry:         parsed.entry,
		LDBin:         baseMeta.LDBin,
		CoreAPath:     coreAPath,
		LibStdCPPPath: baseMeta.LibStdCPPPath,
		LibMPath:      baseMeta.LibMPath,
		LibCPath:      baseMeta.LibCPath,
		LibGCCPath:    baseMeta.LibGCCPath,
		SymELFPath:    filepath.Join(finalDir, "base.sym.elf"),
		OverlayLDPath: filepath.Join(finalDir, "overlay.ld"),
		OverlayObj:    filepath.Join(finalDir, "overlay_entry.o"),
		BaseSegsPath:  filepath.Join(finalDir, "base_segments.bin"),
		BaseSegsSHA:   parsed.baseSegsSHA,
		BaseFlashB:    int64(len(parsed.baseSegsBlob)),
		BaseRAMB:      baseRAM,
		DROMSegIdx:    parsed.dromIdx,
		IROMSegIdx:    parsed.iromIdx,
		UserDROMVMA:   parsed.userDROMVMA,
		UserDROMMax:   userDROMMax,
		UserIROMVMA:   parsed.userIROMVMA,
		UserIROMMax:   userIROMMax,
		UserIRAMAddr:  parsed.userIRAMAddr,
		UserIRAMMax:   parsed.userIRAMMax,
		UserRAMAddr:   parsed.userRAMAddr,
		UserRAMMax:    userRAMMax,
		HdrPtrVMA:     parsed.hdrPtrVMA,
		BakedLibs:     baked,
		Segments:      parsed.segDescs,
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stageDir, "meta.json"), metaBytes, 0o644); err != nil {
		return err
	}
	if err := os.Rename(stageDir, finalDir); err != nil {
		if _, stErr := os.Stat(filepath.Join(finalDir, "meta.json")); stErr == nil {
			invalidateSplitTierListCache(splitRoot)
			return nil
		}
		return err
	}
	invalidateSplitTierListCache(splitRoot)
	return nil
}

type parsedSplitBaseELF struct {
	entry        uint32
	segDescs     []SplitLinkSegmentDesc
	baseSegsBlob []byte
	baseSegsSHA  string
	dromIdx      int
	iromIdx      int
	userDROMVMA  uint32
	userIROMVMA  uint32
	userIRAMAddr uint32
	userIRAMMax  uint32
	userRAMAddr  uint32
	hdrPtrVMA    uint32
	ramTotal     int64
}

func parseDynamicSplitBaseELF(elfPath, chip string, wantIRAMMax uint32) (*parsedSplitBaseELF, error) {
	spec, ok := espChipImageSpecs[chip]
	if !ok {
		return nil, fmt.Errorf("unsupported splitlink chip %s", chip)
	}
	ef, err := elf.Open(elfPath)
	if err != nil {
		return nil, err
	}
	defer ef.Close()

	type rawSeg struct {
		addr    uint32
		data    []byte
		hasDesc bool
	}
	var rawSegs []rawSeg
	var ramTotal int64
	for _, sec := range ef.Sections {
		if (sec.Flags&elf.SHF_ALLOC) == 0 || sec.Size == 0 {
			continue
		}
		addr := uint32(sec.Addr)
		if !spec.isFlashMapped(addr) && (addr < 0x40000000 || ((chip == "esp32c5" || chip == "esp32c6") && addr >= 0x40800000 && addr < 0x40900000)) {
			ramTotal += int64(sec.Size)
		}
		if sec.Type == elf.SHT_NOBITS {
			continue
		}
		data, err := sec.Data()
		if err != nil {
			return nil, err
		}
		if rem := len(data) % 4; rem != 0 {
			pad := make([]byte, len(data)+(4-rem))
			copy(pad, data)
			data = pad
		}
		rawSegs = append(rawSegs, rawSeg{
			addr:    addr,
			data:    data,
			hasDesc: sec.Name == ".flash.appdesc" || sec.Name == ".dram0.bootdesc",
		})
	}
	sort.Slice(rawSegs, func(i, j int) bool { return rawSegs[i].addr < rawSegs[j].addr })

	var merged []rawSeg
	for _, s := range rawSegs {
		if len(merged) > 0 {
			last := &merged[len(merged)-1]
			if last.addr+uint32(len(last.data)) == s.addr && spec.isFlashMapped(last.addr) == spec.isFlashMapped(s.addr) {
				last.data = append(last.data, s.data...)
				last.hasDesc = last.hasDesc || s.hasDesc
				continue
			}
		}
		buf := make([]byte, len(s.data))
		copy(buf, s.data)
		merged = append(merged, rawSeg{addr: s.addr, data: buf, hasDesc: s.hasDesc})
	}

	var flashIndices []int
	for i, s := range merged {
		if spec.isFlashMapped(s.addr) {
			flashIndices = append(flashIndices, i)
		}
	}
	if len(flashIndices) != 2 {
		return nil, fmt.Errorf("expected 2 flash segments (DROM+IROM), got %d", len(flashIndices))
	}
	dromIdx, iromIdx := -1, -1
	for _, idx := range flashIndices {
		if merged[idx].hasDesc {
			dromIdx = idx
		} else {
			iromIdx = idx
		}
	}
	if dromIdx < 0 || iromIdx < 0 {
		return nil, fmt.Errorf("failed to identify DROM/IROM segments")
	}

	dromEnd := merged[dromIdx].addr + uint32(len(merged[dromIdx].data))
	iromEnd := merged[iromIdx].addr + uint32(len(merged[iromIdx].data))
	userDROMVMA := (dromEnd + 15) &^ 15
	userIROMVMA := (iromEnd + 15) &^ 15

	// Fail-closed virtual MMU non-overlap proof for shared-offset chips
	if chip == "esp32s3" || chip == "esp32c3" || chip == "esp32c5" || chip == "esp32c6" {
		iromVirtLimit := (userIROMVMA & 0x00FFFFFF) + 0x28000
		dromVirtStart := merged[dromIdx].addr & 0x00FFFFFF
		if iromVirtLimit > dromVirtStart {
			return nil, fmt.Errorf("MMU overlap on %s: irom_limit=0x%x > drom_start=0x%x", chip, iromVirtLimit, dromVirtStart)
		}
	}

	syms, err := ef.Symbols()
	if err != nil {
		return nil, err
	}
	symAddr := make(map[string]uint32)
	hasLegacyRMT, hasModernRMT := false, false
	for _, sym := range syms {
		if sym.Section == elf.SHN_UNDEF {
			continue
		}
		switch sym.Name {
		case "__acbe_user_ram", "__acbe_user_hdr_addr", "__acbe_user_iram_start", "__acbe_user_iram_end", "_iram_text_end":
			symAddr[sym.Name] = uint32(sym.Value)
		case "rmt_config", "rmt_driver_install", "check_rmt_legacy_driver_conflict":
			hasLegacyRMT = true
		case "rmt_new_tx_channel", "rmt_new_rx_channel":
			hasModernRMT = true
		}
	}
	if hasLegacyRMT && hasModernRMT {
		return nil, fmt.Errorf("mixed legacy and modern RMT drivers in base.elf")
	}
	for _, req := range []string{"__acbe_user_ram", "__acbe_user_hdr_addr", "__acbe_user_iram_start", "__acbe_user_iram_end", "_iram_text_end"} {
		if _, ok := symAddr[req]; !ok {
			return nil, fmt.Errorf("missing required symbol %s in base.elf", req)
		}
	}
	userIRAMAddr := symAddr["__acbe_user_iram_start"]
	userIRAMEnd := symAddr["__acbe_user_iram_end"]
	userIRAMMax := userIRAMEnd - userIRAMAddr
	if userIRAMMax != wantIRAMMax {
		return nil, fmt.Errorf("unexpected user_iram_max=0x%x != 0x%x", userIRAMMax, wantIRAMMax)
	}
	if userIRAMEnd > symAddr["_iram_text_end"] {
		return nil, fmt.Errorf("user_iram_end 0x%x > _iram_text_end 0x%x", userIRAMEnd, symAddr["_iram_text_end"])
	}
	hdrPtrVMA := symAddr["__acbe_user_hdr_addr"]

	segDescs := make([]SplitLinkSegmentDesc, 0, len(merged))
	var blob []byte
	verifiedHdr := false
	for _, s := range merged {
		if s.addr <= hdrPtrVMA && hdrPtrVMA+4 <= s.addr+uint32(len(s.data)) {
			rel := hdrPtrVMA - s.addr
			val := binary.LittleEndian.Uint32(s.data[rel : rel+4])
			if val != acbeUserHeaderPlaceholder {
				return nil, fmt.Errorf("expected 0xDEADBEEF at hdr_ptr_vma 0x%x, got 0x%08x", hdrPtrVMA, val)
			}
			verifiedHdr = true
		}
		segDescs = append(segDescs, SplitLinkSegmentDesc{
			Addr:    s.addr,
			Offset:  len(blob),
			Length:  len(s.data),
			HasDesc: s.hasDesc,
		})
		blob = append(blob, s.data...)
	}
	if !verifiedHdr {
		return nil, fmt.Errorf("__acbe_user_hdr_addr 0x%x not found in base segments", hdrPtrVMA)
	}
	sum := sha256.Sum256(blob)

	return &parsedSplitBaseELF{
		entry:        uint32(ef.Entry),
		segDescs:     segDescs,
		baseSegsBlob: blob,
		baseSegsSHA:  hex.EncodeToString(sum[:]),
		dromIdx:      dromIdx,
		iromIdx:      iromIdx,
		userDROMVMA:  userDROMVMA,
		userIROMVMA:  userIROMVMA,
		userIRAMAddr: userIRAMAddr,
		userIRAMMax:  userIRAMMax,
		userRAMAddr:  symAddr["__acbe_user_ram"],
		hdrPtrVMA:    hdrPtrVMA,
		ramTotal:     ramTotal,
	}, nil
}

const dynSplitOverlayEntrySrc = `#include <stdint.h>
extern void setup();
extern void loop();
extern "C" {
  extern const uint8_t __acbe_data_load[];
  extern uint8_t __acbe_data_start[];
  extern uint8_t __acbe_data_end[];
  extern void (*__acbe_init_start[])(void);
  extern void (*__acbe_init_end[])(void);
}
struct AcbeUserHeader {
  uint32_t magic;
  void (*setup_fn)(void);
  void (*loop_fn)(void);
  const uint8_t *data_load;
  uint8_t *data_start;
  uint8_t *data_end;
  void (**init_start)(void);
  void (**init_end)(void);
};
__attribute__((section(".acbe_hdr"), used))
extern const AcbeUserHeader __acbe_user_hdr = {
  0x41434245u, &setup, &loop,
  __acbe_data_load, __acbe_data_start, __acbe_data_end,
  __acbe_init_start, __acbe_init_end
};
`

const dynSplitCoreStubBody = `#include <Arduino.h>
#include <Wire.h>
#include <SPI.h>
#include <FS.h>
#include <SPIFFS.h>
#include <Preferences.h>
#include <EEPROM.h>
#include <driver/spi_master.h>
#include <esp_timer.h>
#include <esp_sleep.h>
#include <esp_task_wdt.h>
#include <esp_idf_version.h>
#include <soc/soc_caps.h>
#include <time.h>
#include <unistd.h>
#include <string.h>
#include <stdio.h>
#include <stdlib.h>
#include <strings.h>
#include <stdint.h>
#include <ctype.h>
#include <freertos/FreeRTOS.h>
#include <freertos/event_groups.h>
struct AcbeUserHeader {
  uint32_t magic;
  void (*setup_fn)(void);
  void (*loop_fn)(void);
  const uint8_t *data_load;
  uint8_t *data_start;
  uint8_t *data_end;
  void (**init_start)(void);
  void (**init_end)(void);
};
extern "C" alignas(16) uint8_t __acbe_user_ram[32768];
alignas(16) uint8_t __acbe_user_ram[32768];
extern "C" volatile uint32_t __acbe_user_hdr_addr = 0xDEADBEEFu;
static volatile int __acbe_never_true = 0;
extern "C" __attribute__((noinline, used)) void __acbe_keep_refs() {
  if (__acbe_never_true == 1234567) {
    __acbe_user_ram[0] = 1;
    char sb[24]; int si = __acbe_never_true; const char * volatile sp = "1"; sprintf(sb, "%d", si); snprintf(sb, sizeof(sb), "%d", si); sscanf(sp, "%d", &si); (void)atoi(sp); (void)atol(sp); (void)atof(sp); (void)strtol(sp, nullptr, 10); (void)strtoul(sp, nullptr, 10); (void)strtof(sp, nullptr); (void)strtod(sp, nullptr); (void)strtok(sb, ","); (void)strrchr(sp, '1'); (void)strstr(sp, "1"); (void)strcasecmp(sp, "1"); (void)strncasecmp(sp, "1", 1); (void)abs(si); (void)labs((long)si); (void)bsearch(&si, sb, 1, 1, nullptr);
    Serial.begin(115200); Serial.print("a"); Serial.print(si); Serial.print((long)si, 10); Serial.print((unsigned long)si, 10); Serial.print(1.5, 2); Serial.println("a"); Serial.println(si); Serial.println((long)si, 10); Serial.println((unsigned long)si, 16); Serial.println(1.5); Serial.println(); Serial.printf("%d %s %f\n", si, sb, 1.5); Serial.available(); Serial.read(); Serial.write((uint8_t)1); Serial.write((const uint8_t*)sb, 1);
    String s("x"); s += String(123); s += String(1.5f); s.toInt(); s.toFloat();
    uint8_t tb[2] = {0, 0};
    Wire.begin(); Wire.setClock(400000); Wire.getClock(); Wire.beginTransmission(0x40); Wire.write((uint8_t)1); Wire.write((const uint8_t*)tb, 1); Wire.endTransmission(); Wire.endTransmission(false); Wire.requestFrom(0x40, 1); Wire.requestFrom((uint8_t)0x40, (uint8_t)1, (uint8_t)1); Wire.available(); Wire.read(); Wire.flush();
    SPI.begin(); SPI.beginTransaction(SPISettings(1000000, MSBFIRST, SPI_MODE0)); SPI.transfer(0); SPI.transfer((void*)tb, (uint32_t)2); SPI.transfer16(0); SPI.transfer32(0); SPI.write(0); SPI.write16(0); SPI.write32(0); SPI.writeBytes((const uint8_t*)"a", 1); SPI.transferBytes((const uint8_t*)"a", tb, 1); SPI.endTransaction(); SPI.end();
    if (SPIFFS.begin(false)) {
      (void)SPIFFS.exists("/a");
      fs::File f = SPIFFS.open("/a", "r");
      if (f) {
        (void)f.isDirectory(); (void)f.size(); (void)f.available(); (void)f.read(); (void)f.read(tb, 1);
        (void)f.seek(0, fs::SeekSet); (void)f.position(); (void)f.write(tb, 1); f.close();
      }
      SPIFFS.end();
    }
    spi_bus_config_t buscfg = {}; spi_device_interface_config_t devcfg = {}; spi_device_handle_t dh = nullptr; spi_transaction_t *rt = nullptr;
    (void)spi_bus_initialize(SPI2_HOST, &buscfg, SPI_DMA_CH_AUTO);
    (void)spi_bus_add_device(SPI2_HOST, &devcfg, &dh);
    (void)spi_device_queue_trans(dh, rt, 0);
    (void)spi_device_get_trans_result(dh, &rt, 0);
    (void)spi_bus_remove_device(dh);
    (void)spi_bus_free(SPI2_HOST);
    Preferences p; p.begin("a", false); p.getInt("k", 0); p.putInt("k", 1); p.getUInt("u", 0); p.putUInt("u", 1); p.getBool("b", false); p.putBool("b", true); p.getString("s", ""); p.putString("s", "v"); p.end();
    EEPROM.begin(64); EEPROM.read(0); EEPROM.write(0, 1); EEPROM.commit();
    pinMode(2, OUTPUT); digitalWrite(2, HIGH); digitalRead(2); analogWrite(2, 128); attachInterrupt(0, nullptr, RISING); attachInterruptArg(0, nullptr, nullptr, RISING); detachInterrupt(0); ledcAttach(2, 5000, 8); ledcWrite(2, 128); shiftOut(2, 3, MSBFIRST, 0); shiftIn(2, 3, MSBFIRST); pulseIn(2, HIGH, 1000); tone(2, 440, 10); noTone(2); delay(1); delayMicroseconds(1); millis(); micros();
#if !defined(CONFIG_IDF_TARGET_ESP32S3) && !defined(CONFIG_IDF_TARGET_ESP32C6)
    analogRead(0);
    (void)analogReadMilliVolts(0);
#endif
    (void)tolower(si); (void)toupper(si); randomSeed((unsigned long)si); (void)random((long)(si + 10)); srand((unsigned int)si); (void)rand();
    rmtInit(2, RMT_TX_MODE, RMT_MEM_NUM_BLOCKS_1, 10000000); rmtWrite(2, nullptr, 0, 0); rmtDeinit(2);
    (void)esp_timer_is_active((esp_timer_handle_t)nullptr);
    (void)esp_timer_restart((esp_timer_handle_t)nullptr, 1000);
    (void)esp_sleep_enable_timer_wakeup(1000);
    (void)esp_light_sleep_start();
    esp_deep_sleep(1000);
    (void)esp_task_wdt_delete(nullptr);
    (void)esp_task_wdt_status(nullptr);
    (void)esp_task_wdt_deinit();
    (void)esp_task_wdt_reconfigure((const esp_task_wdt_config_t *)nullptr);
    (void)ESP.getFreeHeap(); (void)ESP.getEfuseMac(); (void)ESP.getChipModel(); ESP.restart();
    hw_timer_t *__acbe_tmr = timerBegin(1000000); timerAttachInterrupt(__acbe_tmr, nullptr); timerAlarm(__acbe_tmr, 1000, true, 0); timerEnd(__acbe_tmr);
    struct timespec __acbe_ts = {}; (void)clock_gettime(CLOCK_MONOTONIC, &__acbe_ts); (void)sleep(0); (void)usleep(0);
    BaseType_t __acbe_hpw = 0; xEventGroupSetBitsFromISR((EventGroupHandle_t)nullptr, (EventBits_t)1, &__acbe_hpw);
    static volatile uint8_t __acbe_ab = 0; (void)__atomic_exchange_n(&__acbe_ab, (uint8_t)si, __ATOMIC_SEQ_CST);
    static volatile uint32_t __acbe_au32 = 0; uint32_t __acbe_exp = 0; (void)__atomic_compare_exchange_n(&__acbe_au32, &__acbe_exp, 1u, false, __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST); (void)__atomic_fetch_add(&__acbe_au32, 1u, __ATOMIC_SEQ_CST);
    void *m = operator new(16); operator delete(m);
    char * volatile __acbe_arr = new char[8]; operator delete[](__acbe_arr, (size_t)8);
    char * volatile __acbe_arr2 = new char[8]; operator delete[](__acbe_arr2);
  }
}
static const AcbeUserHeader *g_acbe_hdr = nullptr;
static bool g_acbe_user_inited = false;
static void __acbe_init_user_once() {
  if (g_acbe_user_inited) return;
  g_acbe_user_inited = true;
  const AcbeUserHeader *hdr = reinterpret_cast<const AcbeUserHeader *>(static_cast<uintptr_t>(__acbe_user_hdr_addr));
  g_acbe_hdr = hdr;
  if (hdr && hdr->magic == 0x41434245u) {
    size_t dlen = static_cast<size_t>(hdr->data_end - hdr->data_start);
    if (dlen > 0) memcpy(hdr->data_start, hdr->data_load, dlen);
    for (void (**fn)(void) = hdr->init_start; fn < hdr->init_end; ++fn) { if (*fn) (*fn)(); }
  }
}
__attribute__((constructor(65535))) static void __acbe_early_user_init() {
  __acbe_init_user_once();
}
void setup() {
  __acbe_keep_refs();
  __acbe_init_user_once();
  if (g_acbe_hdr && g_acbe_hdr->magic == 0x41434245u && g_acbe_hdr->setup_fn) {
    g_acbe_hdr->setup_fn();
  }
}
void loop() { if (g_acbe_hdr && g_acbe_hdr->loop_fn) g_acbe_hdr->loop_fn(); }
`

const dynSplitWiFiStubBody = `#include <Arduino.h>
#include <WiFi.h>
#include <WiFiUdp.h>
#include <HTTPClient.h>
#include <WebServer.h>
#include <Wire.h>
#include <SPI.h>
#include <FS.h>
#include <Preferences.h>
#include <esp_timer.h>
#include <esp_sleep.h>
#include <esp_task_wdt.h>
#include <esp_netif.h>
#include <lwip/dns.h>
#include <lwip/tcp.h>
#include <time.h>
#include <unistd.h>
#if __has_include(<sha/sha_dma.h>)
#include <sha/sha_dma.h>
#define __ACBE_HAS_ESP_SHA 1
#elif __has_include(<sha/sha_parallel_engine.h>)
#include <sha/sha_parallel_engine.h>
#define __ACBE_HAS_ESP_SHA 1
#endif
#include <string.h>
#include <strings.h>
#include <stdlib.h>
#include <stdint.h>
struct AcbeUserHeader {
  uint32_t magic;
  void (*setup_fn)(void);
  void (*loop_fn)(void);
  const uint8_t *data_load;
  uint8_t *data_start;
  uint8_t *data_end;
  void (**init_start)(void);
  void (**init_end)(void);
};
extern "C" alignas(16) uint8_t __acbe_user_ram[32768];
alignas(16) uint8_t __acbe_user_ram[32768];
extern "C" volatile uint32_t __acbe_user_hdr_addr = 0xDEADBEEFu;
static volatile int __acbe_never_true = 0;
extern "C" __attribute__((noinline, used)) void __acbe_keep_refs() {
  if (__acbe_never_true == 1234567) {
    __acbe_user_ram[0] = 1;
    uint8_t tb[2] = {0, 0};
    Serial.begin(115200); Serial.print("a"); Serial.println("a"); Serial.println(1); Serial.printf("%d %s\n", 1, "a"); Serial.available(); Serial.read(); Serial.write((uint8_t)1);
    String s("x"); s += String(123); s.toInt();
    Wire.begin(); Wire.beginTransmission(0x40); Wire.write((uint8_t)1); Wire.endTransmission(); Wire.requestFrom(0x40, 1); Wire.available(); Wire.read();
    SPI.begin(); SPI.beginTransaction(SPISettings(1000000, MSBFIRST, SPI_MODE0)); SPI.transfer(0); SPI.transfer((void*)tb, (uint32_t)2); SPI.endTransaction(); SPI.end();
    Preferences p; p.begin("a", false); p.getInt("k", 0); p.putInt("k", 1); p.getUInt("u", 0); p.putUInt("u", 1); p.getBool("b", false); p.putBool("b", true); p.getString("s", ""); p.putString("s", "v"); p.end();
    WiFi.mode(WIFI_STA); WiFi.begin("a", "b"); WiFi.disconnect(); WiFi.status(); WiFi.localIP(); WiFi.RSSI(); WiFi.macAddress();
    WiFi.softAP("ap", "12345678"); (void)WiFi.softAPIP(); (void)WiFi.scanNetworks(); (void)WiFi.SSID(0); (void)WiFi.channel();
    WiFiClient wc; (void)wc.remoteIP(); wc.setNoDelay(true); (void)wc.connect("127.0.0.1", 80); wc.stop();
    WiFiServer ws(80); ws.begin(); ws.end();
    WiFiUDP udp; udp.begin(1234); udp.beginPacket("127.0.0.1", 1234); udp.write((uint8_t)1); udp.endPacket(); udp.parsePacket(); udp.read(); udp.stop();
    HTTPClient h; h.begin("http://127.0.0.1/"); h.addHeader("X-A", "1"); h.GET(); h.POST("x"); h.getString(); h.end();
    WebServer srv(80); srv.on("/", [](){}); srv.onNotFound([](){}); srv.send(200, "text/plain", "ok"); srv.arg("x"); srv.hasArg("x"); (void)srv.uri(); srv.begin(); srv.handleClient();
    ip_addr_t __acbe_ip = {}; (void)dns_gethostbyname("a", &__acbe_ip, nullptr, nullptr);
    (void)tcp_listen_with_backlog((struct tcp_pcb *)nullptr, 1);
    (void)esp_netif_get_netif_impl_index(nullptr);
    (void)esp_timer_is_active((esp_timer_handle_t)nullptr);
    (void)esp_timer_restart((esp_timer_handle_t)nullptr, 1000);
#ifdef __ACBE_HAS_ESP_SHA
    unsigned char __acbe_sha_out[32];
    esp_sha(SHA1, tb, 1, __acbe_sha_out);
#endif
    static volatile uint32_t __acbe_au32 = 0; uint32_t __acbe_exp = 0; (void)__atomic_compare_exchange_n(&__acbe_au32, &__acbe_exp, 1u, false, __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST); (void)__atomic_fetch_add(&__acbe_au32, 1u, __ATOMIC_SEQ_CST);
    pinMode(2, OUTPUT); digitalWrite(2, HIGH); digitalRead(2); analogWrite(2, 128); attachInterrupt(0, nullptr, RISING); attachInterruptArg(0, nullptr, nullptr, RISING); detachInterrupt(0); ledcAttach(2, 5000, 8); ledcWrite(2, 128); tone(2, 440, 10); noTone(2); delay(1); delayMicroseconds(1); millis(); micros();
#if !defined(CONFIG_IDF_TARGET_ESP32S3) && !defined(CONFIG_IDF_TARGET_ESP32C6)
    analogRead(0); analogReadMilliVolts(0);
#endif
    (void)esp_sleep_enable_timer_wakeup(1000); (void)esp_light_sleep_start(); esp_deep_sleep(1000);
    (void)esp_task_wdt_delete(nullptr); (void)esp_task_wdt_status(nullptr);
    (void)ESP.getFreeHeap(); (void)ESP.getEfuseMac(); (void)ESP.getChipModel(); ESP.restart();
    hw_timer_t *__acbe_tmr = timerBegin(1000000); timerAttachInterrupt(__acbe_tmr, nullptr); timerAlarm(__acbe_tmr, 1000, true, 0); timerEnd(__acbe_tmr);
    struct timespec __acbe_ts = {}; (void)clock_gettime(CLOCK_MONOTONIC, &__acbe_ts); (void)sleep(0); (void)usleep(0);
    int si = __acbe_never_true; char sb[8] = "1"; sb[0] = (char)si; const char * volatile sp = "1"; randomSeed((unsigned long)si); (void)random(10); srand((unsigned int)si); (void)rand(); (void)atoi(sp); (void)strtok(sb, ","); (void)strrchr(sp, '1'); (void)strstr(sp, "1"); (void)strcasecmp(sp, "1"); (void)abs(si); (void)labs((long)si);
    void *m = operator new(16); operator delete(m);
    char * volatile __acbe_arr = new char[8]; operator delete[](__acbe_arr, (size_t)8);
    char * volatile __acbe_arr2 = new char[8]; operator delete[](__acbe_arr2);
  }
}
static const AcbeUserHeader *g_acbe_hdr = nullptr;
static bool g_acbe_user_inited = false;
static void __acbe_init_user_once() {
  if (g_acbe_user_inited) return;
  g_acbe_user_inited = true;
  const AcbeUserHeader *hdr = reinterpret_cast<const AcbeUserHeader *>(static_cast<uintptr_t>(__acbe_user_hdr_addr));
  g_acbe_hdr = hdr;
  if (hdr && hdr->magic == 0x41434245u) {
    size_t dlen = static_cast<size_t>(hdr->data_end - hdr->data_start);
    if (dlen > 0) memcpy(hdr->data_start, hdr->data_load, dlen);
    for (void (**fn)(void) = hdr->init_start; fn < hdr->init_end; ++fn) { if (*fn) (*fn)(); }
  }
}
__attribute__((constructor(65535))) static void __acbe_early_user_init() {
  __acbe_init_user_once();
}
void setup() {
  __acbe_keep_refs();
  __acbe_init_user_once();
  if (g_acbe_hdr && g_acbe_hdr->magic == 0x41434245u && g_acbe_hdr->setup_fn) {
    g_acbe_hdr->setup_fn();
  }
}
void loop() { if (g_acbe_hdr && g_acbe_hdr->loop_fn) g_acbe_hdr->loop_fn(); }
`

const dynSplitBLEStubBody = `#include <Arduino.h>
#include <Wire.h>
#include <SPI.h>
#include <Preferences.h>
#include <esp_timer.h>
#include <esp_sleep.h>
#include <esp_task_wdt.h>
#include <time.h>
#include <unistd.h>
#include <string.h>
#include <stdio.h>
#include <stdlib.h>
#include <strings.h>
#include <stdint.h>
#include <ctype.h>
struct AcbeUserHeader {
  uint32_t magic;
  void (*setup_fn)(void);
  void (*loop_fn)(void);
  const uint8_t *data_load;
  uint8_t *data_start;
  uint8_t *data_end;
  void (**init_start)(void);
  void (**init_end)(void);
};
extern "C" alignas(16) uint8_t __acbe_user_ram[32768];
alignas(16) uint8_t __acbe_user_ram[32768];
extern "C" volatile uint32_t __acbe_user_hdr_addr = 0xDEADBEEFu;
static volatile int __acbe_never_true = 0;
extern "C" __attribute__((noinline, used)) void __acbe_keep_refs() {
  if (__acbe_never_true == 1234567) {
    __acbe_user_ram[0] = 1;
    char sb[24]; int si = __acbe_never_true; const char * volatile sp = "1"; uint8_t tb[2] = {0, 0};
    sprintf(sb, "%d", si); snprintf(sb, sizeof(sb), "%d", si);
    (void)atoi(sp); (void)atol(sp); (void)atof(sp); (void)strtol(sp, nullptr, 10); (void)strtoul(sp, nullptr, 10);
    (void)strtok(sb, ","); (void)strrchr(sp, '1'); (void)strstr(sp, "1"); (void)strcasecmp(sp, "1"); (void)abs(si); (void)labs((long)si);
    Serial.begin(115200); Serial.print("a"); Serial.print(si); Serial.print((long)si, 10); Serial.print(1.5, 2);
    Serial.println("a"); Serial.println(si); Serial.println(); Serial.printf("%d %s\n", si, sb);
    Serial.available(); Serial.read(); Serial.write((uint8_t)1); Serial.write((const uint8_t*)sb, 1);
    String s("x"); s += String(123); s += String(1.5f); s.toInt(); s.toFloat();
    Wire.begin(); Wire.setClock(400000); Wire.beginTransmission(0x40); Wire.write((uint8_t)1); Wire.write((const uint8_t*)tb, 1);
    Wire.endTransmission(); Wire.endTransmission(false); Wire.requestFrom(0x40, 1); Wire.available(); Wire.read(); Wire.flush();
    SPI.begin(); SPI.beginTransaction(SPISettings(1000000, MSBFIRST, SPI_MODE0)); SPI.transfer(0); SPI.transfer((void*)tb, (uint32_t)2);
    SPI.transfer16(0); SPI.write(0); SPI.write16(0); SPI.writeBytes((const uint8_t*)"a", 1); SPI.endTransaction(); SPI.end();
    Preferences p; p.begin("a", false); p.getInt("k", 0); p.putInt("k", 1); p.end();
    pinMode(2, OUTPUT); digitalWrite(2, HIGH); digitalRead(2); analogWrite(2, 128);
#if !defined(CONFIG_IDF_TARGET_ESP32S3) && !defined(CONFIG_IDF_TARGET_ESP32C6)
    analogRead(0); analogReadMilliVolts(0);
#endif
    attachInterrupt(0, nullptr, RISING); attachInterruptArg(0, nullptr, nullptr, RISING); detachInterrupt(0); ledcAttach(2, 5000, 8); ledcWrite(2, 128); tone(2, 440, 10); noTone(2);
    delay(1); delayMicroseconds(1); millis(); micros();
    (void)esp_timer_is_active((esp_timer_handle_t)nullptr); (void)esp_timer_restart((esp_timer_handle_t)nullptr, 1000);
    (void)esp_sleep_enable_timer_wakeup(1000); (void)esp_light_sleep_start(); esp_deep_sleep(1000);
    (void)esp_task_wdt_delete(nullptr); (void)esp_task_wdt_status(nullptr);
    (void)ESP.getFreeHeap(); (void)ESP.getEfuseMac(); (void)ESP.getChipModel(); ESP.restart();
    struct timespec __acbe_ts = {}; (void)clock_gettime(CLOCK_MONOTONIC, &__acbe_ts); (void)sleep(0); (void)usleep(0);
    randomSeed((unsigned long)si); (void)random((long)(si + 10)); srand((unsigned int)si); (void)rand();
    static volatile uint32_t __acbe_au32 = 0; uint32_t __acbe_exp = 0; (void)__atomic_compare_exchange_n(&__acbe_au32, &__acbe_exp, 1u, false, __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST); (void)__atomic_fetch_add(&__acbe_au32, 1u, __ATOMIC_SEQ_CST);
    void *m = operator new(16); operator delete(m);
    char * volatile __acbe_arr = new char[8]; operator delete[](__acbe_arr, (size_t)8);
    char * volatile __acbe_arr2 = new char[8]; operator delete[](__acbe_arr2);
  }
}
static const AcbeUserHeader *g_acbe_hdr = nullptr;
static bool g_acbe_user_inited = false;
static void __acbe_init_user_once() {
  if (g_acbe_user_inited) return;
  g_acbe_user_inited = true;
  const AcbeUserHeader *hdr = reinterpret_cast<const AcbeUserHeader *>(static_cast<uintptr_t>(__acbe_user_hdr_addr));
  g_acbe_hdr = hdr;
  if (hdr && hdr->magic == 0x41434245u) {
    size_t dlen = static_cast<size_t>(hdr->data_end - hdr->data_start);
    if (dlen > 0) memcpy(hdr->data_start, hdr->data_load, dlen);
    for (void (**fn)(void) = hdr->init_start; fn < hdr->init_end; ++fn) { if (*fn) (*fn)(); }
  }
}
__attribute__((constructor(65535))) static void __acbe_early_user_init() {
  __acbe_init_user_once();
}
void setup() {
  __acbe_keep_refs();
  __acbe_init_user_once();
  if (g_acbe_hdr && g_acbe_hdr->magic == 0x41434245u && g_acbe_hdr->setup_fn) {
    g_acbe_hdr->setup_fn();
  }
}
void loop() { if (g_acbe_hdr && g_acbe_hdr->loop_fn) g_acbe_hdr->loop_fn(); }
`
