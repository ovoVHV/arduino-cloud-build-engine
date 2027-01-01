package boards

import (
	"strings"
	"testing"
)

func TestModelProfiles(t *testing.T) {
	seen := make(map[string]string)
	for _, id := range SupportedFQBNs() {
		spec, _ := Lookup(id)
		key := spec.ProfileKey()
		if key == "" || seen[key] != "" || DisplayName(id) == id {
			t.Fatalf("missing name or duplicate profile %q: %s and %s", key, seen[key], id)
		}
		seen[key] = id
		if !IsModelBoard(id) || id == ProMini {
			continue
		}
		generic, ok := Lookup("esp32:esp32:" + spec.Chip)
		if !ok || !spec.ArchPool.IsESP32() || spec.SDKSubdir != generic.SDKSubdir || spec.VariantName == "" {
			t.Fatalf("invalid SDK or variant: %+v", spec)
		}
		opts := map[string]string{"FlashSize": "16M"}
		if _, err := ValidateAndNormalize(id, opts, "void setup(){}", nil); err == nil || ValidateOptionsForCore(id, "3.3.13", opts) == nil {
			t.Fatalf("generic menu leaked into %s", id)
		}
	}
	for _, id := range DefaultFQBNs() {
		if IsModelBoard(id) {
			t.Fatalf("optional board in baseline: %s", id)
		}
	}
}

func TestValidateAndNormalize(t *testing.T) {
	t.Run("valid single file with sorted board options", func(t *testing.T) {
		in, err := ValidateAndNormalize("esp32:esp32:esp32s3", map[string]string{
			"PartitionScheme": "huge_app",
			"FlashMode":       "dio",
		}, "void setup(){} void loop(){}", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		wantFQBN := "esp32:esp32:esp32s3:FlashMode=dio,PartitionScheme=huge_app"
		if in.FullFQBN != wantFQBN {
			t.Fatalf("FullFQBN = %q, want %q", in.FullFQBN, wantFQBN)
		}
		if in.Spec.ArchPool != PoolESP32Xtensa {
			t.Fatalf("ArchPool = %q, want %q", in.Spec.ArchPool, PoolESP32Xtensa)
		}
	})

	t.Run("rejects path traversal and config injection filenames", func(t *testing.T) {
		badFiles := []map[string]string{
			{"sketch.ino": "void setup(){}", "../etc/passwd": "x"},
			{"sketch.ino": "void setup(){}", "platform.local.txt": "recipe.c.o.pattern=id"},
			{"sketch.ino": "void setup(){}", "sketch.yaml": "profiles:"},
			{"helper.h": "#define X 1"},
		}
		for _, bf := range badFiles {
			if _, err := ValidateAndNormalize("arduino:avr:uno", nil, "", bf); err == nil {
				t.Fatalf("expected error for %v, got nil", bf)
			}
		}
	})

	t.Run("rejects unsupported board and unsafe option", func(t *testing.T) {
		if _, err := ValidateAndNormalize("rp2040:rp2040:rpipico", nil, "void setup(){}", nil); err == nil {
			t.Fatal("expected error for unsupported board")
		}
		if _, err := ValidateAndNormalize("esp32:esp32:esp32", map[string]string{
			"PartitionScheme": "default;rm -rf /",
		}, "void setup(){}", nil); err == nil {
			t.Fatal("expected error for injected board option")
		}
	})

	t.Run("avr uno/nano/mega options validation", func(t *testing.T) {
		if _, err := ValidateAndNormalize("arduino:avr:uno", map[string]string{"cpu": "atmega328"}, "void setup(){} void loop(){}", nil); err == nil {
			t.Fatal("expected uno to reject board_options")
		}
		for _, cpu := range []string{"atmega328", "atmega328old", "atmega168"} {
			in, err := ValidateAndNormalize("arduino:avr:nano", map[string]string{"cpu": cpu}, "void setup(){} void loop(){}", nil)
			if err != nil {
				t.Fatalf("nano cpu=%s failed: %v", cpu, err)
			}
			if in.Spec.ArchPool != PoolAVR || in.Spec.Chip != "avr_nano" || in.FullFQBN != "arduino:avr:nano:cpu="+cpu {
				t.Fatalf("unexpected nano normalized: %+v", in)
			}
		}
		if _, err := ValidateAndNormalize("arduino:avr:nano", map[string]string{"cpu": "atmega2560"}, "void setup(){} void loop(){}", nil); err == nil {
			t.Fatal("expected nano to reject atmega2560")
		}
		for _, cpu := range []string{"atmega2560", "atmega1280"} {
			in, err := ValidateAndNormalize("arduino:avr:mega", map[string]string{"cpu": cpu}, "void setup(){} void loop(){}", nil)
			if err != nil {
				t.Fatalf("mega cpu=%s failed: %v", cpu, err)
			}
			if in.Spec.ArchPool != PoolAVR || in.Spec.Chip != "avr_mega" || in.FullFQBN != "arduino:avr:mega:cpu="+cpu {
				t.Fatalf("unexpected mega normalized: %+v", in)
			}
		}
		if _, err := ValidateAndNormalize("arduino:avr:mega", map[string]string{"cpu": "atmega328"}, "void setup(){} void loop(){}", nil); err == nil {
			t.Fatal("expected mega to reject atmega328")
		}
	})

	t.Run("rejects oversized source", func(t *testing.T) {
		big := strings.Repeat("A", MaxTotalSourceSize+1)
		if _, err := ValidateAndNormalize("esp32:esp32:esp32c3", nil, big, nil); err == nil {
			t.Fatal("expected size limit error")
		}
	})
}
