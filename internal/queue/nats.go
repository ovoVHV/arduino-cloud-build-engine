package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// NATSConfig configures the NATS JetStream distributed queue broker.
type NATSConfig struct {
	URL           string
	StreamName    string        // defaults to ACBE_JOBS
	SubjectPrefix string        // defaults to acbe.jobs
	AckWait       time.Duration // defaults to 45s (workers extend via InProgress heartbeats)
	MaxDeliver    int           // defaults to 5
}

// NATSBroker implements Broker over NATS JetStream using durable per-ArchPool pull consumers.
type NATSBroker struct {
	nc            *nats.Conn
	js            jetstream.JetStream
	streamName    string
	subjectPrefix string
	ackWait       time.Duration
	maxDeliver    int
}

// NewNATSBroker connects to NATS and initializes JetStream.
func NewNATSBroker(cfg NATSConfig) (*NATSBroker, error) {
	if strings.TrimSpace(cfg.URL) == "" {
		return nil, errors.New("queue: NATS URL is required")
	}
	if cfg.StreamName == "" {
		cfg.StreamName = StreamName
	}
	if strings.TrimSpace(cfg.SubjectPrefix) == "" {
		cfg.SubjectPrefix = SubjectPrefix
	}
	if cfg.AckWait <= 0 {
		cfg.AckWait = 45 * time.Second
	}
	if cfg.MaxDeliver <= 0 {
		cfg.MaxDeliver = 5
	}
	nc, err := nats.Connect(cfg.URL,
		nats.Name("acbe-jetstream-client"),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(2*time.Second),
	)
	if err != nil {
		return nil, fmt.Errorf("queue: connect nats %s: %w", cfg.URL, err)
	}
	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("queue: init jetstream: %w", err)
	}
	return &NATSBroker{
		nc:            nc,
		js:            js,
		streamName:    cfg.StreamName,
		subjectPrefix: strings.TrimSuffix(strings.TrimSpace(cfg.SubjectPrefix), "."),
		ackWait:       cfg.AckWait,
		maxDeliver:    cfg.MaxDeliver,
	}, nil
}

func (b *NATSBroker) subjectForPool(pool boards.ArchPool) string {
	return b.subjectPrefix + "." + string(pool)
}

// EnsureStreams creates or updates the durable JetStream stream covering all ArchPool subjects.
func (b *NATSBroker) EnsureStreams(ctx context.Context) error {
	_, err := b.js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:      b.streamName,
		Subjects:  []string{b.subjectPrefix + ".>"},
		Retention: jetstream.WorkQueuePolicy,
		Storage:   jetstream.FileStorage,
		MaxAge:    24 * time.Hour,
		Replicas:  1,
	})
	if err != nil {
		return fmt.Errorf("queue: ensure stream %s: %w", b.streamName, err)
	}
	return nil
}

// PublishJob publishes msg to its ArchPool subject with deterministic Nats-Msg-Id deduplication.
func (b *NATSBroker) PublishJob(ctx context.Context, msg JobMessage) error {
	if msg.EnqueuedAt.IsZero() {
		msg.EnqueuedAt = time.Now().UTC()
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("queue: marshal job message: %w", err)
	}
	subject := b.subjectForPool(msg.ArchPool)
	if msg.ArchPool.IsESP32() && msg.CoreVersion != "" {
		if !boards.IsValidCoreVersion(msg.CoreVersion) {
			return errors.New("queue: invalid ESP32 core version")
		}
		subject += ".core." + coreToken(msg.CoreVersion)
	}
	msgID := fmt.Sprintf("%s-a%d-%d", msg.JobID, msg.Attempt, msg.EnqueuedAt.UnixNano())
	if _, err := b.js.Publish(ctx, subject, raw, jetstream.WithMsgID(msgID)); err != nil {
		return fmt.Errorf("queue: publish %s to %s: %w", msg.JobID, subject, err)
	}
	return nil
}

type natsDelivery struct {
	raw jetstream.Msg
	msg JobMessage
}

func (d *natsDelivery) Message() JobMessage { return d.msg }
func (d *natsDelivery) Ack() error          { return d.raw.Ack() }
func (d *natsDelivery) InProgress() error   { return d.raw.InProgress() }
func (d *natsDelivery) Term() error         { return d.raw.Term() }
func (d *natsDelivery) Nak(delay time.Duration) error {
	if delay > 0 {
		return d.raw.NakWithDelay(delay)
	}
	return d.raw.Nak()
}

