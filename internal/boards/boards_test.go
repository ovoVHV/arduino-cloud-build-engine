package boards

import (
	"strings"
	"testing"
)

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

	t.Run("rejects oversized source", func(t *testing.T) {
		big := strings.Repeat("A", MaxTotalSourceSize+1)
		if _, err := ValidateAndNormalize("esp32:esp32:esp32c3", nil, big, nil); err == nil {
			t.Fatal("expected size limit error")
		}
	})
}
