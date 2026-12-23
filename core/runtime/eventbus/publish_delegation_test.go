package eventbus

import (
	"context"
	"path/filepath"
	"testing"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
)

// TestDelegationShrinksToDelegator verifies the delegation rule: an event
// carrying DelegatorID is allowed only when BOTH the sender and the delegator
// could publish it, so a broad sender (e.g. the program worker, "*") acting for
// a narrowed delegator is shrunk to the delegator's grant — never widened.
func TestDelegationShrinksToDelegator(t *testing.T) {
	registry, err := NewFileIdentityRegistry(filepath.Join(t.TempDir(), "identities.json"))
	if err != nil {
		t.Fatalf("registry: %v", err)
	}

	// program: broad sender (the executor that relays script calls).
	if err := registry.Register(corebus.Identity{
		WorkerID:     "program",
		PublishAllow: []event.PublishPattern{event.NewPublishPattern("*")},
	}); err != nil {
		t.Fatalf("register program: %v", err)
	}
	// reason: narrowed to sending any type only to "niq" — it may not reach
	// "workspace", and it may not broadcast.
	if err := registry.Register(corebus.Identity{
		WorkerID:     "reason",
		PublishAllow: []event.PublishPattern{{Type: "*", Target: "niq"}},
	}); err != nil {
		t.Fatalf("register reason: %v", err)
	}
	for _, id := range []string{"niq", "workspace"} {
		if err := registry.Register(corebus.Identity{
			WorkerID:       id,
			SubscribeAllow: []event.EventPattern{event.NewPattern("*")},
		}); err != nil {
			t.Fatalf("register %s: %v", id, err)
		}
	}

	engine := NewEngine(registry, nil)
	cn := &recvChannel{id: "niq", worker: "niq"}
	cw := &recvChannel{id: "workspace", worker: "workspace"}
	for _, c := range []*recvChannel{cn, cw} {
		if err := engine.Connect(c.worker, c); err != nil {
			t.Fatalf("connect %s: %v", c.worker, err)
		}
	}

	sendDelegated := func(delegator, target string) {
		evt := event.New("bash", "program", nil)
		evt.DelegatorID = delegator
		engine.HandleRequest(context.Background(), corebus.Request{
			Type:    corebus.RequestSend,
			Events:  []event.Event{evt},
			Targets: []string{target},
		}, "program")
	}

	// program acting for itself reaches workspace (its own "*" grant).
	engine.HandleRequest(context.Background(), corebus.Request{
		Type:    corebus.RequestSend,
		Events:  []event.Event{event.New("bash", "program", nil)},
		Targets: []string{"workspace"},
	}, "program")
	if len(cw.got) != 1 {
		t.Fatalf("program acting for self: workspace got %d, want 1", len(cw.got))
	}

	// acting ON BEHALF OF reason toward workspace is denied: reason may not reach
	// workspace, so the intersection forbids it even though program's own grant
	// would allow it. This is the confused-deputy gap closing.
	sendDelegated("reason", "workspace")
	if len(cw.got) != 1 {
		t.Fatalf("delegation bypassed reason's ACL: workspace got %d, want 1 (unchanged)", len(cw.got))
	}

	// acting ON BEHALF OF reason toward niq is allowed: reason may reach niq.
	sendDelegated("reason", "niq")
	if len(cn.got) != 1 {
		t.Fatalf("delegation to allowed target: niq got %d, want 1", len(cn.got))
	}

	// DelegatorID=self is the same as no delegation: program's own grant applies.
	sendDelegated("program", "workspace")
	if len(cw.got) != 2 {
		t.Fatalf("self-delegator: workspace got %d, want 2", len(cw.got))
	}
}

