package boards

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// ArchPool identifies the isolated worker execution pool for a board family.
type ArchPool string

const (
	PoolAVR         ArchPool = "avr"
	PoolESP32Xtensa ArchPool = "esp32_xtensa"
	PoolESP32RISCV  ArchPool = "esp32_riscv"
)

// Spec defines a frozen, verified board target in the compatibility matrix.
type Spec struct {
	BaseFQBN          string   `json:"base_fqbn"`
	ArchPool          ArchPool `json:"arch_pool"`
	Chip              string   `json:"chip"`
	VariantName       string   `json:"variant_name"`
	Ext               string   `json:"ext"`
	PlatSubdir        string   `json:"plat_subdir"`
	SDKSubdir         string   `json:"sdk_subdir,omitempty"`
	CompilerSubdir    string   `json:"compiler_subdir"`
	CompilerBinName   string   `json:"compiler_bin_name"`
	LinkerBinName     string   `json:"linker_bin_name"`
	EsptoolSubdir     string   `json:"esptool_subdir,omitempty"`
	EsptoolBinName    string   `json:"esptool_bin_name,omitempty"`
	ObjcopyBinName    string   `json:"objcopy_bin_name,omitempty"`
	DefaultMemMaxMB   int      `json:"default_mem_max_mb"`
	DefaultCPUQuota   int      `json:"default_cpu_quota"`
	DefaultTasksMax   int      `json:"default_tasks_max"`
	DefaultTimeoutSec int      `json:"default_timeout_sec"`
}

