package compiler

import (
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler/templates"
	"log"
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
	unpin       func()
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
	dynSplitFailedKeys = make(map[string]time.Time)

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
	unlock, ok := task.runner.pinWarmup()
	if !ok {
		return false
	}
	task.unpin = unlock
	dynSplitWarmupOnce.Do(func() {
		dynSplitWarmupCh = make(chan *dynSplitWarmupTask, 16)
		go func() {
			for t := range dynSplitWarmupCh {
				func() {
					defer t.runner.bgWG.Done()
					defer t.unpin()
					bgWarmupExecMu.Lock()
					defer bgWarmupExecMu.Unlock()
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
					defer cancel()
					if !t.runner.waitForIdle() {
						dynSplitFlightMu.Lock()
						delete(dynSplitInFlight, dynamicProfileSplitRoot(t.prof)+"|"+t.tier)
						dynSplitFlightMu.Unlock()
						return
					}
					if err := t.runner.BuildDynamicSplitLinkBase(ctx, t.baseProf, t.prof, t.spec, t.compileOpts, t.tier, t.reg); err != nil {
						log.Printf("split warmup failed chip=%s tier=%s (%T)", t.spec.Chip, t.tier, err)
					}
				}()
			}
		}()
	})
	task.runner.bgWG.Add(1)
	select {
	case dynSplitWarmupCh <- task:
		return true
	default:
		task.unpin()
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
	if _, err := loadSplitLinkBaseEntryFromDir(splitRoot, spec.Chip, tier); err == nil {
		return
	}
	key := splitRoot + "|" + tier
	dynSplitFlightMu.Lock()
	if dynSplitInFlight[key] || time.Now().Before(dynSplitFailedKeys[key]) {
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
			stubBody:    templates.CoreStubBody,
			objLibs:     []string{"Wire", "SPI", "FS", "SPIFFS", "Preferences", "EEPROM", "Hash"},
			keepSymLibs: []string{"Preferences", "FS", "Wire", "SPI", "EEPROM", "Hash"},
			keepExclude: []string{"HMAC", "PBKDF2", "SHA2", "SHA3"},
			iramMax:     0x2000,
		}, true
	case "wifi":
		return dynSplitTierSpec{
			stubBody:    templates.WiFiStubBody,
			objLibs:     []string{"WebServer", "FS", "Wire", "SPI", "Preferences", "Hash"},
			preLibs:     []string{"WiFi", "Network", "HTTPClient", "NetworkClientSecure"},
			keepSymLibs: []string{"Preferences", "FS", "Wire", "SPI", "Hash", "Network"},
			keepExclude: []string{"HMAC", "PBKDF2", "SHA2", "SHA3", "NetworkManager"},
			iramMax:     0x2000,
		}, true
	case "ble":
		return dynSplitTierSpec{
			stubBody:    templates.BLEStubBody,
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
			if len(dynSplitFailedKeys) >= 512 {
				clear(dynSplitFailedKeys)
			}
			dynSplitFailedKeys[key] = time.Now().Add(time.Minute)
		}
		dynSplitFlightMu.Unlock()
	}()

	if !canBuildDynamicSplitLink(spec, compileOpts, tier) || splitRoot == "" || prof == nil || baseProf == nil {
		return fmt.Errorf("dynamic splitlink ineligible for %s/%s", spec.Chip, tier)
	}
	finalDir := filepath.Join(splitRoot, tier)
	if needed, e := prepareSplitRebuild(splitRoot, spec.Chip, tier); e != nil || !needed {
		return e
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
	if err := os.WriteFile(filepath.Join(workJobDir, "overlay_entry.cpp"), []byte(templates.OverlayEntrySrc), 0o644); err != nil {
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
	if err := sealSplitBase(stageDir); err != nil {
		return err
	}
	if err := os.Rename(stageDir, finalDir); err != nil {
		if _, stErr := loadSplitLinkBaseEntryFromDir(splitRoot, spec.Chip, tier); stErr == nil {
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
