package compiler

import (
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

// FastPathProfile holds an offline-captured, BoM-v3-audited direct compilation recipe
// for a single board target (bypassing arduino-cli startup and multi-round gcc -E discovery).
type FastPathProfile struct {
	SchemaVersion       int      `json:"schema_version"`
	Chip                string   `json:"chip"`
	BaseFQBN            string   `json:"base_fqbn"`
	CompilerBin         string   `json:"compiler_bin"`
	CompileArgs         []string `json:"compile_args"`
	PCHHeader           string   `json:"pch_header,omitempty"`
	PCHTriggerHeaders   []string `json:"pch_trigger_headers,omitempty"`
	LinkerBin           string   `json:"linker_bin"`
	LinkArgs            []string `json:"link_args"`
	ObjcopyBin          string   `json:"objcopy_bin,omitempty"`
	ObjcopyArgs         []string `json:"objcopy_args,omitempty"`
	BootloaderPath      string   `json:"bootloader_path,omitempty"`
	BootloaderOffset    int      `json:"bootloader_offset,omitempty"`
	PartitionsPath      string   `json:"partitions_path,omitempty"`
	PartitionsOffset    int      `json:"partitions_offset,omitempty"`
	BootApp0Path        string   `json:"boot_app0_path,omitempty"`
	BootApp0Offset      int      `json:"boot_app0_offset,omitempty"`
	AppOffset           int      `json:"app_offset,omitempty"`
	FlashMaxBytes       int64    `json:"flash_max_bytes,omitempty"`
	RAMMaxBytes         int64    `json:"ram_max_bytes,omitempty"`
	AllowedAngleHeaders []string `json:"allowed_angle_headers"`
}

func loadFastPathProfile(baseDir, chip string) (*FastPathProfile, error) {
	profPath := filepath.Join(baseDir, "precompiled-cores", "fastpath", chip, "profile.json")
	raw, err := os.ReadFile(profPath)
	if err != nil {
		return nil, err
	}
	var p FastPathProfile
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("parse fastpath profile %s: %w", profPath, err)
	}
	if p.SchemaVersion != 1 || p.Chip != chip || p.CompilerBin == "" || p.LinkerBin == "" {
		return nil, fmt.Errorf("incomplete fastpath profile %s", profPath)
	}
	return &p, nil
}

var includeDirectiveRe = regexp.MustCompile(`(?m)^\s*#\s*include\s*([<"])([^>"]+)[>"]`)

var safeSDKHeaderPrefixes = []string{
	"avr/", "util/", "sys/",
	"esp_", "freertos/", "driver/", "soc/", "hal/", "lwip/", "mbedtls/", "rom/",
}

