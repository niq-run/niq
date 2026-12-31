package worker

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
)

// fakeChannel satisfies corebus.WorkerSideChannel so the SDK can be exercised
// against a fake bus instead of a gateway.
type fakeChannel struct {
	mu   sync.Mutex
	sent []event.Event
	in   chan event.Event
}

func newFakeChannel() *fakeChannel {
	return &fakeChannel{in: make(chan event.Event, 16)}
}

func (c *fakeChannel) ID() string { return "fake" }

func (c *fakeChannel) Send(_ context.Context, evt event.Event, _ ...string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, evt)
	return nil
}

func (c *fakeChannel) Broadcast(_ context.Context, evt event.Event) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, evt)
	return nil
}

func (c *fakeChannel) Receive(context.Context) (<-chan event.Event, error) {
	return c.in, nil
}

func (c *fakeChannel) Close() error { return nil }

func (c *fakeChannel) push(evt event.Event) { c.in <- evt }

func (c *fakeChannel) snapshot() []event.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]event.Event(nil), c.sent...)
}

// waitFor polls until an event with the wanted type (and request id, when
// given) has been sent.
func waitFor(t *testing.T, ch *fakeChannel, typ event.EventType, reqID string) event.Event {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, evt := range ch.snapshot() {
			if evt.Type != typ {
				continue
			}
			if reqID != "" && evt.RequestId != reqID {
				continue
			}
			return evt
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s (id %q); sent = %+v", typ, reqID, ch.snapshot())
	return event.Event{}
}

func TestNewValidatesOptions(t *testing.T) {
	if _, err := New(Options{WorkerID: "w"}); err == nil {
		t.Fatal("a remote worker without BusURL/Credential must fail")
	}
	if _, err := New(Options{BusURL: "http://x", Credential: "c"}); err == nil {
		t.Fatal("a worker without an id must fail")
	}
	// An injected channel needs no transport options: this is the embedded /
	// test shape.
	if _, err := New(Options{WorkerID: "w", Channel: newFakeChannel()}); err != nil {
		t.Fatalf("channel override should not require BusURL: %v", err)
	}
}

func TestRunAnnouncesPresenceAndServes(t *testing.T) {
	ch := newFakeChannel()
	w, err := New(Options{
		WorkerID:    "weather",
		Type:        "weather",
		Description: "weather lookups",
		Publishes:   []map[string]any{{"type": "weather.report"}},
		Channel:     ch,
	})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	w.Register(Extension{
		Event:       "weather.now",
		Description: "current conditions",
		Parameters:  map[string]any{"type": "object"},
		Response:    map[string]any{"type": "string"},
	}, func(evt Event) {
		tc := ParseToolCall(evt)
		w.ReplyCompleted(tc.CallerID, tc.CallID, "sunny", tc.TraceID)
	})

	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() { runErr <- w.Run(ctx) }()

	// Presence first: a ready broadcast with {type, description} and no
	// contract snapshot.
	ready := waitFor(t, ch, event.TypeWorkerReady, "")
	if ready.Payload["type"] != "weather" {
		t.Fatalf("ready payload = %+v", ready.Payload)
	}
	if _, hasWatch := ready.Payload["watch"]; hasWatch {
		t.Fatal("ready is presence only; the contract is worker.discover")
	}

	// Discover index: the capability plus the declared publishes, no schemas.
	disc := event.New(event.TypeWorkerDiscover, "asker", map[string]any{})
	disc.RequestId = "d1"
	ch.push(disc)
	reply := waitFor(t, ch, event.TypeRequestCompleted, "d1")
	if reply.RequestId != "d1" {
		t.Fatalf("request id = %q, want d1", reply.RequestId)
	}
	if reply.Payload["type"] != "weather" {
		t.Fatalf("contract type = %+v", reply.Payload["type"])
	}
	events, _ := reply.Payload["responds_to"].([]map[string]any)
	if len(events) != 1 || events[0]["event"] != "weather.now" {
		t.Fatalf("responds_to = %+v", reply.Payload["responds_to"])
	}
	if _, hasSchema := events[0]["parameters"]; hasSchema {
		t.Fatal("the index must not carry schemas")
	}
	publishes, _ := reply.Payload["publishes"].([]map[string]any)
	if len(publishes) != 1 || publishes[0]["type"] != "weather.report" {
		t.Fatalf("publishes = %+v", reply.Payload["publishes"])
	}

	// Health: a request that answers with presence.
	health := event.New(event.TypeWorkerHealth, "asker", nil)
	health.RequestId = "h1"
	ch.push(health)
	reply = waitFor(t, ch, event.TypeRequestCompleted, "h1")
	if reply.Payload["type"] != "weather" {
		t.Fatalf("health reply = %+v", reply.Payload)
	}

	// A capability invocation is answered through the normal reply pipeline.
	call := event.New("weather.now", "asker", map[string]any{"city": "oslo"})
	call.RequestId = "c1"
	ch.push(call)
	reply = waitFor(t, ch, event.TypeRequestCompleted, "c1")
	if String(reply.Payload["result"]) != "sunny" {
		t.Fatalf("capability reply = %+v", reply.Payload)
	}

	cancel()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("run after cancel = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("run did not stop after cancel")
	}
}

// String reads a non-object reply that was wrapped as {"result": value}.
func String(v any) string {
	s, _ := v.(string)
	return s
}

func TestRunMailboxFiltersExpiredEvents(t *testing.T) {
	ch := newFakeChannel()
	w, err := New(Options{WorkerID: "weather", Type: "weather", Channel: ch})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	seen := make(chan Event, 4)
	w.Register(Extension{Event: "weather.now"}, func(evt Event) {
		seen <- evt
	})

	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() { runErr <- w.Run(ctx) }()

	expired := event.New("weather.now", "asker", map[string]any{"which": "old"})
	expired.ExpiresAt = time.Now().Add(-time.Second).UnixMilli()
	fresh := event.New("weather.now", "asker", map[string]any{"which": "new"})
	ch.push(expired)
	ch.push(fresh)

	select {
	case got := <-seen:
		if got.Payload["which"] != "new" {
			t.Fatalf("delivered %+v, want only the fresh event", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the fresh event")
	}
	select {
	case extra := <-seen:
		t.Fatalf("unexpected extra delivery: %+v", extra)
	case <-time.After(50 * time.Millisecond):
	}

	cancel()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("run after cancel = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("run did not stop after cancel")
	}
}

func TestRunMailboxRejectsRequestWhenFull(t *testing.T) {
	ch := newFakeChannel()
	w, err := New(Options{
		WorkerID:        "weather",
		Type:            "weather",
		Channel:         ch,
		MailboxCapacity: 2,
	})
	if err != nil {
		t.Fatalf("new: %v", err)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	w.Register(Extension{Event: "weather.now"}, func(evt Event) {
		if evt.Payload["which"] == "block" {
			close(entered)
			<-release
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runErr := make(chan error, 1)
	go func() { runErr <- w.Run(ctx) }()

	ch.push(event.New("weather.now", "asker", map[string]any{"which": "block"}))
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the blocking handler")
	}
	ch.push(event.New("weather.now", "asker", map[string]any{"which": "queued"}))

	req := event.New("weather.now", "caller", map[string]any{"which": "dropped"})
	req.RequestId = "req-full"
	req.TraceID = "trace-full"
	ch.push(req)

	rejected := waitFor(t, ch, event.TypeRequestRejected, "req-full")
	if rejected.TraceID != "trace-full" {
		t.Fatalf("rejection trace = %q, want trace-full", rejected.TraceID)
	}
	if rejected.Payload["reason"] != "worker mailbox is full" {
		t.Fatalf("rejection payload = %+v", rejected.Payload)
	}

	close(release)
	cancel()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("run after cancel = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("run did not stop after cancel")
	}
}
