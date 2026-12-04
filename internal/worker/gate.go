package worker

import (
	"context"
	"sync"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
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
	inflight     int
	starveWindow time.Duration
	waiters      []*gateWaiter
}

type gateWaiter struct {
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
		capacity:     capacity,
		starveWindow: starveWindow,
	}
}

func (g *PriorityCompileGate) Acquire(ctx context.Context, pool boards.ArchPool) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	g.mu.Lock()
	if g.inflight < g.capacity && len(g.waiters) == 0 {
		g.inflight++
		g.mu.Unlock()
		return g.makeRelease(), nil
	}

	w := &gateWaiter{
		pool:       pool,
		prio:       poolPriority(pool),
		enqueuedAt: time.Now(),
		granted:    make(chan struct{}),
	}
	g.waiters = append(g.waiters, w)
	g.mu.Unlock()

	select {
	case <-w.granted:
		return g.makeRelease(), nil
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
		g.release()
		return nil, ctx.Err()
	}
}

func (g *PriorityCompileGate) makeRelease() func() {
	var once sync.Once
	return func() {
		once.Do(g.release)
	}
}

func (g *PriorityCompileGate) release() {
	g.mu.Lock()
	defer g.mu.Unlock()

	if len(g.waiters) == 0 {
		if g.inflight > 0 {
			g.inflight--
		}
		return
	}

	// Pick best next waiter: any waiter exceeding starveWindow gets highest urgency (oldest first);
	// otherwise pick lowest prio number (avr=0 > esp32_riscv=1 > esp32_xtensa=2), FIFO within same prio.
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
	// inflight count stays constant because capacity transfers directly to chosen!
	close(chosen.granted)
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
	if a.prio != b.prio {
		return a.prio < b.prio
	}
	return a.enqueuedAt.Before(b.enqueuedAt)
}