// stripCComments removes // and /* */ comments while preserving newlines so commented-out
// #include lines do not trigger false fast-path rejections.
func stripCComments(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	n := len(src)
	inStr := byte(0)
	for i := 0; i < n; i++ {
		c := src[i]
		if inStr != 0 {
			b.WriteByte(c)
			if c == '\\' && i+1 < n {
				i++
				b.WriteByte(src[i])
			} else if c == inStr {
				inStr = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inStr = c
			b.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < n && src[i+1] == '/' {
			for i < n && src[i] != '\n' {
				i++
			}
			if i < n {
				b.WriteByte('\n')
			}
			continue
		}
		if c == '/' && i+1 < n && src[i+1] == '*' {
			i += 2
			for i+1 < n && !(src[i] == '*' && src[i+1] == '/') {
				if src[i] == '\n' {
					b.WriteByte('\n')
				}
				i++
			}
			i++
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// checkFastPathEligibility returns (eligible, useCompositePCH).
// Any custom board options, extra .c/.cpp translation units, or non-allowlisted #include
// headers safely return (false, false) so Runner falls back transparently to arduino-cli.
func checkFastPathEligibility(in *boards.NormalizedInput, prof *FastPathProfile) (eligible bool, usePCH bool) {
	if in == nil || prof == nil || len(in.BoardOptions) > 0 {
		return false, false
	}
	if in.Spec.BaseFQBN != prof.BaseFQBN {
		return false, false
	}

	// Only single sketch.ino + optional local .h/.hpp headers use fast-path;
	// multi-.c/.cpp sketches fall back to arduino-cli cleanly.
	for name := range in.Files {
		if name == "sketch.ino" {
			continue
		}
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".h" && ext != ".hpp" {
			return false, false
		}
	}

	allowed := make(map[string]bool, len(prof.AllowedAngleHeaders))
	for _, h := range prof.AllowedAngleHeaders {
		allowed[h] = true
	}
	pchTriggers := make(map[string]bool, len(prof.PCHTriggerHeaders))
	for _, h := range prof.PCHTriggerHeaders {
		pchTriggers[h] = true
	}

	for _, content := range in.Files {
		cleaned := stripCComments(content)
		matches := includeDirectiveRe.FindAllStringSubmatch(cleaned, -1)
		for _, m := range matches {
			delim, hdr := m[1], strings.TrimSpace(m[2])
			if delim == `"` {
				if _, isLocal := in.Files[hdr]; isLocal {
					continue
				}
			}
			if pchTriggers[hdr] {
				usePCH = true
			}
			if allowed[hdr] {
				continue
			}
			prefixOK := false
			for _, pfx := range safeSDKHeaderPrefixes {
				if strings.HasPrefix(hdr, pfx) {
					prefixOK = true
					break
				}
			}
			if !prefixOK {
				return false, false
			}
		}
	}
	return true, usePCH
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func formatShellCmd(bin string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, shellSingleQuote(bin))
	for _, a := range args {
		parts = append(parts, shellSingleQuote(a))
	}
	return strings.Join(parts, " ")
}

func expandProfileArgs(args []string, repl map[string]string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		v := a
		for k, val := range repl {
			if strings.Contains(v, k) {
				v = strings.ReplaceAll(v, k, val)
			}
		}
		out[i] = v
	}
	return out
}

func prepareSketchCPP(sketchCode string) string {
	cleaned := stripCComments(sketchCode)
	hasArduinoH := false
	for _, m := range includeDirectiveRe.FindAllStringSubmatch(cleaned, -1) {
		if strings.TrimSpace(m[2]) == "Arduino.h" {
			hasArduinoH = true
			break
		}
	}
	if hasArduinoH {
		return sketchCode
	}
	return "#include <Arduino.h>\n#line 1 \"sketch.ino\"\n" + sketchCode
}

// parseELFMemoryUsage computes flash and static RAM usage directly from the compiled ELF
// without spawning an external avr-size or esptool process.
func parseELFMemoryUsage(chip, elfPath string, flashMax, ramMax int64) MemoryUsage {
	u := MemoryUsage{
		FlashMaxBytes: flashMax,
		RAMMaxBytes:   ramMax,
	}
	ef, err := elf.Open(elfPath)
	if err != nil {
		return u
	}
	defer ef.Close()

	if chip == "avr" {
		for _, sec := range ef.Sections {
			if (sec.Flags & elf.SHF_ALLOC) == 0 {
				continue
			}
			switch sec.Name {
			case ".text", ".data", ".bootloader":
				u.FlashBytes += int64(sec.Size)
			}
			switch sec.Name {
			case ".data", ".bss", ".noinit":
				u.RAMBytes += int64(sec.Size)
			}
		}
		return u
	}

	// ESP32 / S3 / C3: sum flash-mapped + IRAM/DRAM allocatable sections
	spec, ok := espChipImageSpecs[chip]
	if !ok {
		return u
	}
	for _, sec := range ef.Sections {
		if (sec.Flags&elf.SHF_ALLOC) == 0 || sec.Size == 0 {
			continue
		}
		addr := uint32(sec.Addr)
		if sec.Type != elf.SHT_NOBITS {
			u.FlashBytes += int64(sec.Size)
		}
		// DRAM static usage (not flash-mapped and not IRAM instruction regions)
		if !spec.isFlashMapped(addr) && addr < 0x40000000 {
			u.RAMBytes += int64(sec.Size)
		}
	}
	return u
}

// tryCompileFastPath attempts direct sandboxed compilation + linking + pure-Go image packing.
// Returns (output, true, nil) on fast-path success, or (nil, false, nil) when the caller
// should transparently fall back to standard arduino-cli (e.g., ineligible sketch, missing
// Arduino auto-prototypes, or syntax error needing standard arduino-cli diagnostics).
func (r *Runner) tryCompileFastPath(ctx context.Context, in CompileInput, validated *boards.NormalizedInput, jobDir, sketchDir, outDir string) (*CompileOutput, bool, error) {
	prof, err := loadFastPathProfile(r.cfg.BaseDir, validated.Spec.Chip)
	if err != nil {
		return nil, false, nil
	}
	eligible, usePCH := checkFastPathEligibility(validated, prof)
	if !eligible {
		return nil, false, nil
	}

	cppHostPath := filepath.Join(sketchDir, "sketch.ino.cpp")
	if err := os.WriteFile(cppHostPath, []byte(prepareSketchCPP(validated.Files["sketch.ino"])), 0o644); err != nil {
		return nil, false, nil
	}

	workRoot := r.cfg.Sandbox.WorkRoot(jobDir)
	workSketchDir := filepath.ToSlash(filepath.Join(workRoot, "sketch"))
	workOutDir := filepath.ToSlash(filepath.Join(workRoot, "out"))
	repl := map[string]string{
		"{{SKETCH_DIR}}": workSketchDir,
		"{{OUT_DIR}}":    workOutDir,
		"{{SKETCH_CPP}}": workSketchDir + "/sketch.ino.cpp",
		"{{SKETCH_OBJ}}": workOutDir + "/sketch.ino.cpp.o",
		"{{ELF}}":        workOutDir + "/sketch.ino.elf",
		"{{HEX}}":        workOutDir + "/sketch.ino.hex",
	}

	compArgs := expandProfileArgs(prof.CompileArgs, repl)
	if usePCH && prof.PCHHeader != "" {
		if _, statErr := os.Stat(prof.PCHHeader + ".gch"); statErr == nil {
			compArgs = append([]string{"-include", prof.PCHHeader}, compArgs...)
		}
	}
	linkArgs := expandProfileArgs(prof.LinkArgs, repl)

	// Run compile + link (+ AVR objcopy) inside ONE single bwrap + cgroup v2 sandbox invocation!
	var script strings.Builder
	script.WriteString("#!/bin/sh\nset -e\n")
	script.WriteString(formatShellCmd(prof.CompilerBin, compArgs))
	script.WriteByte('\n')
	script.WriteString(formatShellCmd(prof.LinkerBin, linkArgs))
	script.WriteByte('\n')
	if validated.Spec.Chip == "avr" && prof.ObjcopyBin != "" {
		ocArgs := expandProfileArgs(prof.ObjcopyArgs, repl)
		script.WriteString(formatShellCmd(prof.ObjcopyBin, ocArgs))
		script.WriteByte('\n')
	}

	scriptHostPath := filepath.Join(jobDir, "fastpath.sh")
	if err := os.WriteFile(scriptHostPath, []byte(script.String()), 0o755); err != nil {
		return nil, false, nil
	}

	t0 := time.Now()
	limits := resolveLimits(validated.Spec, in.Limits, r.cfg.MaxLogBytes)
	execRes := r.cfg.Sandbox.Run(ctx, sandbox.ExecRequest{
		JobID:     in.JobID,
		JobDir:    jobDir,
		Binary:    "/bin/sh",
		Args:      []string{filepath.ToSlash(filepath.Join(workRoot, "fastpath.sh"))},
		Limits:    limits,
		OnLogLine: in.OnLogLine,
	})
	if execRes.Err != nil {
		// If parent context cancelled or timed out, return error directly without fallback retry.
		if execRes.TimedOut || ctx.Err() != nil {
			return &CompileOutput{
				JobID:         in.JobID,
				FQBN:          validated.FullFQBN,
				CompileTime:   time.Since(t0),
				Logs:          execRes.Logs,
				LogTotalBytes: execRes.LogTotalBytes,
				LogTruncated:  execRes.LogTruncated,
				FastPath:      true,
			}, true, execRes.Err
		}
		// Compile/link failed (e.g. missing Arduino auto-prototype or syntax error):
		// transparently fall back to full arduino-cli!
		return nil, false, nil
	}

	elfHostPath := filepath.Join(outDir, "sketch.ino.elf")
	var fwBytes []byte
	var fwExt string
	if validated.Spec.Chip == "avr" {
		hexPath := filepath.Join(outDir, "sketch.ino.hex")
		b, err := os.ReadFile(hexPath)
		if err != nil || len(b) == 0 {
			return nil, false, nil
		}
		fwBytes = b
		fwExt = ".hex"
	} else {
		appBin, err := ConvertESP32ELFToAppBin(validated.Spec.Chip, elfHostPath)
		if err != nil {
			return nil, false, nil
		}
		blBytes, err := os.ReadFile(prof.BootloaderPath)
		if err != nil {
			return nil, false, nil
		}
		partBytes, err := os.ReadFile(prof.PartitionsPath)
		if err != nil {
			return nil, false, nil
		}
		app0Bytes, err := os.ReadFile(prof.BootApp0Path)
		if err != nil {
			return nil, false, nil
		}
		merged, err := MergeESP32Bin([]FlashSegment{
			{Offset: prof.BootloaderOffset, Data: blBytes},
			{Offset: prof.PartitionsOffset, Data: partBytes},
			{Offset: prof.BootApp0Offset, Data: app0Bytes},
			{Offset: prof.AppOffset, Data: appBin},
		})
		if err != nil {
			return nil, false, nil
		}
		fwBytes = merged
		fwExt = ".merged.bin"
	}

	sum := sha256.Sum256(fwBytes)
	usage := parseELFMemoryUsage(validated.Spec.Chip, elfHostPath, prof.FlashMaxBytes, prof.RAMMaxBytes)
	if in.OnLogLine != nil {
		in.OnLogLine(fmt.Sprintf("Fast-path compile+link+pack succeeded (%dms, %d bytes)", time.Since(t0).Milliseconds(), len(fwBytes)))
	}

	return &CompileOutput{
		JobID:         in.JobID,
		FQBN:          validated.FullFQBN,
		FirmwareName:  "firmware" + fwExt,
		FirmwareExt:   fwExt,
		FirmwareBytes: fwBytes,
		FirmwareSize:  int64(len(fwBytes)),
		SHA256:        hex.EncodeToString(sum[:]),
		CompileTime:   time.Since(t0),
		Usage:         usage,
		Logs:          execRes.Logs,
		LogTotalBytes: execRes.LogTotalBytes,
		LogTruncated:  execRes.LogTruncated,
		FastPath:      true,
	}, true, nil
}
