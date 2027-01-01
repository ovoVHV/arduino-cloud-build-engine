package boards

import "strings"

// These platforms share a low-concurrency worker but not a toolchain, core or cache key.
const (
	PoolExtended ArchPool = "extended"
	Pico                  = "arduino:mbed_rp2040:pico"
	Minima                = "arduino:renesas_uno:minima"
	UnoR4WiFi             = "arduino:renesas_uno:unor4wifi"
)

type Platform struct {
	Name, Variant, Core, Offset string
}

var extended = map[string]Platform{
	"esp8266:esp8266:generic":   {"Generic ESP8266 Module (1 MB)", "generic", "3.1.2", "0x0"},
	"esp8266:esp8266:nodemcuv2": {"NodeMCU 1.0 ESP8266 (ESP-12E, 4 MB)", "nodemcu", "3.1.2", "0x0"},
	"esp8266:esp8266:d1_mini":   {"WEMOS D1 mini / D1 R2 ESP8266 (4 MB)", "d1_mini", "3.1.2", "0x0"},
	Minima:                      {"Arduino UNO R4 Minima", "MINIMA", "1.6.0", "0x4000"},
	UnoR4WiFi:                   {"Arduino UNO R4 WiFi", "UNOWIFIR4", "1.6.0", "0x4000"},
	Pico:                        {"Raspberry Pi Pico (RP2040)", "RASPBERRY_PI_PICO", "4.6.0", "0x10000000"},
}

func ExtendedPlatform(id string) (Platform, bool) {
	p, ok := extended[id]
	return p, ok
}

func init() {
	for id, p := range extended {
		parts := strings.Split(id, ":")
		compiler, prefix := "arduino/tools/arm-none-eabi-gcc", "arm-none-eabi-"
		if parts[0] == "esp8266" {
			compiler, prefix = "esp8266/tools/xtensa-lx106-elf-gcc", "xtensa-lx106-elf-"
		}
		ext := ".bin"
		if id == Pico {
			ext = ".uf2"
		}
		matrix[id] = Spec{
			BaseFQBN: id, ArchPool: PoolExtended, Chip: parts[1] + "_" + parts[2], VariantName: p.Variant, Ext: ext,
			PlatSubdir:     "data/packages/" + parts[0] + "/hardware/" + parts[1],
			CompilerSubdir: "data/packages/" + compiler, CompilerBinName: prefix + "g++",
			LinkerBinName: prefix + "ld", ObjcopyBinName: prefix + "objcopy",
			DefaultMemMaxMB: 1024, DefaultCPUQuota: 200, DefaultTasksMax: 96, DefaultTimeoutSec: 180,
		}
	}
}
