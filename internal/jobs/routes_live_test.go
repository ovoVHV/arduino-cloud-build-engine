package jobs

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
)

func TestLivePostgresCoreRoutes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	repo, err := NewPostgresRepository(ctx, livePGDSN(t), true)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	id := NewJobID()
	cfg := queue.NATSConfig{URL: liveNATSURL(t), StreamName: "ACBE_ROUTE_" + strings.ToUpper(id), SubjectPrefix: "acbe.test." + id, MaxDeliver: 1}
	broker, err := queue.NewNATSBroker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()
	nc, err := nats.Connect(cfg.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	if err := broker.EnsureStreams(ctx); err != nil {
		t.Fatal(err)
	}
	defer js.DeleteStream(context.Background(), cfg.StreamName)
	const pool = boards.PoolESP32Xtensa
	const board = "esp32:esp32:esp32s3"
	const newCore = "4.0.0"
	target := queue.Route{Pool: pool, Core: newCore, Board: board}
	if !broker.RouteOffline(ctx, target) {
		t.Fatal("no worker is bound yet")
	}
	type observed struct {
		route queue.Route
		msg   queue.JobMessage
	}
	deliveries := make(chan observed, 6)
	readCtx, stop := context.WithCancel(ctx)
	defer stop()
	old := queue.Route{Pool: pool, Core: "3.3.13"}
	plain := queue.Route{Pool: pool, Core: "3.3.13", Board: "esp32:esp32:esp32"}
	cam := queue.Route{Pool: pool, Core: "3.3.13", Board: "esp32:esp32:esp32cam"}
	routes := []queue.Route{{Pool: pool}, old, plain, target}
	done := make(chan error, len(routes))
	for _, route := range routes {
		read, release, err := broker.BindRoute(ctx, route)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		go func() {
			done <- read(readCtx, func(_ context.Context, d queue.Delivery) error {
				deliveries <- observed{route, d.Message()}
				return d.Ack()
			})
		}()
	}
	if broker.RouteOffline(ctx, target) || broker.RouteOffline(ctx, plain) || !broker.RouteOffline(ctx, cam) ||
		!broker.RouteOffline(ctx, queue.Route{Pool: pool, Core: newCore, Board: plain.Board}) {
		t.Fatal("wrong worker availability")
	}
	// Publish a versioned job only through the outbox. Sending the same envelope
	// via the synchronous path must deduplicate on the same route.
	j, _, err := repo.CreateJob(ctx, &Job{JobID: id, OwnerID: "route-test", BaseFQBN: board, FullFQBN: board, ArchPool: pool, CoreVersion: newCore, SourceFiles: map[string]string{"sketch.ino": "void loop(){}"}})
	if err != nil {
		t.Fatal(err)
	}
	defer repo.pool.Exec(context.Background(), "DELETE FROM build_jobs WHERE job_id=$1", id)
	sweeper := NewRecoverySweeper(repo, broker, nil, time.Second)
	if _, err := sweeper.DispatchOutboxOnce(ctx); err != nil {
		t.Fatal(err)
	}
	for _, m := range []queue.JobMessage{
		{JobID: id, ArchPool: pool, CoreVersion: newCore, BaseFQBN: board, EnqueuedAt: j.CreatedAt},
		{JobID: "plain", ArchPool: pool, CoreVersion: plain.Core, BaseFQBN: plain.Board},
		{JobID: "legacy", ArchPool: pool},
		{JobID: "older", ArchPool: pool, CoreVersion: "3.3.13"},
	} {
		if err := broker.PublishJob(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	expected := map[string]queue.Route{id: target, "legacy": {Pool: pool}, "older": old, "plain": plain}
	for len(expected) > 0 {
		select {
		case got := <-deliveries:
			want, ok := expected[got.msg.JobID]
			if !ok || got.route != want || got.msg.CoreVersion != want.Core || got.msg.BaseFQBN != want.Board {
				t.Fatalf("bad route %+v want %+v", got, want)
			}
			delete(expected, got.msg.JobID)
		case err := <-done:
			t.Fatal(err)
		case <-ctx.Done():
			t.Fatal("missing", expected)
		}
	}
	stop()
	for range routes {
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if len(deliveries) > 0 {
		t.Fatal("duplicate delivery")
	}
}
