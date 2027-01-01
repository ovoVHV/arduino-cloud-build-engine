package boards

import "fmt"

// Maximum partition end, in MiB, from the supported ESP32 SDK tables.
// An unreviewed menu entry must not silently inherit a 4 MiB assumption.
var partitionFlashMB = map[string]int{
	"minimal": 2, "zigbee_2MB": 2, "zigbee_zczr_2MB": 2,
	"default": 4, "huge_app": 4, "min_spiffs": 4, "no_ota": 4, "no_fs": 4,
	"defaultffat": 4, "noota_3g": 4, "noota_ffat": 4, "noota_3gffat": 4,
	"matter": 4, "rainmaker": 4, "rainmaker_4MB": 4, "storage_4MB": 4,
	"zigbee": 4, "zigbee_zczr": 4,
	"default_8MB": 8, "matter_8MB": 8, "rainmaker_8MB": 8,
	"zigbee_8MB": 8, "zigbee_zczr_8MB": 8,
	"fatflash": 16, "app3M_fat9M_16MB": 16, "esp_sr_16": 16,
	"zigbee_16MB": 16, "zigbee_zczr_16MB": 16,
	"app5M_fat24M_32MB": 32, "app5M_little24M_32MB": 32, "app13M_data7M_32MB": 32,
}

func FlashMB(chip string, opts map[string]string) int {
	size := opts["FlashSize"]
	if size == "" {
		size = DefaultBoardOptionValue(chip, "FlashSize")
	}
	return map[string]int{"2M": 2, "4M": 4, "8M": 8, "16M": 16, "32M": 32}[size]
}

func validateFlashLayout(spec Spec, opts map[string]string) error {
	if !IsMenuSupportedOnChip(spec.ProfileKey(), "PartitionScheme") {
		return nil
	}
	if spec.Chip == "esp32s3" {
		// Both supported SDKs ship opi_opi, not opi_qspi. Disabled PSRAM
		// also selects qspi in boards.txt.
		if opts["FlashMode"] == "opi" && opts["PSRAM"] != "opi" {
			return fmt.Errorf("ESP32-S3 FlashMode=opi requires PSRAM=opi")
		}
		if (opts["MSCOnBoot"] == "msc" || opts["DFUOnBoot"] == "dfu") && opts["USBMode"] != "default" {
			return fmt.Errorf("ESP32-S3 USB MSC/DFU requires USBMode=default (USB-OTG)")
		}
	}
	scheme := opts["PartitionScheme"]
	if scheme == "" {
		scheme = DefaultBoardOptionValue(spec.Chip, "PartitionScheme")
	}
	minMB, ok := partitionFlashMB[scheme]
	if !ok {
		return fmt.Errorf("unverified PartitionScheme=%s", scheme)
	}
	if mb := FlashMB(spec.Chip, opts); mb < minMB {
		return fmt.Errorf("PartitionScheme=%s requires at least %dMB Flash; FlashSize=%dM", scheme, minMB, mb)
	}
	return nil
}
