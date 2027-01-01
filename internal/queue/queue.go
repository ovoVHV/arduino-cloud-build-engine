package queue

import (
	"context"
	"fmt"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

const (
	StreamName    = "ACBE_JOBS"
	SubjectPrefix = "acbe.jobs"
)

// JobMessage is the lightweight dispatch envelope published to NATS JetStream per ArchPool.
// Source code stays in PostgreSQL so JetStream payloads stay tiny and predictable.
type JobMessage struct {
	JobID       string          `json:"job_id"`
	ArchPool    boards.ArchPool `json:"arch_pool"`
	CoreVersion string          `json:"core_version,omitempty"`
	Attempt     int             `json:"attempt"`
	EnqueuedAt  time.Time       `json:"enqueued_at"`
}

// SubjectForPool returns the isolated JetStream subject for a worker architecture pool.
func SubjectForPool(pool boards.ArchPool) string {
	return fmt.Sprintf("%s.%s", SubjectPrefix, string(pool))
}

// Delivery represents one leased queue message delivered to a worker.
type Delivery interface {
	Message() JobMessage
	Ack() error
	Nak(delay time.Duration) error
	InProgress() error
	Term() error
}

// Broker abstracts NATS JetStream dispatch and per-architecture worker consumption.
type Broker interface {
	EnsureStreams(ctx context.Context) error
	PublishJob(ctx context.Context, msg JobMessage) error
	SubscribePool(ctx context.Context, pool boards.ArchPool, consumerName string, handler func(context.Context, Delivery) error) error
	Close() error
}

// RoutedBroker binds durable readers once, before a worker reports ready.
// An empty core is the original pool subject, also used during rolling upgrades.
type RoutedBroker interface {
	BindRoute(ctx context.Context, pool boards.ArchPool, core string) (Consume, func(), error)
}

type Consume func(context.Context, func(context.Context, Delivery) error) error
