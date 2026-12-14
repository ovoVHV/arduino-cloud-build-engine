package worker

import (
	"context"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler/planner"
	"testing"
	"time"
)

func TestGateCostAndOwnerRotation(t *testing.T) {
	g := NewPriorityCompileGate(1, time.Second)
	now := time.Now()
	busy := &gateWaiter{owner: "busy", prio: 0, enqueuedAt: now}
	heavy := &gateWaiter{owner: "fresh", prio: 4, enqueuedAt: now}
	quick := &gateWaiter{owner: "new", prio: 1, enqueuedAt: now}
	g.active["busy"] = 1
	if !g.betterWaiter(heavy, busy, now) || !g.betterWaiter(quick, heavy, now) {
		t.Fatal("owner fairness or cost priority")
	}
	heavy.enqueuedAt = now.Add(-time.Minute)
	if !g.betterWaiter(heavy, quick, now) {
		t.Fatal("old build starved")
	}
	delete(g.active, "busy")
	est := planner.Estimate{Key: "k", Class: "heavy", Rank: 4}
	g.observe(est, 100*time.Millisecond)
	rel, e := g.acquireBuild(context.Background(), boards.PoolESP32Xtensa, "a", est)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := g.acquireBuild(ctx, boards.PoolAVR, "b", est); err == nil {
		t.Fatal("canceled waiter admitted")
	}
	rel()
	rel()
	if len(g.active) != 0 || g.inflight != 0 {
		t.Fatal("leaked owner accounting")
	}
}
