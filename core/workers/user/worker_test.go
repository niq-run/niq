package user

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/elicitation"
	"github.com/niq-run/niq/core/itfs/event"
)

// fakeChannel is the bus side of the worker: what it sends is recorded, and what
// the test pushes into `in` is delivered to its loop.
type fakeChannel struct {
	mu      sync.Mutex
	sent    []event.Event
	targets [][]string
	in      chan event.Event
}

func newFakeChannel() *fakeChannel { return &fakeChannel{in: make(chan event.Event, 16)} }

func (c *fakeChannel) ID() string { return "user" }
func (c *fakeChannel) Send(_ context.Context, evt event.Event, targets ...string) error {
	c.mu.Lock()
	c.sent = append(c.sent, evt)
	c.targets = append(c.targets, append([]string(nil), targets...))
	c.mu.Unlock()
	return nil
}
func (c *fakeChannel) Broadcast(_ context.Context, evt event.Event) error {
	c.mu.Lock()
	c.sent = append(c.sent, evt)
	c.targets = append(c.targets, nil)
	c.mu.Unlock()
	return nil
}
func (c *fakeChannel) Receive(context.Context) (<-chan event.Event, error) { return c.in, nil }
func (c *fakeChannel) Close() error                                        { return nil }

func (c *fakeChannel) find(pred func(event.Event) bool) (event.Event, []string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, evt := range c.sent {
		if pred(evt) {
			return evt, c.targets[i], true
		}
	}
	return event.Event{}, nil, false
}

