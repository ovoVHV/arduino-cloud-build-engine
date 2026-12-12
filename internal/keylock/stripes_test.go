package keylock

import (
	"strconv"
	"sync"
	"testing"
)

func TestStripesBounded(t *testing.T) {
	var table Stripes
	seen := make(map[*sync.Mutex]bool)
	for i := 0; i < 10000; i++ {
		key := strconv.Itoa(i)
		mu := table.For(key)
		if table.For(key) != mu {
			t.Fatal("same key received distinct locks")
		}
		seen[mu] = true
	}
	if len(seen) > 256 || len(seen) < 2 {
		t.Fatalf("unexpected number of distinct locks: %d", len(seen))
	}
}
