package compiler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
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

// dynamicProfileKey computes a deterministic, environment-sensitive cache key for a custom FullFQBN.
func dynamicProfileKey(baseProf *FastPathProfile, baseDir string, validated *boards.NormalizedInput) string {
	h := sha256.New()
	fmt.Fprintf(h, "dyn_v2|%s|%s\n", validated.FullFQBN, profileCompileSignature(baseProf))
	// Also mix platform.txt & boards.txt mtime/size so platform edits invalidate dynamic profiles
	platParent := filepath.Join(baseDir, validated.Spec.PlatSubdir)
	if entries, err := os.ReadDir(platParent); err == nil {
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				for _, cfg := range []string{"boards.txt", "platform.txt", "platform.local.txt"} {
					if st, err := os.Stat(filepath.Join(platParent, e.Name(), cfg)); err == nil {
						fmt.Fprintf(h, "%s:%d:%d\n", cfg, st.Size(), st.ModTime().UnixNano())
					}
				}
			}
		}
	}
	return validated.Spec.Chip + "_" + hex.EncodeToString(h.Sum(nil))[:16]
}

// loadDynamicFastPathProfile returns a previously materialized profile for custom BoardOptions.
func (r *Runner) loadDynamicFastPathProfile(baseProf *FastPathProfile, validated *boards.NormalizedInput) (*FastPathProfile, string, bool) {
	if baseProf == nil || len(validated.BoardOptions) == 0 {
		return nil, "", false
	}
	cacheRoot, needsExtraBind := r.resolveRuntimeCacheRoot()
	key := dynamicProfileKey(baseProf, r.cfg.BaseDir, validated)
	profPath := filepath.Join(cacheRoot, "profiles", key, "profile.json")
	prof, err := loadFastPathProfileFromPath(profPath, validated.Spec.Chip)
	if err != nil {
		return nil, "", false
	}
	if prof.FullFQBN != validated.FullFQBN {
		return nil, "", false
	}
	if len(prof.PrecompiledLibs) == 0 && len(baseProf.PrecompiledLibs) > 0 {
		prof.PrecompiledLibs = inheritSafeBasePrecompiledLibs(baseProf, validated)
	}
	extraBind := ""
	if needsExtraBind {
		extraBind = cacheRoot
	}
	return prof, extraBind, true
}

// inheritSafeBasePrecompiledLibs safely reuses offline-precompiled bundled libraries from baseProf
// for dynamic BoardOptions profiles when compiler ABI and library-visible macros are unchanged.
func inheritSafeBasePrecompiledLibs(baseProf *FastPathProfile, validated *boards.NormalizedInput) map[string]PrecompiledLibEntry {
	if baseProf == nil || validated == nil || len(baseProf.PrecompiledLibs) == 0 {
		return nil
	}
	exclude := make(map[string]bool)
	for k, v := range validated.BoardOptions {
		switch k {
		case "DebugLevel", "ZigbeeMode", "MatterNetwork":
			// DebugLevel changes CORE_DEBUG_LEVEL across all libraries; Zigbee/Matter change SDK macros.
			return nil
		case "PSRAM":
			if validated.Spec.Chip == "esp32" && v == "enabled" {
				// Classic ESP32 PSRAM adds -mfix-esp32-psram-cache-issue codegen flags -> must recompile libs.
				return nil
			}
			exclude["core:Matter"] = true
		case "CDCOnBoot", "USBMode", "MSCOnBoot", "DFUOnBoot":
			exclude["core:ESP32"] = true
			exclude["core:USB"] = true
		case "EventsCore":
			exclude["core:Network"] = true
		case "CPUFreq", "LoopCore", "FlashMode":
			// Verified against ESP32 Core 4.0.0 libraries/: zero bundled libs reference F_CPU/ARDUINO_RUNNING_CORE.
		default:
			return nil
		}
	}
	out := make(map[string]PrecompiledLibEntry, len(baseProf.PrecompiledLibs))
	for k, entry := range baseProf.PrecompiledLibs {
		if exclude[k] {
			continue
		}
		out[k] = entry
	}
	return out
}

