package boards

import (
	"fmt"
	"sort"
	"strings"
)

// OptionChoice describes one selectable value for a board menu option.
type OptionChoice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// OptionMenuSpec describes a supported board configuration menu exposed to Web IDE / SDK clients.
type OptionMenuSpec struct {
	Key        string         `json:"key"`
	Label      string         `json:"label"`
	Category   string         `json:"category"` // "flash" | "hardware" | "usb" | "runtime" | "upload"
	Default    string         `json:"default"`
	FastPath   string         `json:"fast_path"` // "zero_cold_start" | "dynamic_profile" | "upload_only"
	Choices    []OptionChoice `json:"choices"`
	MinFlashMB map[string]int `json:"min_flash_mb,omitempty"`
}

// OptionPreset is a one-click curated board option combination for common hardware modules.
type OptionPreset struct {
	ID      string            `json:"id"`
	Label   string            `json:"label"`
	Options map[string]string `json:"options"`
}

// DisplayName returns a human-readable display name for a supported BaseFQBN.
func DisplayName(baseFQBN string) string {
	if p, ok := ExtendedPlatform(baseFQBN); ok {
		return p.Name
	}
	if m, ok := espModels[baseFQBN]; ok {
		return m.name
	}
	switch baseFQBN {
	case ProMini:
		return "Arduino Pro / Pro Mini"
	case BluePillF103C8:
		return "STM32F103C8T6 Blue Pill（测试中）"
	case "arduino:avr:uno":
		return "Arduino Uno (AVR)"
	case "arduino:avr:nano":
		return "Arduino Nano (AVR)"
	case "arduino:avr:mega":
		return "Arduino Mega 2560 (AVR)"
	case Leonardo:
		return "Arduino Leonardo (ATmega32U4)"
	case Micro:
		return "Arduino Micro (ATmega32U4)"
	case "esp32:esp32:esp32":
		return "ESP32 Dev Module"
	case "esp32:esp32:esp32s2":
		return "ESP32-S2 Dev Module"
	case "esp32:esp32:esp32s3":
		return "ESP32-S3 Dev Module"
	case "esp32:esp32:esp32c3":
		return "ESP32-C3 Dev Module"
	case "esp32:esp32:esp32c5":
		return "ESP32-C5 Dev Module"
	case "esp32:esp32:esp32c6":
		return "ESP32-C6 Dev Module"
	default:
		return baseFQBN
	}
}

func isESP32CoreV3(coreVersion string) bool {
	return strings.HasPrefix(strings.TrimSpace(coreVersion), "3.")
}

type menuMeta struct {
	key      string
	label    string
	category string
	fastPath string
	choices  func(chip, coreVersion string) []OptionChoice
}

func fixedChoices(choices ...OptionChoice) func(string, string) []OptionChoice {
	return func(_, _ string) []OptionChoice { return append([]OptionChoice(nil), choices...) }
}

