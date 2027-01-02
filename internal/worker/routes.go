package worker

import (
	"context"
	"sort"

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

func (a *Agent) bindReader(ctx context.Context) (queue.Consume, func(), error) {
	if broker, ok := a.cfg.Broker.(queue.RoutedBroker); ok {
		read, release, err := broker.BindRoutes(ctx, a.routes())
		if err != nil {
			return nil, nil, err
		}
		stop := context.AfterFunc(ctx, release)
		return read, func() {
			if stop() {
				release()
			}
		}, nil
	}
	pool := a.cfg.ArchPool
	return func(ctx context.Context, h func(context.Context, queue.Delivery) error) error {
		return a.cfg.Broker.SubscribePool(ctx, pool, "worker_"+string(pool), h)
	}, func() {}, nil
}
