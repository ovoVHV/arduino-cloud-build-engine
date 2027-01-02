package compiler

import (
	"context"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

func TestVariantSeedScope(t *testing.T) {
	r := new(Runner)
	in, err := boards.ValidateAndNormalize(boards.Pico, nil, "void setup(){} void loop(){}", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.WarmVariant(context.Background(), boards.Pico); err == nil {
		t.Fatal("accepted unaudited SDK")
	}
	entry := &unitEntry{}
	r.variantSeeds.Store(boards.Pico, variantSeed{"env", entry})
	if r.variantSeedFor(in, "env") != entry || r.variantSeedFor(in, "other") != nil {
		t.Fatal("wrong SDK scope")
	}
	in.FullFQBN += ":extra=1"
	if r.variantSeedFor(in, "env") != nil {
		t.Fatal("variant seed used on non-default options")
	}
	for _, id := range []string{boards.Minima, boards.UnoR4WiFi} {
		other, err := boards.ValidateAndNormalize(id, nil, "void setup(){} void loop(){}", nil)
		if err != nil || r.variantSeedFor(other, "env") != nil {
			t.Fatalf("variant seed crossed boards: %s", id)
		}
	}
}
