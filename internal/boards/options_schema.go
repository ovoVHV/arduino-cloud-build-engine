package boards

import "sort"

// OptionChoice describes one selectable value for a board menu option.
type OptionChoice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// OptionMenuSpec describes a supported board configuration menu exposed to Web IDE / SDK clients.
type OptionMenuSpec struct {
	Key      string         `json:"key"`
	Label    string         `json:"label"`
	Category string         `json:"category"` // "flash" | "hardware" | "usb" | "runtime" | "upload"
	Default  string         `json:"default"`
	FastPath string         `json:"fast_path"` // "zero_cold_start" | "dynamic_profile" | "upload_only"
	Choices  []OptionChoice `json:"choices"`
}

// OptionPreset is a one-click curated board option combination for common hardware modules.
type OptionPreset struct {
	ID      string            `json:"id"`
	Label   string            `json:"label"`
	Options map[string]string `json:"options"`
}

// DisplayName returns a human-readable display name for a supported BaseFQBN.
func DisplayName(baseFQBN string) string {
	switch baseFQBN {
	case "arduino:avr:uno":
		return "Arduino Uno (AVR)"
	case "arduino:avr:nano":
		return "Arduino Nano (AVR)"
	case "arduino:avr:mega":
		return "Arduino Mega 2560 (AVR)"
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

type menuMeta struct {
	key      string
	label    string
	category string
	fastPath string
	choices  func(chip string) []OptionChoice
}

var orderedMenuMetas = []menuMeta{
	{
		key: "cpu", label: "处理器 (Processor)", category: "hardware", fastPath: "dynamic_profile",
		choices: func(chip string) []OptionChoice {
			switch chip {
			case "avr_nano":
				return []OptionChoice{
					{Value: "atmega328", Label: "ATmega328P (新 Bootloader 115200)"},
					{Value: "atmega328old", Label: "ATmega328P (Old Bootloader 57600)"},
					{Value: "atmega168", Label: "ATmega168 (14KB Flash)"},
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
		choices: func(chip string) []OptionChoice {
			switch chip {
			case "esp32s3":
				return []OptionChoice{
					{Value: "4M", Label: "4MB (32Mb)"},
					{Value: "8M", Label: "8MB (64Mb)"},
					{Value: "16M", Label: "16MB (128Mb)"},
					{Value: "32M", Label: "32MB (256Mb)"},
				}
			case "esp32c3", "esp32":
				return []OptionChoice{
					{Value: "2M", Label: "2MB (16Mb)"},
					{Value: "4M", Label: "4MB (32Mb)"},
					{Value: "8M", Label: "8MB (64Mb)"},
					{Value: "16M", Label: "16MB (128Mb)"},
				}
			default:
				return []OptionChoice{
					{Value: "4M", Label: "4MB (32Mb)"},
					{Value: "8M", Label: "8MB (64Mb)"},
					{Value: "16M", Label: "16MB (128Mb)"},
				}
			}
		},
	},
	{
		key: "PartitionScheme", label: "分区方案 (Partition Scheme)", category: "flash", fastPath: "zero_cold_start",
		choices: func(chip string) []OptionChoice {
			base := []OptionChoice{
				{Value: "default", Label: "Default 4MB (1.2MB APP / 1.5MB SPIFFS)"},
				{Value: "huge_app", Label: "Huge APP (3MB No OTA / 1MB SPIFFS)"},
				{Value: "min_spiffs", Label: "Minimal SPIFFS (1.9MB APP w/ OTA)"},
				{Value: "no_ota", Label: "No OTA (2MB APP / 2MB SPIFFS)"},
				{Value: "defaultffat", Label: "Default 4MB with FFat"},
				{Value: "fatflash", Label: "4MB with 1.5MB FFat"},
				{Value: "rainmaker_4MB", Label: "RainMaker 4MB (No OTA)"},
				{Value: "storage_4MB", Label: "Storage 4MB (No OTA)"},
				{Value: "default_8MB", Label: "8MB Flash (3MB APP / 1.5MB SPIFFS)"},
				{Value: "app3M_fat9M_16MB", Label: "16MB Flash (3MB APP / 9.9MB FATFS)"},
			}
			if chip == "esp32s3" {
				base = append(base,
					OptionChoice{Value: "app13M_data7M_32MB", Label: "32MB Flash (13MB APP / 7MB Data)"},
					OptionChoice{Value: "app5M_fat24M_32MB", Label: "32MB Flash (5MB APP / 24MB FATFS)"},
					OptionChoice{Value: "app5M_little24M_32MB", Label: "32MB Flash (5MB APP / 24MB LittleFS)"},
				)
			}
			return base
		},
	},
	{
		key: "FlashMode", label: "Flash 模式 (Flash Mode)", category: "flash", fastPath: "zero_cold_start",
		choices: func(chip string) []OptionChoice {
			if chip == "esp32s3" {
				return []OptionChoice{
					{Value: "qio", Label: "QIO 80MHz"},
					{Value: "dio", Label: "DIO 80MHz"},
					{Value: "opi", Label: "OPI 80MHz (Octal Flash)"},
				}
			}
			return []OptionChoice{
				{Value: "qio", Label: "QIO"},
				{Value: "dio", Label: "DIO"},
				{Value: "qout", Label: "QOUT"},
				{Value: "dout", Label: "DOUT"},
			}
		},
	},
	{
		key: "FlashFreq", label: "Flash 频率 (Flash Freq)", category: "flash", fastPath: "zero_cold_start",
		choices: func(_ string) []OptionChoice {
			return []OptionChoice{
				{Value: "80", Label: "80MHz"},
				{Value: "40", Label: "40MHz"},
			}
		},
	},
	{
		key: "PSRAM", label: "PSRAM 内存", category: "hardware", fastPath: "dynamic_profile",
		choices: func(chip string) []OptionChoice {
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
		key: "CDCOnBoot", label: "USB CDC On Boot", category: "usb", fastPath: "dynamic_profile",
		choices: func(_ string) []OptionChoice {
			return []OptionChoice{
				{Value: "default", Label: "Disabled (UART0)"},
				{Value: "cdc", Label: "Enabled (USB-CDC 串口打印)"},
			}
		},
	},
	{
		key: "USBMode", label: "USB 模式 (USB Mode)", category: "usb", fastPath: "dynamic_profile",
		choices: func(_ string) []OptionChoice {
			return []OptionChoice{
				{Value: "hwcdc", Label: "Hardware CDC and JTAG"},
				{Value: "default", Label: "USB-OTG (TinyUSB)"},
			}
		},
	},
	{
		key: "CPUFreq", label: "CPU 主频 (CPU Freq)", category: "hardware", fastPath: "dynamic_profile",
		choices: func(chip string) []OptionChoice {
			if chip == "esp32c3" || chip == "esp32c6" {
				return []OptionChoice{
					{Value: "160", Label: "160MHz (WiFi)"},
					{Value: "80", Label: "80MHz (WiFi / 低功耗)"},
					{Value: "40", Label: "40MHz"},
				}
			}
			return []OptionChoice{
				{Value: "240", Label: "240MHz (WiFi/BT)"},
				{Value: "160", Label: "160MHz (WiFi/BT)"},
				{Value: "80", Label: "80MHz (WiFi/BT)"},
			}
		},
	},
	{
		key: "DebugLevel", label: "核心调试日志 (Core Debug)", category: "runtime", fastPath: "dynamic_profile",
		choices: func(_ string) []OptionChoice {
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
		choices: func(_ string) []OptionChoice {
			return []OptionChoice{
				{Value: "1", Label: "Core 1 (默认)"},
				{Value: "0", Label: "Core 0"},
			}
		},
	},
	{
		key: "EventsCore", label: "Events 运行核", category: "runtime", fastPath: "dynamic_profile",
		choices: func(_ string) []OptionChoice {
			return []OptionChoice{
				{Value: "1", Label: "Core 1 (默认)"},
				{Value: "0", Label: "Core 0"},
			}
		},
	},
	{
		key: "ZigbeeMode", label: "Zigbee 模式", category: "runtime", fastPath: "dynamic_profile",
		choices: func(_ string) []OptionChoice {
			return []OptionChoice{
				{Value: "default", Label: "Disabled"},
				{Value: "ed", Label: "Zigbee ED (End Device)"},
				{Value: "zczr", Label: "Zigbee ZCZR (Coordinator/Router)"},
			}
		},
	},
	{
		key: "MatterNetwork", label: "Matter 网络", category: "runtime", fastPath: "dynamic_profile",
		choices: func(_ string) []OptionChoice {
			return []OptionChoice{
				{Value: "default", Label: "Default"},
				{Value: "wifi", Label: "Wi-Fi"},
				{Value: "thread", Label: "Thread"},
			}
		},
	},
	{
		key: "MSCOnBoot", label: "USB Firmware MSC", category: "usb", fastPath: "dynamic_profile",
		choices: func(_ string) []OptionChoice {
			return []OptionChoice{
				{Value: "default", Label: "Disabled"},
				{Value: "msc", Label: "Enabled"},
			}
		},
	},
	{
		key: "DFUOnBoot", label: "USB DFU On Boot", category: "usb", fastPath: "dynamic_profile",
		choices: func(_ string) []OptionChoice {
			return []OptionChoice{
				{Value: "default", Label: "Disabled"},
				{Value: "dfu", Label: "Enabled"},
			}
		},
	},
}

// OptionsSchema returns the supported UI option menus and one-click presets for baseFQBN.
// AVR Uno returns nil slices because it takes no FQBN board_options.
func OptionsSchema(baseFQBN string) ([]OptionMenuSpec, []OptionPreset) {
	spec, ok := Lookup(baseFQBN)
	if !ok || spec.Chip == "avr" {
		return nil, nil
	}

	menus := make([]OptionMenuSpec, 0, len(orderedMenuMetas))
	for _, meta := range orderedMenuMetas {
		if !IsMenuSupportedOnChip(spec.Chip, meta.key) {
			continue
		}
		fp := meta.fastPath
		if spec.Chip == "esp32s3" && meta.key == "FlashMode" {
			fp = "dynamic_profile" // S3 FlashMode switches OPI vs QIO memory config
		}
		menus = append(menus, OptionMenuSpec{
			Key:      meta.key,
			Label:    meta.label,
			Category: meta.category,
			Default:  DefaultBoardOptionValue(spec.Chip, meta.key),
			FastPath: fp,
			Choices:  meta.choices(spec.Chip),
		})
	}

	return menus, presetsForChip(spec.Chip)
}

func presetsForChip(chip string) []OptionPreset {
	switch chip {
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
			{ID: "default", Label: "标准 4MB (1s 极速)", Options: map[string]string{}},
			{ID: "s3_8m_huge", Label: "8MB Huge App (1s)", Options: map[string]string{"FlashSize": "8M", "PartitionScheme": "default_8MB"}},
			{ID: "s3_n16r8", Label: "N16R8 (16MB+OPI PSRAM+CDC)", Options: map[string]string{"FlashSize": "16M", "PartitionScheme": "app3M_fat9M_16MB", "PSRAM": "opi", "CDCOnBoot": "cdc"}},
			{ID: "s3_cdc", Label: "USB-CDC 串口直出", Options: map[string]string{"CDCOnBoot": "cdc"}},
		}
	case "esp32c3":
		return []OptionPreset{
			{ID: "default", Label: "标准 4MB (1s 极速)", Options: map[string]string{}},
			{ID: "c3_supermini", Label: "SuperMini (USB-CDC)", Options: map[string]string{"CDCOnBoot": "cdc"}},
			{ID: "c3_huge", Label: "4MB Huge App (1s)", Options: map[string]string{"PartitionScheme": "huge_app"}},
			{ID: "c3_80m", Label: "80MHz 低功耗", Options: map[string]string{"CPUFreq": "80"}},
		}
	case "esp32c6":
		return []OptionPreset{
			{ID: "default", Label: "标准 4MB (1s 极速)", Options: map[string]string{}},
			{ID: "c6_cdc", Label: "USB-CDC 串口直出", Options: map[string]string{"CDCOnBoot": "cdc"}},
			{ID: "c6_8m", Label: "8MB Flash (1s)", Options: map[string]string{"FlashSize": "8M", "PartitionScheme": "default_8MB"}},
		}
	case "esp32":
		return []OptionPreset{
			{ID: "default", Label: "标准 4MB (1s 极速)", Options: map[string]string{}},
			{ID: "esp32_huge", Label: "4MB Huge App (1s)", Options: map[string]string{"PartitionScheme": "huge_app"}},
			{ID: "esp32_wrover", Label: "WROVER (PSRAM+8MB)", Options: map[string]string{"PSRAM": "enabled", "FlashSize": "8M", "PartitionScheme": "default_8MB"}},
		}
	case "esp32s2":
		return []OptionPreset{
			{ID: "default", Label: "标准 4MB (1s 极速)", Options: map[string]string{}},
			{ID: "s2_huge", Label: "4MB Huge App (1s)", Options: map[string]string{"PartitionScheme": "huge_app"}},
			{ID: "s2_cdc_psram", Label: "USB-CDC + PSRAM", Options: map[string]string{"CDCOnBoot": "cdc", "PSRAM": "enabled"}},
		}
	case "esp32c5":
		return []OptionPreset{
			{ID: "default", Label: "标准 4MB (1s 极速)", Options: map[string]string{}},
			{ID: "c5_8m", Label: "8MB Flash (1s)", Options: map[string]string{"FlashSize": "8M", "PartitionScheme": "default_8MB"}},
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
