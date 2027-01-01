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
	PoolSTM32       ArchPool = "stm32"
	BluePillF103C8           = "STMicroelectronics:stm32:GenF1"
	STM32Core                = "2.12.0"
	Leonardo                 = "arduino:avr:leonardo"
	Micro                    = "arduino:avr:micro"
	ProMini                  = "arduino:avr:pro"
)

func (p ArchPool) IsESP32() bool { return p == PoolESP32Xtensa || p == PoolESP32RISCV }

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

func IsAVR32U4(fqbn string) bool { return fqbn == Leonardo || fqbn == Micro }

func avrBoard(fqbn, variant string) Spec {
	return Spec{
		BaseFQBN: fqbn, ArchPool: PoolAVR, Chip: "avr_" + strings.TrimPrefix(fqbn, "arduino:avr:"), VariantName: variant, Ext: ".hex",
		PlatSubdir: "data/packages/arduino/hardware/avr", CompilerSubdir: "data/packages/arduino/tools/avr-gcc",
		CompilerBinName: "avr-g++", LinkerBinName: "avr-ld", ObjcopyBinName: "avr-objcopy",
		DefaultMemMaxMB: 512, DefaultCPUQuota: 200, DefaultTasksMax: 64, DefaultTimeoutSec: 45,
	}
}

// Only the SDK and compiler are shared with the generic ESP32 targets.
var espModels = map[string]struct{ chip, variant, name string }{
	"esp32:esp32:esp32cam":            {"esp32", "esp32", "AI Thinker ESP32-CAM"},
	"esp32:esp32:esp32doit-devkit-v1": {"esp32", "doitESP32devkitV1", "DOIT ESP32 DEVKIT V1"},
	"esp32:esp32:nodemcu-32s":         {"esp32", "nodemcu-32s", "NodeMCU-32S"},
	"esp32:esp32:lolin32":             {"esp32", "lolin32", "WEMOS LOLIN32"},
	"esp32:esp32:esp32wrover":         {"esp32", "esp32", "ESP32 Wrover Module"},
	"esp32:esp32:XIAO_ESP32C3":        {"esp32c3", "XIAO_ESP32C3", "Seeed XIAO ESP32C3"},
	"esp32:esp32:XIAO_ESP32S3":        {"esp32s3", "XIAO_ESP32S3", "Seeed XIAO ESP32S3"},
	"esp32:esp32:XIAO_ESP32C6":        {"esp32c6", "XIAO_ESP32C6", "Seeed XIAO ESP32C6"},
}

func init() {
	for id, m := range espModels {
		spec := matrix["esp32:esp32:"+m.chip]
		spec.BaseFQBN, spec.VariantName = id, m.variant
		matrix[id] = spec
	}
}

func IsModelBoard(id string) bool {
	_, ok := espModels[id]
	return ok || id == ProMini
}

// ProfileKey keeps pin maps, compile flags and partitions separate from chip-level SDKs.
func (s Spec) ProfileKey() string {
	if _, ok := espModels[s.BaseFQBN]; ok {
		return strings.TrimPrefix(s.BaseFQBN, "esp32:esp32:")
	}
	return s.Chip
}

