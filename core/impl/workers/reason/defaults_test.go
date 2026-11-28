package reason

import (
	"testing"

	reasonBase "github.com/niq-run/niq/core/impl/reason"
	"github.com/niq-run/niq/core/itfs/event"
)

// TestCoreExtensionsRegistered verifies the default worker registers its
// toolkit on the extension registry: send_message / search / context
// ops each as their own event type, and the context ops as self-editing
// meta extensions.
func TestCoreExtensionsRegistered(t *testing.T) {
	w := NewWorker(Config{ID: "w1", Bus: newMockChannel()})

	// Own extensions reach the LLM through discovery (the self-directed
	// worker.ready), so the registry is the source of truth to assert against.
	registered := func(evt event.EventType) bool {
		for _, e := range w.Extensions() {
			if e.Event == evt {
				return true
			}
		}
		return false
	}

	if !registered(event.EventType("message")) {
		t.Fatal("message not registered under its own event type")
	}
	if !registered(reasonBase.TypeContextCompress) {
		t.Fatal("context.compress not registered as a self-editing meta extension")
	}
	// search / describe are NOT the reason worker's tools anymore
	// — the fleet directory lives on the HOST worker, so a reason worker does
	// not surface peer-reason capabilities as callable tools.
	if registered("search") || registered("describe") {
		t.Fatal("search / describe must not be registered on the reason worker (host owns the directory)")
	}
}

// TestHandleSendMessageSendsAppendInput verifies send_message delivers the
// message as a worker.input event in append mode (input_mode:"append") — a
// gentle wake-up that does not interrupt the target's in-flight reasoning.
func TestHandleSendMessageSendsAppendInput(t *testing.T) {
	ch := newMockChannel()
	w := NewWorker(Config{ID: "w1", Bus: ch})

	handleSendMessage(w.BaseReasonWorker, "call-1", "send_message", "w1", "trace-1", map[string]any{
		"target": "w2",
		"text":   "hi",
	})

	inputs := ch.eventsOf(event.TypeWorkerInput)
	if len(inputs) != 1 {
		t.Fatalf("sent %d worker.input events, want 1", len(inputs))
	}
	in := inputs[0]
	if in.WorkerId != "w1" {
		t.Fatalf("input from = %q, want w1", in.WorkerId)
	}
	if text, _ := in.Payload["text"].(string); text != "hi" {
		t.Fatalf("text = %q, want hi", text)
	}
	if mode, _ := in.Payload["input_mode"].(string); mode != "append" {
		t.Fatalf("input_mode = %q, want append", mode)
	}
}

// TestCoreToolPolicy verifies the reason worker's tool list is exactly the three
// built-in sends — message, request, run — and nothing else. Everything
// else (capability workers' tools, the directory's lookups, the worker's own meta
// events) is reachable only through request.
func TestCoreToolPolicy(t *testing.T) {
	w := NewWorker(Config{ID: "w1", Bus: newMockChannel()})

	// The self-directed ready carries the full contract (Internal included).
	w.HandleWorkerReady(event.New(event.TypeWorkerReady, w.ID(), map[string]any{
		"worker_id": w.ID(),
		"watch":     w.WatchEntries(true),
	}))
	w.HandleWorkerReady(event.New(event.TypeWorkerReady, "directory", map[string]any{
		"type":      "directory",
		"worker_id": "directory",
		"watch": []map[string]any{
			{"event": "search"},
			{"event": "describe"},
			{"event": "search"},
		},
	}))
	w.HandleWorkerReady(event.New(event.TypeWorkerReady, "workspace", map[string]any{
		"type":      "workspace",
		"worker_id": "workspace",
		"watch":     []map[string]any{{"event": "bash"}},
	}))
	// A directory worker, and a same-typed one with a non-default id: neither
	// contributes a tool any more — discovery is reached with request.
	w.HandleWorkerReady(event.New(event.TypeWorkerReady, "dir-2", map[string]any{
		"type":      "directory",
		"worker_id": "dir-2",
		"watch":     []map[string]any{{"event": "custom_lookup"}},
	}))

	got := make(map[string]bool)
	for _, d := range w.LLMToolDefs() {
		got[d.Name] = true
	}
	for _, want := range []string{"message", "request", "run"} {
		if !got[want] {
			t.Fatalf("expected %q in LLM tool list, got %v", want, keysOf(got))
		}
	}
	for _, unwanted := range []string{
		"directory__search", "directory__describe", "dir-2__custom_lookup",
		"context_compress", "program_query", "program_attach", "program_detach",
		"provider_switch", "provider_list", "provider_current",
		"workspace__bash",
	} {
		if got[unwanted] {
			t.Fatalf("%q must be request-only, got %v", unwanted, keysOf(got))
		}
	}
}

func keysOf(m map[string]bool) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	return ks
}

// TestPresenceAndContractSplit verifies ready is presence only (type +
// description, no watch) while Contract renders the peer-facing extension list.
func TestPresenceAndContractSplit(t *testing.T) {
	ch := newMockChannel()
	w := NewWorker(Config{ID: "w1", Bus: ch})

	w.AnnounceReady()

	ready := ch.eventsOf(event.TypeWorkerReady)
	if len(ready) != 1 {
		t.Fatalf("expected one ready announcement, got %d", len(ready))
	}
	if ready[0].ExcludeWorkerID != w.ID() {
		t.Fatal("presence broadcast must exclude the sender")
	}
	if _, has := ready[0].Payload["watch"]; has {
		t.Fatalf("ready must not carry a contract: %+v", ready[0].Payload)
	}
	if ready[0].Payload["type"] != "reason" {
		t.Fatalf("ready type = %v, want reason", ready[0].Payload["type"])
	}
	if _, has := ready[0].Payload["description"]; !has {
		t.Fatalf("ready must carry a description: %+v", ready[0].Payload)
	}

	contract := w.Contract()
	responds, _ := contract["responds_to"].([]map[string]any)
	has := func(evt string) bool {
		for _, e := range responds {
			if e["event"] == evt {
				return true
			}
		}
		return false
	}
	if !has("provider.switch") {
		t.Fatal("contract must include peer-facing provider.switch")
	}
	if has("message") {
		t.Fatal("contract must exclude Internal message")
	}
	if contract["worker_id"] != "w1" || contract["type"] != "reason" {
		t.Fatalf("contract identity = %+v", contract)
	}
}

// TestDefaultToolsDeclareResponse verifies the reason toolkit's own generated
// tools describe their reply as well: the model sees them every round, and a
// PTC script can reach them through request, so an undeclared reply there would
// be the blind spot peer tools no longer have.
func TestDefaultToolsDeclareResponse(t *testing.T) {
	w := NewWorker(Config{ID: "w1", Bus: newMockChannel()})
	want := []event.EventType{
		reasonBase.TypeMessage, reasonBase.TypeRequest, reasonBase.TypeContextCompress,
		TypeProgramQuery, TypeProgramAttach, TypeProgramDetach,
	}
	have := map[event.EventType]bool{}
	for _, e := range w.WatchEntries(true) {
		ev, _ := e["event"].(string)
		if _, ok := e["response"]; ok {
			have[event.EventType(ev)] = true
		}
	}
	for _, ev := range want {
		if !have[ev] {
			t.Errorf("%s does not declare a response schema", ev)
		}
	}
}