var orderedMenuMetas = []menuMeta{
	{key: "xserial", label: "硬件串口", category: "hardware", fastPath: "dynamic_profile", choices: fixedChoices(
		OptionChoice{"generic", "启用 Serial"}, OptionChoice{"none", "仅独立串口"}, OptionChoice{"disabled", "关闭硬件串口"},
	)},
	{key: "usb", label: "USB 功能", category: "usb", fastPath: "dynamic_profile", choices: fixedChoices(
		OptionChoice{"none", "关闭"}, OptionChoice{"CDCgen", "CDC 作为 Serial"}, OptionChoice{"CDC", "CDC 仅 SerialUSB"}, OptionChoice{"HID", "HID 键盘与鼠标"},
	)},
	{key: "opt", label: "编译优化", category: "runtime", fastPath: "dynamic_profile", choices: fixedChoices(
		OptionChoice{"osstd", "最小体积 (-Os)"}, OptionChoice{"oslto", "最小体积 (-Os + LTO)"},
		OptionChoice{"o1std", "基础优化 (-O1)"}, OptionChoice{"o1lto", "基础优化 (-O1 + LTO)"},
		OptionChoice{"o2std", "速度优先 (-O2)"}, OptionChoice{"o2lto", "速度优先 (-O2 + LTO)"},
		OptionChoice{"o3std", "最高优化 (-O3)"}, OptionChoice{"o3lto", "最高优化 (-O3 + LTO)"},
		OptionChoice{"ogstd", "方便调试 (-Og)"}, OptionChoice{"o0std", "关闭优化 (-O0)"},
	)},
	{key: "dbg", label: "调试信息", category: "runtime", fastPath: "dynamic_profile", choices: fixedChoices(
		OptionChoice{"none", "关闭"}, OptionChoice{"enable_sym", "调试符号 (-g)"}, OptionChoice{"enable_log", "内核日志"}, OptionChoice{"enable_all", "日志与调试符号"},
	)},
	{key: "rtlib", label: "C 运行库", category: "runtime", fastPath: "dynamic_profile", choices: fixedChoices(
		OptionChoice{"nano", "Newlib Nano"}, OptionChoice{"nanofp", "Nano + 浮点 printf"}, OptionChoice{"nanofs", "Nano + 浮点 scanf"},
		OptionChoice{"nanofps", "Nano + 浮点输入输出"}, OptionChoice{"full", "标准 Newlib"},
	)},
	{
		key: "cpu", label: "处理器 (Processor)", category: "hardware", fastPath: "dynamic_profile",
		choices: func(chip, _ string) []OptionChoice {
			switch chip {
			case "avr_nano":
				return []OptionChoice{
					{Value: "atmega328", Label: "ATmega328P (新 Bootloader 115200)"},
					{Value: "atmega328old", Label: "ATmega328P (Old Bootloader 57600)"},
					{Value: "atmega168", Label: "ATmega168 (14KB Flash)"},
				}
			case "avr_pro":
				return []OptionChoice{
					{"16MHzatmega328", "ATmega328P (5V, 16 MHz)"},
					{"8MHzatmega328", "ATmega328P (3.3V, 8 MHz)"},
					{"16MHzatmega168", "ATmega168 (5V, 16 MHz)"},
					{"8MHzatmega168", "ATmega168 (3.3V, 8 MHz)"},
				}
			case "avr_mega":
				return []OptionChoice{
					{Value: "atmega2560", Label: "ATmega2560 (Mega 2560)"},
					{Value: "atmega1280", Label: "ATmega1280 (Mega 1280)"},
				}
			default:
				return nil
			}
		},
	},
	{
		key: "FlashSize", label: "Flash 容量 (Flash Size)", category: "flash", fastPath: "zero_cold_start",
		choices: func(chip, _ string) []OptionChoice {
			switch chip {
			case "esp32s3":
				return []OptionChoice{
					{Value: "4M", Label: "4MB (32Mb)"},
					{Value: "8M", Label: "8MB (64Mb)"},
					{Value: "16M", Label: "16MB (128Mb)"},
					{Value: "32M", Label: "32MB (256Mb)"},
				}
			default:
				return []OptionChoice{
					{Value: "2M", Label: "2MB (16Mb)"},
					{Value: "4M", Label: "4MB (32Mb)"},
					{Value: "8M", Label: "8MB (64Mb)"},
					{Value: "16M", Label: "16MB (128Mb)"},
				}
			}
		},
	},
	{
		key: "PartitionScheme", label: "分区方案 (Partition Scheme)", category: "flash", fastPath: "dynamic_profile",
		choices: func(chip, coreVersion string) []OptionChoice {
			isV3 := isESP32CoreV3(coreVersion)
			base := []OptionChoice{
				{Value: "default", Label: "Default 4MB with SPIFFS (1.2MB APP / 1.5MB SPIFFS)"},
				{Value: "huge_app", Label: "Huge APP (3MB No OTA / 1MB SPIFFS)"},
				{Value: "min_spiffs", Label: "Minimal SPIFFS (1.9MB APP w/ OTA / 128KB SPIFFS)"},
				{Value: "no_ota", Label: "No OTA (2MB APP / 2MB SPIFFS)"},
				{Value: "no_fs", Label: "No FS 4MB (2MB APP ×2)"},
				{Value: "minimal", Label: "Minimal (1.3MB APP / 700KB SPIFFS)"},
				{Value: "defaultffat", Label: "Default 4MB with FFat (1.2MB APP / 1.5MB FATFS)"},
				{Value: "noota_3g", Label: "No OTA (1MB APP / 3MB SPIFFS)"},
				{Value: "noota_ffat", Label: "No OTA (2MB APP / 2MB FATFS)"},
				{Value: "noota_3gffat", Label: "No OTA (1MB APP / 3MB FATFS)"},
				{Value: "default_8MB", Label: "8MB Flash (3MB APP / 1.5MB SPIFFS)"},
				{Value: "fatflash", Label: "16MB Flash (2MB APP / 12.5MB FATFS)"},
				{Value: "app3M_fat9M_16MB", Label: "16MB Flash (3MB APP / 9.9MB FATFS)"},
				{Value: "matter", Label: "Matter 4MB with SPIFFS"},
				{Value: "matter_8MB", Label: "Matter 8MB with SPIFFS"},
				{Value: "rainmaker", Label: "RainMaker 4MB"},
				{Value: "rainmaker_4MB", Label: "RainMaker 4MB (No OTA)"},
				{Value: "rainmaker_8MB", Label: "RainMaker 8MB"},
			}
			switch chip {
			case "esp32":
				base = append(base,
					OptionChoice{Value: "storage_4MB", Label: "Storage APP 4MB (2MB APP / 1MB NVS / 1MB SPIFFS)"},
				)
			case "esp32s3":
				base = append(base,
					OptionChoice{Value: "esp_sr_16", Label: "ESP SR 16MB (3MB APP / 6MB SPIFFS / 3.9MB MODEL)"},
					OptionChoice{Value: "app5M_fat24M_32MB", Label: "32MB Flash (4.8MB APP / 22MB FATFS)"},
					OptionChoice{Value: "app5M_little24M_32MB", Label: "32MB Flash (4.8MB APP / 22MB LittleFS)"},
					OptionChoice{Value: "app13M_data7M_32MB", Label: "32MB Flash (13MB APP / 6.75MB SPIFFS)"},
				)
			case "esp32c5", "esp32c6":
				base = append(base,
					OptionChoice{Value: "zigbee_2MB", Label: "Zigbee 2MB with SPIFFS"},
					OptionChoice{Value: "zigbee", Label: "Zigbee 4MB with SPIFFS"},
					OptionChoice{Value: "zigbee_8MB", Label: "Zigbee 8MB with SPIFFS"},
				)
				if !isV3 {
					base = append(base, OptionChoice{Value: "zigbee_16MB", Label: "Zigbee 16MB with SPIFFS"})
				}
				base = append(base, OptionChoice{Value: "zigbee_zczr_2MB", Label: "Zigbee ZCZR 2MB with SPIFFS"})
			}
			base = append(base,
				OptionChoice{Value: "zigbee_zczr", Label: "Zigbee ZCZR 4MB with SPIFFS"},
				OptionChoice{Value: "zigbee_zczr_8MB", Label: "Zigbee ZCZR 8MB with SPIFFS"},
			)
			if !isV3 {
				base = append(base, OptionChoice{Value: "zigbee_zczr_16MB", Label: "Zigbee ZCZR 16MB with SPIFFS"})
			}
			return base
		},
	},
	{
		key: "FlashMode", label: "Flash 模式 (Flash Mode)", category: "flash", fastPath: "zero_cold_start",
		choices: func(chip, _ string) []OptionChoice {
			if chip == "esp32s3" {
				return []OptionChoice{
					{Value: "qio", Label: "QIO 80MHz"},
					{Value: "qio120", Label: "QIO 120MHz"},
					{Value: "dio", Label: "DIO 80MHz"},
					{Value: "opi", Label: "OPI 80MHz (Octal Flash)"},
				}
			}
			return []OptionChoice{
				{Value: "qio", Label: "QIO"},
				{Value: "dio", Label: "DIO"},
			}
		},
	},
	{
		key: "FlashFreq", label: "Flash 频率 (Flash Freq)", category: "flash", fastPath: "zero_cold_start",
		choices: func(_, _ string) []OptionChoice {
			return []OptionChoice{
				{Value: "80", Label: "80MHz"},
				{Value: "40", Label: "40MHz"},
			}
		},
	},
	{
		key: "PSRAM", label: "PSRAM 内存", category: "hardware", fastPath: "dynamic_profile",
		choices: func(chip, _ string) []OptionChoice {
			if chip == "esp32s3" {
				return []OptionChoice{
					{Value: "disabled", Label: "Disabled"},
					{Value: "opi", Label: "OPI PSRAM (N16R8 / N8R8)"},
					{Value: "enabled", Label: "QSPI PSRAM (N4R2 / N8R2)"},
				}
			}
			return []OptionChoice{
				{Value: "disabled", Label: "Disabled"},
				{Value: "enabled", Label: "Enabled"},
			}
		},
	},
	{
		key: "CPUFreq", label: "CPU 主频 (CPU Freq)", category: "hardware", fastPath: "dynamic_profile",
		choices: func(chip, _ string) []OptionChoice {
			switch chip {
			case "esp32":
				return []OptionChoice{
					{Value: "240", Label: "240MHz (WiFi/BT)"},
					{Value: "160", Label: "160MHz (WiFi/BT)"},
					{Value: "80", Label: "80MHz (WiFi/BT)"},
					{Value: "40", Label: "40MHz (40MHz XTAL)"},
					{Value: "26", Label: "26MHz (26MHz XTAL)"},
					{Value: "20", Label: "20MHz (40MHz XTAL)"},
					{Value: "13", Label: "13MHz (26MHz XTAL)"},
					{Value: "10", Label: "10MHz (40MHz XTAL)"},
				}
			case "esp32s2", "esp32s3":
				return []OptionChoice{
					{Value: "240", Label: "240MHz (WiFi)"},
					{Value: "160", Label: "160MHz (WiFi)"},
					{Value: "80", Label: "80MHz (WiFi)"},
					{Value: "40", Label: "40MHz"},
					{Value: "20", Label: "20MHz"},
					{Value: "10", Label: "10MHz"},
				}
			case "esp32c3":
				return []OptionChoice{
					{Value: "160", Label: "160MHz (WiFi)"},
					{Value: "80", Label: "80MHz (WiFi / 低功耗)"},
					{Value: "40", Label: "40MHz"},
					{Value: "20", Label: "20MHz"},
					{Value: "10", Label: "10MHz"},
				}
			case "esp32c5":
				return []OptionChoice{
					{Value: "240", Label: "240MHz (WiFi)"},
					{Value: "120", Label: "120MHz (WiFi)"},
					{Value: "80", Label: "80MHz (WiFi / 低功耗)"},
					{Value: "40", Label: "40MHz"},
					{Value: "20", Label: "20MHz"},
					{Value: "10", Label: "10MHz"},
				}
			case "esp32c6":
				return []OptionChoice{
					{Value: "160", Label: "160MHz (WiFi)"},
					{Value: "120", Label: "120MHz (WiFi)"},
					{Value: "80", Label: "80MHz (WiFi / 低功耗)"},
					{Value: "40", Label: "40MHz"},
					{Value: "20", Label: "20MHz"},
					{Value: "10", Label: "10MHz"},
				}
			default:
				return nil
			}
		},
	},
	{
		key: "CDCOnBoot", label: "USB CDC On Boot", category: "usb", fastPath: "dynamic_profile",
		choices: func(_, _ string) []OptionChoice {
			return []OptionChoice{
				{Value: "default", Label: "Disabled (UART0)"},
				{Value: "cdc", Label: "Enabled (USB-CDC 串口打印)"},
			}
		},
	},
	{
		key: "USBMode", label: "USB 模式 (USB Mode)", category: "usb", fastPath: "dynamic_profile",
		choices: func(_, _ string) []OptionChoice {
			return []OptionChoice{
				{Value: "hwcdc", Label: "Hardware CDC and JTAG"},
				{Value: "default", Label: "USB-OTG (TinyUSB)"},
			}
		},
	},
	{
		key: "MSCOnBoot", label: "USB Firmware MSC", category: "usb", fastPath: "dynamic_profile",
		choices: func(chip, _ string) []OptionChoice {
			if chip == "esp32s3" {
				return []OptionChoice{
					{Value: "default", Label: "Disabled"},
					{Value: "msc", Label: "Enabled (需 USB-OTG 模式)"},
				}
			}
			return []OptionChoice{
				{Value: "default", Label: "Disabled"},
				{Value: "msc", Label: "Enabled"},
			}
		},
	},
	{
		key: "DFUOnBoot", label: "USB DFU On Boot", category: "usb", fastPath: "dynamic_profile",
		choices: func(chip, _ string) []OptionChoice {
			if chip == "esp32s3" {
				return []OptionChoice{
					{Value: "default", Label: "Disabled"},
					{Value: "dfu", Label: "Enabled (需 USB-OTG 模式)"},
				}
			}
			return []OptionChoice{
				{Value: "default", Label: "Disabled"},
				{Value: "dfu", Label: "Enabled"},
			}
		},
	},
	{
		key: "DebugLevel", label: "核心调试日志 (Core Debug)", category: "runtime", fastPath: "dynamic_profile",
		choices: func(_, _ string) []OptionChoice {
			return []OptionChoice{
				{Value: "none", Label: "None"},
				{Value: "error", Label: "Error"},
				{Value: "warn", Label: "Warn"},
				{Value: "info", Label: "Info"},
				{Value: "debug", Label: "Debug"},
				{Value: "verbose", Label: "Verbose"},
			}
		},
	},
	{
		key: "LoopCore", label: "Arduino Loop 运行核", category: "runtime", fastPath: "dynamic_profile",
		choices: func(_, _ string) []OptionChoice {
			return []OptionChoice{
				{Value: "1", Label: "Core 1 (默认)"},
				{Value: "0", Label: "Core 0"},
			}
		},
	},
	{
		key: "EventsCore", label: "Events 运行核", category: "runtime", fastPath: "dynamic_profile",
		choices: func(_, _ string) []OptionChoice {
			return []OptionChoice{
				{Value: "1", Label: "Core 1 (默认)"},
				{Value: "0", Label: "Core 0"},
			}
		},
	},
	{
		key: "ZigbeeMode", label: "Zigbee 模式", category: "runtime", fastPath: "dynamic_profile",
		choices: func(chip, _ string) []OptionChoice {
			if chip == "esp32c5" || chip == "esp32c6" {
				return []OptionChoice{
					{Value: "default", Label: "Disabled"},
					{Value: "ed", Label: "Zigbee ED (End Device)"},
					{Value: "zczr", Label: "Zigbee ZCZR (Coordinator/Router)"},
					{Value: "ed_debug", Label: "Zigbee ED - Debug"},
					{Value: "zczr_debug", Label: "Zigbee ZCZR - Debug"},
				}
			}
			return []OptionChoice{
				{Value: "default", Label: "Disabled"},
				{Value: "zczr", Label: "Zigbee ZCZR (Coordinator/Router)"},
			}
		},
	},
	{
		key: "MatterNetwork", label: "Matter 网络", category: "runtime", fastPath: "dynamic_profile",
		choices: func(_, _ string) []OptionChoice {
			return []OptionChoice{
				{Value: "default", Label: "Disabled"},
				{Value: "wifi", Label: "Wi-Fi"},
				{Value: "thread", Label: "Thread"},
			}
		},
	},
	{
		key: "UploadMode", label: "上传模式 (Upload Mode)", category: "upload", fastPath: "upload_only",
		choices: func(chip, _ string) []OptionChoice {
			if chip == "esp32s3" {
				return []OptionChoice{
					{Value: "default", Label: "UART0 / Hardware CDC"},
					{Value: "cdc", Label: "USB-OTG CDC (TinyUSB)"},
				}
			}
			return []OptionChoice{
				{Value: "default", Label: "UART0"},
				{Value: "cdc", Label: "Internal USB"},
			}
		},
	},
}