var matrix = map[string]Spec{
	Leonardo: avrBoard(Leonardo, "leonardo"),
	Micro:    avrBoard(Micro, "micro"),
	ProMini:  avrBoard(ProMini, "eightanaloginputs"),
	BluePillF103C8: {
		BaseFQBN: BluePillF103C8, ArchPool: PoolSTM32, Chip: "stm32f103c8",
		VariantName: "STM32F1xx/F103C8T_F103CB(T-U)", Ext: ".bin",
		PlatSubdir:      "data/packages/STMicroelectronics/hardware/stm32",
		CompilerSubdir:  "data/packages/STMicroelectronics/tools/xpack-arm-none-eabi-gcc",
		CompilerBinName: "arm-none-eabi-g++", LinkerBinName: "arm-none-eabi-ld", ObjcopyBinName: "arm-none-eabi-objcopy",
		DefaultMemMaxMB: 1024, DefaultCPUQuota: 200, DefaultTasksMax: 96, DefaultTimeoutSec: 180,
	},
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
		DefaultCPUQuota:   200,
		DefaultTasksMax:   64,
		DefaultTimeoutSec: 45,
	},
	"arduino:avr:nano": {
		BaseFQBN:          "arduino:avr:nano",
		ArchPool:          PoolAVR,
		Chip:              "avr_nano",
		VariantName:       "eightanaloginputs",
		Ext:               ".hex",
		PlatSubdir:        "data/packages/arduino/hardware/avr",
		CompilerSubdir:    "data/packages/arduino/tools/avr-gcc",
		CompilerBinName:   "avr-g++",
		LinkerBinName:     "avr-ld",
		ObjcopyBinName:    "avr-objcopy",
		DefaultMemMaxMB:   512,
		DefaultCPUQuota:   200,
		DefaultTasksMax:   64,
		DefaultTimeoutSec: 45,
	},
	"arduino:avr:mega": {
		BaseFQBN:          "arduino:avr:mega",
		ArchPool:          PoolAVR,
		Chip:              "avr_mega",
		VariantName:       "mega",
		Ext:               ".hex",
		PlatSubdir:        "data/packages/arduino/hardware/avr",
		CompilerSubdir:    "data/packages/arduino/tools/avr-gcc",
		CompilerBinName:   "avr-g++",
		LinkerBinName:     "avr-ld",
		ObjcopyBinName:    "avr-objcopy",
		DefaultMemMaxMB:   512,
		DefaultCPUQuota:   200,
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
		DefaultCPUQuota:   200,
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
		DefaultCPUQuota:   200,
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
		DefaultCPUQuota:   200,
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
		DefaultCPUQuota:   200,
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
		DefaultCPUQuota:   200,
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
		DefaultCPUQuota:   200,
		DefaultTasksMax:   64,
		DefaultTimeoutSec: 120,
	},
}

// Strict allowlist for optional FQBN board menu options (full ESP32 Core 4.0.0 menu coverage).
var allowedOptionKeys = map[string]*regexp.Regexp{
	"xserial":         regexp.MustCompile("^(generic|none|disabled)$"),
	"usb":             regexp.MustCompile("^(none|CDCgen|CDC|HID)$"),
	"opt":             regexp.MustCompile("^(o[s123](std|lto)|o[g0]std)$"),
	"dbg":             regexp.MustCompile("^(none|enable_sym|enable_log|enable_all)$"),
	"rtlib":           regexp.MustCompile("^(nano|nanofp|nanofs|nanofps|full)$"),
	"PartitionScheme": regexp.MustCompile(`^[a-zA-Z0-9_]+$`),
	"FlashMode":       regexp.MustCompile(`^(qio|qio120|dio|qout|dout|opi)$`),
	"FlashFreq":       regexp.MustCompile(`^(40|80)$`),
	"FlashSize":       regexp.MustCompile(`^(2M|4M|8M|16M|32M)$`),
	"CPUFreq":         regexp.MustCompile(`^(10|13|20|26|40|80|120|160|240)$`),
	"PSRAM":           regexp.MustCompile(`^(disabled|enabled|opi)$`),
	"CDCOnBoot":       regexp.MustCompile(`^(default|cdc)$`),
	"USBMode":         regexp.MustCompile(`^(hwcdc|default)$`),
	"MSCOnBoot":       regexp.MustCompile(`^(default|msc)$`),
	"DFUOnBoot":       regexp.MustCompile(`^(default|dfu)$`),
	"DebugLevel":      regexp.MustCompile(`^(none|error|warn|info|debug|verbose)$`),
	"LoopCore":        regexp.MustCompile(`^(0|1)$`),
	"EventsCore":      regexp.MustCompile(`^(0|1)$`),
	"ZigbeeMode":      regexp.MustCompile(`^(default|ed|zczr|ed_debug|zczr_debug)$`),
	"MatterNetwork":   regexp.MustCompile(`^(default|wifi|thread)$`),
	"UploadSpeed":     regexp.MustCompile(`^(115200|230400|256000|460800|512000|921600)$`),
	"UploadMode":      regexp.MustCompile(`^(default|cdc)$`),
	"EraseFlash":      regexp.MustCompile(`^(none|all)$`),
	"JTAGAdapter":     regexp.MustCompile(`^(default|builtin|external|bridge)$`),
	"cpu":             regexp.MustCompile(`^(atmega328|atmega328old|atmega168|atmega2560|atmega1280|(8|16)MHzatmega(168|328))$`),
}

