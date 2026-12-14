package worker

import (
	"context"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

func TestPresetSlotIsIdleOnlyAndBounded(t *testing.T) {
	if _, _, ok := NewPriorityCompileGate(1, time.Second).TryReserveWarmup(); ok {
		t.Fatal("reserved the last slot")
	}
	g := NewPriorityCompileGate(2, time.Second)
	release, quiet, ok := g.TryReserveWarmup()
	if !ok || !quiet() || g.WarmupAllowed() {
		t.Fatal("bad warmup reservation")
	}
	if _, _, ok := g.TryReserveWarmup(); ok {
		t.Fatal("two simultaneous warmups")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done, err := g.Acquire(ctx, boards.PoolAVR)
	if err != nil {
		t.Fatal(err)
	}
	if quiet() {
		t.Fatal("did not see foreground work")
	}
	release()
	release()
	if _, _, ok := g.TryReserveWarmup(); ok {
		t.Fatal("reserved during foreground build")
	}
	done()
	if !g.WarmupAllowed() {
		t.Fatal("leaked capacity")
	}
}
