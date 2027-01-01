package worker

import (
	"context"
	"sort"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
)

// Keep the original durable consumer for old messages and unversioned jobs.
// Explicit ESP32 versions never compete with incompatible SDK installations.
func (a *Agent) bindReaders(ctx context.Context) ([]queue.Consume, func(), error) {
	pool := a.cfg.ArchPool
	broker, ok := a.cfg.Broker.(queue.RoutedBroker)
	if !ok {
		return []queue.Consume{func(ctx context.Context, h func(context.Context, queue.Delivery) error) error {
			return a.cfg.Broker.SubscribePool(ctx, pool, "worker_"+string(pool), h)
		}}, func() {}, nil
	}
	versions := map[string]bool{"": true}
	if pool.IsESP32() {
		if len(a.runtimes) > 0 {
			for ver := range a.runtimes {
				versions[ver] = true
			}
		} else {
			for _, env := range a.cfg.Envs {
				versions[env.CoreVersion] = true
			}
		}
	}
	var routes []string
	for v := range versions {
		routes = append(routes, v)
	}
	sort.Strings(routes)
	var readers []queue.Consume
	var releases []func()
	release := func() {
		for _, closeRoute := range releases {
			closeRoute()
		}
	}
	for _, version := range routes {
		read, closeRoute, err := broker.BindRoute(ctx, pool, version)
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