type profFlightCall struct {
	wg  sync.WaitGroup
	err error
}

var (
	profFlightMu    sync.Mutex
	profFlightCalls = make(map[string]*profFlightCall)
)

// EnsureDynamicFastPathProfile synchronously loads or singleflight-materializes a dynamic
// FastPathProfile for compile-affecting BoardOptions. Concurrent requests for the same custom
// config coalesce onto ONE single seed build (~20s) instead of stampeding arduino-cli!
func (r *Runner) EnsureDynamicFastPathProfile(ctx context.Context, baseProf *FastPathProfile, validated *boards.NormalizedInput) (*FastPathProfile, string, bool) {
	if baseProf == nil || validated == nil || len(validated.BoardOptions) == 0 {
		return nil, "", false
	}
	if prof, bind, ok := r.loadDynamicFastPathProfile(baseProf, validated); ok {
		return prof, bind, true
	}

	key := dynamicProfileKey(baseProf, r.cfg.BaseDir, validated)
	profFlightMu.Lock()
	if existing, exists := profFlightCalls[key]; exists {
		profFlightMu.Unlock()
		doneCh := make(chan struct{})
		go func() {
			existing.wg.Wait()
			close(doneCh)
		}()
		select {
		case <-doneCh:
			return r.loadDynamicFastPathProfile(baseProf, validated)
		case <-ctx.Done():
			return nil, "", false
		}
	}
	call := &profFlightCall{}
	call.wg.Add(1)
	profFlightCalls[key] = call
	profFlightMu.Unlock()

	defer func() {
		call.wg.Done()
		profFlightMu.Lock()
		delete(profFlightCalls, key)
		profFlightMu.Unlock()
	}()

	matCtx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()
	call.err = r.MaterializeDynamicProfile(matCtx, validated)
	if call.err != nil {
		return nil, "", false
	}
	return r.loadDynamicFastPathProfile(baseProf, validated)
}

