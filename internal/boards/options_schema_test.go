package boards

import (
	"strconv"
	"testing"
)

func TestOptionsSchemaMatchesValidator(t *testing.T) {
	const minimalSketch = "void setup() {}\nvoid loop() {}\n"
	for _, fqbn := range SupportedFQBNs() {
		spec, _ := Lookup(fqbn)
		cores := []string{""}
		if spec.ArchPool.IsESP32() {
			cores = []string{"", "3.3.13", "4.0.0"}
		}
		for _, coreVer := range cores {
			menus, presets := OptionsSchemaForCore(fqbn, coreVer)
			if spec.ArchPool == PoolExtended || spec.Chip == "avr" || IsAVR32U4(fqbn) || spec.ProfileKey() != spec.Chip {
				if len(menus) != 0 || len(presets) != 0 {
					t.Fatalf("expected no options schema for %s", fqbn)
				}
				if _, err := ValidateAndNormalize(fqbn, map[string]string{"cpu": "atmega328"}, minimalSketch, nil); err == nil {
					t.Fatalf("fixed board %s accepted a Nano CPU option", fqbn)
				}
				continue
			}
			if len(menus) == 0 {
				t.Fatalf("expected non-empty options schema for %s (core=%q)", fqbn, coreVer)
			}
			for _, m := range menus {
				if m.Default == "" {
					t.Fatalf("%s (core=%q) menu %s missing default value", fqbn, coreVer, m.Key)
				}
				hasDefault := false
				seen := make(map[string]bool, len(m.Choices))
				for _, ch := range m.Choices {
					if seen[ch.Value] {
						t.Errorf("%s (core=%q) menu %s has duplicate choice %q", fqbn, coreVer, m.Key, ch.Value)
					}
					seen[ch.Value] = true
					if ch.Value == m.Default {
						hasDefault = true
					}
					opts := map[string]string{m.Key: ch.Value}
					if spec.Chip == "esp32s3" {
						if opts["FlashMode"] == "opi" {
							opts["PSRAM"] = "opi"
						}
						if opts["MSCOnBoot"] == "msc" || opts["DFUOnBoot"] == "dfu" {
							opts["USBMode"] = "default"
						}
					}
					if m.Key == "FlashSize" && ch.Value == "2M" {
						opts["PartitionScheme"] = "minimal"
					}
					if minMB := m.MinFlashMB[ch.Value]; minMB > 4 {
						opts["FlashSize"] = strconv.Itoa(minMB) + "M"
					}
					if _, err := ValidateAndNormalize(fqbn, opts, minimalSketch, nil); err != nil {
						t.Errorf("schema choice %s %s=%s rejected by validator: %v", fqbn, m.Key, ch.Value, err)
					}
					if err := ValidateOptionsForCore(fqbn, coreVer, opts); err != nil {
						t.Errorf("schema choice %s (core=%q) %s=%s rejected by core validator: %v", fqbn, coreVer, m.Key, ch.Value, err)
					}
				}
				if !hasDefault {
					t.Errorf("%s (core=%q) menu %s default %q not present in choices", fqbn, coreVer, m.Key, m.Default)
				}
			}
			for _, p := range presets {
				if _, err := ValidateAndNormalize(fqbn, p.Options, minimalSketch, nil); err != nil {
					t.Errorf("preset %s (%s) rejected by validator: %v", fqbn, p.ID, err)
				}
				if err := ValidateOptionsForCore(fqbn, coreVer, p.Options); err != nil {
					t.Errorf("preset %s (%s, core=%q) rejected by core validator: %v", fqbn, p.ID, coreVer, err)
				}
			}
		}
	}
}

func TestBluePillMenuTarget(t *testing.T) {
	const sketch = "void setup(){} void loop(){}"
	in, err := ValidateAndNormalize(BluePillF103C8, map[string]string{"usb": "CDCgen", "rtlib": "nanofp", "opt": "o2std"}, sketch, nil)
	if err != nil || in.FullFQBN != BluePillF103C8+":pnum=BLUEPILL_F103C8,upload_method=serialMethod,opt=o2std,rtlib=nanofp,usb=CDCgen" {
		t.Fatalf("incorrect Blue Pill target: %+v %v", in, err)
	}
	for key, val := range map[string]string{"usb": "HS", "xusb": "HS", "pnum": "OTHER", "upload_method": "dfuMethod", "opt": "osstd,pnum=OTHER", "cpu": "atmega1280", "dbg": "all", "rtlib": "newlib"} {
		if _, err := ValidateAndNormalize(BluePillF103C8, map[string]string{key: val}, sketch, nil); err == nil {
			t.Errorf("accepted %s=%s", key, val)
		}
	}
}