// OptionsSchema returns the supported UI option menus and one-click presets for baseFQBN
// (using the latest/superset ESP32 core menu definition).
// AVR Uno returns nil slices because it takes no FQBN board_options.
func OptionsSchema(baseFQBN string) ([]OptionMenuSpec, []OptionPreset) {
	return OptionsSchemaForCore(baseFQBN, "")
}

// OptionsSchemaForCore returns the exact supported UI option menus and presets for (baseFQBN, coreVersion),
// aligned with official arduino-avr 1.8.8 and esp32 3.3.13 / 4.0.0 boards.txt definitions.
func OptionsSchemaForCore(baseFQBN, coreVersion string) ([]OptionMenuSpec, []OptionPreset) {
	spec, ok := Lookup(baseFQBN)
	if !ok || spec.Chip == "avr" || spec.ProfileKey() != spec.Chip {
		return nil, nil
	}

	menus := make([]OptionMenuSpec, 0, len(orderedMenuMetas))
	for _, meta := range orderedMenuMetas {
		if !IsMenuSupportedOnChip(spec.Chip, meta.key) {
			continue
		}
		choices := meta.choices(spec.Chip, coreVersion)
		if len(choices) == 0 {
			continue
		}
		fp := meta.fastPath
		var minMB map[string]int
		if meta.key == "PartitionScheme" {
			minMB = make(map[string]int, len(choices))
			for _, choice := range choices {
				minMB[choice.Value] = partitionFlashMB[choice.Value]
			}
		}
		if spec.Chip == "esp32s3" && meta.key == "FlashMode" {
			fp = "dynamic_profile" // S3 FlashMode switches OPI / QIO 120MHz vs QIO 80MHz memory config
		}
		menus = append(menus, OptionMenuSpec{
			Key:        meta.key,
			Label:      meta.label,
			Category:   meta.category,
			Default:    DefaultBoardOptionValue(spec.Chip, meta.key),
			FastPath:   fp,
			Choices:    choices,
			MinFlashMB: minMB,
		})
	}

	return menus, presetsForChip(spec.Chip)
}