// TriggerDynamicProfileWarmup asynchronously materializes a FastPathProfile for a custom
// BoardOptions FQBN so all subsequent compiles for that FQBN execute on Fast-Path.
func (r *Runner) TriggerDynamicProfileWarmup(validated *boards.NormalizedInput) {
	if validated == nil || len(validated.BoardOptions) == 0 || !r.cfg.EnableFastPath {
		return
	}
	baseProf, err := loadFastPathProfile(r.cfg.BaseDir, validated.Spec.Chip)
	if err != nil {
		return
	}
	key := dynamicProfileKey(baseProf, r.cfg.BaseDir, validated)

	profFlightMu.Lock()
	if _, exists := profFlightCalls[key]; exists {
		profFlightMu.Unlock()
		return
	}
	call := &profFlightCall{}
	call.wg.Add(1)
	profFlightCalls[key] = call
	profFlightMu.Unlock()

	r.bgWG.Add(1)
	go func() {
		defer r.bgWG.Done()
		defer func() {
			call.wg.Done()
			profFlightMu.Lock()
			delete(profFlightCalls, key)
			profFlightMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
		defer cancel()
		call.err = r.MaterializeDynamicProfile(ctx, validated)
	}()
}

// WaitPendingMaterializations waits for any background dynamic FQBN profile warm-up tasks to finish.
func (r *Runner) WaitPendingMaterializations() {
	r.bgWG.Wait()
}

// MaterializeDynamicProfile compiles a clean minimal multi-file seed for a custom BoardOptions
// FQBN via arduino-cli -v, extracts its exact C++/C/ASM/link/flash recipes + core.a + bootloader
// + partitions, verifies zero temp-path leakage, and atomically persists it into fastpath-runtime.
func (r *Runner) MaterializeDynamicProfile(ctx context.Context, validated *boards.NormalizedInput) error {
	if validated == nil || len(validated.BoardOptions) == 0 {
		return nil
	}
	baseProf, err := loadFastPathProfile(r.cfg.BaseDir, validated.Spec.Chip)
	if err != nil {
		return fmt.Errorf("load base profile for dynamic materialization: %w", err)
	}
	if _, _, ok := r.loadDynamicFastPathProfile(baseProf, validated); ok {
		return nil
	}

	cacheRoot, _ := r.resolveRuntimeCacheRoot()
	profilesRoot := filepath.Join(cacheRoot, "profiles")
	if err := os.MkdirAll(profilesRoot, 0o755); err != nil {
		return fmt.Errorf("create runtime profiles root: %w", err)
	}
	key := dynamicProfileKey(baseProf, r.cfg.BaseDir, validated)
	finalDir := filepath.Join(profilesRoot, key)
	if _, err := os.Stat(filepath.Join(finalDir, "profile.json")); err == nil {
		return nil
	}

	// Run clean minimal seed (sketch.ino + seed_c.c) in ephemeral tmpfs dir
	randID := randomHex(6)
	workJobID := "dynprof-" + randID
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

	sketchDir := filepath.Join(workJobDir, "sketch")
	cacheDir := filepath.Join(workJobDir, "cache")
	buildDir := filepath.Join(workJobDir, "build")
	outDir := filepath.Join(workJobDir, "out")
	for _, d := range []string{sketchDir, cacheDir, buildDir, outDir} {
		if err := os.Mkdir(d, 0o755); err != nil {
			return err
		}
	}

	const seedINO = "#include <Arduino.h>\nextern \"C\" int acbe_seed_c(int x);\nvoid setup(){Serial.begin(115200);Serial.println(acbe_seed_c(1));}\nvoid loop(){delay(100);}\n"
	const seedC = "int acbe_seed_c(int x){return x+1;}\n"
	if err := os.WriteFile(filepath.Join(sketchDir, "sketch.ino"), []byte(seedINO), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(sketchDir, "seed_c.c"), []byte(seedC), 0o644); err != nil {
		return err
	}

	workRoot := r.cfg.Sandbox.WorkRoot(workJobDir)
	cliCfg := RenderCLIConfig(r.cfg.BaseDir, workRoot)
	if err := os.WriteFile(filepath.Join(workJobDir, "arduino-cli.yaml"), []byte(cliCfg), 0o644); err != nil {
		return err
	}

	matJobs := 2
	if r.cfg.CompileJobs > matJobs {
		matJobs = r.cfg.CompileJobs
	}
	cliBin := filepath.Join(r.cfg.BaseDir, "bin", "arduino-cli")
	cliArgs := []string{
		"compile",
		"--config-file", filepath.Join(workRoot, "arduino-cli.yaml"),
		"--fqbn", validated.FullFQBN,
		"--jobs", strconv.Itoa(matJobs),
		"--build-path", filepath.Join(workRoot, "build"),
		"--output-dir", filepath.Join(workRoot, "out"),
		"--no-color", "-v",
		filepath.Join(workRoot, "sketch"),
	}
	limits := resolveLimits(validated.Spec, sandbox.Limits{
		CPUQuotaPct: 200,
		Timeout:     180 * time.Second,
		MaxLogBytes: 2 * 1024 * 1024,
	}, 2*1024*1024)
	execRes := r.cfg.Sandbox.Run(ctx, sandbox.ExecRequest{
		JobID:  workJobID,
		JobDir: workJobDir,
		Binary: cliBin,
		Args:   cliArgs,
		Limits: limits,
	})
	if execRes.Err != nil {
		return fmt.Errorf("dynamic profile seed compile failed for %s: %w", validated.FullFQBN, execRes.Err)
	}

	// Stage persistent profile directory
	stageDir := filepath.Join(profilesRoot, ".stage_"+key+"_"+randID)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(stageDir)

	prof, err := parseVerboseToDynamicProfile(execRes.Logs, workRoot, workJobDir, outDir, finalDir, stageDir, baseProf, validated)
	if err != nil {
		return err
	}

	// Fail-closed self-check: zero ephemeral workRoot or /tmp paths may leak into profile.json
	for _, list := range [][]string{prof.CompileArgs, prof.CCompileArgs, prof.LinkArgs} {
		for _, tok := range list {
			if strings.Contains(tok, workRoot) || strings.Contains(tok, workJobDir) || strings.Contains(tok, "/../") {
				return fmt.Errorf("fail-closed: leaked ephemeral path in dynamic profile %s: %s", validated.FullFQBN, tok)
			}
		}
	}

	profBytes, err := json.MarshalIndent(prof, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stageDir, "profile.json"), profBytes, 0o644); err != nil {
		return err
	}
	if err := os.Rename(stageDir, finalDir); err != nil {
		if _, statErr := os.Stat(filepath.Join(finalDir, "profile.json")); statErr == nil {
			return nil
		}
		return fmt.Errorf("persist dynamic profile %s: %w", validated.FullFQBN, err)
	}
	return nil
}

