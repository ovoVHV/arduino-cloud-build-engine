package main

import (
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/ops"
	"testing"
)

func TestCapacityHysteresis(t *testing.T) {
	c := pressureControl{}
	s := ops.Capacity{Max: 4, FreeMiB: 2048, CPU: 80}
	for _, n := range []int{4, 4, 3} {
		if got := c.step(s); got.Limit != n {
			t.Fatal(got)
		}
	}
	s.FreeMiB = 250
	if c.step(s).Limit != 1 {
		t.Fatal("emergency")
	}
	s.CPU = 0
	s.FreeMiB = 2100
	for i := 0; i < 5; i++ {
		if c.step(s).Limit != 1 {
			t.Fatal("premature growth")
		}
	}
	if c.step(s).Limit != 2 {
		t.Fatal("capacity not restored")
	}
	s.Memory = -1
	for i := 0; i < 10; i++ {
		if c.step(s).Limit != 2 {
			t.Fatal("bad pressure signal")
		}
	}
	s.Memory = 0
	for i := 0; i < 30; i++ {
		if c.step(s).Limit > 4 {
			t.Fatal("breached ceiling")
		}
	}
	if c.limit != 4 {
		t.Fatal(c.limit)
	}
}

func TestLearnedPresetsAreBoundedAndValidated(t *testing.T) {
	s3 := "esp32:esp32:esp32s3"
	c3 := "esp32:esp32:esp32c3"
	rows := []jobs.PopularOptions{
		{Board: c3, Options: map[string]string{"CDCOnBoot": "cdc"}},
		{Board: c3, Options: map[string]string{"CPUFreq": "bogus"}},
		{Board: s3, Options: map[string]string{"FlashSize": "16M"}},
		{Board: s3, Options: map[string]string{"PSRAM": "opi", "CPUFreq": "160"}},
		{Board: s3, Options: map[string]string{"PSRAM": "opi", "CPUFreq": "160", "FlashSize": "8M"}},
		{Board: c3, Options: map[string]string{"CPUFreq": "80"}},
		{Board: s3, Options: map[string]string{"CPUFreq": "80"}},
	}
	allowed := func(string) bool { return true }
	got := choosePopular(rows, "3.3.13", allowed)
	if len(got) != 2 || got[0].FullFQBN != s3+":CPUFreq=160,PSRAM=opi" || got[1].FullFQBN != c3+":CPUFreq=80" {
		t.Fatalf("wrong set %+v", got)
	}
	if len(choosePopular(rows, "3.3.13", func(string) bool { return false })) != 0 {
		t.Fatal("allowlist bypass")
	}
}