// Per-chip allowed values for menus whose valid choices differ strictly by board (e.g. AVR cpu).
var chipAllowedOptionValues = map[string]map[string]map[string]bool{
	"avr_nano": {
		"cpu": {"atmega328": true, "atmega328old": true, "atmega168": true},
	},
	"avr_mega": {
		"cpu": {"atmega2560": true, "atmega1280": true},
	},
}

// IsAVRChip reports whether chip belongs to the Arduino AVR family (uno, nano, mega).
func IsAVRChip(chip string) bool {
	return chip == "avr" || strings.HasPrefix(chip, "avr_")
}

// Per-chip default menu values directly matching arduino:avr 1.8.8 & ESP32 Core 4.0.0 boards.txt.
// Any option matching its chip's default value is a no-op for compilation.
var chipDefaultMenuValues = map[string]map[string]string{
	"avr_pro":     {"cpu": "16MHzatmega328"},
	"stm32f103c8": {"xserial": "generic", "usb": "none", "opt": "osstd", "dbg": "none", "rtlib": "nano"},
	"avr_nano": {
		"cpu": "atmega328",
	},
	"avr_mega": {
		"cpu": "atmega2560",
	},
	"esp32": {
		"JTAGAdapter": "default", "PSRAM": "disabled", "PartitionScheme": "default",
		"CPUFreq": "240", "FlashMode": "qio", "FlashFreq": "80", "FlashSize": "4M",
		"UploadSpeed": "921600", "LoopCore": "1", "EventsCore": "1",
		"DebugLevel": "none", "EraseFlash": "none", "ZigbeeMode": "default",
	},
	"esp32s2": {
		"JTAGAdapter": "default", "CDCOnBoot": "default", "MSCOnBoot": "default",
		"DFUOnBoot": "default", "UploadMode": "default", "PSRAM": "disabled",
		"PartitionScheme": "default", "CPUFreq": "240", "FlashMode": "qio",
		"FlashFreq": "80", "FlashSize": "4M", "UploadSpeed": "921600",
		"DebugLevel": "none", "EraseFlash": "none", "ZigbeeMode": "default",
	},
	"esp32s3": {
		"JTAGAdapter": "default", "PSRAM": "disabled", "FlashMode": "qio", "FlashSize": "4M",
		"LoopCore": "1", "EventsCore": "1", "USBMode": "hwcdc", "CDCOnBoot": "default",
		"MSCOnBoot": "default", "DFUOnBoot": "default", "UploadMode": "default",
		"PartitionScheme": "default", "CPUFreq": "240", "UploadSpeed": "921600",
		"DebugLevel": "none", "EraseFlash": "none", "ZigbeeMode": "default",
	},
	"esp32c3": {
		"JTAGAdapter": "default", "CDCOnBoot": "default", "PartitionScheme": "default",
		"CPUFreq": "160", "FlashMode": "qio", "FlashFreq": "80", "FlashSize": "4M",
		"UploadSpeed": "921600", "DebugLevel": "none", "EraseFlash": "none", "ZigbeeMode": "default",
	},
	"esp32c5": {
		"JTAGAdapter": "default", "PSRAM": "disabled", "CDCOnBoot": "default",
		"PartitionScheme": "default", "CPUFreq": "240", "FlashMode": "qio",
		"FlashFreq": "80", "FlashSize": "4M", "UploadSpeed": "921600",
		"DebugLevel": "none", "EraseFlash": "none", "ZigbeeMode": "default", "MatterNetwork": "default",
	},
	"esp32c6": {
		"JTAGAdapter": "default", "CDCOnBoot": "default", "PartitionScheme": "default",
		"CPUFreq": "160", "FlashMode": "qio", "FlashFreq": "80", "FlashSize": "4M",
		"UploadSpeed": "921600", "DebugLevel": "none", "EraseFlash": "none", "ZigbeeMode": "default",
	},
}