// Frozen Phase-2/Phase-3A supported board matrix (AVR + ESP32/S3/C3).
var matrix = map[string]Spec{
	"arduino:avr:uno": {
		BaseFQBN:          "arduino:avr:uno",
		ArchPool:          PoolAVR,
		Chip:              "avr",
		VariantName:       "standard",
		Ext:               ".hex",
		PlatSubdir:        "data/packages/arduino/hardware/avr",
		CompilerSubdir:    "data/packages/arduino/tools/avr-gcc",
		CompilerBinName:   "avr-g++",
		LinkerBinName:     "avr-ld",
		ObjcopyBinName:    "avr-objcopy",
		DefaultMemMaxMB:   512,
		DefaultCPUQuota:   100,
		DefaultTasksMax:   64,
		DefaultTimeoutSec: 45,
	},
	"esp32:esp32:esp32": {
		BaseFQBN:          "esp32:esp32:esp32",
		ArchPool:          PoolESP32Xtensa,
		Chip:              "esp32",
		VariantName:       "esp32",
		Ext:               ".merged.bin",
		PlatSubdir:        "data/packages/esp32/hardware/esp32",
		SDKSubdir:         "data/packages/esp32/tools/esp32-libs",
		CompilerSubdir:    "data/packages/esp32/tools/esp-x32",
		CompilerBinName:   "xtensa-esp32-elf-g++",
		LinkerBinName:     "xtensa-esp32-elf-ld",
		EsptoolSubdir:     "data/packages/esp32/tools/esptool_py",
		EsptoolBinName:    "esptool",
		DefaultMemMaxMB:   1536,
		DefaultCPUQuota:   100,
		DefaultTasksMax:   64,
		DefaultTimeoutSec: 120,
	},
	"esp32:esp32:esp32s2": {
		BaseFQBN:          "esp32:esp32:esp32s2",
		ArchPool:          PoolESP32Xtensa,
		Chip:              "esp32s2",
		VariantName:       "esp32s2",
		Ext:               ".merged.bin",
		PlatSubdir:        "data/packages/esp32/hardware/esp32",
		SDKSubdir:         "data/packages/esp32/tools/esp32s2-libs",
		CompilerSubdir:    "data/packages/esp32/tools/esp-x32",
		CompilerBinName:   "xtensa-esp32s2-elf-g++",
		LinkerBinName:     "xtensa-esp32s2-elf-ld",
		EsptoolSubdir:     "data/packages/esp32/tools/esptool_py",
		EsptoolBinName:    "esptool",
		DefaultMemMaxMB:   1536,
		DefaultCPUQuota:   100,
		DefaultTasksMax:   64,
		DefaultTimeoutSec: 120,
	},
	"esp32:esp32:esp32s3": {
		BaseFQBN:          "esp32:esp32:esp32s3",
		ArchPool:          PoolESP32Xtensa,
		Chip:              "esp32s3",
		VariantName:       "esp32s3",
		Ext:               ".merged.bin",
		PlatSubdir:        "data/packages/esp32/hardware/esp32",
		SDKSubdir:         "data/packages/esp32/tools/esp32s3-libs",
		CompilerSubdir:    "data/packages/esp32/tools/esp-x32",
		CompilerBinName:   "xtensa-esp32s3-elf-g++",
		LinkerBinName:     "xtensa-esp32s3-elf-ld",
		EsptoolSubdir:     "data/packages/esp32/tools/esptool_py",
		EsptoolBinName:    "esptool",
		DefaultMemMaxMB:   1536,
		DefaultCPUQuota:   100,
		DefaultTasksMax:   64,
		DefaultTimeoutSec: 120,
	},
	"esp32:esp32:esp32c3": {
		BaseFQBN:          "esp32:esp32:esp32c3",
		ArchPool:          PoolESP32RISCV,
		Chip:              "esp32c3",
		VariantName:       "esp32c3",
		Ext:               ".merged.bin",
		PlatSubdir:        "data/packages/esp32/hardware/esp32",
		SDKSubdir:         "data/packages/esp32/tools/esp32c3-libs",
		CompilerSubdir:    "data/packages/esp32/tools/esp-rv32",
		CompilerBinName:   "riscv32-esp-elf-g++",
		LinkerBinName:     "riscv32-esp-elf-ld",
		EsptoolSubdir:     "data/packages/esp32/tools/esptool_py",
		EsptoolBinName:    "esptool",
		DefaultMemMaxMB:   1536,
		DefaultCPUQuota:   100,
		DefaultTasksMax:   64,
		DefaultTimeoutSec: 120,
	},
	"esp32:esp32:esp32c5": {
		BaseFQBN:          "esp32:esp32:esp32c5",
		ArchPool:          PoolESP32RISCV,
		Chip:              "esp32c5",
		VariantName:       "esp32c5",
		Ext:               ".merged.bin",
		PlatSubdir:        "data/packages/esp32/hardware/esp32",
		SDKSubdir:         "data/packages/esp32/tools/esp32c5-libs",
		CompilerSubdir:    "data/packages/esp32/tools/esp-rv32",
		CompilerBinName:   "riscv32-esp-elf-g++",
		LinkerBinName:     "riscv32-esp-elf-ld",
		EsptoolSubdir:     "data/packages/esp32/tools/esptool_py",
		EsptoolBinName:    "esptool",
		DefaultMemMaxMB:   1536,
		DefaultCPUQuota:   100,
		DefaultTasksMax:   64,
		DefaultTimeoutSec: 120,
	},
	"esp32:esp32:esp32c6": {
		BaseFQBN:          "esp32:esp32:esp32c6",
		ArchPool:          PoolESP32RISCV,
		Chip:              "esp32c6",
		VariantName:       "esp32c6",
		Ext:               ".merged.bin",
		PlatSubdir:        "data/packages/esp32/hardware/esp32",
		SDKSubdir:         "data/packages/esp32/tools/esp32c6-libs",
		CompilerSubdir:    "data/packages/esp32/tools/esp-rv32",
		CompilerBinName:   "riscv32-esp-elf-g++",
		LinkerBinName:     "riscv32-esp-elf-ld",
		EsptoolSubdir:     "data/packages/esp32/tools/esptool_py",
		EsptoolBinName:    "esptool",
		DefaultMemMaxMB:   1536,
		DefaultCPUQuota:   100,
		DefaultTasksMax:   64,
		DefaultTimeoutSec: 120,
	},
}