func parseVerboseToDynamicProfile(
	logs, workRoot, hostWorkDir, hostOutDir, finalDir, stageDir string,
	baseProf *FastPathProfile,
	validated *boards.NormalizedInput,
) (*FastPathProfile, error) {
	var cppCmd, cCmd, linkCmd, elf2ImgCmd, mergeBinCmd []string
	bootMode := baseProf.BootMode
	bootFreq := baseProf.BootFreq
	blElfRe := regexp.MustCompile(`bootloader_([a-z0-9]+)_([0-9]+m)\.elf`)

	for _, rawLine := range strings.Split(logs, "\n") {
		line := strings.TrimSpace(rawLine)
		if m := blElfRe.FindStringSubmatch(line); len(m) == 3 {
			bootMode = m[1]
			bootFreq = m[2]
		}
		if !strings.HasPrefix(line, "/") && !strings.HasPrefix(line, `"`) {
			continue
		}
		parts := splitShellWords(line)
		if len(parts) < 3 {
			continue
		}
		exe := filepath.Base(parts[0])
		hasCFlag := containsStr(parts, "-c")
		if strings.HasSuffix(exe, "g++") && hasCFlag && containsSubstr(parts, "sketch.ino.cpp.o") {
			cppCmd = parts
		} else if strings.HasSuffix(exe, "gcc") && hasCFlag && containsSubstr(parts, "seed_c.c.o") {
			cCmd = parts
		} else if (exe == "avr-gcc" || strings.HasSuffix(exe, "g++")) && !hasCFlag && containsSubstr(parts, "sketch.ino.elf") {
			linkCmd = parts
		} else if strings.Contains(exe, "esptool") && containsStr(parts, "elf2image") && containsSubstr(parts, "sketch.ino.elf") {
			elf2ImgCmd = parts
		} else if strings.Contains(exe, "esptool") && (containsStr(parts, "merge-bin") || containsStr(parts, "merge_bin")) {
			mergeBinCmd = parts
		}
	}
	if len(cppCmd) == 0 || len(linkCmd) == 0 {
		return nil, fmt.Errorf("failed to capture compile/link commands from arduino-cli -v for %s", validated.FullFQBN)
	}

	mapWorkToHost := func(p string) string {
		if strings.HasPrefix(p, workRoot+"/") {
			return filepath.Join(hostWorkDir, filepath.FromSlash(strings.TrimPrefix(p, workRoot+"/")))
		}
		return p
	}

	normalizeCompile := func(cmd []string, srcSuffix, objSuffix string) ([]string, error) {
		var out []string
		skip := false
		for _, a := range cmd[1:] {
			if skip {
				skip = false
				continue
			}
			if a == "-MMD" {
				continue
			}
			if a == "-o" {
				out = append(out, "-o", "{{OBJ_FILE}}")
				skip = true
				continue
			}
			if strings.HasSuffix(a, srcSuffix) {
				out = append(out, "{{SRC_FILE}}")
				continue
			}
			if strings.HasPrefix(a, "-I") && (strings.Contains(a, workRoot) || strings.Contains(a, hostWorkDir) || strings.HasPrefix(a, "-I/tmp/")) {
				continue
			}
			if strings.HasPrefix(a, "@") && (strings.Contains(a, workRoot) || strings.Contains(a, hostWorkDir) || strings.HasPrefix(a, "@/tmp/")) {
				hostSrc := mapWorkToHost(a[1:])
				baseName := filepath.Base(hostSrc)
				dstStage := filepath.Join(stageDir, baseName)
				dstFinal := filepath.Join(finalDir, baseName)
				if _, err := os.Stat(hostSrc); err == nil {
					if err := copyFileExact(hostSrc, dstStage); err != nil {
						return nil, err
					}
				} else {
					if err := os.WriteFile(dstStage, nil, 0o644); err != nil {
						return nil, err
					}
				}
				out = append(out, "@"+dstFinal)
				continue
			}
			if strings.Contains(a, "..") {
				if realP, err := filepath.EvalSymlinks(a); err == nil {
					a = realP
				}
			}
			out = append(out, a)
		}
		return append([]string{"-I{{SKETCH_DIR}}"}, out...), nil
	}

	normCPP, err := normalizeCompile(cppCmd, "sketch.ino.cpp", "sketch.ino.cpp.o")
	if err != nil {
		return nil, err
	}
	var normC []string
	cBin := baseProf.CCompilerBin
	if len(cCmd) > 0 {
		cBin = cCmd[0]
		normC, err = normalizeCompile(cCmd, "seed_c.c", "seed_c.c.o")
		if err != nil {
			return nil, err
		}
	} else {
		normC = append([]string(nil), baseProf.CCompileArgs...)
	}

	// Normalize link args & persist core.a and @link_libs.txt inside stageDir/finalDir
	var normLink []string
	skip := false
	insertedSketchObjs := false
	insertedPreLibs := false
	for _, a := range linkCmd[1:] {
		if skip {
			skip = false
			continue
		}
		if a == "-o" {
			normLink = append(normLink, "-o", "{{ELF}}")
			skip = true
			continue
		}
		if strings.HasSuffix(a, "sketch.ino.cpp.o") || strings.HasSuffix(a, "seed_c.c.o") {
			if !insertedSketchObjs {
				normLink = append(normLink, "{{SKETCH_OBJS}}", "{{LIB_OBJS}}")
				insertedSketchObjs = true
			}
			continue
		}
		if strings.HasPrefix(a, "-Wl,-Map=") || strings.HasSuffix(a, ".map") {
			continue
		}
		if strings.HasPrefix(a, "-L") && (strings.Contains(a, workRoot) || strings.Contains(a, hostWorkDir) || strings.HasPrefix(a, "-L/tmp/")) {
			normLink = append(normLink, "-L{{OUT_DIR}}")
			continue
		}
		if strings.HasPrefix(a, "@") && (strings.Contains(a, workRoot) || strings.Contains(a, hostWorkDir) || strings.HasPrefix(a, "@/tmp/")) {
			hostSrc := mapWorkToHost(a[1:])
			baseName := filepath.Base(hostSrc)
			if err := copyFileExact(hostSrc, filepath.Join(stageDir, baseName)); err != nil {
				return nil, err
			}
			normLink = append(normLink, "@"+filepath.Join(finalDir, baseName))
			continue
		}
		if strings.HasSuffix(a, "/core.a") && (strings.Contains(a, workRoot) || strings.Contains(a, hostWorkDir) || strings.HasPrefix(a, "/tmp/")) {
			hostSrc := mapWorkToHost(a)
			if err := copyFileExact(hostSrc, filepath.Join(stageDir, "core.a")); err != nil {
				return nil, err
			}
			normLink = append(normLink, filepath.Join(finalDir, "core.a"))
			continue
		}
		if a == "-Wl,--end-group" && !insertedPreLibs {
			normLink = append(normLink, "{{PRECOMPILED_LIB_FLAGS}}", a)
			insertedPreLibs = true
			continue
		}
		if strings.Contains(a, "..") {
			if realP, err := filepath.EvalSymlinks(a); err == nil {
				a = realP
			}
		}
		normLink = append(normLink, a)
	}
	if !insertedPreLibs {
		normLink = append(normLink, "{{PRECOMPILED_LIB_FLAGS}}")
	}

	// Copy bootloader.bin & partitions.bin from hostOutDir (ESP32 only)
	isAVR := boards.IsAVRChip(validated.Spec.Chip)
	blDst := ""
	partDst := ""
	var objcopyBin string
	var objcopyArgs []string
	sCompileArgs := append([]string(nil), baseProf.SCompileArgs...)
	if isAVR {
		objcopyBin = baseProf.ObjcopyBin
		objcopyArgs = append([]string(nil), baseProf.ObjcopyArgs...)
		// Keep assembly compiler -mmcu= synchronized with dynamic AVR cpu selection (e.g. atmega168/atmega1280).
		dynMCU := ""
		for _, a := range normC {
			if strings.HasPrefix(a, "-mmcu=") {
				dynMCU = a
				break
			}
		}
		if dynMCU != "" {
			for i, a := range sCompileArgs {
				if strings.HasPrefix(a, "-mmcu=") {
					sCompileArgs[i] = dynMCU
				}
			}
		}
	} else {
		blDst = filepath.Join(finalDir, "bootloader.bin")
		partDst = filepath.Join(finalDir, "partitions.bin")
		if err := copyFileExact(filepath.Join(hostOutDir, "sketch.ino.bootloader.bin"), filepath.Join(stageDir, "bootloader.bin")); err != nil {
			return nil, fmt.Errorf("copy dynamic bootloader.bin: %w", err)
		}
		if err := copyFileExact(filepath.Join(hostOutDir, "sketch.ino.partitions.bin"), filepath.Join(stageDir, "partitions.bin")); err != nil {
			return nil, fmt.Errorf("copy dynamic partitions.bin: %w", err)
		}
	}

	// Parse flash_mode / flash_freq / flash_size from esptool elf2image
	flashMode := baseProf.FlashMode
	flashFreq := baseProf.FlashFreq
	flashSize := baseProf.FlashSize
	for i := 0; i+1 < len(elf2ImgCmd); i++ {
		switch elf2ImgCmd[i] {
		case "--flash-mode", "--flash_mode":
			flashMode = elf2ImgCmd[i+1]
		case "--flash-freq", "--flash_freq":
			flashFreq = elf2ImgCmd[i+1]
		case "--flash-size", "--flash_size":
			flashSize = elf2ImgCmd[i+1]
		}
	}

	// Parse flash offsets from esptool merge-bin if present
	blOff := baseProf.BootloaderOffset
	partOff := baseProf.PartitionsOffset
	app0Off := baseProf.BootApp0Offset
	appOff := baseProf.AppOffset
	for i := 0; i+1 < len(mergeBinCmd); i++ {
		if strings.HasPrefix(mergeBinCmd[i], "0x") || strings.HasPrefix(mergeBinCmd[i], "0X") {
			val, err := strconv.ParseInt(mergeBinCmd[i][2:], 16, 32)
			if err != nil {
				continue
			}
			f := mergeBinCmd[i+1]
			switch {
			case strings.HasSuffix(f, "bootloader.bin"):
				blOff = int(val)
			case strings.HasSuffix(f, "partitions.bin"):
				partOff = int(val)
			case strings.HasSuffix(f, "boot_app0.bin"):
				app0Off = int(val)
			case strings.HasSuffix(f, "sketch.ino.bin"):
				appOff = int(val)
			}
		}
	}

	usage := parseMemoryUsage(logs)
	flashMax := usage.FlashMaxBytes
	if flashMax == 0 {
		flashMax = baseProf.FlashMaxBytes
	}
	ramMax := usage.RAMMaxBytes
	if ramMax == 0 {
		ramMax = baseProf.RAMMaxBytes
	}

	// Collect system include dirs & defines from normCPP + baseProf
	sysInc := collectIncludeDirsFromArgs(normCPP, baseProf.SystemIncludeDirs)
	var baseDefs []string
	if !isAVR {
		baseDefs = baseProf.Defines
	}
	defs := collectDefinesFromArgs(normCPP, baseDefs)

	return &FastPathProfile{
		SchemaVersion:     2,
		Chip:              validated.Spec.Chip,
		BaseFQBN:          validated.Spec.BaseFQBN,
		FullFQBN:          validated.FullFQBN,
		CompilerBin:       cppCmd[0],
		CompileArgs:       normCPP,
		CCompilerBin:      cBin,
		CCompileArgs:      normC,
		SCompilerBin:      baseProf.SCompilerBin,
		SCompileArgs:      sCompileArgs,
		ARBin:             baseProf.ARBin,
		CTagsBin:          baseProf.CTagsBin,
		LinkerBin:         linkCmd[0],
		LinkArgs:          normLink,
		ObjcopyBin:        objcopyBin,
		ObjcopyArgs:       objcopyArgs,
		BootloaderPath:    blDst,
		BootloaderOffset:  blOff,
		PartitionsPath:    partDst,
		PartitionsOffset:  partOff,
		BootApp0Path:      baseProf.BootApp0Path,
		BootApp0Offset:    app0Off,
		AppOffset:         appOff,
		SDKDir:            baseProf.SDKDir,
		PartitionsDir:     baseProf.PartitionsDir,
		BootMode:          bootMode,
		BootFreq:          bootFreq,
		FlashMode:         flashMode,
		FlashFreq:         flashFreq,
		FlashSize:         flashSize,
		FlashMaxBytes:     flashMax,
		RAMMaxBytes:       ramMax,
		SystemIncludeDirs: sysInc,
		Defines:           defs,
	}, nil
}

