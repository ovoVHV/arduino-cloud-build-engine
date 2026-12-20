package worker

import (
	"context"
	"sync"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler/planner"
)

// CompileGate limits total simultaneous compiler sandboxes on a single host while supporting
// priority-aware, starvation-free scheduling across fast (AVR) and heavy (ESP32) pools.
type CompileGate interface {
	Acquire(ctx context.Context, pool boards.ArchPool) (release func(), err error)
}

// PriorityCompileGate implements a bounded concurrency gate (e.g. cap=4 on 4C4G) that
// prioritizes fast-finishing architecture pools (avr <1s > esp32_riscv ~3.5s > esp32_xtensa ~15s)
// so short builds aren't trapped behind long links, while aging guarantees zero starvation.
type PriorityCompileGate struct {
	mu           sync.Mutex
	capacity     int
	limit        int
	inflight     int
	starveWindow time.Duration
	waiters      []*gateWaiter
	lastOwner    string
	active       map[string]int
	latency      map[string]time.Duration
}

type gateWaiter struct {
	owner      string
	pool       boards.ArchPool
	prio       int
	enqueuedAt time.Time
	granted    chan struct{}
	removed    bool
}

func poolPriority(p boards.ArchPool) int {
	switch p {
	case boards.PoolAVR:
		return 0
	case boards.PoolESP32RISCV:
		return 1
	default:
		return 2
	}
}

// NewPriorityCompileGate creates a host-wide compile slot gate with capacity slots and
// starvation aging window (defaults to 15s: any waiter older than starveWindow is promoted
// ahead of newer fast jobs so heavy ESP32 pools always make steady progress).
func NewPriorityCompileGate(capacity int, starveWindow time.Duration) *PriorityCompileGate {
	if capacity <= 0 {
		capacity = 1
	}
	if starveWindow <= 0 {
		starveWindow = 15 * time.Second
	}
	return &PriorityCompileGate{
		capacity: capacity, limit: capacity,
		active: map[string]int{}, latency: map[string]time.Duration{},
		starveWindow: starveWindow,
	}
}

func (g *PriorityCompileGate) Acquire(ctx context.Context, pool boards.ArchPool) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return g.acquire(ctx, pool, "", poolPriority(pool))
}

func (g *PriorityCompileGate) acquireBuild(ctx context.Context, pool boards.ArchPool, owner string, cost planner.Estimate) (func(), error) {
	g.mu.Lock()
	estimate := g.latency[cost.Key]
	g.mu.Unlock()
	rank := cost.Rank
	if estimate > 0 && estimate < time.Second {
		rank = 1
	}
	if estimate > 8*time.Second {
		rank = 4
	}
	return g.acquire(ctx, pool, owner, rank)
}
func (g *PriorityCompileGate) observe(cost planner.Estimate, d time.Duration) {
	if d <= 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if prev := g.latency[cost.Key]; prev > 0 {
		d = prev*3/4 + d/4
	}
	if len(g.latency) >= 1024 {
		clear(g.latency)
	}
	g.latency[cost.Key] = d
}
func (g *PriorityCompileGate) acquire(ctx context.Context, pool boards.ArchPool, owner string, rank int) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g.mu.Lock()
	if g.inflight < g.limit && len(g.waiters) == 0 {
		g.inflight++
		g.active[owner]++
		g.mu.Unlock()
		return g.makeRelease(owner), nil
	}

	w := &gateWaiter{
		pool: pool,
		prio: rank, owner: owner,
		enqueuedAt: time.Now(),
		granted:    make(chan struct{}),
	}
	g.waiters = append(g.waiters, w)
	g.mu.Unlock()

	select {
	case <-w.granted:
		return g.makeRelease(owner), nil
	case <-ctx.Done():
		g.mu.Lock()
		if !w.removed {
			// Remove w from waiters if not yet granted
			for i, cand := range g.waiters {
				if cand == w {
					g.waiters = append(g.waiters[:i], g.waiters[i+1:]...)
					w.removed = true
					break
				}
			}
			g.mu.Unlock()
			return nil, ctx.Err()
		}
		// w was already granted concurrently -> release slot immediately so we never leak capacity!
		g.mu.Unlock()
		g.release(owner)
		return nil, ctx.Err()
	}
}

func (g *PriorityCompileGate) makeRelease(owner string) func() {
	var once sync.Once
	return func() {
		once.Do(func() { g.release(owner) })
	}
}

func (g *PriorityCompileGate) release(owner string) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.lastOwner = owner
	g.active[owner]--
	if g.active[owner] == 0 {
		delete(g.active, owner)
	}
	g.inflight--
	g.dispatchLocked()
}

// SetLimit drains excess work naturally. Restoring capacity must wake waiters
// immediately, even when no other slot is about to finish.
func (g *PriorityCompileGate) SetLimit(n int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.limit = max(1, min(g.capacity, n))
	g.dispatchLocked()
}

func (g *PriorityCompileGate) dispatchLocked() {
	for g.inflight < g.limit && len(g.waiters) > 0 {
		// Pick best next waiter: any waiter exceeding starveWindow gets highest urgency (oldest first);
		// otherwise share slots by owner, then prefer lower estimated cost, FIFO within a class.
		now := time.Now()
		bestIdx := 0
		for i := 1; i < len(g.waiters); i++ {
			if g.betterWaiter(g.waiters[i], g.waiters[bestIdx], now) {
				bestIdx = i
			}
		}
		chosen := g.waiters[bestIdx]
		g.waiters = append(g.waiters[:bestIdx], g.waiters[bestIdx+1:]...)
		chosen.removed = true
		g.active[chosen.owner]++
		g.inflight++
		close(chosen.granted)
	}
}

func (g *PriorityCompileGate) betterWaiter(a, b *gateWaiter, now time.Time) bool {
	aStarving := now.Sub(a.enqueuedAt) >= g.starveWindow
	bStarving := now.Sub(b.enqueuedAt) >= g.starveWindow
	if aStarving != bStarving {
		return aStarving
	}
	if aStarving && bStarving {
		return a.enqueuedAt.Before(b.enqueuedAt)
	}
	// An idle owner gets a turn before a second slot goes to a busy owner.
	if g.active[a.owner] != g.active[b.owner] {
		return g.active[a.owner] < g.active[b.owner]
	}
	if a.owner != b.owner && g.lastOwner != "" && (a.owner == g.lastOwner || b.owner == g.lastOwner) {
		return b.owner == g.lastOwner
	}
	if a.prio != b.prio {
		return a.prio < b.prio
	}
	return a.enqueuedAt.Before(b.enqueuedAt)
}

// WarmupAllowed only admits background work between foreground builds.
func (g *PriorityCompileGate) WarmupAllowed() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.limit == g.capacity && g.inflight == 0 && len(g.waiters) == 0
}

// Load returns the total active + queued foreground builds sharing this gate so
// multi-file sub-compilers can burst across all cores when solo and scale down under contention.
func (g *PriorityCompileGate) Load() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.inflight + len(g.waiters)
}

// TryReserveWarmup never queues ahead of a build or takes the last slot.
// While the slot is held, quiet reports whether any foreground work arrived.
func (g *PriorityCompileGate) TryReserveWarmup() (release func(), quiet func() bool, ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.limit < 2 || g.limit < g.capacity || g.inflight != 0 || len(g.waiters) != 0 {
		return nil, nil, false
	}
	g.inflight++
	g.active[""]++
	return g.makeRelease(""), func() bool {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.limit == g.capacity && g.inflight == 1 && len(g.waiters) == 0
	}, true
}
