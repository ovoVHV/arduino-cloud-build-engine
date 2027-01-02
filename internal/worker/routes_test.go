package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/api"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

func TestRoutesMatchAuditedBoardsPerRuntime(t *testing.T) {
	const plain, cam = "esp32:esp32:esp32", "esp32:esp32:esp32cam"
	a := Agent{cfg: Config{ArchPool: boards.PoolESP32Xtensa}, defaultCoreVersion: "3.3.13",
		runtimes: map[string]*resolvedRuntime{
			"3.3.13": {envs: map[string]*bom.EnvironmentManifest{plain: {}}},
			"4.0.0":  {envs: map[string]*bom.EnvironmentManifest{cam: {}}},
		}}
	bound := map[queue.Route]bool{}
	for _, route := range a.routes() {
		if bound[route] {
			t.Fatalf("duplicate route %+v", route)
		}
		bound[route] = true
	}
	for _, core := range []string{"", "3.3.13", "4.0.0"} {
		for _, board := range []string{plain, cam} {
			route := queue.Route{Pool: a.cfg.ArchPool, Core: core, Board: board}
			if bound[route] != a.supportsJob(&jobs.Job{CoreVersion: core, BaseFQBN: board}) {
				t.Fatalf("advertised routes disagree with worker: %+v", route)
			}
		}
	}
}

// Only the toolchain is mocked. Exercise the real probe, database, publisher,
// durable readers and lease path with exactly one audited board.
func TestLivePostgresBoardAdmission(t *testing.T) {
	dsn, url := os.Getenv("ACBE_LIVE_PG_DSN"), os.Getenv("ACBE_LIVE_NATS_URL")
	if dsn == "" || url == "" {
		t.Skip("requires isolated PostgreSQL and NATS")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || !strings.HasPrefix(cfg.Database, "acbe_test_") {
		t.Fatal("requires an acbe_test_ database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	repo, err := jobs.NewPostgresRepository(ctx, dsn, true)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	db, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	id := jobs.NewJobID()
	q := queue.NATSConfig{URL: url, StreamName: "BOARD_" + id, SubjectPrefix: "acbe.test." + id}
	broker, err := queue.NewNATSBroker(q)
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()
	nc, err := nats.Connect(url)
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
	defer js.DeleteStream(context.Background(), q.StreamName)
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const core = "3.3.13"
	base, env := makeMockESP32Base(t, core)
	fc := &fakeCompiler{}
	a, err := NewAgent(Config{WorkerID: id, ArchPool: boards.PoolESP32Xtensa, Slots: 1,
		Repo: repo, Broker: broker, Storage: store, BaseDir: base, Compiler: fc,
		Envs: map[string]*bom.EnvironmentManifest{env.BaseFQBN: env}})
	if err != nil {
		t.Fatal(err)
	}
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- a.RunReady(ctx, func() { close(ready) }) }()
	select {
	case <-ready:
		defer func() { cancel(); <-done }()
	case err := <-done:
		t.Fatalf("worker exited before readiness: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	srv, err := api.NewServer(api.Config{Repo: repo, Broker: broker, Storage: store, SpoolDir: t.TempDir(),
		EnableModels: true, ESP32CoreVersions: []boards.CoreOption{{Version: core}}})
	if err != nil {
		t.Fatal(err)
	}
	submit := func(board string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/v1/jobs", strings.NewReader(`{"fqbn":"esp32:esp32:`+board+`","code":"void setup(){} void loop(){}","no_cache":true}`))
		req.Header.Set("Idempotency-Key", id+"-"+board)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w
	}
	defer db.Exec(context.Background(), "DELETE FROM build_jobs WHERE idempotency_key IN ($1,$2)", id+"-esp32cam", id+"-esp32")
	if w := submit("esp32cam"); w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
		t.Fatalf("CAM: %d %s", w.Code, w.Body)
	}
	var exists bool
	if err := db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM build_jobs WHERE idempotency_key=$1)", id+"-esp32cam").Scan(&exists); err != nil || exists {
		t.Fatalf("unsupported board persisted: exists=%t err=%v", exists, err)
	}
	w := submit("esp32")
	var created jobs.Job
	if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &created) != nil || created.JobID == "" {
		t.Fatalf("ESP32: %d %s", w.Code, w.Body)
	}
	for ctx.Err() == nil {
		job, err := repo.GetJob(ctx, created.JobID)
		if err != nil {
			t.Fatal(err)
		}
		if job.Status.IsTerminal() {
			if job.Status != jobs.StatusSucceeded || job.Attempt != 1 || fc.calls.Load() != 1 {
				t.Fatalf("status=%s attempts=%d calls=%d", job.Status, job.Attempt, fc.calls.Load())
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal(ctx.Err())
}