// IsUploadOnlyOption reports whether a board_option affects only host serial/JTAG flashing
// and never modifies the compiled ELF or merged flash firmware bytes.
func IsUploadOnlyOption(key string) bool {
	switch key {
	case "UploadSpeed", "UploadMode", "EraseFlash", "JTAGAdapter":
		return true
	default:
		return false
	}
}

// DefaultBoardOptionValue returns the default menu value for (chip, key) from boards.txt,
// or "" if that menu key is not defined on chip.
func DefaultBoardOptionValue(chip, key string) string {
	if m, ok := chipDefaultMenuValues[chip]; ok {
		return m[key]
	}
	return ""
}

// IsMenuSupportedOnChip reports whether menu key exists on chip in ESP32 Core 4.0.0 boards.txt.
func IsMenuSupportedOnChip(chip, key string) bool {
	if m, ok := chipDefaultMenuValues[chip]; ok {
		_, exists := m[key]
		return exists
	}
	return false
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

// DefaultFQBNs is the baseline matrix audited by the single-node golden fixture.
func DefaultFQBNs() []string {
	var out []string
	for _, id := range SupportedFQBNs() {
		if matrix[id].ArchPool != PoolExtended && matrix[id].ArchPool != PoolSTM32 && !IsAVR32U4(id) && !IsModelBoard(id) {
			out = append(out, id)
		}
	}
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
	if spec.BaseFQBN == BluePillF103C8 {
		fullFQBN += ":pnum=BLUEPILL_F103C8,upload_method=serialMethod"
	}
	if len(opts) > 0 {
		if _, hasMenus := chipDefaultMenuValues[spec.ProfileKey()]; !hasMenus {
			return nil, fmt.Errorf("board_options are not supported for %s", spec.BaseFQBN)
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
			if !IsMenuSupportedOnChip(spec.Chip, k) {
				return nil, fmt.Errorf("board_option %q is not supported on %s", k, spec.BaseFQBN)
			}
			if byKey, ok := chipAllowedOptionValues[spec.Chip]; ok {
				if vals, ok := byKey[k]; ok && !vals[val] {
					return nil, fmt.Errorf("disallowed board_option value %q=%q for %s", k, val, spec.BaseFQBN)
				}
			}
			if k == "PartitionScheme" && val == "custom" {
				return nil, errors.New("PartitionScheme=custom requires a custom partitions.csv file and is not supported")
			}
			if !IsOptionValueValidForChip(spec.Chip, "", k, val) {
				return nil, fmt.Errorf("disallowed board_option value %q=%q for %s", k, val, spec.BaseFQBN)
			}
			normOpts[k] = val
			parts = append(parts, k+"="+val)
		}
		if spec.BaseFQBN == BluePillF103C8 {
			fullFQBN += "," + strings.Join(parts, ",")
		} else {
			fullFQBN += ":" + strings.Join(parts, ",")
		}
	}

	if err := validateFlashLayout(spec, normOpts); err != nil {
		return nil, err
	}
	normFiles := make(map[string]string)
	if len(files) > 0 {
		if len(files) > MaxSourceFiles {
			return nil, fmt.Errorf("too many source files: %d (max %d)", len(files), MaxSourceFiles)
		}
		hasIno := false
		totalSize := 0
		for name, content := range files {
			if strings.EqualFold(name, "sketch.ino.cpp") {
				return nil, errors.New("sketch.ino.cpp is generated by Arduino; rename the source file to another .cpp name")
			}
			// ESP8266's prebuild script extracts compiler options from sketch.ino.globals.h.
			if spec.ArchPool == PoolExtended && (strings.HasSuffix(strings.ToLower(name), ".globals.h") || strings.EqualFold(name, "build_opt.h")) {
				return nil, fmt.Errorf("reserved platform build filename %q", name)
			}
			// STM32duino's prebuild hook turns build_opt.h into a compiler response
			// file and creates requiredLibraries.cpp itself. Neither is user code.
			if spec.ArchPool == PoolSTM32 && (strings.EqualFold(name, "build_opt.h") || strings.EqualFold(name, "requiredLibraries.cpp")) {
				return nil, fmt.Errorf("reserved STM32 build filename %q", name)
			}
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
