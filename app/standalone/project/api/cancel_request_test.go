package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/runtime/eventbus"
	eventbusapi "github.com/niq-run/niq/core/runtime/eventbus/api"
)

type cancelTestBus struct {
	sent    event.Event
	targets []string
}

func (h *cancelTestBus) ID() string { return "user" }
func (h *cancelTestBus) Send(_ context.Context, evt event.Event, targets ...string) error {
	h.sent = evt
	h.targets = append([]string(nil), targets...)
	return nil
}
func (h *cancelTestBus) Broadcast(context.Context, event.Event) error { return nil }
func (h *cancelTestBus) Request(context.Context, string, event.Event) (event.Event, error) {
	return event.Event{}, nil
}

type cancelTestSide struct{}

func (cancelTestSide) ID() string                              { return "conn-ws" }
func (cancelTestSide) WorkerID() string                        { return "ws" }
func (cancelTestSide) Send(context.Context, event.Event) error { return nil }
func (cancelTestSide) Receive(context.Context) (<-chan corebus.Request, error) {
	return make(chan corebus.Request), nil
}
func (cancelTestSide) Close() error { return nil }

// TestHandleCancelRequestPreservesOriginalRequestID verifies the UI stop
// endpoint resolves the invocation's target + original caller and publishes
// request.cancel with the ORIGINAL request_id (so the target's request.canceled
// reply pairs with the invocation and reaches the original caller).
func TestHandleCancelRequestPreservesOriginalRequestID(t *testing.T) {
	registry, err := eventbus.NewFileIdentityRegistry(filepath.Join(t.TempDir(), "identities.json"))
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	if err := registry.Register(corebus.Identity{WorkerID: "ws", Type: "workspace"}); err != nil {
		t.Fatalf("register ws: %v", err)
	}
	store := eventbus.NewMemoryEventStore()
	engine := eventbus.NewEngine(registry, store)
	if err := engine.Connect("ws", cancelTestSide{}); err != nil {
		t.Fatalf("connect ws: %v", err)
	}
	log := eventbusapi.NewEventLog(engine, store)
	s := New(log, engine, nil, registry, ":0", false)
	h := &cancelTestBus{}
	s.SetWorker(h)

	inv := event.New("bash", "reason-worker", map[string]any{"command": "sleep 10"})
	inv.RequestId = "call-1"
	inv.TraceID = "trace-1"
	inv.Recipients = []string{"ws"}
	if err := store.Append(context.Background(), inv); err != nil {
		t.Fatalf("append invocation: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/requests/call-1/cancel", nil)
	req.SetPathValue("requestId", "call-1")
	rec := httptest.NewRecorder()
	s.handleCancelRequest(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if h.sent.Type != event.TypeRequestCancel || h.sent.RequestId != "call-1" {
		t.Fatalf("sent cancel = %+v", h.sent)
	}
	if len(h.targets) != 1 || h.targets[0] != "ws" {
		t.Fatalf("cancel targets = %v, want [ws]", h.targets)
	}
	if got := h.sent.Payload["caller_id"]; got != "reason-worker" {
		t.Fatalf("caller_id = %v, want reason-worker", got)
	}
	if got := h.sent.Payload["trace_id"]; got != "trace-1" {
		t.Fatalf("trace_id = %v, want trace-1", got)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out["target"] != "ws" || out["caller_id"] != "reason-worker" {
		t.Fatalf("response = %v", out)
	}
}

// TestHandleCancelRequestRefusesFinishedRequest keeps the stop endpoint from
// publishing a cancel for an already-terminal call.
func TestHandleCancelRequestRefusesFinishedRequest(t *testing.T) {
	registry, err := eventbus.NewFileIdentityRegistry(filepath.Join(t.TempDir(), "identities.json"))
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	store := eventbus.NewMemoryEventStore()
	engine := eventbus.NewEngine(registry, store)
	log := eventbusapi.NewEventLog(engine, store)
	s := New(log, engine, nil, registry, ":0", false)
	h := &cancelTestBus{}
	s.SetWorker(h)

	inv := event.New("bash", "reason-worker", map[string]any{"command": "true"})
	inv.RequestId = "call-done"
	inv.TraceID = "trace-done"
	inv.Recipients = []string{"ws"}
	done := event.New(event.TypeRequestCompleted, "ws", map[string]any{"result": "ok"})
	done.RequestId = "call-done"
	done.TraceID = "trace-done"
	if err := store.Append(context.Background(), inv, done); err != nil {
		t.Fatalf("append: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/requests/call-done/cancel", nil)
	req.SetPathValue("requestId", "call-done")
	rec := httptest.NewRecorder()
	s.handleCancelRequest(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d body=%s, want 409", rec.Code, rec.Body.String())
	}
	if h.sent.ID != "" {
		t.Fatalf("finished request still sent cancel: %+v", h.sent)
	}
}