// IsOptionValueValidForChip checks whether (key, val) is a valid choice on chip for coreVersion.
// When coreVersion is empty, the superset across supported cores (4.0.0) is accepted.
func IsOptionValueValidForChip(chip, coreVersion, key, val string) bool {
	if !IsMenuSupportedOnChip(chip, key) {
		return false
	}
	for _, meta := range orderedMenuMetas {
		if meta.key != key {
			continue
		}
		for _, ch := range meta.choices(chip, coreVersion) {
			if ch.Value == val {
				return true
			}
		}
		return false
	}
	// Upload-only menus not in orderedMenuMetas (UploadSpeed, EraseFlash, JTAGAdapter)
	// remain validated by allowedOptionKeys in boards.go.
	return true
}

// ValidateOptionsForCore checks whether every board_option in opts is valid for (baseFQBN, coreVersion).
func ValidateOptionsForCore(baseFQBN, coreVersion string, opts map[string]string) error {
	if len(opts) == 0 {
		return nil
	}
	spec, ok := Lookup(baseFQBN)
	if !ok {
		return fmt.Errorf("unsupported fqbn %q", baseFQBN)
	}
	keys := make([]string, 0, len(opts))
	for k := range opts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		val := opts[k]
		if !IsOptionValueValidForChip(spec.ProfileKey(), coreVersion, k, val) {
			if coreVersion != "" {
				return fmt.Errorf("board_option %q=%q is not supported on %s (core %s)", k, val, spec.BaseFQBN, coreVersion)
			}
			return fmt.Errorf("board_option %q=%q is not supported on %s", k, val, spec.BaseFQBN)
		}
	}
	return validateFlashLayout(spec, opts)
}

