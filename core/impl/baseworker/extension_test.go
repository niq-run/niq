package baseworker

import (
	"strings"
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
)

// TestUnknownEventRepliesFailed verifies a request for an event the worker does
// not serve is answered with request.failed (no silent drop), while a
// notification is dropped silently.
func TestUnknownEventRepliesFailed(t *testing.T) {
	ch := &recordingChannel{}
	w := NewBaseWorker("w1", ch)

	evt := event.New("nope", "peer", nil)
	evt.RequestId = "r1"
	if w.DispatchExtension(evt) {
		t.Fatal("no handler should have run")
	}
	if len(ch.sent) != 1 || ch.sent[0].Type != event.TypeRequestFailed || ch.sent[0].RequestId != "r1" {
		t.Fatalf("expected request.failed for r1, got %+v", ch.sent)
	}
	if msg, _ := ch.sent[0].Payload["error"].(string); msg != `w1 does not serve event "nope"; it serves: (none)` {
		t.Fatalf("error = %q, want the event named and what is served", msg)
	}

	// A notification is dropped silently: nothing is waiting on it.
	w.DispatchExtension(event.New("nope", "peer", nil))
	if len(ch.sent) != 1 {
		t.Fatalf("notification produced a reply: %+v", ch.sent)
	}
}

// TestInternalExtensionRefusesForeignSender verifies an Internal extension is
// self-scoped: a peer's request never reaches the handler and is rejected back,
// while the owner invokes it normally.
func TestInternalExtensionRefusesForeignSender(t *testing.T) {
	ch := &recordingChannel{}
	w := NewBaseWorker("w1", ch)
	ran := 0
	w.Register(Extension{Event: "internal.op", Internal: true}, func(event.Event) { ran++ })

	peer := event.New("internal.op", "peer", nil)
	peer.RequestId = "r1"
	if !w.DispatchExtension(peer) {
		t.Fatal("a refusal should count as handled")
	}
	if ran != 0 {
		t.Fatal("internal handler ran for a foreign sender")
	}
	if len(ch.sent) != 1 || ch.sent[0].Type != event.TypeRequestRejected || ch.sent[0].RequestId != "r1" {
		t.Fatalf("expected a request.rejected for r1, got %+v", ch.sent)
	}

	// A notification (no request id) is refused silently.
	note := event.New("internal.op", "peer", nil)
	if !w.DispatchExtension(note) {
		t.Fatal("a refusal should count as handled")
	}
	if len(ch.sent) != 1 {
		t.Fatalf("a notification refusal must not reply, got %d sends", len(ch.sent))
	}

	// The owner invokes it normally.
	mine := event.New("internal.op", "w1", nil)
	if !w.DispatchExtension(mine) || ran != 1 {
		t.Fatal("internal handler did not run for its owner")
	}
}

// TestUnregisterRemovesExtensions verifies a worker can withdraw capabilities
// it registered dynamically; unknown events are a no-op.
func TestUnregisterRemovesExtensions(t *testing.T) {
	w := NewBaseWorker("w", nil)
	w.Register(Extension{Event: "a"}, func(event.Event) {})
	w.Register(Extension{Event: "b"}, func(event.Event) {})

	w.Unregister("a", "missing")

	var got []string
	for _, e := range w.Extensions() {
		got = append(got, string(e.Event))
	}
	if len(got) != 1 || got[0] != "b" {
		t.Fatalf("extensions after unregister = %v, want [b]", got)
	}
}

// TestWatchEntriesCarriesResponse verifies the declared reply shape rides the
// advertised contract (it is how peers, the directory roster and PTC scripts
// learn what a capability returns).
func TestWatchEntriesCarriesResponse(t *testing.T) {
	w := NewBaseWorker("w1", nil)
	w.Register(Extension{
		Event:       "typed",
		Description: "returns a typed reply",
		Parameters:  map[string]any{"type": "object"},
		Response:    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
	}, func(event.Event) {})
	w.Register(Extension{Event: "plain", Description: "no schema"}, func(event.Event) {})

	entries := w.WatchEntries(false)
	byEvent := map[string]map[string]any{}
	for _, e := range entries {
		ev, _ := e["event"].(string)
		byEvent[ev] = e
	}
	got, ok := byEvent["typed"]["response"].(map[string]any)
	if !ok || got["type"] != "array" {
		t.Fatalf("typed.response = %#v, want the declared schema", byEvent["typed"]["response"])
	}
	if _, present := byEvent["plain"]["response"]; present {
		t.Fatal("a capability without a Response must not advertise one")
	}
}

// TestUnknownEventListsWhatIsServed verifies the failure reply names the events
// the worker does serve (caller-visible only), so a wrong name is obvious
// instead of just "no handler".
func TestUnknownEventListsWhatIsServed(t *testing.T) {
	ch := &recordingChannel{}
	w := NewBaseWorker("w1", ch)
	w.Register(Extension{Event: "search", Description: "roster"}, func(event.Event) {})
	w.Register(Extension{Event: "describe", Description: "contract"}, func(event.Event) {})
	w.Register(Extension{Event: "internal_thing", Internal: true}, func(event.Event) {})

	evt := event.New("nope", "peer", nil)
	evt.RequestId = "r1"
	w.DispatchExtension(evt)

	msg, _ := ch.sent[0].Payload["error"].(string)
	if !strings.Contains(msg, "search") || !strings.Contains(msg, "describe") {
		t.Fatalf("reply should list the served events: %q", msg)
	}
	if strings.Contains(msg, "internal_thing") {
		t.Fatalf("a peer must not see Internal events in the list: %q", msg)
	}
}

