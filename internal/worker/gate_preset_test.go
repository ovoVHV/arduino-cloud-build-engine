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

func TestAdaptiveLimitDrainsAndWakesQueuedBuilds(t *testing.T) {
	g := NewPriorityCompileGate(2, time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	first, _ := g.Acquire(ctx, boards.PoolAVR)
	second, _ := g.Acquire(ctx, boards.PoolAVR)
	g.SetLimit(0)
	if _, _, ok := g.TryReserveWarmup(); ok {
		t.Fatal("speculation under pressure")
	}
	waiting := make(chan func(), 1)
	go func() { rel, _ := g.Acquire(ctx, boards.PoolAVR); waiting <- rel }()
	for {
		g.mu.Lock()
		n := len(g.waiters)
		g.mu.Unlock()
		if n == 1 {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("not queued")
		}
		time.Sleep(time.Millisecond)
	}
	first()
	g.mu.Lock()
	pending, active := len(g.waiters), g.inflight
	g.mu.Unlock()
	if pending != 1 || active != 1 {
		t.Fatal("capacity did not drain")
	}
	g.SetLimit(100)
	select {
	case rel := <-waiting:
		if rel == nil {
			t.Fatal("no grant")
		}
		rel()
	case <-ctx.Done():
		t.Fatal("did not wake")
	}
	second()
	if !g.WarmupAllowed() {
		t.Fatal("slot leaked")
	}
}
