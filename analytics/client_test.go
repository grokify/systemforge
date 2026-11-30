package analytics

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

// sink records what it is sent.
type sink struct {
	mu    sync.Mutex
	msgs  []Message
	err   error
	block chan struct{}
}

func (s *sink) Send(ctx context.Context, msgs []Message) error {
	if _, ok := ctx.Deadline(); !ok {
		return errors.New("no deadline")
	}
	if s.block != nil {
		select {
		case <-s.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.msgs = append(s.msgs, msgs...)
	return s.err
}

func (s *sink) messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Message(nil), s.msgs...)
}

var testTime = time.Date(2026, 11, 4, 9, 0, 0, 0, time.UTC)

func newTestClient(t *testing.T, s *sink, edit func(*Config)) (Client, *bytes.Buffer) {
	t.Helper()
	logs := &bytes.Buffer{}
	cfg := Config{
		IDKey:         testKey,
		Events:        StandardEvents(),
		FlushInterval: time.Hour, // only Close or a full batch sends
		Logger:        slog.New(slog.NewTextHandler(logs, nil)),
		Now:           func() time.Time { return testTime },
	}
	if edit != nil {
		edit(&cfg)
	}
	c, err := New(cfg, s)
	if err != nil {
		t.Fatal(err)
	}
	return c, logs
}

func closeClient(t *testing.T, c Client) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func feature(f string) Event {
	return Event{Name: EventFeatureUsed, Site: "build", PrincipalID: "p1", Props: map[string]any{"feature": f}}
}

func TestNewWithoutASenderIsNop(t *testing.T) {
	c, err := New(Config{}, nil)
	if err != nil || c != Nop() {
		t.Errorf("New = %T, %v, want the no-op client", c, err)
	}
}

func TestNewRejectsMisconfiguration(t *testing.T) {
	for name, cfg := range map[string]Config{
		"no key":        {Events: StandardEvents()},
		"short key":     {IDKey: []byte("short"), Events: StandardEvents()},
		"no events":     {IDKey: testKey},
		"personal prop": {IDKey: testKey, Events: Events{"signed_up": {"email"}}},
	} {
		if _, err := New(cfg, &sink{}); !errors.Is(err, ErrConfig) {
			t.Errorf("%s: err = %v, want ErrConfig", name, err)
		}
	}
}

func TestCaptureSendsHashedIDsAndRegisteredProps(t *testing.T) {
	s := &sink{}
	c, logs := newTestClient(t, s, nil)
	c.Capture(context.Background(), Event{
		Name: EventSignupCompleted, Site: "portfolio", PrincipalID: "principal-1", OrganizationID: "org-1",
		Props: map[string]any{"plan": "free", "email": "ann@example.com", "surface": "spoofed"},
	})
	closeClient(t, c)
	msgs := s.messages()
	if len(msgs) != 1 {
		t.Fatalf("sent %d events, want 1", len(msgs))
	}
	m := msgs[0]
	if m.Event != EventSignupCompleted || m.DistinctID != DistinctID(testKey, "principal-1") || !m.Time.Equal(testTime) || m.ID == "" {
		t.Errorf("message = %+v", m)
	}
	p := m.Properties
	if p["site"] != "portfolio" || p["surface"] != SurfaceApp || p["plan"] != "free" ||
		p["org_id"] != OrganizationRef(testKey, "org-1") || len(p) != 4 {
		t.Errorf("properties = %v", p)
	}
	if strings.Contains(logs.String(), "ann@example.com") || !strings.Contains(logs.String(), "property=email") {
		t.Errorf("a removed property must be logged by name only: %s", logs)
	}
}

func TestRegistryCannotChangeAfterNew(t *testing.T) {
	s := &sink{}
	events := StandardEvents()
	c, _ := newTestClient(t, s, func(cfg *Config) { cfg.Events = events })
	events[EventFeatureUsed][0] = "email"
	events["added"] = nil
	c.Capture(context.Background(), feature("a"))
	c.Capture(context.Background(), Event{Name: "added", Site: "build", PrincipalID: "p1"})
	closeClient(t, c)
	if msgs := s.messages(); len(msgs) != 1 || msgs[0].Properties["feature"] != "a" {
		t.Errorf("sent %v", msgs)
	}
}

func TestCaptureDropsInvalidEvents(t *testing.T) {
	s := &sink{}
	c, logs := newTestClient(t, s, nil)
	c.Capture(context.Background(), Event{Name: "page_scrolled", Site: "build", PrincipalID: "p1"})
	closeClient(t, c)
	if len(s.messages()) != 0 || !strings.Contains(logs.String(), "not a registered event") {
		t.Errorf("sent %v, logs %s", s.messages(), logs)
	}
}

func TestFullQueueDropsOldest(t *testing.T) {
	s := &sink{}
	c, logs := newTestClient(t, s, func(cfg *Config) { cfg.QueueSize = 2 })
	for _, f := range []string{"first", "second", "third"} {
		c.Capture(context.Background(), feature(f))
	}
	closeClient(t, c)
	msgs := s.messages()
	if len(msgs) != 2 || msgs[0].Properties["feature"] != "second" || msgs[1].Properties["feature"] != "third" {
		t.Errorf("sent %v", msgs)
	}
	if !strings.Contains(logs.String(), "oldest event dropped") {
		t.Error("the drop was not logged")
	}
}

func TestFullBatchIsSentWithoutWaiting(t *testing.T) {
	s := &sink{}
	c, _ := newTestClient(t, s, func(cfg *Config) { cfg.BatchSize = 2 })
	c.Capture(context.Background(), feature("a"))
	c.Capture(context.Background(), feature("b"))
	deadline := time.Now().Add(5 * time.Second)
	for len(s.messages()) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("a full batch was not sent before Close")
		}
		time.Sleep(5 * time.Millisecond)
	}
	closeClient(t, c)
}

func TestCaptureNeverBlocksOnAStalledSender(t *testing.T) {
	s := &sink{block: make(chan struct{})}
	c, _ := newTestClient(t, s, func(cfg *Config) {
		cfg.BatchSize, cfg.QueueSize = 1, 3
		cfg.Logger = slog.New(slog.DiscardHandler)
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 100 {
			c.Capture(context.Background(), feature("a"))
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Capture blocked on the sender")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := c.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Close = %v, want the context's deadline", err)
	}
	close(s.block)
	closeClient(t, c)
}

func TestSendTimeout(t *testing.T) {
	s := &sink{block: make(chan struct{})}
	c, logs := newTestClient(t, s, func(cfg *Config) { cfg.SendTimeout = 5 * time.Millisecond })
	c.Capture(context.Background(), feature("a"))
	closeClient(t, c)
	if !strings.Contains(logs.String(), "batch dropped") {
		t.Errorf("logs = %s", logs)
	}
}

func TestFailedSendIsLoggedAndDropped(t *testing.T) {
	s := &sink{err: errors.New("unavailable")}
	c, logs := newTestClient(t, s, nil)
	c.Capture(context.Background(), feature("a"))
	closeClient(t, c)
	if !strings.Contains(logs.String(), "batch dropped") || !strings.Contains(logs.String(), "unavailable") {
		t.Errorf("logs = %s", logs)
	}
}

func TestCaptureAfterCloseIsDropped(t *testing.T) {
	s := &sink{}
	c, logs := newTestClient(t, s, nil)
	closeClient(t, c)
	c.Capture(context.Background(), feature("a"))
	if len(s.messages()) != 0 || !strings.Contains(logs.String(), "client closed") {
		t.Errorf("sent %v, logs %s", s.messages(), logs)
	}
	closeClient(t, c) // a second Close is harmless
}