func (c *fakeChannel) reset() {
	c.mu.Lock()
	c.sent = nil
	c.targets = nil
	c.mu.Unlock()
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestElicitationInboxAcksAnswersPersistsAndSurvivesRestart covers the user
// worker's unified inbox: an elicitation is parked and immediately acked, a
// response is sent as elicitation.response, durable requests/decisions survive
// snapshot/restore, and durable changes notify the checkpoint hook.
func TestElicitationInboxAcksAnswersPersistsAndSurvivesRestart(t *testing.T) {
	ch := newFakeChannel()
	durable := make(chan struct{}, 8)
	w := New(Config{ID: "user", Type: "user", Events: ch, OnDurableChange: func() { durable <- struct{}{} }})
	if got := w.PresenceInfo().Type; got != "user" {
		t.Fatalf("presence type = %q, want user", got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = w.Stop() })

	ready, targets, ok := ch.find(func(e event.Event) bool { return e.Type == event.TypeWorkerReady })
	if !ok || ready.Payload["type"] != "user" || !ready.Transient || len(targets) != 0 {
		t.Fatalf("worker.ready = %+v targets=%v", ready, targets)
	}
	declared := map[event.EventType]bool{}
	for _, ext := range w.Extensions() {
		declared[ext.Event] = true
	}
	if !declared[event.TypeElicitationRequest] || !declared[event.TypeElicitationDismiss] {
		t.Fatalf("elicitation capabilities not declared: %v", declared)
	}

	req := event.New(event.TypeElicitationRequest, "ws.0", elicitation.Request{
		Mode:    elicitation.ModeDecision,
		Purpose: elicitation.PurposeWorkspaceApproval,
		Message: "Allow mounting /etc?",
		Context: map[string]any{"action": "mount.add", "path": "/etc", "origin": "niq"},
	}.Payload())
	req.RequestId = "approve-1"
	req.TraceID = "trace-1"
	req.OriginWorkerID = "niq"
	ch.in <- req

	waitFor(t, "the parked elicitation", func() bool { return len(w.PendingElicitations()) == 1 })
	pending := w.PendingElicitations()[0]
	if pending.ID != "approve-1" || pending.Requester != "ws.0" || pending.Mode != elicitation.ModeDecision ||
		pending.Context["action"] != "mount.add" || pending.Context["path"] != "/etc" {
		t.Fatalf("pending = %+v", pending)
	}
	ack, targets, ok := ch.find(func(e event.Event) bool {
		return e.Type == event.TypeRequestCompleted && e.RequestId == "approve-1"
	})
	if !ok {
		t.Fatal("elicitation.request was not immediately acknowledged")
	}
	if len(targets) != 1 || targets[0] != "ws.0" || ack.Payload["status"] != "received" || ack.Payload["elicitation_id"] != "approve-1" {
		t.Fatalf("ack = %+v targets=%v", ack, targets)
	}
	select {
	case <-durable:
	case <-time.After(2 * time.Second):
		t.Fatal("durable request did not signal OnDurableChange")
	}

	// Park a second durable request so the snapshot carries both pending/decided.
	req2 := event.New(event.TypeElicitationRequest, "mcp", elicitation.Request{
		Mode:    elicitation.ModeDecision,
		Purpose: elicitation.PurposeMCPElicitation,
		Message: "Approve deploy?",
	}.Payload())
	req2.RequestId = "approve-2"
	ch.in <- req2
	waitFor(t, "second pending", func() bool { return len(w.PendingElicitations()) == 2 })
	select {
	case <-durable:
	case <-time.After(2 * time.Second):
		t.Fatal("second request did not signal OnDurableChange")
	}

	if err := w.RespondElicitation(context.Background(), "approve-1", elicitation.Response{
		Action: elicitation.ActionAccept,
		Note:   "ok",
	}); err != nil {
		t.Fatalf("RespondElicitation: %v", err)
	}
	resp, targets, ok := ch.find(func(e event.Event) bool {
		return e.Type == event.TypeElicitationResponse && e.RequestId == "approve-1"
	})
	if !ok {
		t.Fatal("elicitation.response was not sent")
	}
	if len(targets) != 1 || targets[0] != "ws.0" || resp.Payload["action"] != elicitation.ActionAccept || resp.Payload["note"] != "ok" || resp.TraceID != "trace-1" || resp.OriginWorkerID != "niq" {
		t.Fatalf("response = %+v targets=%v", resp, targets)
	}
	if len(w.PendingElicitations()) != 1 || len(w.DecidedElicitations()) != 1 {
		t.Fatalf("pending=%d decided=%d", len(w.PendingElicitations()), len(w.DecidedElicitations()))
	}
	if got := w.DecidedElicitations()[0]; got.ID != "approve-1" || got.Response == nil || got.Response.Action != elicitation.ActionAccept || got.Response.Note != "ok" {
		t.Fatalf("decided = %+v", got)
	}
	select {
	case <-durable:
	case <-time.After(2 * time.Second):
		t.Fatal("decision did not signal OnDurableChange")
	}

	// Snapshot/restore keeps durable pending and decided history.
	blob, err := w.Snapshot()
	if err != nil || len(blob) == 0 {
		t.Fatalf("Snapshot = %v, %v", blob, err)
	}
	restored := New(Config{ID: "user", Type: "user", Events: newFakeChannel()})
	if err := restored.Restore(blob); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if len(restored.PendingElicitations()) != 1 || restored.PendingElicitations()[0].ID != "approve-2" {
		t.Fatalf("restored pending = %+v", restored.PendingElicitations())
	}
	if len(restored.DecidedElicitations()) != 1 || restored.DecidedElicitations()[0].Response == nil || restored.DecidedElicitations()[0].Response.Action != elicitation.ActionAccept {
		t.Fatalf("restored decided = %+v", restored.DecidedElicitations())
	}
}

// TestCredentialElicitationsAreEphemeral checks credential prompts stay out of
// snapshots/decided history, dismiss retracts them, and no secret fields are
// required to travel in responses beyond the explicit reference content.
func TestCredentialElicitationsAreEphemeral(t *testing.T) {
	ch := newFakeChannel()
	w := New(Config{ID: "user", Type: "user", Events: ch})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = w.Stop() })

	tokenReq := event.New(event.TypeElicitationRequest, "credential", elicitation.Request{
		Mode:    elicitation.ModeForm,
		Purpose: elicitation.PurposeCredentialToken,
		Message: "Enter token",
		RequestedSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"token": map[string]any{
					"type": "string", "format": "password",
					elicitation.SchemaWidget:      elicitation.WidgetSecret,
					elicitation.SchemaSecretStore: "token/notion",
				},
			},
			"required": []any{"token"},
		},
		Context:   map[string]any{"kind": "token", "name": "token/notion"},
		Ephemeral: true,
	}.Payload())
	tokenReq.RequestId = "flow-token"
	ch.in <- tokenReq
	waitFor(t, "token prompt", func() bool { return len(w.PendingElicitations()) == 1 })
	p := w.PendingElicitations()[0]
	if !p.Ephemeral || p.Purpose != elicitation.PurposeCredentialToken || p.RequestedSchema == nil {
		t.Fatalf("token elicitation = %+v", p)
	}
	props := p.RequestedSchema["properties"].(map[string]any)
	tok := props["token"].(map[string]any)
	if tok[elicitation.SchemaWidget] != elicitation.WidgetSecret || tok[elicitation.SchemaSecretStore] != "token/notion" {
		t.Fatalf("token schema markers = %#v", tok)
	}

	oauthReq := event.New(event.TypeElicitationRequest, "credential", elicitation.Request{
		Mode:    elicitation.ModeURL,
		Purpose: elicitation.PurposeCredentialOAuthDevice,
		Message: "Authorize",
		URL:     "https://verify.example/device",
		Presentation: map[string]any{
			"kind":       elicitation.WidgetOAuthDevice,
			"user_code":  "ABCD-1234",
			"expires_at": time.Now().Add(time.Minute).UTC().Format(time.RFC3339),
		},
		Ephemeral: true,
	}.Payload())
	oauthReq.RequestId = "flow-oauth"
	ch.in <- oauthReq
	waitFor(t, "oauth prompt", func() bool { return len(w.PendingElicitations()) == 2 })

	// Ephemeral entries are absent from the snapshot.
	blob, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	restored := New(Config{ID: "user", Type: "user", Events: newFakeChannel()})
	if err := restored.Restore(blob); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if len(restored.PendingElicitations()) != 0 {
		t.Fatalf("ephemeral prompts restored from snapshot: %+v", restored.PendingElicitations())
	}

	// Responding to a token elicitation sends the reference only, removes it,
	// and does not add a decided history entry.
	if err := w.RespondElicitation(context.Background(), "flow-token", elicitation.Response{
		Action:  elicitation.ActionAccept,
		Content: map[string]any{"secret_ref": "vault://token/notion"},
	}); err != nil {
		t.Fatalf("respond token: %v", err)
	}
	if len(w.DecidedElicitations()) != 0 {
		t.Fatalf("ephemeral prompt entered decided history: %+v", w.DecidedElicitations())
	}
	resp, targets, ok := ch.find(func(e event.Event) bool {
		return e.Type == event.TypeElicitationResponse && e.RequestId == "flow-token"
	})
	if !ok || len(targets) != 1 || targets[0] != "credential" {
		t.Fatalf("token response missing or misdirected: %+v %v", resp, targets)
	}
	if resp.Payload["action"] != elicitation.ActionAccept {
		t.Fatalf("token response payload = %#v", resp.Payload)
	}

	// Dismiss retracts the pending OAuth prompt.
	ch.in <- event.New(event.TypeElicitationDismiss, "credential", map[string]any{
		"elicitation_id": "flow-oauth", "status": "completed",
	})
	waitFor(t, "dismissed prompt", func() bool { return len(w.PendingElicitations()) == 0 })
}

