package worker

import (
	"context"
	"sort"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
)

// Mirror supportsJob using the audited board set for each individual runtime.
// Keep the old pool/core consumers during a worker-first rolling upgrade.
func (a *Agent) routes() []queue.Route {
	pool := a.cfg.ArchPool
	set := map[queue.Route]bool{{Pool: pool}: true}
	add := func(core, board string, isDefault bool) {
		if pool == boards.PoolAVR {
			core = "" // API normalizes the sole AVR version to an empty string.
		}
		set[queue.Route{Pool: pool, Core: core, Board: board}] = true
		if pool.IsESP32() {
			set[queue.Route{Pool: pool, Core: core}] = true
			if isDefault {
				set[queue.Route{Pool: pool, Board: board}] = true
			}
		}
	}
	if len(a.runtimes) > 0 {
		for ver, rt := range a.runtimes {
			for board := range rt.envs {
				add(ver, board, ver == a.defaultCoreVersion)
			}
		}
	} else {
		for board, env := range a.cfg.Envs {
			add(env.CoreVersion, board, true)
		}
	}
	var routes []queue.Route
	for route := range set {
		routes = append(routes, route)
	}
	sort.Slice(routes, func(i, j int) bool {
		if routes[i].Core != routes[j].Core {
			return routes[i].Core < routes[j].Core
		}
		return routes[i].Board < routes[j].Board
	})
	return routes
}

func (a *Agent) bindReaders(ctx context.Context) ([]queue.Consume, func(), error) {
	pool := a.cfg.ArchPool
	broker, ok := a.cfg.Broker.(queue.RoutedBroker)
	if !ok {
		return []queue.Consume{func(ctx context.Context, h func(context.Context, queue.Delivery) error) error {
			return a.cfg.Broker.SubscribePool(ctx, pool, "worker_"+string(pool), h)
		}}, func() {}, nil
	}
	var readers []queue.Consume
	var releases []func()
	release := func() {
		for _, closeRoute := range releases {
			closeRoute()
		}
	}
	for _, route := range a.routes() {
		read, closeRoute, err := broker.BindRoute(ctx, route)
		if err != nil {
			release()
			return nil, nil, err
		}
		readers = append(readers, read)
		releases = append(releases, closeRoute)
	}
	stop := context.AfterFunc(ctx, release)
	return readers, func() {
		if stop() {
			release()
		}
	}, nil
}

// Share the original per-pool slot cap across all readers. A delivery waiting
// here must extend its JetStream ack deadline but must not claim a DB lease.
func (a *Agent) dispatch(intake, work context.Context, slots chan int, del queue.Delivery) error {
	tick := time.NewTicker(a.cfg.HeartbeatInterval)
	defer tick.Stop()
	for {
		select {
		case <-intake.Done():
			return del.Nak(time.Second)
		case <-tick.C:
			if err := del.InProgress(); err != nil {
				return err
			}
		case slot := <-slots:
			defer func() { slots <- slot }()
			if intake.Err() != nil {
				return del.Nak(time.Second)
			}
			return a.ProcessDelivery(work, slot, del)
		}
	}
}