func presetsForChip(chip string) []OptionPreset {
	switch chip {
	case "stm32f103c8":
		return []OptionPreset{
			{ID: "stm32_size", Label: "节省空间", Options: map[string]string{"opt": "oslto"}},
			{ID: "stm32_speed", Label: "速度优先", Options: map[string]string{"opt": "o2std"}},
			{ID: "stm32_usb", Label: "USB 串口", Options: map[string]string{"usb": "CDCgen"}},
			{ID: "stm32_debug", Label: "调试", Options: map[string]string{"dbg": "enable_sym", "opt": "ogstd"}},
		}
	case "avr_nano":
		return []OptionPreset{
			{ID: "nano_new", Label: "ATmega328P 新版 (115200)", Options: map[string]string{}},
			{ID: "nano_old", Label: "ATmega328P 旧版 (57600, 0冷启动)", Options: map[string]string{"cpu": "atmega328old"}},
			{ID: "nano_168", Label: "ATmega168 (旧款 14KB)", Options: map[string]string{"cpu": "atmega168"}},
		}
	case "avr_mega":
		return []OptionPreset{
			{ID: "mega_2560", Label: "ATmega2560 (256KB Flash)", Options: map[string]string{}},
			{ID: "mega_1280", Label: "ATmega1280 (128KB Flash)", Options: map[string]string{"cpu": "atmega1280"}},
		}
	case "esp32s3":
		return []OptionPreset{
			{ID: "default", Label: "标准 4MB (预编)", Options: map[string]string{}},
			{ID: "s3_8m_huge", Label: "8MB Huge App (预编)", Options: map[string]string{"FlashSize": "8M", "PartitionScheme": "default_8MB"}},
			{ID: "s3_n16r8", Label: "N16R8 (16MB+OPI PSRAM+CDC)", Options: map[string]string{"FlashSize": "16M", "PartitionScheme": "app3M_fat9M_16MB", "PSRAM": "opi", "CDCOnBoot": "cdc"}},
			{ID: "s3_cdc", Label: "USB-CDC 串口直出", Options: map[string]string{"CDCOnBoot": "cdc"}},
		}
	case "esp32c3":
		return []OptionPreset{
			{ID: "default", Label: "标准 4MB (预编)", Options: map[string]string{}},
			{ID: "c3_supermini", Label: "SuperMini (USB-CDC)", Options: map[string]string{"CDCOnBoot": "cdc"}},
			{ID: "c3_huge", Label: "4MB Huge App (预编)", Options: map[string]string{"PartitionScheme": "huge_app"}},
			{ID: "c3_80m", Label: "80MHz 低功耗", Options: map[string]string{"CPUFreq": "80"}},
		}
	case "esp32c6":
		return []OptionPreset{
			{ID: "default", Label: "标准 4MB (预编)", Options: map[string]string{}},
			{ID: "c6_cdc", Label: "USB-CDC 串口直出", Options: map[string]string{"CDCOnBoot": "cdc"}},
			{ID: "c6_8m", Label: "8MB Flash (预编)", Options: map[string]string{"FlashSize": "8M", "PartitionScheme": "default_8MB"}},
		}
	case "esp32":
		return []OptionPreset{
			{ID: "default", Label: "标准 4MB (预编)", Options: map[string]string{}},
			{ID: "esp32_huge", Label: "4MB Huge App (预编)", Options: map[string]string{"PartitionScheme": "huge_app"}},
			{ID: "esp32_wrover", Label: "WROVER (PSRAM+8MB)", Options: map[string]string{"PSRAM": "enabled", "FlashSize": "8M", "PartitionScheme": "default_8MB"}},
		}
	case "esp32s2":
		return []OptionPreset{
			{ID: "default", Label: "标准 4MB (预编)", Options: map[string]string{}},
			{ID: "s2_huge", Label: "4MB Huge App (预编)", Options: map[string]string{"PartitionScheme": "huge_app"}},
			{ID: "s2_cdc_psram", Label: "USB-CDC + PSRAM", Options: map[string]string{"CDCOnBoot": "cdc", "PSRAM": "enabled"}},
		}
	case "esp32c5":
		return []OptionPreset{
			{ID: "default", Label: "标准 4MB (预编)", Options: map[string]string{}},
			{ID: "c5_8m", Label: "8MB Flash (预编)", Options: map[string]string{"FlashSize": "8M", "PartitionScheme": "default_8MB"}},
			{ID: "c5_cdc", Label: "USB-CDC 串口直出", Options: map[string]string{"CDCOnBoot": "cdc"}},
		}
	default:
		return nil
	}
}

// SortedOptionKeys returns all allowed option keys in deterministic order.
func SortedOptionKeys() []string {
	out := make([]string, 0, len(allowedOptionKeys))
	for k := range allowedOptionKeys {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