func TestOptionsSchemaRealBoardsTxtAlignment(t *testing.T) {
	hasChoice := func(fqbn, core, menuKey, val string) bool {
		menus, _ := OptionsSchemaForCore(fqbn, core)
		for _, m := range menus {
			if m.Key == menuKey {
				for _, ch := range m.Choices {
					if ch.Value == val {
						return true
					}
				}
			}
		}
		return false
	}

	// S3 has qio120, esp_sr_16, UploadMode=cdc; 4.0.0 adds zigbee_zczr_16MB while 3.3.13 omits it.
	if !hasChoice("esp32:esp32:esp32s3", "3.3.13", "FlashMode", "qio120") {
		t.Fatal("esp32s3 missing FlashMode=qio120")
	}
	if !hasChoice("esp32:esp32:esp32s3", "3.3.13", "PartitionScheme", "esp_sr_16") {
		t.Fatal("esp32s3 missing PartitionScheme=esp_sr_16")
	}
	if !hasChoice("esp32:esp32:esp32s3", "3.3.13", "UploadMode", "cdc") {
		t.Fatal("esp32s3 missing UploadMode=cdc")
	}
	if hasChoice("esp32:esp32:esp32s3", "3.3.13", "PartitionScheme", "zigbee_zczr_16MB") {
		t.Fatal("esp32s3 3.3.13 should not expose 4.0.0-only zigbee_zczr_16MB")
	}
	if !hasChoice("esp32:esp32:esp32s3", "4.0.0", "PartitionScheme", "zigbee_zczr_16MB") {
		t.Fatal("esp32s3 4.0.0 missing zigbee_zczr_16MB")
	}
	if err := ValidateOptionsForCore("esp32:esp32:esp32s3", "3.3.13", map[string]string{"PartitionScheme": "zigbee_zczr_16MB"}); err == nil {
		t.Fatal("expected 3.3.13 validator to reject 4.0.0-only zigbee_zczr_16MB")
	}

	// C5 & C6: 120MHz supported; C5 rejects non-existent 160MHz; C6 4.0.0 adds zigbee_16MB.
	if !hasChoice("esp32:esp32:esp32c5", "3.3.13", "CPUFreq", "120") {
		t.Fatal("esp32c5 missing CPUFreq=120")
	}
	if hasChoice("esp32:esp32:esp32c5", "3.3.13", "CPUFreq", "160") {
		t.Fatal("esp32c5 should not offer CPUFreq=160")
	}
	if _, err := ValidateAndNormalize("esp32:esp32:esp32c5", map[string]string{"CPUFreq": "160"}, "void setup(){} void loop(){}", nil); err == nil {
		t.Fatal("expected esp32c5 to reject CPUFreq=160")
	}
	if !hasChoice("esp32:esp32:esp32c6", "3.3.13", "ZigbeeMode", "ed_debug") {
		t.Fatal("esp32c6 missing ZigbeeMode=ed_debug")
	}
	if !hasChoice("esp32:esp32:esp32c6", "4.0.0", "PartitionScheme", "zigbee_16MB") || hasChoice("esp32:esp32:esp32c6", "3.3.13", "PartitionScheme", "zigbee_16MB") {
		t.Fatal("esp32c6 zigbee_16MB core gating mismatch")
	}

	// Non-S3 boards must not expose/accept qout or dout, and non-esp32 must not expose/accept storage_4MB.
	if _, err := ValidateAndNormalize("esp32:esp32:esp32c3", map[string]string{"FlashMode": "dout"}, "void setup(){} void loop(){}", nil); err == nil {
		t.Fatal("expected esp32c3 to reject FlashMode=dout")
	}
	if !hasChoice("esp32:esp32:esp32", "3.3.13", "PartitionScheme", "storage_4MB") {
		t.Fatal("classic esp32 missing storage_4MB")
	}
	if _, err := ValidateAndNormalize("esp32:esp32:esp32s3", map[string]string{"PartitionScheme": "storage_4MB"}, "void setup(){} void loop(){}", nil); err == nil {
		t.Fatal("expected esp32s3 to reject storage_4MB")
	}
	if _, err := ValidateAndNormalize("esp32:esp32:esp32s3", map[string]string{"ZigbeeMode": "ed"}, "void setup(){} void loop(){}", nil); err == nil {
		t.Fatal("expected esp32s3 to reject ZigbeeMode=ed")
	}
	for _, fqbn := range []string{"esp32:esp32:esp32s2", "esp32:esp32:esp32c5", "esp32:esp32:esp32c6"} {
		if !hasChoice(fqbn, "3.3.13", "FlashSize", "2M") {
			t.Fatalf("%s missing FlashSize=2M", fqbn)
		}
	}
}