// TestReplyInheritsDelegation verifies a reply inherits the delegation of the
// request it answers (so the WebUI's worker-scoped filter reaches the answer to
// a delegated sub-call), AND that the reply is ACL-exempt from that attribution
// — the delegator's narrowed grant must not block the answer the caller awaits.
func TestReplyInheritsDelegation(t *testing.T) {
	registry, err := NewFileIdentityRegistry(filepath.Join(t.TempDir(), "identities.json"))
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	if err := registry.Register(corebus.Identity{
		WorkerID:       "program",
		PublishAllow:   []event.PublishPattern{event.NewPublishPattern("*")},
		SubscribeAllow: []event.EventPattern{event.NewPattern("*")},
	}); err != nil {
		t.Fatalf("register program: %v", err)
	}
	// reason may send "bash" to workspace, but NOT request.completed to program —
	// so the exemption is what lets the reply through.
	if err := registry.Register(corebus.Identity{
		WorkerID:     "reason",
		PublishAllow: []event.PublishPattern{{Type: "bash", Target: "workspace"}},
	}); err != nil {
		t.Fatalf("register reason: %v", err)
	}
	if err := registry.Register(corebus.Identity{
		WorkerID:       "workspace",
		PublishAllow:   []event.PublishPattern{{Type: "request.*", Target: "program"}},
		SubscribeAllow: []event.EventPattern{event.NewPattern("*")},
	}); err != nil {
		t.Fatalf("register workspace: %v", err)
	}

	engine := NewEngine(registry, nil)
	cw := &recvChannel{id: "workspace", worker: "workspace"}
	cp := &recvChannel{id: "program", worker: "program"}
	for _, c := range []*recvChannel{cw, cp} {
		if err := engine.Connect(c.worker, c); err != nil {
			t.Fatalf("connect %s: %v", c.worker, err)
		}
	}

	// program relays a script call as reason's delegate.
	req := event.New("bash", "program", nil)
	req.RequestId = "r1"
	req.DelegatorID = "reason"
	engine.HandleRequest(context.Background(), corebus.Request{
		Type:    corebus.RequestSend,
		Events:  []event.Event{req},
		Targets: []string{"workspace"},
	}, "program")
	if len(cw.got) != 1 {
		t.Fatalf("workspace got %d, want 1 (delegated request delivered)", len(cw.got))
	}

	// workspace answers.
	reply := event.New(event.TypeRequestCompleted, "workspace", map[string]any{"result": "ok"})
	reply.RequestId = "r1"
	engine.HandleRequest(context.Background(), corebus.Request{
		Type:    corebus.RequestSend,
		Events:  []event.Event{reply},
		Targets: []string{"program"},
	}, "workspace")
	if len(cp.got) != 1 {
		t.Fatalf("program got %d replies, want 1 (reply ACL-exempt from reason's narrow grant)", len(cp.got))
	}
	if got := cp.got[0].DelegatorID; got != "reason" {
		t.Fatalf("reply DelegatorID = %q, want reason (inherited from the request)", got)
	}
}

