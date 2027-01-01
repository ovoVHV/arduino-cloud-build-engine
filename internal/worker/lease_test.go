package worker

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

type writeFault struct {
	*jobs.MemoryRepository
	fault error
}

func (r *writeFault) FailJob(context.Context, string, string, string, jobs.FailureResult) (*jobs.Job, error) {
	return nil, r.fault
}
func (r *writeFault) CompleteJob(ctx context.Context, id, w, tok string, res jobs.CompletionResult) (*jobs.Job, error) {
	if res.CacheHit {
		return nil, r.fault
	}
	return r.MemoryRepository.CompleteJob(ctx, id, w, tok, res)
}
func (r *writeFault) RenewLease(ctx context.Context, id, w, tok string, d time.Duration) (time.Time, error) {
	<-ctx.Done()
	return time.Time{}, ctx.Err()
}

type trackedDelivery struct {
	incompatibleDelivery
	acks int
}

func (d *trackedDelivery) Ack() error { d.acks++; return nil }

func TestDeliveryWriteFailure(t *testing.T) {
	const board = "arduino:avr:uno"
	ctx := context.Background()
	repo := &writeFault{jobs.NewMemoryRepository(), errors.New("connection unavailable")}
	broker := queue.NewMemoryBroker(8)
	defer broker.Close()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := &bom.EnvironmentManifest{SchemaVersion: bom.SchemaVersion, BaseFQBN: board, ArchPool: boards.PoolAVR, CoreVersion: "1.8.8", ArduinoCLIVersion: "1.4.1", LibraryAuditPolicy: bom.LibraryAuditPolicy, LibraryExcludedDirs: bom.DefaultLibraryExcludedDirs}
	env.EnvironmentDigest, err = bom.ComputeEnvironmentDigest(env)
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeCompiler{}
	agent, err := NewAgent(Config{WorkerID: "write-test", ArchPool: boards.PoolAVR, Repo: repo, Broker: broker, Storage: store, Compiler: fc, Envs: map[string]*bom.EnvironmentManifest{board: env}})
	if err != nil {
		t.Fatal(err)
	}
	submit := func(code string, nak bool) {
		t.Helper()
		j, _, err := repo.CreateJob(ctx, &jobs.Job{JobID: jobs.NewJobID(), BaseFQBN: board, FullFQBN: board, ArchPool: boards.PoolAVR, SourceFiles: map[string]string{"sketch.ino": code}})
		if err != nil {
			t.Fatal(err)
		}
		del := &trackedDelivery{}
		del.message = queue.JobMessage{JobID: j.JobID, ArchPool: j.ArchPool}
		if err := agent.ProcessDelivery(ctx, 0, del); err != nil {
			t.Fatal(err)
		}
		if del.declined != nak || (del.acks == 1) == nak {
			t.Fatalf("nak=%v ack=%d want nak=%v", del.declined, del.acks, nak)
		}
	}
	const code = "void setup(){} void loop(){}"
	submit(code, false)
	submit(code, true)
	submit("", true)
	repo.fault = jobs.ErrLeaseMismatch
	submit(code, false)
	submit("", false)
	if fc.calls.Load() != 1 {
		t.Fatalf("unexpected compile calls: %d", fc.calls.Load())
	}
}

func TestHeartbeatStalledDatabase(t *testing.T) {
	a := Agent{cfg: Config{Repo: &writeFault{}, HeartbeatInterval: 20 * time.Millisecond, LeaseDuration: 110 * time.Millisecond}}
	ctx, cancel := context.WithCancel(context.Background())
	lost, stop := a.watchLease(ctx, cancel, &jobs.LeaseClaim{Job: &jobs.Job{JobID: "stalled"}}, &trackedDelivery{})
	defer stop()
	select {
	case <-ctx.Done():
		if !lost.Load() {
			t.Fatal("lease loss not signaled")
		}
	case <-time.After(time.Second):
		t.Fatal("blocked renewal did not cancel compiler")
	}
}
