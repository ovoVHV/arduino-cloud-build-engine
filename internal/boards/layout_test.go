package boards

import "testing"

func TestFlashLayout(t *testing.T) {
	const id = "esp32:esp32:esp32s3"
	for _, opts := range []map[string]string{
		{"FlashMode": "opi"}, {"FlashMode": "opi", "PSRAM": "enabled"},
		{"DFUOnBoot": "dfu"}, {"MSCOnBoot": "msc", "USBMode": "hwcdc"},
		{"FlashSize": "4M", "PartitionScheme": "app3M_fat9M_16MB"},
		{"PartitionScheme": "default_8MB"}, {"FlashSize": "2M"},
		{"FlashSize": "16M", "PartitionScheme": "app13M_data7M_32MB"},
	} {
		if ValidateOptionsForCore(id, "3.3.13", opts) == nil {
			t.Fatal(opts)
		}
		if _, err := ValidateAndNormalize(id, opts, "void loop(){}", nil); err == nil {
			t.Fatal(opts)
		}
	}
	for _, id := range SupportedFQBNs() {
		for _, core := range []string{"3.3.13", "4.0.0"} {
			menus, _ := OptionsSchemaForCore(id, core)
			for _, menu := range menus {
				if menu.Key != "PartitionScheme" {
					continue
				}
				for _, ch := range menu.Choices {
					if menu.MinFlashMB[ch.Value] == 0 {
						t.Fatal(id, core, ch.Value)
					}
				}
			}
		}
	}
	if err := ValidateOptionsForCore(id, "3.3.13", map[string]string{"FlashSize": "16M", "PartitionScheme": "app3M_fat9M_16MB"}); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateAndNormalize(id, nil, "", map[string]string{"sketch.ino": "void loop(){}", "sketch.ino.cpp": "int a;"}); err == nil {
		t.Fatal("accepted generated source filename")
	}
}