func collectIncludeDirsFromArgs(args, baseDirs []string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" || strings.Contains(d, "{{") || seen[d] {
			return
		}
		seen[d] = true
		out = append(out, d)
	}
	for _, d := range baseDirs {
		add(d)
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-I") && len(a) > 2 {
			add(a[2:])
		} else if a == "-I" && i+1 < len(args) {
			add(args[i+1])
			i++
		}
	}
	return out
}

func collectDefinesFromArgs(args, baseDefs []string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" || seen[d] {
			return
		}
		seen[d] = true
		out = append(out, d)
	}
	for _, d := range baseDefs {
		add(d)
	}
	for _, a := range args {
		if strings.HasPrefix(a, "-D") && len(a) > 2 {
			add(a[2:])
		}
	}
	sort.Strings(out)
	return out
}

func containsStr(slice []string, target string) bool {
	for _, s := range slice {
		if s == target {
			return true
		}
	}
	return false
}

func containsSubstr(slice []string, sub string) bool {
	for _, s := range slice {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// splitShellWords parses a POSIX shell-quoted command line emitted by arduino-cli -v.
func splitShellWords(line string) []string {
	var out []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	hasToken := false

	for i := 0; i < len(line); i++ {
		c := line[i]
		if inSingle {
			if c == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		if inDouble {
			if c == '"' {
				inDouble = false
			} else if c == '\\' && i+1 < len(line) {
				i++
				cur.WriteByte(line[i])
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		switch c {
		case '\'':
			inSingle = true
			hasToken = true
		case '"':
			inDouble = true
			hasToken = true
		case '\\':
			if i+1 < len(line) {
				i++
				cur.WriteByte(line[i])
				hasToken = true
			}
		case ' ', '\t', '\r':
			if hasToken {
				out = append(out, cur.String())
				cur.Reset()
				hasToken = false
			}
		default:
			cur.WriteByte(c)
			hasToken = true
		}
	}
	if hasToken {
		out = append(out, cur.String())
	}
	return out
}

// QueryCompilerDefaultIncludes runs `<g++> -E -x c++ - -v` if needed for tests.
var includeSearchLineRe = regexp.MustCompile(`^\s*(/\S+)\s*$`)

func queryCompilerIncludeDirs(compilerBin string) []string {
	cmd := exec.Command(compilerBin, "-E", "-x", "c++", "/dev/null", "-v")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil
	}
	var dirs []string
	inList := false
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, "#include <...> search starts here:") {
			inList = true
			continue
		}
		if inList {
			if strings.Contains(line, "End of search list") {
				break
			}
			if m := includeSearchLineRe.FindStringSubmatch(line); len(m) == 2 {
				if realP, err := filepath.EvalSymlinks(m[1]); err == nil {
					dirs = append(dirs, realP)
				} else {
					dirs = append(dirs, filepath.Clean(m[1]))
				}
			}
		}
	}
	return dirs
}
