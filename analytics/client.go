package analytics

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Defaults for [Config].
const (
	DefaultQueueSize     = 1000
	DefaultBatchSize     = 100
	DefaultFlushInterval = 10 * time.Second
	DefaultSendTimeout   = 10 * time.Second
	DefaultMaxValueLen   = 200
)

// Message is one event ready to send: validated, with hashed IDs.
type Message struct {
	ID         string // a UUID, which lets the service drop a duplicate
	Event      string
	DistinctID string
	Properties map[string]any // includes site, surface and org_id
	Time       time.Time      // UTC
}

// Sender delivers messages to an analytics service.
type Sender interface {
	// Send delivers msgs, by ctx's deadline. It may be called until the
	// client's Close returns, and never concurrently. An error must not
	// hold a credential: it is logged, and the messages are dropped.
	Send(ctx context.Context, msgs []Message) error
}

// Config configures a [Client].
type Config struct {
	// IDKey keys the hashes of principal and organization IDs. At least
	// [MinIDKeyLen] bytes. It is a secret, and must not change: a new key
	// makes every person and organization new. Applications that share one
	// can have their people matched with each other, so give each its own.
	IDKey []byte
	// Events are the registered events. Required.
	Events Events

	QueueSize     int           // default DefaultQueueSize
	BatchSize     int           // default DefaultBatchSize
	FlushInterval time.Duration // default DefaultFlushInterval
	SendTimeout   time.Duration // longest one batch may take; default DefaultSendTimeout
	MaxValueLen   int           // longest string value kept; default DefaultMaxValueLen

	Logger *slog.Logger // default slog.Default()
	Now    func() time.Time
}

// New returns a client that sends through sender. Events wait in a bounded
// queue and are sent in batches by one goroutine; a full queue drops the
// oldest event, and a failed send is logged and dropped. A nil sender means
// analytics is off: the client is a no-op and cfg is ignored.
func New(cfg Config, sender Sender) (Client, error) {
	if sender == nil {
		return Nop(), nil
	}
	if len(cfg.IDKey) < MinIDKeyLen {
		return nil, fmt.Errorf("%w: the ID key must be at least %d bytes", ErrConfig, MinIDKeyLen)
	}
	if err := cfg.Events.Validate(); err != nil {
		return nil, err
	}
	events, err := MergeEvents(cfg.Events) // a copy the caller cannot change
	if err != nil {
		return nil, err
	}
	cfg.Events = events
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = DefaultQueueSize
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = DefaultBatchSize
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = DefaultFlushInterval
	}
	if cfg.MaxValueLen <= 0 {
		cfg.MaxValueLen = DefaultMaxValueLen
	}
	if cfg.SendTimeout <= 0 {
		cfg.SendTimeout = DefaultSendTimeout
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	c := &client{
		cfg:     cfg,
		sender:  sender,
		wake:    make(chan struct{}, 1),
		stop:    make(chan struct{}),
		stopped: make(chan struct{}),
	}
	go c.run()
	return c, nil
}

type client struct {
	cfg    Config
	sender Sender

	mu      sync.Mutex
	queue   []Message
	closed  bool
	wake    chan struct{} // a batch is ready
	stop    chan struct{} // Close was called
	stopped chan struct{} // the sender has finished
}

// Capture implements [Client].
func (c *client) Capture(ctx context.Context, e Event) {
	m, err := c.message(ctx, e)
	if err != nil {
		c.cfg.Logger.WarnContext(ctx, "analytics: event dropped", "event", e.Name, "reason", err.Error())
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		c.cfg.Logger.WarnContext(ctx, "analytics: event dropped", "event", e.Name, "reason", "client closed")
		return
	}
	dropped := ""
	if len(c.queue) >= c.cfg.QueueSize {
		dropped = c.queue[0].Event
		c.queue = slices.Delete(c.queue, 0, 1)
	}
	c.queue = append(c.queue, m)
	ready := len(c.queue) >= c.cfg.BatchSize
	c.mu.Unlock()

	if dropped != "" {
		c.cfg.Logger.WarnContext(ctx, "analytics: queue full, oldest event dropped", "event", dropped)
	}
	if ready {
		select {
		case c.wake <- struct{}{}:
		default: // the sender is already woken
		}
	}
}

// message validates e and builds what is sent. Invalid properties are
// removed and logged by name, never by value; an invalid event is an error.
func (c *client) message(ctx context.Context, e Event) (Message, error) {
	props, removed, err := c.cfg.Events.Check(e, c.cfg.MaxValueLen)
	if err != nil {
		return Message{}, err
	}
	for k, reason := range removed {
		c.cfg.Logger.WarnContext(ctx, "analytics: property removed", "event", e.Name, "property", k, "reason", reason)
	}
	props["site"] = e.Site
	props["surface"] = SurfaceApp
	if e.OrganizationID != "" {
		props["org_id"] = OrganizationRef(c.cfg.IDKey, e.OrganizationID)
	}
	at := e.Time
	if at.IsZero() {
		at = c.cfg.Now()
	}
	return Message{
		ID:         uuid.NewString(),
		Event:      e.Name,
		DistinctID: DistinctID(c.cfg.IDKey, e.PrincipalID),
		Properties: props,
		Time:       at.UTC(),
	}, nil
}

// run sends batches until Close, then sends what is left.
func (c *client) run() {
	defer close(c.stopped)
	t := time.NewTicker(c.cfg.FlushInterval)
	defer t.Stop()
	for {
		stopping := false
		select {
		case <-t.C:
		case <-c.wake:
		case <-c.stop:
			stopping = true
		}
		for c.sendNext(context.Background()) {
		}
		if stopping {
			return
		}
	}
}

// sendNext sends up to one batch and reports whether more are waiting.
func (c *client) sendNext(ctx context.Context) bool {
	c.mu.Lock()
	n := min(len(c.queue), c.cfg.BatchSize)
	if n == 0 {
		c.mu.Unlock()
		return false
	}
	msgs := slices.Clone(c.queue[:n])
	c.queue = slices.Delete(c.queue, 0, n)
	more := len(c.queue) > 0
	c.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, c.cfg.SendTimeout)
	defer cancel()
	if err := c.sender.Send(ctx, msgs); err != nil {
		c.cfg.Logger.WarnContext(ctx, "analytics: batch dropped", "events", len(msgs), "error", err.Error())
	}
	return more
}

// Close implements [Client].
func (c *client) Close(ctx context.Context) error {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		close(c.stop)
	}
	c.mu.Unlock()
	select {
	case <-c.stopped:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("analytics: closing: %w", ctx.Err())
	}
}