// TestRestoreLegacyApprovalSnapshot verifies an old BaseWorker approval
// snapshot is converted into unified decision elicitations rather than dropped.
func TestRestoreLegacyApprovalSnapshot(t *testing.T) {
	old := []byte(`{
		"pending":[{"id":"evt-p","request_id":"evt-p","worker_id":"ws","action":"mount.add","path":"/tmp/p","timestamp":1700000000000,"payload":{"action":"mount.add","origin":"niq","path":"/tmp/p"}}],
		"decided":[{"id":"evt-d","request_id":"evt-d","worker_id":"ws","action":"mount.add","path":"/tmp/d","timestamp":1700000000001,"payload":{"origin":"niq"},"decision":{"approved":true,"note":"ok","timestamp":1700000000002}}]
	}`)
	w := New(Config{ID: "user", Type: "user", Events: newFakeChannel()})
	if err := w.Restore(old); err != nil {
		t.Fatalf("Restore legacy: %v", err)
	}
	if p := w.PendingElicitations(); len(p) != 1 || p[0].ID != "evt-p" || p[0].Mode != elicitation.ModeDecision || p[0].Context["path"] != "/tmp/p" {
		t.Fatalf("legacy pending = %+v", p)
	}
	if d := w.DecidedElicitations(); len(d) != 1 || d[0].ID != "evt-d" || d[0].Response == nil || d[0].Response.Action != elicitation.ActionAccept || d[0].Response.Note != "ok" {
		t.Fatalf("legacy decided = %+v", d)
	}
}
