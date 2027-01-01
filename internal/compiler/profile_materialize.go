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
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler/cache"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler/templates"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

// dynamicProfileKey computes a deterministic, environment-sensitive cache key for a custom FullFQBN.
func (r *Runner) dynamicProfileKey(baseProf *FastPathProfile, baseDir string, validated *boards.NormalizedInput) string {
	h := sha256.New()
	digest, _ := r.environment.Load(validated.Spec.BaseFQBN)
	fmt.Fprintf(h, "dyn_v3|%v|%s|%s|", digest, templates.Digest, baseDir)
	fmt.Fprintf(h, "%s|%s\n", validated.FullFQBN, profileCompileSignature(baseProf))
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
	key := r.dynamicProfileKey(baseProf, r.cfg.BaseDir, validated)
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
	touchCache(profPath)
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
			exclude["core:WiFi"] = true
			exclude["core:Network"] = true
		case "CDCOnBoot", "USBMode", "MSCOnBoot", "DFUOnBoot":
			// Exclude every bundled core library whose .c/.cpp references USB macros or global Serial/HWCDC
			// (audited across both Arduino-ESP32 3.3.13 and 4.0.0 libraries/).
			for _, dir := range []string{
				"ESP32", "USB", "Console", "BLE", "WiFi", "ArduinoOTA",
				"BluetoothSerial", "DNSServer", "ESP_HostedOTA", "ESP_NOW",
				"Matter", "OpenThread", "PPP", "RainMaker", "Zigbee",
			} {
				exclude["core:"+dir] = true
			}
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

	key := r.dynamicProfileKey(baseProf, r.cfg.BaseDir, validated)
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

var profileQueue = make(chan struct{}, 8)

// TriggerDynamicProfileWarmup asynchronously materializes a FastPathProfile for a custom
// BoardOptions FQBN so all subsequent compiles for that FQBN execute on Fast-Path.
func (r *Runner) TriggerDynamicProfileWarmup(validated *boards.NormalizedInput) {
	if validated == nil || len(validated.BoardOptions) == 0 || !r.cfg.EnableFastPath || cache.Pressure(r.cfg.BaseDir) {
		return
	}
	select {
	case profileQueue <- struct{}{}:
	default:
		return
	}
	unlock, ok := r.pinWarmup()
	if !ok {
		<-profileQueue
		return
	}
	r.bgWG.Add(1)
	go func() {
		defer r.bgWG.Done()
		defer unlock()
		defer func() { <-profileQueue }()
		bgWarmupExecMu.Lock()
		defer bgWarmupExecMu.Unlock()
		if !r.waitForIdle() {
			return
		}
		baseProf, err := loadFastPathProfile(r.cfg.BaseDir, validated.Spec)
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
		defer cancel()
		r.EnsureDynamicFastPathProfile(ctx, baseProf, validated)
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
	baseProf, err := loadFastPathProfile(r.cfg.BaseDir, validated.Spec)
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
	key := r.dynamicProfileKey(baseProf, r.cfg.BaseDir, validated)
	finalDir := filepath.Join(profilesRoot, key)
	if _, err := os.Stat(filepath.Join(finalDir, "profile.json")); err == nil {
		return nil
	}

	if r.restorePreset(validated.Spec.Chip, key, finalDir) {
		return nil
	}

	// Fast path for proven pure-macro ESP32 options (CPUFreq, LoopCore, EventsCore, CDCOnBoot,
	// USBMode, MSCOnBoot, DFUOnBoot) — or pure-macro options layered over a cached SDK dynamic
	// profile (e.g. PSRAM=opi + CPUFreq=160). Recompiles ONLY the 1-9 affected core .c/.cpp
	// files in parallel and updates core.a via `ar rcs` (~0.6-1.5s vs ~30s full arduino-cli).
	// Strictly fail-closed: any ambiguity falls through to full arduino-cli materialization.
	if derived, ok := r.tryDeriveIncrementalCoreProfile(ctx, baseProf, validated, profilesRoot, key, finalDir); ok && derived != nil {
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

	matJobs := runtime.NumCPU()
	if matJobs < 2 {
		matJobs = 2
	}
	if matJobs > 4 {
		matJobs = 4
	}
	if r.cfg.CompileJobs > matJobs {
		matJobs = r.cfg.CompileJobs
	}
	cpuQuota := 200
	if runtime.NumCPU() >= 4 {
		cpuQuota = 300
	}
	if r.cfg.Sandbox.Background {
		matJobs = 1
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
		CPUQuotaPct: cpuQuota,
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

// pureMacroOverrideFlag maps verified pure-macro ESP32 board options (identical in both
// Arduino-ESP32 3.3.13 and 4.0.0 boards.txt, changing ONLY -D defines and -DARDUINO_FQBN,
// never SDK directories, linker scripts, or codegen flags) to their exact compiler macro.
func pureMacroOverrideFlag(key, val string) (macroName, macroVal string, ok bool) {
	switch key {
	case "PartitionScheme":
		return "ARDUINO_PARTITION_" + partitionName(val), "1", true
	case "CPUFreq":
		mhz, err := strconv.Atoi(val)
		if err != nil || mhz <= 0 {
			return "", "", false
		}
		return "F_CPU", strconv.Itoa(mhz) + "000000L", true
	case "LoopCore":
		if val == "0" || val == "1" {
			return "ARDUINO_RUNNING_CORE", val, true
		}
	case "EventsCore":
		if val == "0" || val == "1" {
			return "ARDUINO_EVENT_RUNNING_CORE", val, true
		}
	case "CDCOnBoot":
		switch val {
		case "default":
			return "ARDUINO_USB_CDC_ON_BOOT", "0", true
		case "cdc":
			return "ARDUINO_USB_CDC_ON_BOOT", "1", true
		}
	case "USBMode":
		switch val {
		case "hwcdc":
			return "ARDUINO_USB_MODE", "1", true
		case "default":
			return "ARDUINO_USB_MODE", "0", true
		}
	case "MSCOnBoot":
		switch val {
		case "default":
			return "ARDUINO_USB_MSC_ON_BOOT", "0", true
		case "msc":
			return "ARDUINO_USB_MSC_ON_BOOT", "1", true
		}
	case "DFUOnBoot":
		switch val {
		case "default":
			return "ARDUINO_USB_DFU_ON_BOOT", "0", true
		case "dfu":
			return "ARDUINO_USB_DFU_ON_BOOT", "1", true
		}
	case "DebugLevel":
		switch val {
		case "none":
			return "CORE_DEBUG_LEVEL", "0", true
		case "error":
			return "CORE_DEBUG_LEVEL", "1", true
		case "warn":
			return "CORE_DEBUG_LEVEL", "2", true
		case "info":
			return "CORE_DEBUG_LEVEL", "3", true
		case "debug":
			return "CORE_DEBUG_LEVEL", "4", true
		case "verbose":
			return "CORE_DEBUG_LEVEL", "5", true
		}
	}
	return "", "", false
}

// splitSDKAndMacroOpts separates SDK/codegen-changing options (PSRAM, ZigbeeMode, MatterNetwork,
// S3 FlashMode=dio/opi, AVR cpu) from pure-macro options (CPUFreq, LoopCore, EventsCore,
// CDCOnBoot, USBMode, MSCOnBoot, DFUOnBoot, DebugLevel).
func splitSDKAndMacroOpts(opts map[string]string) (sdkOpts, macroOpts map[string]string) {
	sdkOpts = make(map[string]string)
	macroOpts = make(map[string]string)
	for k, v := range opts {
		if k == "FlashSize" && opts["PartitionScheme"] != "" {
			continue // only needed for the full CLI seed; applied at packaging
		}
		if _, _, ok := pureMacroOverrideFlag(k, v); ok {
			macroOpts[k] = v
		} else {
			sdkOpts[k] = v
		}
	}
	return sdkOpts, macroOpts
}

// patchMacroCompilerArgs updates -D<MACRO>=<VAL> and -DARDUINO_FQBN="<fullFQBN>" in-place,
// inserting any missing overrides deterministically before input/output placeholders.
func patchMacroCompilerArgs(args []string, overrides map[string]string, fullFQBN string) []string {
	if len(args) == 0 {
		return nil
	}
	want := make(map[string]string, len(overrides)+1)
	for k, v := range overrides {
		want[k] = v
	}
	if fullFQBN != "" {
		want["ARDUINO_FQBN"] = `"` + fullFQBN + `"`
	}
	seen := make(map[string]bool, len(want))
	out := make([]string, 0, len(args)+len(want))
	for _, a := range args {
		if strings.HasPrefix(a, "-D") && len(a) > 2 {
			body := a[2:]
			name := body
			if eq := strings.IndexByte(body, '='); eq >= 0 {
				name = body[:eq]
			}
			if val, ok := want[name]; ok {
				out = append(out, "-D"+name+"="+val)
				seen[name] = true
				continue
			}
		}
		out = append(out, a)
	}
	var missing []string
	for k := range want {
		if !seen[k] {
			missing = append(missing, k)
		}
	}
	if len(missing) == 0 {
		return out
	}
	sort.Strings(missing)
	extra := make([]string, 0, len(missing))
	for _, k := range missing {
		extra = append(extra, "-D"+k+"="+want[k])
	}
	insertAt := len(out)
	for i, a := range out {
		if a == "{{SKETCH_CPP}}" || a == "{{SRC_FILE}}" || a == "-o" || a == "-c" {
			insertAt = i
			break
		}
	}
	res := make([]string, 0, len(out)+len(extra))
	res = append(res, out[:insertAt]...)
	res = append(res, extra...)
	res = append(res, out[insertAt:]...)
	return res
}

func patchDefinesList(baseDefs []string, overrides map[string]string, fullFQBN string) []string {
	want := make(map[string]string, len(overrides)+1)
	for k, v := range overrides {
		want[k] = v
	}
	if fullFQBN != "" {
		want["ARDUINO_FQBN"] = `"` + fullFQBN + `"`
	}
	seen := make(map[string]bool, len(baseDefs)+len(want))
	out := make([]string, 0, len(baseDefs)+len(want))
	for _, d := range baseDefs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		name := d
		if eq := strings.IndexByte(d, '='); eq >= 0 {
			name = d[:eq]
		}
		if _, replaced := want[name]; replaced {
			continue
		}
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	for k, v := range want {
		entry := k + "=" + v
		if !seen[entry] {
			seen[entry] = true
			out = append(out, entry)
		}
	}
	sort.Strings(out)
	return out
}

func locateESP32CoreSourceDir(baseDir, platSubdir string) string {
	platParent := filepath.Join(baseDir, platSubdir)
	entries, err := os.ReadDir(platParent)
	if err != nil {
		return ""
	}
	var vers []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			vers = append(vers, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(vers)))
	for _, ver := range vers {
		cand := filepath.Join(platParent, ver, "cores", "esp32")
		if st, err := os.Stat(filepath.Join(cand, "Arduino.h")); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

// findAffectedCoreSources computes the conservative set of core source files under coreDir
// affected by changedMacros (via direct reference or transitive header inclusion).
// Returns (nil, false) fail-closed if duplicate basenames exist or any member in archiveMembers
// cannot be mapped back to coreDir.
func findAffectedCoreSources(coreDir string, changedMacros []string, archiveMembers map[string]bool) ([]string, bool) {
	if coreDir == "" || len(archiveMembers) == 0 {
		return nil, false
	}
	headers := make(map[string]string)
	sources := make(map[string]string)
	srcByObj := make(map[string]string)
	dupBase := false
	err := filepath.WalkDir(coreDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		ext := filepath.Ext(name)
		switch ext {
		case ".h", ".hpp":
			raw, rerr := os.ReadFile(path)
			if rerr != nil {
				return rerr
			}
			headers[name] = string(raw)
		case ".c", ".cpp", ".S":
			objName := name + ".o"
			if _, exists := srcByObj[objName]; exists {
				dupBase = true
				return nil
			}
			raw, rerr := os.ReadFile(path)
			if rerr != nil {
				return rerr
			}
			sources[path] = string(raw)
			srcByObj[objName] = path
		}
		return nil
	})
	if err != nil || dupBase {
		return nil, false
	}
	// Fail-closed: every member in core.a must correspond to an audited source under coreDir.
	for member := range archiveMembers {
		if _, ok := srcByObj[member]; !ok {
			return nil, false
		}
	}

	tokenSet := map[string]bool{"ARDUINO_FQBN": true}
	usbMacroChanged := false
	debugMacroChanged := false
	for _, m := range changedMacros {
		tokenSet[m] = true
		if m == "F_CPU" {
			tokenSet["clockCycles"] = true
		}
		if m == "CORE_DEBUG_LEVEL" {
			debugMacroChanged = true
		}
		switch m {
		case "ARDUINO_USB_CDC_ON_BOOT", "ARDUINO_USB_MODE", "ARDUINO_USB_MSC_ON_BOOT", "ARDUINO_USB_DFU_ON_BOOT":
			usbMacroChanged = true
		}
	}
	if usbMacroChanged {
		// Arduino.h includes HardwareSerial.h which defines Serial/Serial0/USBSerial/HWCDCSerial;
		// matching those identifiers catches any core TU that accesses Serial solely via Arduino.h.
		for _, sym := range []string{"Serial", "Serial0", "USBSerial", "HWCDCSerial", "FirmwareMSC"} {
			tokenSet[sym] = true
		}
	}
	if debugMacroChanged {
		// esp32-hal-log.h expands log_e/log_w/log_i/log_d/log_v/log_n/isr_log_* based on CORE_DEBUG_LEVEL.
		for _, sym := range []string{
			"CORE_DEBUG_LEVEL", "log_e", "log_w", "log_i", "log_d", "log_v", "log_n",
			"isr_log_e", "isr_log_w", "isr_log_i", "isr_log_d", "isr_log_v",
			"ARDUHAL_LOG", "ESP_LOG", "CONFIG_LOG_DEFAULT_LEVEL",
		} {
			tokenSet[sym] = true
		}
	}
	tokens := make([]string, 0, len(tokenSet))
	for t := range tokenSet {
		tokens = append(tokens, t)
	}
	hasAnyToken := func(txt string) bool {
		for _, t := range tokens {
			if strings.Contains(txt, t) {
				return true
			}
		}
		return false
	}

	// Exclude umbrella headers (Arduino.h, esp32-hal.h) from header-closure seeding because
	// esp32-hal.h only carries fallback #ifndef guards and Arduino.h is included everywhere.
	skipHdr := map[string]bool{"Arduino.h": true, "esp32-hal.h": true}
	affectedHdrs := make(map[string]bool)
	for hName, txt := range headers {
		if skipHdr[hName] {
			continue
		}
		if hasAnyToken(txt) {
			affectedHdrs[hName] = true
		}
	}
	// Transitive closure across core headers
	for {
		changed := false
		for hName, txt := range headers {
			if skipHdr[hName] || affectedHdrs[hName] {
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

	var affected []string
	for srcPath, txt := range sources {
		objName := filepath.Base(srcPath) + ".o"
		if !archiveMembers[objName] {
			continue
		}
		matched := hasAnyToken(txt)
		if !matched {
			for _, m := range includeDirectiveRe.FindAllStringSubmatch(txt, -1) {
				incBase := filepath.Base(strings.ReplaceAll(strings.TrimSpace(m[2]), "\\", "/"))
				if affectedHdrs[incBase] {
					matched = true
					break
				}
			}
		}
		if matched {
			affected = append(affected, srcPath)
		}
	}
	sort.Strings(affected)
	return affected, true
}

func (r *Runner) tryDeriveIncrementalCoreProfile(
	ctx context.Context,
	baseProf *FastPathProfile,
	validated *boards.NormalizedInput,
	profilesRoot, key, finalDir string,
) (*FastPathProfile, bool) {
	if baseProf == nil || validated == nil || baseProf.SchemaVersion < 2 || boards.IsAVRChip(validated.Spec.Chip) {
		return nil, false
	}
	sdkOpts, macroOpts := splitSDKAndMacroOpts(validated.BoardOptions)
	if len(macroOpts) == 0 {
		return nil, false
	}

	parentProf := baseProf
	if len(sdkOpts) > 0 {
		sdkInput, err := boards.ValidateAndNormalize(validated.Spec.BaseFQBN, sdkOpts, "", validated.Files)
		if err != nil {
			return nil, false
		}
		sdkProf, _, ok := r.loadDynamicFastPathProfile(baseProf, sdkInput)
		if !ok || sdkProf == nil {
			// Parent SDK dynamic profile not cached yet: let full arduino-cli build directly once.
			return nil, false
		}
		parentProf = sdkProf
	}
	if parentProf.ARBin == "" || parentProf.CompilerBin == "" || len(parentProf.CompileArgs) == 0 || len(parentProf.LinkArgs) == 0 {
		return nil, false
	}

	parentCoreA := ""
	coreAIdx := -1
	for i, a := range parentProf.LinkArgs {
		if strings.HasSuffix(filepath.ToSlash(a), "/core.a") && !strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "@") {
			parentCoreA = a
			coreAIdx = i
			break
		}
	}
	if parentCoreA == "" || coreAIdx < 0 {
		return nil, false
	}
	if st, err := os.Stat(parentCoreA); err != nil || st.Size() == 0 {
		return nil, false
	}

	// Read exact archive member list from parent core.a (<2ms)
	arOut, err := exec.CommandContext(ctx, parentProf.ARBin, "t", parentCoreA).Output()
	if err != nil {
		return nil, false
	}
	archiveMembers := make(map[string]bool)
	for _, line := range strings.Split(string(arOut), "\n") {
		m := strings.TrimSpace(line)
		if m != "" {
			archiveMembers[m] = true
		}
	}
	if len(archiveMembers) == 0 {
		return nil, false
	}

	coreDir := locateESP32CoreSourceDir(r.cfg.BaseDir, validated.Spec.PlatSubdir)
	if coreDir == "" {
		return nil, false
	}

	overrides := make(map[string]string, len(macroOpts))
	changedMacros := make([]string, 0, len(macroOpts))
	if macroOpts["PartitionScheme"] != "" {
		if !partitionProfileMatches(parentProf, "default") {
			return nil, false
		}
		// Work on a copy: the default profile is shared by concurrent jobs.
		copyProf := *parentProf
		copyProf.CompileArgs = withoutPartition(parentProf.CompileArgs)
		copyProf.CCompileArgs = withoutPartition(parentProf.CCompileArgs)
		copyProf.SCompileArgs = withoutPartition(parentProf.SCompileArgs)
		copyProf.Defines = withoutPartition(parentProf.Defines)
		parentProf = &copyProf
		changedMacros = append(changedMacros, "ARDUINO_PARTITION_default", "ARDUINO_FQBN")
	}
	for k, v := range macroOpts {
		mName, mVal, ok := pureMacroOverrideFlag(k, v)
		if !ok {
			return nil, false
		}
		overrides[mName] = mVal
		changedMacros = append(changedMacros, mName)
	}
	sort.Strings(changedMacros)

	affected, ok := findAffectedCoreSources(coreDir, changedMacros, archiveMembers)
	maxAffected := 25
	if _, hasDebug := macroOpts["DebugLevel"]; hasDebug {
		// DebugLevel changes CORE_DEBUG_LEVEL across ~35-50 core TUs; compiling them directly
		// in parallel (~4-6s) is still ~10x faster than full arduino-cli seed compilation (~60s).
		maxAffected = len(archiveMembers)
	}
	if !ok || (len(affected) == 0 && macroOpts["PartitionScheme"] == "") || len(affected) > maxAffected {
		return nil, false
	}

	// Patch compiler recipes (keeping parent's readable @... paths for the sandbox build step)
	buildCPPArgs := patchMacroCompilerArgs(parentProf.CompileArgs, overrides, validated.FullFQBN)
	buildCArgs := patchMacroCompilerArgs(parentProf.CCompileArgs, overrides, validated.FullFQBN)
	buildSArgs := patchMacroCompilerArgs(parentProf.SCompileArgs, overrides, validated.FullFQBN)

	randID := randomHex(6)
	workJobID := "dyninc-" + randID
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

	var compileUnits []compileUnitCmd
	var objPaths []string
	for _, srcPath := range affected {
		baseName := filepath.Base(srcPath)
		objWork := workOutDir + "/" + baseName + ".o"
		objPaths = append(objPaths, objWork)

		var bin string
		var templateArgs []string
		switch filepath.Ext(baseName) {
		case ".cpp":
			bin = parentProf.CompilerBin
			templateArgs = buildCPPArgs
		case ".c":
			bin = parentProf.CCompilerBin
			templateArgs = buildCArgs
		case ".S":
			bin = parentProf.SCompilerBin
			templateArgs = buildSArgs
		default:
			return nil, false
		}
		if bin == "" || len(templateArgs) == 0 {
			return nil, false
		}
		repl := map[string]string{
			"{{SKETCH_DIR}}": workOutDir,
			"{{OUT_DIR}}":    workOutDir,
			"{{SKETCH_CPP}}": srcPath,
			"{{SRC_FILE}}":   srcPath,
			"{{SKETCH_OBJ}}": objWork,
			"{{OBJ_FILE}}":   objWork,
		}
		args := make([]string, 0, len(templateArgs)+1)
		for _, a := range templateArgs {
			if a == "-I{{SKETCH_DIR}}" {
				continue
			}
			v := a
			for rk, rv := range repl {
				if strings.Contains(v, rk) {
					v = strings.ReplaceAll(v, rk, rv)
				}
			}
			args = append(args, v)
		}
		args = prependPipeFlag(args)
		compileUnits = append(compileUnits, compileUnitCmd{
			SourcePath: srcPath,
			Command:    formatShellCmd(bin, args),
		})
	}

	deriveWorkers, deriveCPUQuota := r.parallelCompileBudget(len(compileUnits))
	var script strings.Builder
	script.WriteString("#!/bin/sh\nset -e\n")
	if err := emitParallelCompileCommands(&script, workJobDir, workRoot, "core", compileUnits, deriveWorkers); err != nil {
		return nil, false
	}
	workCoreA := workOutDir + "/core.a"
	fmt.Fprintf(&script, "cp %s %s\nchmod 644 %s\n", shellSingleQuote(parentCoreA), shellSingleQuote(workCoreA), shellSingleQuote(workCoreA))
	arArgs := append([]string{"rcs", workCoreA}, objPaths...)
	script.WriteString(formatShellCmd(parentProf.ARBin, arArgs))
	script.WriteByte('\n')

	scriptHost := filepath.Join(workJobDir, "derive_core.sh")
	if err := os.WriteFile(scriptHost, []byte(script.String()), 0o755); err != nil {
		return nil, false
	}

	cpuQuota := deriveCPUQuota
	if cpuQuota < 200 {
		cpuQuota = 200
	}
	limits := resolveLimits(validated.Spec, sandbox.Limits{
		CPUQuotaPct: cpuQuota,
		Timeout:     60 * time.Second,
		MaxLogBytes: 512 * 1024,
	}, 512*1024)
	var extraBinds []string
	if cacheRoot, needsBind := r.resolveRuntimeCacheRoot(); needsBind && cacheRoot != "" {
		extraBinds = append(extraBinds, cacheRoot)
	}
	execRes := r.cfg.Sandbox.Run(ctx, sandbox.ExecRequest{
		JobID:        workJobID,
		JobDir:       workJobDir,
		Binary:       "/bin/sh",
		Args:         []string{filepath.ToSlash(filepath.Join(workRoot, "derive_core.sh"))},
		ExtraROBinds: extraBinds,
		Limits:       limits,
	})
	if execRes.Err != nil {
		return nil, false
	}

	builtCoreA := filepath.Join(outDir, "core.a")
	if st, err := os.Stat(builtCoreA); err != nil || st.Size() == 0 {
		return nil, false
	}

	// Stage self-contained profile directory
	stageDir := filepath.Join(profilesRoot, ".stage_"+key+"_"+randID)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return nil, false
	}
	defer os.RemoveAll(stageDir)

	if err := copyFileExact(builtCoreA, filepath.Join(stageDir, "core.a")); err != nil {
		return nil, false
	}
	blDst := filepath.Join(finalDir, "bootloader.bin")
	partDst := filepath.Join(finalDir, "partitions.bin")
	if parentProf.BootloaderPath == "" || parentProf.PartitionsPath == "" {
		return nil, false
	}
	if err := copyFileExact(parentProf.BootloaderPath, filepath.Join(stageDir, "bootloader.bin")); err != nil {
		return nil, false
	}
	if err := copyFileExact(parentProf.PartitionsPath, filepath.Join(stageDir, "partitions.bin")); err != nil {
		return nil, false
	}

	// Copy any @-file residing inside profilesRoot into stageDir so each dynamic profile is self-contained.
	cleanProfilesRoot := filepath.Clean(profilesRoot) + string(filepath.Separator)
	copiedAt := make(map[string]string)
	rewriteAtFiles := func(args []string) ([]string, error) {
		if len(args) == 0 {
			return nil, nil
		}
		out := make([]string, len(args))
		for i, a := range args {
			if strings.HasPrefix(a, "@") && len(a) > 1 {
				srcP := filepath.Clean(a[1:])
				if strings.HasPrefix(srcP, cleanProfilesRoot) {
					if mapped, ok := copiedAt[srcP]; ok {
						out[i] = "@" + mapped
						continue
					}
					baseName := filepath.Base(srcP)
					if err := copyFileExact(srcP, filepath.Join(stageDir, baseName)); err != nil {
						return nil, err
					}
					mapped := filepath.Join(finalDir, baseName)
					copiedAt[srcP] = mapped
					out[i] = "@" + mapped
					continue
				}
			}
			out[i] = a
		}
		return out, nil
	}

	finalCPPArgs, err := rewriteAtFiles(buildCPPArgs)
	if err != nil {
		return nil, false
	}
	finalCArgs, err := rewriteAtFiles(buildCArgs)
	if err != nil {
		return nil, false
	}
	finalSArgs, err := rewriteAtFiles(buildSArgs)
	if err != nil {
		return nil, false
	}
	finalLinkArgs, err := rewriteAtFiles(parentProf.LinkArgs)
	if err != nil {
		return nil, false
	}
	finalLinkArgs[coreAIdx] = filepath.Join(finalDir, "core.a")

	// Fail-closed self-check: zero ephemeral workRoot/workJobDir paths may leak into profile.json
	for _, list := range [][]string{finalCPPArgs, finalCArgs, finalSArgs, finalLinkArgs} {
		for _, tok := range list {
			if strings.Contains(tok, workRoot) || strings.Contains(tok, workJobDir) || strings.Contains(tok, "/../") {
				return nil, false
			}
		}
	}

	derived := &FastPathProfile{
		SchemaVersion:     2,
		Chip:              validated.Spec.Chip,
		BaseFQBN:          validated.Spec.BaseFQBN,
		FullFQBN:          validated.FullFQBN,
		CompilerBin:       parentProf.CompilerBin,
		CompileArgs:       finalCPPArgs,
		CCompilerBin:      parentProf.CCompilerBin,
		CCompileArgs:      finalCArgs,
		SCompilerBin:      parentProf.SCompilerBin,
		SCompileArgs:      finalSArgs,
		ARBin:             parentProf.ARBin,
		CTagsBin:          parentProf.CTagsBin,
		LinkerBin:         parentProf.LinkerBin,
		LinkArgs:          finalLinkArgs,
		BootloaderPath:    blDst,
		BootloaderOffset:  parentProf.BootloaderOffset,
		PartitionsPath:    partDst,
		PartitionsOffset:  parentProf.PartitionsOffset,
		BootApp0Path:      parentProf.BootApp0Path,
		BootApp0Offset:    parentProf.BootApp0Offset,
		AppOffset:         parentProf.AppOffset,
		SDKDir:            parentProf.SDKDir,
		PartitionsDir:     parentProf.PartitionsDir,
		BootMode:          parentProf.BootMode,
		BootFreq:          parentProf.BootFreq,
		FlashMode:         parentProf.FlashMode,
		FlashFreq:         parentProf.FlashFreq,
		FlashSize:         parentProf.FlashSize,
		FlashMaxBytes:     parentProf.FlashMaxBytes,
		RAMMaxBytes:       parentProf.RAMMaxBytes,
		SystemIncludeDirs: append([]string(nil), parentProf.SystemIncludeDirs...),
		Defines:           patchDefinesList(parentProf.Defines, overrides, validated.FullFQBN),
	}

	profBytes, err := json.MarshalIndent(derived, "", "  ")
	if err != nil {
		return nil, false
	}
	if err := os.WriteFile(filepath.Join(stageDir, "profile.json"), profBytes, 0o644); err != nil {
		return nil, false
	}
	if err := os.Rename(stageDir, finalDir); err != nil {
		if _, statErr := os.Stat(filepath.Join(finalDir, "profile.json")); statErr == nil {
			return derived, true
		}
		return nil, false
	}
	return derived, true
}
