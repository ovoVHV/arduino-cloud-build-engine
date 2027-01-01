package main

import "testing"

func TestWorkload(t *testing.T) {
	for _, n := range []int{30, 100, 1000} {
		counts := map[string]int{}
		for i := 0; i < n; i++ {
			b, _ := makeSketch("mixed100", i, n, "r1")
			counts[b]++
		}
		for b, pct := range map[string]int{"arduino:avr:uno": 50, "esp32:esp32:esp32c3": 30, "esp32:esp32:esp32": 10, "esp32:esp32:esp32s3": 10} {
			if counts[b] != pct*n/100 {
				t.Fatal(n, counts)
			}
		}
	}
	if b, _ := makeSketch("esp32s3", 0, 1, "r1"); b != "esp32:esp32:esp32s3" {
		t.Fatal(b)
	}
	if b, _ := makeSketch("typo", 0, 1, "r1"); b != "" {
		t.Fatal(b)
	}
}
