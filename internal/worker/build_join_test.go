package worker

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/queue"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/storage"
)

type observedCache struct {
	*jobs.MemoryRepository
	lookups chan struct{}
}

func (r *observedCache) LookupCache(ctx context.Context, hash string) (*jobs.ArtifactCacheEntry, error) {
	entry, err := r.MemoryRepository.LookupCache(ctx, hash)
	r.lookups <- struct{}{}
	return entry, err
}

func TestConcurrentBuildJoin(t *testing.T) {
	for _, mode := range []string{"same", "different", "no-cache", "standard", "publisher-failure", "cancel-publisher", "cancel-waiter"} {
		t.Run(mode, func(t *testing.T) {
			const board = "arduino:avr:uno"
			const pool = boards.PoolAVR
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			repo := &observedCache{jobs.NewMemoryRepository(), make(chan struct{}, 8)}
			broker := queue.NewMemoryBroker(8)
			defer broker.Close()
			store, err := storage.NewLocalStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			env := &bom.EnvironmentManifest{
				SchemaVersion: bom.SchemaVersion, BaseFQBN: board, ArchPool: pool,
				CoreVersion: "1.8.8", ArduinoCLIVersion: "1.4.1",
				LibraryAuditPolicy: bom.LibraryAuditPolicy, LibraryExcludedDirs: bom.DefaultLibraryExcludedDirs,
			}
			env.EnvironmentDigest, err = bom.ComputeEnvironmentDigest(env)
			if err != nil {
				t.Fatal(err)
			}
			started, release := make(chan struct{}), make(chan struct{})
			base := &fakeCompiler{}
			fc := &fakeCompiler{fn: func(ctx context.Context, in compiler.CompileInput) (*compiler.CompileOutput, error) {
				if in.OwnerID == "first" {
					close(started)
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case <-release:
					}
					if mode == "publisher-failure" {
						return nil, errors.New("first session only")
					}
				}
				return base.Compile(ctx, in)
			}}
			a, err := NewAgent(Config{
				WorkerID: "join", ArchPool: pool, Slots: 2, HeartbeatInterval: 10 * time.Millisecond,
				CompileGate: NewPriorityCompileGate(2, time.Second),
				Repo:        repo, Broker: broker, Storage: store, Compiler: fc,
				Envs: map[string]*bom.EnvironmentManifest{board: env},
			})
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- a.Run(ctx) }()
			defer func() {
				cancel()
				if err := <-done; err != nil {
					t.Error(err)
				}
			}()
			submit := func(id string) {
				code := "void setup(){} void loop(){}"
				if id == "second" && mode == "different" {
					code = "void setup(){} void loop(){delay(5);}"
				}
				_, _, err := repo.CreateJob(ctx, &jobs.Job{
					JobID: id, OwnerID: id, ArchPool: pool, BaseFQBN: board, FullFQBN: board,
					SourceFiles:  map[string]string{"sketch.ino": code},
					NoCache:      id == "second" && mode == "no-cache",
					StandardLink: id == "second" && mode == "standard",
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := broker.PublishJob(ctx, queue.JobMessage{JobID: id, ArchPool: pool}); err != nil {
					t.Fatal(err)
				}
			}
			wait := func(signal <-chan struct{}) {
				t.Helper()
				select {
				case <-signal:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			terminal := func(id string, want jobs.Status) *jobs.Job {
				t.Helper()
				for {
					j, err := repo.GetJob(ctx, id)
					if err != nil {
						t.Fatal(err)
					}
					if j.Status.IsTerminal() {
						if j.Status != want || j.OwnerID != id {
							t.Fatalf("%s: status=%s owner=%s error=%q", id, j.Status, j.OwnerID, j.ErrorMessage)
						}
						return j
					}
					time.Sleep(time.Millisecond)
				}
			}
			submit("first")
			wait(started)
			wait(repo.lookups)
			submit("second")
			if mode != "no-cache" && mode != "standard" {
				wait(repo.lookups)
			}
			firstStatus, secondStatus := jobs.StatusSucceeded, jobs.StatusSucceeded
			wantCalls := int32(2)
			switch mode {
			case "same":
				wantCalls = 1
			case "different", "no-cache", "standard":
				// These must complete independently while the first compiler is still blocked.
				terminal("second", jobs.StatusSucceeded)
			case "publisher-failure":
				firstStatus = jobs.StatusFailed
			case "cancel-publisher":
				firstStatus = jobs.StatusCancelled
				if _, err := repo.CancelJob(ctx, "first", "cancel"); err != nil {
					t.Fatal(err)
				}
				terminal("second", jobs.StatusSucceeded)
			case "cancel-waiter":
				secondStatus = jobs.StatusCancelled
				wantCalls = 1
				if _, err := repo.CancelJob(ctx, "second", "cancel"); err != nil {
					t.Fatal(err)
				}
				// A cancelled waiter must free its own consumer before publication.
				submit("third")
				wait(repo.lookups)
			}
			close(release)
			first := terminal("first", firstStatus)
			second := terminal("second", secondStatus)
			if mode == "cancel-waiter" && !terminal("third", jobs.StatusSucceeded).CacheHit {
				t.Fatal("cancel affected another waiter")
			}
			if mode == "same" && (first.FirmwareSHA256 == "" || first.FirmwareSHA256 != second.FirmwareSHA256 || second.LogTail != "") {
				t.Fatal("expected verified firmware without publisher logs")
			}
			if mode == "same" && !strings.Contains(a.cfg.Metrics.Render(), `acbe_build_join_wait_seconds_count{arch_pool="avr"} 1`) {
				t.Fatal("expected exactly one build join")
			}
			if second.CacheHit != (mode == "same") || fc.calls.Load() != wantCalls {
				t.Fatalf("cache hit=%v, compiler calls=%d", second.CacheHit, fc.calls.Load())
			}
		})
	}
}