// Strict allowlist for optional FQBN board menu options.
var allowedOptionKeys = map[string]*regexp.Regexp{
	"PartitionScheme": regexp.MustCompile(`^[a-zA-Z0-9_]+$`),
	"FlashMode":       regexp.MustCompile(`^(qio|qio120|dio|qout|dout|opi)$`),
	"FlashFreq":       regexp.MustCompile(`^(40|80)$`),
	"FlashSize":       regexp.MustCompile(`^(2M|4M|8M|16M|32M)$`),
	"CPUFreq":         regexp.MustCompile(`^(80|160|240)$`),
	"PSRAM":           regexp.MustCompile(`^(disabled|enabled|opi|qspi)$`),
}

var allowedFileExt = map[string]bool{
	".ino": true,
	".c":   true,
	".cpp": true,
	".h":   true,
	".hpp": true,
}

var safeFileNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

const (
	MaxSourceFiles     = 20
	MaxTotalSourceSize = 512 * 1024 // 512 KiB
)

// Lookup returns a board Spec from the frozen compatibility matrix.
func Lookup(baseFQBN string) (Spec, bool) {
	s, ok := matrix[baseFQBN]
	return s, ok
}

// SupportedFQBNs returns all supported base FQBNs in deterministic sorted order.
func SupportedFQBNs() []string {
	out := make([]string, 0, len(matrix))
	for k := range matrix {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// NormalizedInput is a validated, canonicalized build request ready for BoM hashing and compilation.
type NormalizedInput struct {
	Spec         Spec
	FullFQBN     string
	BoardOptions map[string]string
	Files        map[string]string
}

// ValidateAndNormalize strictly validates FQBN, board options, and sketch source files.
func ValidateAndNormalize(baseFQBN string, opts map[string]string, code string, files map[string]string) (*NormalizedInput, error) {
	spec, ok := Lookup(baseFQBN)
	if !ok {
		return nil, fmt.Errorf("unsupported fqbn %q (supported: %s)", baseFQBN, strings.Join(SupportedFQBNs(), ", "))
	}

	normOpts := make(map[string]string, len(opts))
	fullFQBN := spec.BaseFQBN
	if len(opts) > 0 {
		if spec.ArchPool == PoolAVR {
			return nil, errors.New("board_options are not supported for arduino:avr:uno")
		}
		keys := make([]string, 0, len(opts))
		for k := range opts {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			val := opts[k]
			re, allowed := allowedOptionKeys[k]
			if !allowed || !re.MatchString(val) {
				return nil, fmt.Errorf("disallowed board_option %q=%q", k, val)
			}
			normOpts[k] = val
			parts = append(parts, k+"="+val)
		}
		fullFQBN = spec.BaseFQBN + ":" + strings.Join(parts, ",")
	}

	normFiles := make(map[string]string)
	if len(files) > 0 {
		if len(files) > MaxSourceFiles {
			return nil, fmt.Errorf("too many source files: %d (max %d)", len(files), MaxSourceFiles)
		}
		hasIno := false
		totalSize := 0
		for name, content := range files {
			if !safeFileNameRe.MatchString(name) || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
				return nil, fmt.Errorf("invalid source filename %q", name)
			}
			ext := strings.ToLower(filepath.Ext(name))
			if !allowedFileExt[ext] {
				return nil, fmt.Errorf("disallowed file extension in %q", name)
			}
			totalSize += len(content)
			if totalSize > MaxTotalSourceSize {
				return nil, fmt.Errorf("total source size exceeds %d bytes", MaxTotalSourceSize)
			}
			if name == "sketch.ino" {
				hasIno = true
			}
			normFiles[name] = content
		}
		if !hasIno {
			return nil, errors.New("multi-file request must contain sketch.ino")
		}
		if len(strings.TrimSpace(normFiles["sketch.ino"])) == 0 {
			return nil, errors.New("sketch.ino cannot be empty")
		}
	} else {
		if len(strings.TrimSpace(code)) == 0 {
			return nil, errors.New("empty sketch code")
		}
		if len(code) > MaxTotalSourceSize {
			return nil, fmt.Errorf("source size exceeds %d bytes", MaxTotalSourceSize)
		}
		normFiles["sketch.ino"] = code
	}

	return &NormalizedInput{
		Spec:         spec,
		FullFQBN:     fullFQBN,
		BoardOptions: normOpts,
		Files:        normFiles,
	}, nil
}
