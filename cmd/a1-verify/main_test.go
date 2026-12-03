package main

import (
	"path/filepath"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler"
)

func TestGoldenFixtureCoversAllFrozenBoardsAndEnforcesParity(t *testing.T) {
	fxPath := filepath.Join("..", "..", "testdata", "phase2_regression_golden.json")
	fx, err := loadGoldenFixture(fxPath)
	if err != nil {
		t.Fatalf("loadGoldenFixture: %v", err)
	}
	if len(fx.Cases) != 4 {
		t.Fatalf("expected 4 golden cases (AVR + ESP32 + S3 + C3), got %d", len(fx.Cases))
	}

	for _, tc := range fx.Cases {
		exact := &compiler.CompileOutput{
			FirmwareName: tc.ExpectedFirmwareName,
			FirmwareSize: tc.ExpectedSize,
			SHA256:       tc.ExpectedSHA256,
		}
		if err := verifyGoldenMatch(tc, exact); err != nil {
			t.Fatalf("expected exact match to pass for %s: %v", tc.Name, err)
		}

		badSHA := *exact
		badSHA.SHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
		if err := verifyGoldenMatch(tc, &badSHA); err == nil {
			t.Fatalf("expected SHA256 mismatch to fail for %s", tc.Name)
		}

		badSize := *exact
		badSize.FirmwareSize++
		if err := verifyGoldenMatch(tc, &badSize); err == nil {
			t.Fatalf("expected size mismatch to fail for %s", tc.Name)
		}

		badName := *exact
		badName.FirmwareName = "firmware.bin"
		if err := verifyGoldenMatch(tc, &badName); err == nil {
			t.Fatalf("expected firmware name mismatch to fail for %s", tc.Name)
		}
	}
}
