package bom

import (
	"strings"
	"testing"
)

func TestBuildSemantics(t *testing.T) {
	d := strings.Repeat("a", 64)
	old, err := computeBuildHash("arduino:avr:uno", d, d, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	current, err := ComputeBuildHash("arduino:avr:uno", d, d, "")
	if err != nil || old == current {
		t.Fatal("old engine cache reused", err)
	}
}