// TestReplyIsNeverAnswered pins the mechanism-level guard: a reply event
// (request.completed / failed / rejected / progressed) that this worker has no
// handler for must be dropped, not answered. Answering it produces another
// reply, which the peer answers in turn — the loop that once wrote 1.17M rows
// in ten minutes. request.cancel is a request, not a reply, so it still gets
// the normal failure answer.
func TestReplyIsNeverAnswered(t *testing.T) {
	for _, typ := range []event.EventType{
		event.TypeRequestCompleted, event.TypeRequestFailed,
		event.TypeRequestRejected, event.TypeRequestProgressed,
	} {
		ch := &recordingChannel{}
		w := NewBaseWorker("w1", ch)

		evt := event.New(typ, "peer", map[string]any{"error": "no handler"})
		evt.RequestId = "r1"
		if w.DispatchExtension(evt) {
			t.Fatalf("%s: dispatched to a handler it does not have", typ)
		}
		if len(ch.sent) != 0 {
			t.Fatalf("%s: replied with %s; a reply is never answered", typ, ch.sent[0].Type)
		}
	}

	// A cancel is a request: an unknown one still gets the failure answer.
	ch := &recordingChannel{}
	w := NewBaseWorker("w1", ch)
	cancel := event.New(event.TypeRequestCancel, "peer", nil)
	cancel.RequestId = "r2"
	w.DispatchExtension(cancel)
	if len(ch.sent) != 1 || ch.sent[0].Type != event.TypeRequestFailed {
		t.Fatalf("request.cancel should still be answered with request.failed, got %+v", ch.sent)
	}
}

// TestAnswerDiscoverRepliesWithContract verifies a directed discover with a
// request id gets a request.completed carrying the contract, and a discover
// without one is ignored.
func TestAnswerDiscoverRepliesWithContract(t *testing.T) {
	ch := &recordingChannel{}
	w := NewBaseWorker("w1", ch)
	w.SetPresence(Presence{Type: "test", Description: "a test worker"})
	w.Register(Extension{Event: "echo", Description: "echo"}, func(event.Event) {})

	evt := event.New(event.TypeWorkerDiscover, "peer", nil)
	evt.RequestId = "r1"
	w.AnswerDiscover(evt)
	if len(ch.sent) != 1 || ch.sent[0].Type != event.TypeRequestCompleted {
		t.Fatalf("sent = %+v, want one request.completed", ch.sent)
	}
	if ch.sent[0].RequestId != "r1" {
		t.Fatalf("request id = %q, want r1", ch.sent[0].RequestId)
	}
	responds, _ := ch.sent[0].Payload["responds_to"].([]map[string]any)
	if len(responds) != 1 || responds[0]["event"] != "echo" {
		t.Fatalf("responds_to = %+v, want echo", ch.sent[0].Payload["responds_to"])
	}

	ch.sent = nil
	w.AnswerDiscover(event.New(event.TypeWorkerDiscover, "peer", nil))
	if len(ch.sent) != 0 {
		t.Fatalf("discover without a request id was answered: %+v", ch.sent)
	}
}

// TestAnswerHealthRepliesCompleted verifies the health request is answered with
// a transient request.completed carrying presence, and that a health without a
// request id or a broadcast self-echo is ignored.
func TestAnswerHealthRepliesCompleted(t *testing.T) {
	ch := &recordingChannel{}
	w := NewBaseWorker("w1", ch)
	w.SetPresence(Presence{Type: "test", Description: "a test worker"})

	evt := event.New(event.TypeWorkerHealth, "peer", nil)
	evt.RequestId = "h1"
	w.AnswerHealth(evt)
	if len(ch.sent) != 1 || ch.sent[0].Type != event.TypeRequestCompleted {
		t.Fatalf("sent = %+v, want one request.completed", ch.sent)
	}
	if ch.sent[0].RequestId != "h1" {
		t.Fatalf("request id = %q, want h1", ch.sent[0].RequestId)
	}
	if ch.sent[0].Payload["type"] != "test" || ch.sent[0].Payload["description"] != "a test worker" {
		t.Fatalf("presence payload = %+v", ch.sent[0].Payload)
	}
	if !ch.sent[0].Transient {
		t.Fatal("a health reply is presence: it must stay transient")
	}

	ch.sent = nil
	w.AnswerHealth(event.New(event.TypeWorkerHealth, "peer", nil))
	if len(ch.sent) != 0 {
		t.Fatalf("health without a request id was answered: %+v", ch.sent)
	}

	ch.sent = nil
	w.AnswerHealth(event.New(event.TypeWorkerHealth, "w1", nil))
	if len(ch.sent) != 0 {
		t.Fatalf("broadcast self echo was answered: %+v", ch.sent)
	}
}