// TestReplyDelegationFallsBackToStore verifies the read-through fallback: when
// the in-memory delegation cache is cold (a restart, or another cluster node),
// a reply still inherits its request's DelegatorID/ParentRequestID by reading the
// persisted request row back from the store by request_id.
func TestReplyDelegationFallsBackToStore(t *testing.T) {
	registry, err := NewFileIdentityRegistry(filepath.Join(t.TempDir(), "identities.json"))
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	if err := registry.Register(corebus.Identity{
		WorkerID:       "program",
		PublishAllow:   []event.PublishPattern{event.NewPublishPattern("*")},
		SubscribeAllow: []event.EventPattern{event.NewPattern("*")},
	}); err != nil {
		t.Fatalf("register program: %v", err)
	}
	if err := registry.Register(corebus.Identity{
		WorkerID:     "reason",
		PublishAllow: []event.PublishPattern{{Type: "bash", Target: "workspace"}},
	}); err != nil {
		t.Fatalf("register reason: %v", err)
	}
	if err := registry.Register(corebus.Identity{
		WorkerID:       "workspace",
		PublishAllow:   []event.PublishPattern{{Type: "request.*", Target: "program"}},
		SubscribeAllow: []event.EventPattern{event.NewPattern("*")},
	}); err != nil {
		t.Fatalf("register workspace: %v", err)
	}

	store := NewMemoryEventStore()
	engine := NewEngine(registry, store)
	cw := &recvChannel{id: "workspace", worker: "workspace"}
	cp := &recvChannel{id: "program", worker: "program"}
	for _, c := range []*recvChannel{cw, cp} {
		if err := engine.Connect(c.worker, c); err != nil {
			t.Fatalf("connect %s: %v", c.worker, err)
		}
	}

	// The delegated request is already persisted (as if routed in a prior process);
	// the in-memory delegation cache is empty, so the reply must fall back to the
	// store.
	reqEvt := event.New("bash", "program", map[string]any{})
	reqEvt.RequestId = "r1"
	reqEvt.DelegatorID = "reason"
	reqEvt.ParentRequestID = "run1"
	reqEvt.OriginWorkerID = "reason"
	reqEvt.TargetWorkerID = "workspace"
	if err := store.Append(context.Background(), reqEvt); err != nil {
		t.Fatalf("persist request: %v", err)
	}

	reply := event.New(event.TypeRequestCompleted, "workspace", map[string]any{"result": "ok"})
	reply.RequestId = "r1"
	engine.HandleRequest(context.Background(), corebus.Request{
		Type:    corebus.RequestSend,
		Events:  []event.Event{reply},
		Targets: []string{"program"},
	}, "workspace")
	if len(cp.got) != 1 {
		t.Fatalf("program got %d replies, want 1", len(cp.got))
	}
	if got := cp.got[0]; got.DelegatorID != "reason" || got.ParentRequestID != "run1" || got.OriginWorkerID != "reason" {
		t.Fatalf("reply attribution = %q/%q/%q, want reason/run1/reason (from store fallback)", got.DelegatorID, got.ParentRequestID, got.OriginWorkerID)
	}
}

// TestDelegationBroadcastShrinks verifies the delegation rule on broadcasts:
// a delegator that may not broadcast the type blocks the delegated broadcast,
// even when the sender alone could.
func TestDelegationBroadcastShrinks(t *testing.T) {
	registry, err := NewFileIdentityRegistry(filepath.Join(t.TempDir(), "identities.json"))
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	if err := registry.Register(corebus.Identity{
		WorkerID:     "program",
		PublishAllow: []event.PublishPattern{event.NewPublishPattern("*")},
	}); err != nil {
		t.Fatalf("register program: %v", err)
	}
	// reason may only send (targeted), never broadcast.
	if err := registry.Register(corebus.Identity{
		WorkerID:     "reason",
		PublishAllow: []event.PublishPattern{{Type: "*", Target: "niq"}},
	}); err != nil {
		t.Fatalf("register reason: %v", err)
	}
	if err := registry.Register(corebus.Identity{
		WorkerID:       "workspace",
		SubscribeAllow: []event.EventPattern{event.NewPattern("*")},
	}); err != nil {
		t.Fatalf("register workspace: %v", err)
	}

	engine := NewEngine(registry, nil)
	cw := &recvChannel{id: "workspace", worker: "workspace"}
	if err := engine.Connect("workspace", cw); err != nil {
		t.Fatalf("connect workspace: %v", err)
	}

	// A delegated broadcast by reason (narrowed) is denied.
	evt := event.New("bash", "program", nil)
	evt.DelegatorID = "reason"
	engine.HandleRequest(context.Background(), corebus.Request{
		Type:   corebus.RequestBroadcast,
		Events: []event.Event{evt},
	}, "program")
	if len(cw.got) != 0 {
		t.Fatalf("delegated broadcast leaked: workspace got %d, want 0", len(cw.got))
	}

	// The same broadcast by program acting for itself is allowed ("*").
	engine.HandleRequest(context.Background(), corebus.Request{
		Type:   corebus.RequestBroadcast,
		Events: []event.Event{event.New("bash", "program", nil)},
	}, "program")
	if len(cw.got) != 1 {
		t.Fatalf("self broadcast: workspace got %d, want 1", len(cw.got))
	}
}