func coreToken(core string) string {
	return strings.ReplaceAll(strings.TrimSpace(core), ".", "_")
}

// Keep liveness requests outside the persistent jobs stream. Busy workers
// still answer; an empty pull queue is not a reliable sign of availability.
func (b *NATSBroker) probeSubject(pool boards.ArchPool, core string) string {
	return "_ACBE.ready." + b.subjectForPool(pool) + "." + coreToken(core)
}

func (b *NATSBroker) CoreOffline(ctx context.Context, pool boards.ArchPool, core string) bool {
	ctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	_, err := b.nc.RequestWithContext(ctx, b.probeSubject(pool, core), nil)
	return errors.Is(err, nats.ErrNoResponders)
}

func (b *NATSBroker) BindRoute(ctx context.Context, pool boards.ArchPool, core string) (Consume, func(), error) {
	if core != "" && (!pool.IsESP32() || !boards.IsValidCoreVersion(core)) {
		return nil, nil, errors.New("queue: invalid core route")
	}
	reader, err := b.consumer(ctx, pool, "", core)
	if err != nil {
		return nil, nil, err
	}
	release := func() {}
	if core != "" {
		sub, err := b.nc.QueueSubscribe(b.probeSubject(pool, core), "acbe-ready", func(m *nats.Msg) {
			_ = m.Respond([]byte("ok"))
		})
		if err != nil {
			return nil, nil, err
		}
		release = func() { _ = sub.Unsubscribe() }
		if err := b.nc.FlushTimeout(2 * time.Second); err != nil {
			release()
			return nil, nil, err
		}
	}
	return func(ctx context.Context, handler func(context.Context, Delivery) error) error {
		return consume(ctx, reader, handler)
	}, release, nil
}

func (b *NATSBroker) consumer(ctx context.Context, pool boards.ArchPool, consumerName, core string) (jetstream.Consumer, error) {
	if consumerName == "" {
		consumerName = "worker_" + string(pool)
	}
	subject := b.subjectForPool(pool)
	if core != "" {
		consumerName += "_core_" + coreToken(core)
		subject += ".core." + coreToken(core)
	}
	consumer, err := b.js.CreateOrUpdateConsumer(ctx, b.streamName, jetstream.ConsumerConfig{
		Durable:       consumerName,
		FilterSubject: subject,
		AckPolicy:     jetstream.AckExplicitPolicy,
		AckWait:       b.ackWait,
		MaxDeliver:    b.maxDeliver,
		MaxAckPending: 256,
	})
	if err != nil {
		return nil, fmt.Errorf("queue: ensure consumer %s: %w", consumerName, err)
	}
	return consumer, nil
}

// SubscribePool creates a durable pull consumer filtered strictly to pool's subject and
// pulls messages one-by-one (backpressure friendly so workers never hoard unstarted jobs).
func (b *NATSBroker) SubscribePool(ctx context.Context, pool boards.ArchPool, consumerName string, handler func(context.Context, Delivery) error) error {
	consumer, err := b.consumer(ctx, pool, consumerName, "")
	if err != nil {
		return err
	}
	return consume(ctx, consumer, handler)
}

func consume(ctx context.Context, consumer jetstream.Consumer, handler func(context.Context, Delivery) error) error {
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msgs, err := consumer.Fetch(1, jetstream.FetchMaxWait(2*time.Second))
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				continue
			}
			return fmt.Errorf("queue: fetch: %w", err)
		}
		for raw := range msgs.Messages() {
			var jm JobMessage
			if err := json.Unmarshal(raw.Data(), &jm); err != nil {
				_ = raw.Term()
				continue
			}
			del := &natsDelivery{raw: raw, msg: jm}
			if err := handler(ctx, del); err != nil {
				_ = del.Nak(2 * time.Second)
			}
		}
		if fetchErr := msgs.Error(); fetchErr != nil && !errors.Is(fetchErr, nats.ErrTimeout) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(fetchErr, jetstream.ErrConsumerDeleted) {
				return fetchErr
			}
		}
	}
}

func (b *NATSBroker) Ping(ctx context.Context) error {
	if b.nc == nil || !b.nc.IsConnected() {
		return errors.New("queue: nats connection not connected")
	}
	if _, err := b.js.Stream(ctx, b.streamName); err != nil {
		return fmt.Errorf("queue: jetstream stream %s unavailable: %w", b.streamName, err)
	}
	return nil
}

func (b *NATSBroker) Close() error {
	if b.nc != nil {
		b.nc.Close()
	}
	return nil
}
