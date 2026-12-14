// Package planner classifies compile work without parsing or persisting source text.
package planner

import (
	"strings"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

type Estimate struct {
	Class, Key string
	Rank       int
}

func Predict(in *boards.NormalizedInput, core string, split bool) Estimate {
	size, includes := 0, 0
	heavy := false
	for _, src := range in.Files {
		size += len(src)
		includes += strings.Count(src, "#include")
		for _, h := range []string{"BLEDevice.h", "NimBLEDevice.h", "U8g2lib.h", "ESPAsyncWebServer.h", "TFT_eSPI.h", "FastLED.h"} {
			if strings.Contains(src, h) {
				heavy = true
				break
			}
		}
	}
	class, rank := "standard", 3
	switch {
	case boards.IsAVRChip(in.Spec.Chip):
		class, rank = "avr", 0
	case heavy || includes >= 5 || size > 32768 || len(in.Files) > 6:
		class, rank = "heavy", 4
	case split && len(in.BoardOptions) == 0:
		class, rank = "split", 1
	case split:
		class, rank = "custom", 2
	}
	return Estimate{Class: class, Key: in.FullFQBN + "|" + core + "|" + class, Rank: rank}
}
