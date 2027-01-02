package reason

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/baseworkertest"
	"github.com/niq-run/niq/core/workers/reason/llmcaller"
	"github.com/niq-run/niq/core/workers/reason/requesttracker"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// ── mock bus channel ────────────────────────────────────────────────────────

// mockChannel is a minimal WorkerSideChannel for tests: it delivers events the
// test feeds in, and records everything the worker publishes/sends.
type mockChannel struct {
	in  chan event.Event
	mu  sync.Mutex
	out []event.Event
}

func newMockChannel() *mockChannel { return &mockChannel{in: make(chan event.Event, 16)} }

func (m *mockChannel) ID() string { return "mock" }
func (m *mockChannel) Send(_ context.Context, evt event.Event, _ ...string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.out = append(m.out, evt)
	return nil
}
func (m *mockChannel) Broadcast(_ context.Context, evt event.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.out = append(m.out, evt)
	return nil
}
func (m *mockChannel) Receive(_ context.Context) (<-chan event.Event, error) { return m.in, nil }
func (m *mockChannel) Close() error                                          { return nil }

// eventsOf returns all recorded events of the given type.
func (m *mockChannel) eventsOf(typ event.EventType) []event.Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []event.Event
	for _, e := range m.out {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

func (m *mockChannel) hasInterrupted() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.out {
		if e.Type == "reason.end" {
			if sr, _ := e.Payload["stop_reason"].(string); sr == "interrupted" {
				return true
			}
		}
	}
	return false
}

func (m *mockChannel) hasErrorResponse() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.out {
		if e.Type == "reason.response" {
			return true
		}
	}
	return false
}

// ── helpers ─────────────────────────────────────────────────────────────────

func startWorker(t *testing.T, prov llm.LLMProvider) (*Worker, *mockChannel, context.CancelFunc) {
	t.Helper()
	ch := newMockChannel()
	w := NewWorker(Config{ID: "r1", Provider: prov, Events: ch})
	ctx, cancel := context.WithCancel(context.Background())
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() {
		w.Stop()
		cancel()
	})
	return w, ch, cancel
}

// ── NewWorker assembly & lifecycle ──────────────────────────────────────────

// TestNewWorkerDefaults verifies a worker built with a minimal Config gets a
// sensible ID. Subscriptions are not a worker-side declaration: what the
// worker receives over broadcast is the identity's SubscribeAllow, a
// control-plane attribute from its spec.
func TestNewWorkerDefaults(t *testing.T) {
	w := NewWorker(Config{ID: "r1", Events: newMockChannel()})
	if w.ID() != "r1" {
		t.Fatalf("ID = %q, want r1", w.ID())
	}
}

// TestStartStop verifies Start/Stop lifecycle: Start is idempotent-guarded and
// Stop returns cleanly.
func TestStartStop(t *testing.T) {
	ch := newMockChannel()
	w := NewWorker(Config{ID: "r1", Provider: &staticProvider{}, Events: ch})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	withTestMailbox(w)
	if err := w.Start(ctx); err == nil {
		t.Fatal("second Start should fail (already started)")
	}
	if err := w.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if err := w.Stop(); err != nil {
		t.Fatalf("second Stop should be a no-op, got %v", err)
	}
}

// TestWorkerImplementsManagedWorker asserts the reason worker satisfies the
// core ManagedWorker contract.
func TestWorkerImplementsManagedWorker(t *testing.T) {
	var _ coreworker.ManagedWorker = NewWorker(Config{ID: "r1", Events: newMockChannel()})
}

// ── Snapshot / Restore (durable state) ──────────────────────────────────────

// TestSnapshotRestoreRoundTrip verifies Snapshot captures the reasoning
// transcript and Restore rehydrates it into a fresh worker — the durable state
// that must survive a suspend/resume or crash recovery.
func TestSnapshotRestoreRoundTrip(t *testing.T) {
	w := NewWorker(Config{ID: "r1", Events: newMockChannel()})

	// Seed a transcript: a user message, an assistant response, and a tool result,
	// by restoring it from an accumulated transcript blob (the transcript's own
	// write path). This also exercises Restore as the seed mechanism.
	seed := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hello"}}},
		{Role: llm.RoleAssistant, StopReason: "stop", Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hi"}}},
		{Role: llm.RoleToolResult, ToolCallID: "call_1", ToolName: "workspace.bash", IsError: false,
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}},
	}
	// Restore expects a worker snapshot, whose transcript is nested alongside
	// the worker's provider selection — so seed a worker through its own
	// construction path and snapshot that, rather than handing over a bare
	// transcript blob.
	seeded := NewWorker(Config{ID: "r1", Events: newMockChannel(), SeedMessages: seed})
	blob0, err := seeded.Snapshot()
	if err != nil {
		t.Fatalf("seed snapshot: %v", err)
	}
	if err := w.Restore(blob0); err != nil {
		t.Fatalf("seed restore: %v", err)
	}

	blob, err := w.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(blob) == 0 {
		t.Fatal("snapshot blob is empty")
	}

	// Restore into a fresh worker, as happens on suspend/resume or restart.
	fresh := NewWorker(Config{ID: "r1", Events: newMockChannel()})
	if err := fresh.Restore(blob); err != nil {
		t.Fatalf("restore: %v", err)
	}

	gotMsgs, wantMsgs := fresh.Messages(), w.Messages()
	if len(gotMsgs) != len(wantMsgs) {
		t.Fatalf("restored %d messages, want %d", len(gotMsgs), len(wantMsgs))
	}
	for i := range wantMsgs {
		got, want := gotMsgs[i], wantMsgs[i]
		if got.Role != want.Role || got.StopReason != want.StopReason ||
			got.ToolCallID != want.ToolCallID || got.ToolName != want.ToolName ||
			got.IsError != want.IsError {
			t.Fatalf("message %d mismatch after round-trip:\n got %+v\nwant %+v", i, got, want)
		}
		if len(got.Content) != len(want.Content) {
			t.Fatalf("message %d content len mismatch", i)
		}
		for j := range want.Content {
			if got.Content[j].Type != want.Content[j].Type ||
				got.Content[j].Text != want.Content[j].Text {
				t.Fatalf("message %d content[%d] mismatch after round-trip", i, j)
			}
		}
	}
}

// TestSnapshotRestoreBadBlob verifies Restore rejects an invalid blob.
func TestSnapshotRestoreBadBlob(t *testing.T) {
	w := NewWorker(Config{ID: "r1", Events: newMockChannel()})
	if err := w.Restore([]byte("not json")); err == nil {
		t.Fatal("expected error restoring an invalid blob")
	}
}

// TestSnapshotEmptyMessages verifies a fresh worker snapshots to a valid,
// restorable empty-transcript blob.
func TestSnapshotEmptyMessages(t *testing.T) {
	w := NewWorker(Config{ID: "r1", Events: newMockChannel()})
	blob, err := w.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	fresh := NewWorker(Config{ID: "r1", Events: newMockChannel()})
	if err := fresh.Restore(blob); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if len(fresh.Messages()) != 0 {
		t.Fatalf("restored %d messages, want 0", len(fresh.Messages()))
	}
}

// ── Async reasoning (reason() runs on its own goroutine) ────────────────────

// TestAsyncAbortInterruptsReasoning verifies reason() runs on its own
// goroutine: while an LLM call is in flight, the watch loop still processes
// events (an abort), and the abort's cancelReason interrupts the blocked call
// WITHOUT the test having to release the provider.
func TestAsyncAbortInterruptsReasoning(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	_, ch, _ := startWorker(t, prov)

	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hello", "input_mode": "default"})
	waitCond(t, 2*time.Second, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "reasoning to start (LLM call in flight)")

	// Feed an abort while reasoning is blocked. Because reason() is async, the
	// watch loop processes it immediately and cancelReason interrupts the call.
	ch.in <- event.New(event.TypeWorkerAbort, "swarm", map[string]any{})
	waitCond(t, 2*time.Second, ch.hasInterrupted, "reason.end(interrupted)")
}

// TestAsyncNoFakeErrorOnInterrupt ensures cancellation does not publish a
// spurious "Error: context canceled" response.
func TestAsyncNoFakeErrorOnInterrupt(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	_, ch, _ := startWorker(t, prov)

	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hello", "input_mode": "default"})
	waitCond(t, 2*time.Second, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "reasoning to start")
	ch.in <- event.New(event.TypeWorkerAbort, "swarm", map[string]any{})
	waitCond(t, 2*time.Second, ch.hasInterrupted, "reason.end(interrupted)")

	if ch.hasErrorResponse() {
		t.Fatal("published spurious reason.response after interrupt")
	}
}

// ── Seed messages ───────────────────────────────────────────────────────────

// TestSeedMessagesAppliedAtConstruction verifies the spawner's handover brief
// becomes the transcript's first message (goal goes to Programs instead -
// tested on the swarm side).
func TestSeedMessagesAppliedAtConstruction(t *testing.T) {
	seed := []llm.Message{{
		Role: llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText,
			Text: "[handover brief from spawner]\nroot cause found (trace=t_abc)"}},
	}}
	w := NewWorker(Config{ID: "r1", Events: newMockChannel(), SeedMessages: seed})

	msgs := w.Messages()
	if len(msgs) != 1 {
		t.Fatalf("seed not applied, got %d messages", len(msgs))
	}
	if !strings.Contains(msgs[0].Content[0].Text, "trace=t_abc") {
		t.Fatalf("brief content lost: %q", msgs[0].Content[0].Text)
	}
}

// TestSeedAbsentForFreshWorker verifies no seed leaves the transcript empty.
func TestSeedAbsentForFreshWorker(t *testing.T) {
	w := NewWorker(Config{ID: "r1", Events: newMockChannel()})
	if got := len(w.Messages()); got != 0 {
		t.Fatalf("fresh worker should be empty, got %d", got)
	}
}

// ── base_test.go ──

// TestInputDefaultTriggersReasoning verifies a default-mode input produces a
// completed reasoning round (a reason.end event).
func TestInputDefaultTriggersReasoning(t *testing.T) {
	prov := &staticProvider{msg: llm.Message{
		Role: llm.RoleAssistant, StopReason: "stop",
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hi"}},
	}}
	_, ch, _ := startBaseWorker(t, prov)

	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hello", "input_mode": "default"})
	waitCond(t, 2*time.Second, func() bool {
		return len(ch.eventsOf("reason.end")) > 0
	}, "reason.end")
}

// TestInputAppendDoesNotInterruptReasoning verifies an append-mode input does
// NOT cancel an in-flight reasoning call (unlike default mode, which interrupts).
func TestInputAppendDoesNotInterruptReasoning(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	_, ch, _ := startBaseWorker(t, prov)

	// Start a reasoning round and hold it in flight.
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hello", "input_mode": "default"})
	waitCond(t, 2*time.Second, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "reasoning to start")

	// append-mode input must not interrupt the in-flight call.
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "note", "input_mode": "append"})
	time.Sleep(100 * time.Millisecond)
	if ch.hasInterrupted() {
		t.Fatal("append-mode input must not interrupt in-flight reasoning")
	}

	// Release the provider; the round completes normally.
	close(prov.release)
	waitCond(t, 2*time.Second, func() bool {
		return len(ch.eventsOf("reason.end")) > 0
	}, "reason.end")
}

// seedPendingCall plants a dispatched-but-unresolved tool call: a tracker
// entry plus its [pending] transcript placeholder — the state a snapshot taken
// mid-tool-round carries.
func seedPendingCall(w *BaseReasonWorker, callID, name, target string) {
	call := llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: callID, ToolName: name}
	w.requestTracker.Add(target, []llm.ContentBlock{call})
	// A real pending round already wrote its assistant tool_call before the
	// placeholders; seed that first so the fixture is a valid transcript.
	w.transcript.Apply(transcript.AssistantOutputPatch{Message: llm.Message{
		Role:    llm.RoleAssistant,
		Content: []llm.ContentBlock{call},
	}})
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: []llm.ContentBlock{call}})
}

// TestSnapshotRestoreParksPendingRequests verifies a pending tool call survives
// a snapshot: the restored worker parks it (a wait whose target restarted can
// never end, and Resolved() gates schedule-mode input), rewrites the
// [pending] placeholder with the restart explanation, and still matches a
// result arriving afterwards as a late result instead of dropping it.
func TestSnapshotRestoreParksPendingRequests(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	// No w.mu here: seedPendingCall's pieces lock themselves, and Snapshot()
	// takes w.mu — holding it across the call would self-deadlock.
	seedPendingCall(w, "c1", "bash", "workspace")
	blob, err := w.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	fresh := newTestWorker(&staticProvider{}, nil)
	if err := fresh.Restore(blob); err != nil {
		t.Fatalf("restore: %v", err)
	}

	if !fresh.requestTracker.Resolved() {
		t.Fatal("restored pending call must be parked (resolved), not awaited")
	}
	msgs := fresh.transcript.Render()
	if len(msgs) != 2 || msgs[0].Role != llm.RoleAssistant || msgs[1].Role != llm.RoleToolResult {
		t.Fatalf("expected the assistant call + parked placeholder to survive restore, got %+v", msgs)
	}
	if !strings.Contains(msgs[1].Content[0].Text, "did not survive the restart") {
		t.Fatalf("placeholder should carry the restart explanation, got %q", msgs[1].Content[0].Text)
	}

	// The result still arrives afterwards: matched as a late result.
	late := event.New(event.TypeRequestCompleted, "workspace", map[string]any{"result": "late-out"})
	late.RequestId = "c1"
	fresh.handleToolResult(late)

	msgs = fresh.transcript.Render()
	if len(msgs) != 3 {
		t.Fatalf("late result should append one message, got %d", len(msgs))
	}
	last := msgs[len(msgs)-1]
	if last.Role != llm.RoleUser {
		t.Fatalf("late result should be a user message, got role %q", last.Role)
	}
	if !strings.Contains(last.Content[1].Text, "late-out") {
		t.Fatalf("late message should carry the outcome, got %+v", last.Content)
	}
}

// TestSnapshotRestoreRetagsAsyncAsRestart verifies an already-parked async
// call cannot keep advertising itself as a running background task after a
// worker restart: restore keeps it matchable for a late result, but changes
// its cause to restart and rewrites the parked transcript placeholder.
func TestSnapshotRestoreRetagsAsyncAsRestart(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	call := llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: "bg1", ToolName: "request"}
	w.requestTracker.AddEvent("workspace", "bash", []llm.ContentBlock{call})
	w.requestTracker.Park("bg1", requesttracker.PreemptCauseAsync)
	w.transcript.Apply(transcript.AssistantOutputPatch{Message: llm.Message{
		Role: llm.RoleAssistant, Content: []llm.ContentBlock{call},
	}})
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: []llm.ContentBlock{call}})
	w.transcript.Apply(transcript.ToolParkedPatch{CallID: "bg1", Name: "request", Cause: string(requesttracker.PreemptCauseAsync)})
	blob, err := w.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	fresh := newTestWorker(&staticProvider{}, nil)
	if err := fresh.Restore(blob); err != nil {
		t.Fatalf("restore: %v", err)
	}
	tracked := fresh.requestTracker.TrackedRequests()
	if len(tracked) != 1 || tracked[0].CallID != "bg1" || tracked[0].Status != requesttracker.RequestParked ||
		tracked[0].ParkCause != requesttracker.PreemptCauseRestart {
		t.Fatalf("restored async request = %+v, want parked/restart", tracked)
	}
	msgs := fresh.transcript.Render()
	if len(msgs) != 2 || msgs[1].Role != llm.RoleToolResult {
		t.Fatalf("restored transcript = %+v", msgs)
	}
	if !strings.Contains(msgs[1].Content[0].Text, "did not survive the restart") {
		t.Fatalf("async placeholder should be rewritten as restart, got %q", msgs[1].Content[0].Text)
	}

	// A late result still matches and is framed as a restart-interrupted result.
	late := event.New(event.TypeRequestCompleted, "workspace", map[string]any{"result": "late-out"})
	late.RequestId = "bg1"
	fresh.handleToolResult(late)
	msgs = fresh.transcript.Render()
	if len(msgs) != 3 || !strings.Contains(msgs[2].Content[0].Text, "restart") {
		t.Fatalf("late result after restart = %+v, want late restart message", msgs)
	}
}

// TestSnapshotRestoreToolCallSeq verifies the synthesized tool-call id counter
// crosses a snapshot: its uniqueness domain is the whole restored transcript,
// so restarting from 0 would re-mint an id already in history and a result
// would patch that old message instead of the new call's placeholder.
func TestSnapshotRestoreToolCallSeq(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	w.ensureToolCallIDs(llm.Message{Content: []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolName: "a"},
		{Type: llm.ContentToolCall, ToolName: "b"},
	}}) // mints call_1, call_2
	blob, err := w.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	fresh := newTestWorker(&staticProvider{}, nil)
	if err := fresh.Restore(blob); err != nil {
		t.Fatalf("restore: %v", err)
	}
	msg := llm.Message{Content: []llm.ContentBlock{{Type: llm.ContentToolCall, ToolName: "c"}}}
	fresh.ensureToolCallIDs(msg)
	if got := msg.Content[0].ToolCallID; got != "call_3" {
		t.Fatalf("first synthesized id after restore = %q, want call_3", got)
	}
}

// TestRestoreSnapshotWithoutTrackerFields verifies field-absent older snapshots
// restore cleanly: an empty tracker and a zero id counter.
func TestRestoreSnapshotWithoutTrackerFields(t *testing.T) {
	fresh := newTestWorker(&staticProvider{}, nil)
	if err := fresh.Restore([]byte(`{"transcript":null}`)); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if !fresh.requestTracker.Resolved() {
		t.Fatal("tracker should be empty after restoring an old snapshot")
	}
	msg := llm.Message{Content: []llm.ContentBlock{{Type: llm.ContentToolCall, ToolName: "a"}}}
	fresh.ensureToolCallIDs(msg)
	if got := msg.Content[0].ToolCallID; got != "call_1" {
		t.Fatalf("first synthesized id = %q, want call_1", got)
	}
}

// TestDiscoverReplyIsContract verifies a directed worker.discover with a
// request id is answered with exactly one request.completed carrying the
// contract, and a discover without a request id is ignored.
func TestDiscoverReplyIsContract(t *testing.T) {
	w, ch := newTestWorker2()
	discover := event.New(event.TypeWorkerDiscover, "peer", nil)
	discover.RequestId = "r1"
	w.process(context.Background(), discover)

	replies := ch.eventsOf(event.TypeRequestCompleted)
	if len(replies) != 1 {
		t.Fatalf("expected exactly one contract reply, got %d", len(replies))
	}
	if replies[0].RequestId != "r1" {
		t.Fatalf("reply request id = %q, want r1", replies[0].RequestId)
	}
	if _, ok := replies[0].Payload["responds_to"]; !ok {
		t.Fatalf("reply has no responds_to: %+v", replies[0].Payload)
	}

	ch.out = nil
	w.process(context.Background(), event.New(event.TypeWorkerDiscover, "peer", nil))
	if n := len(ch.eventsOf(event.TypeRequestCompleted)); n != 0 {
		t.Fatalf("discover without request id was answered: %d", n)
	}
}

// newTestWorker2 is a small local helper returning the worker and a channel.
func newTestWorker2() (*BaseReasonWorker, *testChannel) {
	ch := newTestChannel()
	return newTestWorker(nil, ch), ch
}

// ── shared fixtures ───────────────────────────────────────────────────────

// A mock bus channel (testChannel), deterministic LLM providers
// (staticProvider, blockingProvider), a worker factory (newTestWorker) and the
// startBaseWorker integration harness, plus waitCond/testTimeout for polling
// async behavior.

type testChannel struct {
	in  chan event.Event
	mu  sync.Mutex
	out []event.Event
}

func newTestChannel() *testChannel { return &testChannel{in: make(chan event.Event, 16)} }

func (m *testChannel) ID() string { return "mock" }
func (m *testChannel) Send(_ context.Context, evt event.Event, _ ...string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.out = append(m.out, evt)
	return nil
}
func (m *testChannel) Broadcast(_ context.Context, evt event.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.out = append(m.out, evt)
	return nil
}
func (m *testChannel) Receive(_ context.Context) (<-chan event.Event, error) { return m.in, nil }
func (m *testChannel) Close() error                                          { return nil }

func (m *testChannel) eventsOf(typ event.EventType) []event.Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []event.Event
	for _, e := range m.out {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

func (m *testChannel) hasInterrupted() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.out {
		if e.Type == "reason.end" {
			if sr, _ := e.Payload["stop_reason"].(string); sr == "interrupted" {
				return true
			}
		}
	}
	return false
}

const testTimeout = 2 * time.Second

func waitCond(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", msg)
}

// newTestWorker constructs a bare BaseReasonWorker wired to the test provider
// and channel (nil args get defaults). Used where a test just needs a worker
// instance without starting its watch loop.
func newTestWorker(provider llm.LLMProvider, ch *testChannel) *BaseReasonWorker {
	if ch == nil {
		ch = newTestChannel()
	}
	return NewBaseReasonWorker(Config{
		ID:       "r1",
		Provider: provider,
		Events:   ch,
	})
}

// staticProvider returns a fixed completion immediately.
type staticProvider struct {
	msg llm.Message
}

func (p *staticProvider) Complete(context.Context, *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return &llm.CompletionResponse{Message: p.msg}, nil
}
func (p *staticProvider) CompleteStream(_ context.Context, _ *llm.CompletionRequest) (*llm.EventStream, error) {
	es := llm.NewEventStream()
	es.Push(llm.EventTextStart{})
	es.Push(llm.EventTextEnd{})
	es.End(p.msg)
	return es, nil
}
func (p *staticProvider) ListModels(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

// blockingProvider holds CompleteStream until release, for holding a round in
// flight.
type blockingProvider struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (p *blockingProvider) Complete(ctx context.Context, _ *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	p.once.Do(func() { close(p.started) })
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.release:
	}
	return &llm.CompletionResponse{Message: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}, nil
}
func (p *blockingProvider) CompleteStream(ctx context.Context, _ *llm.CompletionRequest) (*llm.EventStream, error) {
	p.once.Do(func() { close(p.started) })
	es := llm.NewEventStream()
	go func() {
		select {
		case <-ctx.Done():
			es.Abort(ctx.Err())
		case <-p.release:
			es.Push(llm.EventTextStart{})
			es.Push(llm.EventTextDelta{Delta: "hi"})
			es.Push(llm.EventTextEnd{})
			es.End(llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
				Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hi"}}})
		}
	}()
	return es, nil
}
func (p *blockingProvider) ListModels(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

// startBaseWorker builds a worker and starts its full watch loop, so integration
// tests can feed events via ch.in and observe published events via ch. Returns
// the running worker, its channel, and a cancel func; the worker is stopped
// and cancelled on test cleanup.
func startBaseWorker(t *testing.T, prov llm.LLMProvider) (*BaseReasonWorker, *testChannel, context.CancelFunc) {
	t.Helper()
	ch := newTestChannel()
	w := newTestWorker(prov, ch)
	ctx, cancel := context.WithCancel(context.Background())
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { w.Stop(); cancel() })
	return w, ch, cancel
}

// TestTouchActiveIgnoresPresence verifies the policy a reason worker adds on top
// of baseworker's stamp: presence broadcasts are not use.
func TestTouchActiveIgnoresPresence(t *testing.T) {
	var stamped int
	w := NewBaseReasonWorker(Config{
		ID:       "r1",
		Provider: &staticProvider{},
		Events:   newTestChannel(),
		OnActive: func(at time.Time) { stamped++ },
	})

	w.touchActive(event.TypeWorkerReady)
	w.touchActive(event.TypeWorkerGone)
	w.touchActive(event.TypeWorkerHealth)
	w.touchActive(event.TypeWorkerDiscover)
	if stamped != 0 {
		t.Fatalf("presence events reached the sink %d time(s)", stamped)
	}
	if !w.LastActive().IsZero() {
		t.Fatalf("presence events stamped the worker: %v", w.LastActive())
	}
}

// TestTouchActiveIgnoresQueries verifies read-only queries (the ones the UI
// sends when selecting or inspecting a worker) are not use either. Selecting a
// worker sends provider.list and context.status; if those stamped it, merely
// clicking through the sidebar would reorder it as recently active.
func TestTouchActiveIgnoresQueries(t *testing.T) {
	var stamped int
	w := NewBaseReasonWorker(Config{
		ID:       "r1",
		Provider: &staticProvider{},
		Events:   newTestChannel(),
		OnActive: func(at time.Time) { stamped++ },
	})

	for _, t2 := range []event.EventType{
		event.TypeWorkerReadme,
		TypeProviderList,
		TypeProviderCurrent,
		TypeContextStatus,
		TypeWorkerActivityStatus,
		TypeProgramQuery,
	} {
		w.touchActive(t2)
	}
	if stamped != 0 {
		t.Fatalf("query events reached the sink %d time(s)", stamped)
	}
	if !w.LastActive().IsZero() {
		t.Fatalf("query events stamped the worker: %v", w.LastActive())
	}

	w.touchActive(event.TypeWorkerInput)
	if stamped != 1 {
		t.Fatalf("worker.input stamps = %d, want 1", stamped)
	}
}

// TestProcessQueryDoesNotStamp drives context.status through the real dispatch
// path and checks the activity stamp stays empty.
func TestProcessQueryDoesNotStamp(t *testing.T) {
	prov := &staticProvider{}
	ch := newTestChannel()
	var stamped int
	w := NewBaseReasonWorker(Config{
		ID:       "r1",
		Provider: prov,
		Events:   ch,
		OnActive: func(at time.Time) { stamped++ },
	})
	ctx, cancel := context.WithCancel(context.Background())
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { w.Stop(); cancel() })

	w.process(ctx, event.New(TypeContextStatus, "caller", map[string]any{"request_id": "req-1"}))
	if stamped != 0 || !w.LastActive().IsZero() {
		t.Fatalf("context.status stamped the worker: stamped=%d at=%v", stamped, w.LastActive())
	}
}

// TestTouchActiveStampsThroughBaseWorker verifies an event stamps once, the sink
// sees the same moment the worker reports, and the stamp no longer rides in the
// reason snapshot (activity is not reasoning state).
func TestTouchActiveStampsThroughBaseWorker(t *testing.T) {
	var stamped []time.Time
	w := NewBaseReasonWorker(Config{
		ID:       "r1",
		Provider: &staticProvider{},
		Events:   newTestChannel(),
		OnActive: func(at time.Time) { stamped = append(stamped, at) },
	})

	w.touchActive(event.TypeWorkerInput)
	if len(stamped) != 1 {
		t.Fatalf("worker.input stamps = %d, want 1", len(stamped))
	}
	if stamped[0].IsZero() || !stamped[0].Equal(w.LastActive()) {
		t.Fatalf("sink stamp %v != worker stamp %v", stamped[0], w.LastActive())
	}

	blob, err := w.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if bytes.Contains(blob, []byte("last_active_at")) {
		t.Fatalf("snapshot still carries the activity stamp: %s", blob)
	}
}

// TestLazyRestoreOnStatefulEvent verifies a lazy worker does not restore at
// construction or Start, ignores presence-only events for restore purposes,
// and invokes the injected trigger exactly once before handling the first
// event that needs state.
func TestLazyRestoreOnStatefulEvent(t *testing.T) {
	seed := NewWorker(Config{
		ID: "r1", Events: newMockChannel(),
		SeedMessages: []llm.Message{{
			Role:    llm.RoleUser,
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "restored-history"}},
		}},
	})
	blob, err := seed.Snapshot()
	if err != nil {
		t.Fatalf("seed snapshot: %v", err)
	}

	ch := newMockChannel()
	var triggers atomic.Int32
	w := NewWorker(Config{ID: "r1", Provider: &staticProvider{}, Events: ch})
	w.SetRestoreTrigger(func() error {
		err := w.Restore(blob)
		triggers.Add(1)
		return err
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if triggers.Load() != 0 {
		t.Fatal("Start restored a lazy worker")
	}

	// Presence chatter must not force the restore.
	ch.in <- event.New(event.TypeWorkerReady, "peer", map[string]any{"type": "reason"})
	waitCond(t, 2*time.Second, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.peers["peer"] == "reason"
	}, "presence event processed")
	if triggers.Load() != 0 {
		t.Fatal("worker.ready triggered lazy restore")
	}

	// A stateful request restores first, then sees the restored transcript.
	ch.in <- event.New(event.TypeWorkerReadme, "peer", map[string]any{})
	waitCond(t, 2*time.Second, func() bool {
		return triggers.Load() == 1
	}, "lazy trigger")
	msgs := w.Messages()
	if len(msgs) == 0 || msgs[0].Content[0].Text != "restored-history" {
		t.Fatalf("transcript after lazy restore = %+v", msgs)
	}

	// A second stateful event reuses the in-memory state.
	ch.in <- event.New(event.TypeWorkerReadme, "peer", map[string]any{})
	time.Sleep(50 * time.Millisecond)
	if got := triggers.Load(); got != 1 {
		t.Fatalf("trigger ran %d times, want once", got)
	}
}

// TestLazyRestoreOnSnapshot verifies Snapshot (suspend/shutdown/checkpoint)
// also materializes a lazy worker first, so an untouched worker never writes an
// empty snapshot over its persisted state.
func TestLazyRestoreOnSnapshot(t *testing.T) {
	seed := NewWorker(Config{
		ID: "r1", Events: newMockChannel(),
		SeedMessages: []llm.Message{{
			Role:    llm.RoleUser,
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "kept"}},
		}},
	})
	blob, err := seed.Snapshot()
	if err != nil {
		t.Fatalf("seed snapshot: %v", err)
	}
	var triggers atomic.Int32
	w := NewWorker(Config{ID: "r1", Events: newMockChannel()})
	w.SetRestoreTrigger(func() error {
		err := w.Restore(blob)
		triggers.Add(1)
		return err
	})
	if _, err := w.Snapshot(); err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if triggers.Load() != 1 {
		t.Fatalf("Snapshot triggers = %d, want 1", triggers.Load())
	}
	msgs := w.Messages()
	if len(msgs) == 0 || msgs[0].Content[0].Text != "kept" {
		t.Fatalf("Messages after Snapshot restore = %+v", msgs)
	}
	if _, err := w.Snapshot(); err != nil {
		t.Fatalf("second Snapshot: %v", err)
	}
	if triggers.Load() != 1 {
		t.Fatalf("second Snapshot re-triggered restore: %d", triggers.Load())
	}
}

// ── idle_test.go ──

var (
	_ coreworker.IdleReporter = (*BaseReasonWorker)(nil)
	_ coreworker.IdleReporter = (*Worker)(nil)
)

// TestIdleFalseWhileReasoningThenTrue verifies the reason worker's generic
// idle fact during an in-flight reasoning round and after it settles.
func TestIdleFalseWhileReasoningThenTrue(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	w, ch, _ := startBaseWorker(t, prov)
	if !w.Idle() {
		t.Fatal("fresh reason worker is not idle")
	}

	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hello", "input_mode": "default"})
	waitCond(t, 2*time.Second, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "reasoning to start")
	if w.Idle() {
		t.Fatal("reason worker with a round in flight reported idle")
	}

	close(prov.release)
	waitCond(t, 2*time.Second, func() bool { return w.Idle() }, "worker to become idle after the round")
}

// TestIdleFalseForOwnedWork checks the implementation-specific facts folded
// into the generic idle answer: pending tools, queued work, compaction, a
// rate-limit wait and unfinished preload.
func TestIdleFalseForOwnedWork(t *testing.T) {
	if w := newTestWorker(nil, nil); !w.Idle() {
		t.Fatal("fresh worker is not idle")
	}

	pending := newTestWorker(nil, nil)
	seedPendingCall(pending, "c1", "bash", "workspace")
	if pending.Idle() {
		t.Fatal("worker with a tracked pending call reported idle")
	}

	queued := newTestWorker(nil, nil)
	queued.mu.Lock()
	queued.enqueue()
	queued.mu.Unlock()
	if queued.Idle() {
		t.Fatal("worker with unhandled work reported idle")
	}
	queued.mu.Lock()
	queued.clearUnhandled()
	queued.mu.Unlock()
	if !queued.Idle() {
		t.Fatal("worker did not become idle after clearing unhandled work")
	}

	compacting := newTestWorker(nil, nil)
	compacting.mu.Lock()
	compacting.compaction = &compaction{}
	compacting.mu.Unlock()
	if compacting.Idle() {
		t.Fatal("worker with an in-flight compaction reported idle")
	}

	rateLimited := newTestWorker(nil, nil)
	rateLimited.mu.Lock()
	rateLimited.rateLimit.retry = timerTicket{id: "timer-1", provider: "timer"}
	rateLimited.mu.Unlock()
	if rateLimited.Idle() {
		t.Fatal("worker waiting on a rate-limit retry reported idle")
	}

	preloading := newTestWorker(nil, nil)
	preloading.mu.Lock()
	preloading.preloadStarted = true
	preloading.preloaded = false
	preloading.mu.Unlock()
	if preloading.Idle() {
		t.Fatal("worker with unfinished preload reported idle")
	}
	preloading.mu.Lock()
	preloading.preloaded = true
	preloading.mu.Unlock()
	if !preloading.Idle() {
		t.Fatal("worker did not become idle after preload finished")
	}
}

// TestIdleIncludesMailboxDelivery verifies worker.Idle combines its own
// semantic idle with the activation mailbox: an unacknowledged delivery keeps
// the worker non-idle even when no reason work is in flight.
func TestIdleIncludesMailboxDelivery(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	withTestMailbox(w)

	in, err := w.OpenInbox(ctx)
	if err != nil {
		t.Fatalf("OpenInbox: %v", err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.ServeInbox(ctx, in, func(context.Context, event.Event) {
			close(entered)
			<-release
		})
	}()

	ch.in <- event.New("hold", "a", nil)
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the held delivery")
	}
	if w.Idle() {
		t.Fatal("worker with an unacknowledged mailbox delivery reported idle")
	}
	close(release)
	waitCond(t, 2*time.Second, func() bool { return w.Idle() }, "worker to become idle after Ack")
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ServeInbox to stop")
	}
}

// ── worker_workspace_test.go ──

func toolNames(w *Worker) map[string]bool {
	names := map[string]bool{}
	for _, d := range w.LLMToolDefs() {
		names[d.Name] = true
	}
	return names
}

func transcriptText(w *Worker) string {
	var b strings.Builder
	for _, m := range w.Transcript().Render() {
		for _, c := range m.Content {
			if c.Type == llm.ContentText {
				b.WriteString(c.Text)
				b.WriteString("\n")
			}
		}
	}
	return b.String()
}

// TestWorkspaceExtensionsRegistered verifies every reason worker exposes the
// workspace data-plane attach/detach events to peers/control plane, while
// keeping them out of the model's own tool list.
func TestWorkspaceExtensionsRegistered(t *testing.T) {
	w := NewWorker(Config{ID: "r1", Events: newMockChannel()})
	have := map[string]bool{}
	for _, e := range w.Extensions() {
		have[string(e.Event)] = true
	}
	for _, want := range []string{string(TypeWorkspaceAttach), string(TypeWorkspaceDetach)} {
		if !have[want] {
			t.Errorf("workspace capability %q must be registered (got %v)", want, have)
		}
	}
	names := toolNames(w)
	for _, unwanted := range []string{"workspace_attach", "workspace_detach"} {
		if names[unwanted] {
			t.Errorf("workspace meta event %q must not be a model tool (got %v)", unwanted, names)
		}
	}
}

// TestMultipleWorkspaceGuideSeed verifies the bound workspace set seeds every
// workspace guide at the transcript head in order.
func TestMultipleWorkspaceGuideSeed(t *testing.T) {
	w := NewWorker(Config{
		ID:     "r1",
		Events: newMockChannel(),
		WorkspaceGuides: []WorkspaceGuideSeed{
			{WorkerID: "ws-a"},
			{WorkerID: "ws-b"},
		},
	})
	got := transcriptText(w)
	if !strings.Contains(got, "[bound workspace: ws-a]") || !strings.Contains(got, "[bound workspace: ws-b]") {
		t.Fatalf("multi-workspace seeds missing:\n%s", got)
	}
	if strings.Index(got, "ws-a") > strings.Index(got, "ws-b") {
		t.Fatalf("workspace guides out of order:\n%s", got)
	}
}

// TestWorkspaceGuideSeed verifies a bound-workspace seed becomes a transcript
// message (binding header + guidance), not a system-prompt program.
func TestWorkspaceGuideSeed(t *testing.T) {
	w := NewWorker(Config{
		ID:              "r1",
		Events:          newMockChannel(),
		PreloadTargets:  []string{"ws"},
		WorkspaceGuides: []WorkspaceGuideSeed{{WorkerID: "ws"}},
	})
	got := transcriptText(w)
	for _, want := range []string{
		"[bound workspace: ws]",
		"mount.list",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("transcript seed missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Work in ") {
		t.Errorf("workspace guide must not carry a cwd:\n%s", got)
	}
	for _, p := range w.ProgramsLocked() {
		if strings.Contains(p.EntryContent.Content, "bound workspace") {
			t.Fatal("workspace seed must not be a system-prompt program")
		}
	}
}

// TestNoWorkspaceSeedsByDefault verifies a reason worker without bound
// workspaces starts with an empty transcript (the spawner's brief is added by
// the assembly).
func TestNoWorkspaceSeedsByDefault(t *testing.T) {
	w := NewWorker(Config{ID: "r1", Events: newMockChannel()})
	if got := transcriptText(w); got != "" {
		t.Fatalf("unbound reason worker should have no seed messages, got %q", got)
	}
}

// TestLabelUpdateEnabledViaNewWorker verifies the worker.readme label path is
// governed by Config.AllowLabelUpdate: on NewWorker the label field is
// accepted and reports "label not persisted" without a declaration store.
func TestLabelUpdateEnabledViaNewWorker(t *testing.T) {
	ch := newMockChannel()
	w := NewWorker(Config{ID: "r1", Events: ch, AllowLabelUpdate: true})

	evt := event.New(TypeReadmeUpdate, "caller", map[string]any{"label": "task x"})
	evt.RequestId = "r1"
	w.DispatchExtension(evt)

	completed := ch.eventsOf(event.TypeRequestCompleted)
	if len(completed) != 1 {
		t.Fatalf("reply = %+v, want request.completed", ch.out)
	}
	msg := event.ReplyText(completed[0].Payload)
	if !strings.Contains(msg, "label not persisted") {
		t.Fatalf("reply = %q, want the no-store note", msg)
	}
}

// ── testmailbox_test.go ──

// withTestMailbox injects the test mailbox required by BaseWorker before a
// worker starts.
func withTestMailbox(w baseworkertest.MailboxSetter) {
	baseworkertest.Install(w)
}

// ── preload_test.go ──

// TestDefaultPreloadTargets verifies the generic reason worker preloads the
// program and directory workers by default, and that an explicit list wins.
func TestDefaultPreloadTargets(t *testing.T) {
	w := NewWorker(Config{
		ID: "r1", Events: newMockChannel(),
		ProgramWorkerID: "program", DirectoryWorkerID: "directory",
	})
	if got, want := w.preloadTargets, []string{"program", "directory"}; !slices.Equal(got, want) {
		t.Fatalf("default preload targets = %v, want %v", got, want)
	}

	override := NewWorker(Config{
		ID: "r1", Events: newMockChannel(),
		ProgramWorkerID: "program", DirectoryWorkerID: "directory",
		PreloadTargets: []string{"only-me"},
	})
	if got, want := override.preloadTargets, []string{"only-me"}; !slices.Equal(got, want) {
		t.Fatalf("explicit preload targets = %v, want %v", got, want)
	}
}

// TestPreloadSeedsSelfAndPeersIdempotent verifies finishPreloadLocked seeds the
// transcript with the worker's own schema and the collected peer schemas, and
// that a second run is a no-op (the marker makes it idempotent across restarts).
func TestPreloadSeedsSelfAndPeersIdempotent(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)

	w.mu.Lock()
	w.preloadTargets = []string{"prog"}
	w.preloadEntries = map[string][]map[string]any{
		"prog": {{"event": "run", "desc": "run a script"}},
	}
	w.finishPreloadLocked()
	w.mu.Unlock()

	var sawSelf, sawProg bool
	for _, m := range w.transcript.Render() {
		for _, b := range m.Content {
			if strings.Contains(b.Text, preloadMarker+"r1]") {
				sawSelf = true
			}
			if strings.Contains(b.Text, preloadMarker+"prog]") {
				sawProg = true
			}
		}
	}
	if !sawSelf || !sawProg {
		t.Fatalf("preload seeds missing (self=%v peer=%v): %+v", sawSelf, sawProg, w.transcript.Render())
	}

	w.mu.Lock()
	if !w.preloaded {
		t.Fatal("preloaded must be set after finish")
	}
	before := len(w.transcript.Render())
	w.finishPreloadLocked()
	w.mu.Unlock()
	if after := len(w.transcript.Render()); after != before {
		t.Fatalf("second finish must be a no-op, added %d messages", after-before)
	}
}

// TestLazyRestoreDefersPreload verifies a lazy worker does not run capability
// preload (or seed its transcript) before restore; the preload starts only
// after the restore triggered by the first stateful event.
func TestLazyRestoreDefersPreload(t *testing.T) {
	seed := NewWorker(Config{
		ID: "r1", Events: newMockChannel(),
		SeedMessages: []llm.Message{{
			Role:    llm.RoleUser,
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "restored"}},
		}},
	})
	blob, err := seed.Snapshot()
	if err != nil {
		t.Fatalf("seed snapshot: %v", err)
	}
	ch := newMockChannel()
	w := NewWorker(Config{
		ID: "r1", Provider: &staticProvider{}, Events: ch,
		ProgramWorkerID: "program", PreloadTargets: []string{"program"},
	})
	w.SetRestoreTrigger(func() error { return w.Restore(blob) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Presence chatter after Start still must not restore or preload.
	ch.in <- event.New(event.TypeWorkerReady, "peer", map[string]any{"type": "reason"})
	waitCond(t, 2*time.Second, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.peers["peer"] == "reason"
	}, "presence processed")
	if w.Restored() {
		t.Fatal("presence restored lazy worker")
	}
	if n := len(ch.eventsOf(event.TypeWorkerDiscover)); n != 0 {
		t.Fatalf("preload sent %d discover events before restore", n)
	}

	ch.in <- event.New(event.TypeWorkerReadme, "peer", nil)
	waitCond(t, 2*time.Second, func() bool {
		return w.Restored() && len(ch.eventsOf(event.TypeWorkerDiscover)) > 0
	}, "restore and deferred preload")
}

// ── llm_error_test.go ──

func TestScheduleRateLimitBackoff(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	announceElapse(w, "timer")
	cause := &llm.LLMError{Type: llm.ErrorRateLimit, Message: "429 too many requests"}

	// The first maxRateLimitRetries hits schedule a retry timer and pause the
	// round; nothing is written to the transcript.
	for i := 1; i <= maxRateLimitRetries; i++ {
		err := w.scheduleRateLimitBackoff("tr", cause)
		if !errors.Is(err, errRateLimitBackoff) {
			t.Fatalf("attempt %d: want errRateLimitBackoff, got %v", i, err)
		}
		w.mu.Lock()
		attempts := w.rateLimit.attempts
		timerID := w.rateLimit.retry.id
		timerProvider := w.rateLimit.retry.provider
		waiting := w.rateLimit.waiting()
		remaining := w.rateLimit.remaining()
		n := len(w.transcript.Render())
		w.mu.Unlock()
		if attempts != i {
			t.Fatalf("attempt %d: rateLimitAttempts=%d, want %d", i, attempts, i)
		}
		if timerID == "" || timerProvider != "timer" {
			t.Fatalf("attempt %d: retry ticket = id:%q provider:%q, want armed at timer", i, timerID, timerProvider)
		}
		if !waiting || remaining != maxRateLimitRetries-i {
			t.Fatalf("attempt %d: waiting=%v remaining=%d, want true/%d", i, waiting, remaining, maxRateLimitRetries-i)
		}
		// The attempt fact is written by endRoundLocked at the round exit (see
		// TestRateLimitRoundTrip); scheduling alone leaves it untouched.
		if n != 0 {
			t.Fatalf("attempt %d: 429 must not write the transcript, got %d messages", i, n)
		}
	}

	// The next hit is terminal: the original error returns (the caller records
	// failed{retryable:true}) and no timer is scheduled.
	err := w.scheduleRateLimitBackoff("tr", cause)
	if !errors.Is(err, cause) {
		t.Fatalf("exhausted: want original error, got %v", err)
	}
	w.mu.Lock()
	if w.rateLimit.attempts != 0 || w.rateLimit.waiting() || w.rateLimit.retry.id != "" {
		t.Fatalf("exhausted: attempts=%d waiting=%v timerID=%q, want reset", w.rateLimit.attempts, w.rateLimit.waiting(), w.rateLimit.retry.id)
	}
	w.mu.Unlock()
	if n := len(w.transcript.Render()); n != 0 {
		t.Fatalf("exhausted: transcript has %d messages, want 0", n)
	}

	// Exactly maxRateLimitRetries elapse requests went to the timer worker, each
	// asking for a machine wakeup (worker.retry), not a worker.input reminder.
	reqs := ch.eventsOf("elapse")
	if len(reqs) != maxRateLimitRetries {
		t.Fatalf("dispatched %d elapse requests, want %d", len(reqs), maxRateLimitRetries)
	}
	for i, evt := range reqs {
		if d := evt.Payload["duration_ms"]; d != int64(rateLimitBackoffDuration.Milliseconds()) {
			t.Fatalf("req %d: duration_ms=%v, want %d", i, d, rateLimitBackoffDuration.Milliseconds())
		}
		if p, _ := evt.Payload["purpose"].(string); !strings.Contains(p, "429") {
			t.Fatalf("req %d: purpose %q must describe the 429", i, p)
		}
		if got := evt.Payload["deliver_event"]; got != string(event.TypeWorkerRetry) {
			t.Fatalf("req %d: deliver_event=%v, want %s", i, got, event.TypeWorkerRetry)
		}
		pl, _ := evt.Payload["payload"].(map[string]any)
		if pl["retry_source"] != "rate_limit_timer" {
			t.Fatalf("req %d: payload=%v, want retry_source=rate_limit_timer", i, pl)
		}
	}
}

func TestClassifyLLMErrorRetry(t *testing.T) {
	cases := []struct {
		name      string
		err       *llm.LLMError
		wantRetry bool
	}{
		{"rate limit is terminal at executor", &llm.LLMError{Type: llm.ErrorRateLimit, Message: "429"}, false},
		{"context length is terminal at executor", &llm.LLMError{Type: llm.ErrorContextLength, Message: "over limit"}, false},
		{"bad request fails", &llm.LLMError{Type: llm.ErrorBadRequest, Message: "bad"}, false},
		{"auth fails", &llm.LLMError{Type: llm.ErrorAuthFailed, Message: "no key"}, false},
		{"timeout retries", &llm.LLMError{Type: llm.ErrorTimeout, Message: "slow"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			retry, _ := llmcaller.ClassifyError(tc.err)
			if retry != tc.wantRetry {
				t.Fatalf("retry=%v, want %v", retry, tc.wantRetry)
			}
		})
	}
}

// rateLimitProvider returns ErrorRateLimit for its first `failures` stream
// calls, then a plain text response.
type rateLimitProvider struct {
	failures int
	calls    int
}

func (p *rateLimitProvider) CompleteStream(_ context.Context, _ *llm.CompletionRequest) (*llm.EventStream, error) {
	p.calls++
	if p.calls <= p.failures {
		return nil, &llm.LLMError{Type: llm.ErrorRateLimit, Message: "429 too many requests"}
	}
	es := llm.NewEventStream()
	es.Push(llm.EventTextStart{})
	es.Push(llm.EventTextDelta{Delta: "ok"})
	es.Push(llm.EventTextEnd{})
	es.End(llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}})
	return es, nil
}
func (p *rateLimitProvider) Complete(context.Context, *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return nil, &llm.LLMError{Type: llm.ErrorRateLimit, Message: "429 too many requests"}
}
func (p *rateLimitProvider) ListModels(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

func TestRateLimitRoundTrip(t *testing.T) {
	prov := &rateLimitProvider{failures: 1}
	w, ch, _ := startBaseWorker(t, prov)

	// The timer worker is injected at assembly; the backoff resolves elapse
	// through this id, not through a discovered capability.
	announceElapse(w, "timer")

	// First user input: the round hits a 429 and pauses quietly.
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hello"})
	waitCond(t, testTimeout, func() bool {
		return ch.hasStopReason("rate_limited")
	}, "reason.end rate_limited after 429")

	if n := len(ch.eventsOf("reason.response")); n != 0 {
		t.Fatalf("429 must not surface an error response, got %d", n)
	}

	w.mu.Lock()
	attempts := w.rateLimit.attempts
	timerID := w.rateLimit.retry.id
	la := w.lastAttempt
	w.mu.Unlock()
	if attempts != 1 {
		t.Fatalf("rateLimitAttempts=%d, want 1 after first 429", attempts)
	}
	if timerID == "" {
		t.Fatal("429 must arm a retry timer and record its id")
	}
	if la.outcome != attemptRateLimited || !la.retryable {
		t.Fatalf("lastAttempt=%+v, want rateLimited retryable", la)
	}
	// The rate_limited end carries meta.retryable so the UI offers the same
	// "retry now" action while the backoff waits.
	if !ch.hasStopReasonWithRetryable(string(StopReasonRateLimited), true) {
		t.Fatal("reason.end(rate_limited) must carry meta.retryable=true")
	}

	// 429 no longer writes the transcript: the retry keeps the prompt prefix.
	if transcriptHasText(w.transcript.Render(), "429") {
		t.Fatal("429 must not be recorded in the transcript")
	}

	// A stale timer id is dropped without touching state.
	baseline := len(w.transcript.Render())
	ch.in <- event.New(event.TypeWorkerRetry, "timer", map[string]any{
		"retry_source": "rate_limit_timer", "timer_id": "niq_rl_stale",
	})
	time.Sleep(50 * time.Millisecond)
	w.mu.Lock()
	if w.rateLimit.retry.id != timerID || !w.rateLimit.waiting() {
		w.mu.Unlock()
		t.Fatal("a stale timer id must not consume the armed wait")
	}
	w.mu.Unlock()
	if n := len(w.transcript.Render()); n != baseline {
		t.Fatalf("stale retry must not write the transcript, got %d messages, want %d", n, baseline)
	}

	// The matching timer delivers worker.retry (not a worker.input): no
	// transcript write, straight into the retry round.
	ch.in <- event.New(event.TypeWorkerRetry, "timer", map[string]any{
		"retry_source": "rate_limit_timer", "timer_id": timerID,
	})

	// The retry succeeds and the round completes.
	waitCond(t, testTimeout, func() bool {
		return len(ch.eventsOf("reason.response")) == 1
	}, "retried round succeeds")

	if transcriptHasText(w.transcript.Render(), "429") {
		t.Fatal("the retried prompt must not gain a 429 note")
	}
	if n := len(w.transcript.Render()); n != baseline+1 {
		t.Fatalf("transcript has %d messages, want %d (answer only; retry writes nothing)", n, baseline+1)
	}

	w.mu.Lock()
	attempts = w.rateLimit.attempts
	la = w.lastAttempt
	w.mu.Unlock()
	if attempts != 0 {
		t.Fatalf("rate-limit state must reset after success, got %d", attempts)
	}
	if la.outcome != attemptSucceeded {
		t.Fatalf("lastAttempt=%+v, want succeeded", la)
	}
}

// endHasRetryable reports whether a reason.end(error) event carries the given
// meta.retryable value.
func endHasRetryable(m *testChannel, want bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.out {
		if e.Type != TypeReasonEnd {
			continue
		}
		if sr, _ := e.Payload["stop_reason"].(string); sr != string(StopReasonError) {
			continue
		}
		meta, _ := e.Payload["meta"].(map[string]any)
		if v, ok := meta["retryable"].(bool); ok && v == want {
			return true
		}
	}
	return false
}

// hasStopReasonWithRetryable reports whether a reason.end with stopReason
// carries the given meta.retryable value.
func (m *testChannel) hasStopReasonWithRetryable(stopReason string, want bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.out {
		if e.Type != TypeReasonEnd {
			continue
		}
		if sr, _ := e.Payload["stop_reason"].(string); sr != stopReason {
			continue
		}
		meta, _ := e.Payload["meta"].(map[string]any)
		if v, ok := meta["retryable"].(bool); ok && v == want {
			return true
		}
	}
	return false
}

// hasStopReason reports whether any broadcast reason.end carries stopReason.
func (m *testChannel) hasStopReason(stopReason string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.out {
		if e.Type == "reason.end" {
			if sr, _ := e.Payload["stop_reason"].(string); sr == stopReason {
				return true
			}
		}
	}
	return false
}

// transcriptHasText reports whether any message block in msgs contains sub.
func transcriptHasText(msgs []llm.Message, sub string) bool {
	for _, m := range msgs {
		for _, b := range m.Content {
			if strings.Contains(b.Text, sub) {
				return true
			}
		}
	}
	return false
}

// announceElapse configures the timer worker id used by the rate-limit backoff.
func announceElapse(w *BaseReasonWorker, id string) {
	w.timerWorkerID = id
}

// TestLastAttemptSurvivesSnapshot verifies the failure fact (and the 429 retry
// timer state) survives a snapshot/restore: a retryable failure stays
// retryable after a restart, the armed rate-limit timer still matches, and a
// mid-round in_progress attempt restores as interrupted.
func TestLastAttemptSurvivesSnapshot(t *testing.T) {
	w := newTestWorker(&staticProvider{}, nil)
	w.mu.Lock()
	w.lastAttempt = lastAttempt{outcome: attemptFailed, retryable: true}
	w.rateLimit = rateLimitState{attempts: 2, retry: timerTicket{id: "niq_rl_1_2", provider: "timer"}}
	w.mu.Unlock()

	blob, err := w.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	fresh := newTestWorker(&staticProvider{}, nil)
	if err := fresh.Restore(blob); err != nil {
		t.Fatalf("restore: %v", err)
	}
	fresh.mu.Lock()
	la := fresh.lastAttempt
	attempts := fresh.rateLimit.attempts
	timerID := fresh.rateLimit.retry.id
	timerProvider := fresh.rateLimit.retry.provider
	waiting := fresh.rateLimit.waiting()
	remaining := fresh.rateLimit.remaining()
	canRetry := fresh.canRetryLocked()
	fresh.mu.Unlock()

	if la.outcome != attemptFailed || !la.retryable {
		t.Fatalf("restored lastAttempt = %+v, want failed retryable", la)
	}
	if !canRetry {
		t.Fatal("a restored retryable failure must admit worker.retry")
	}
	if attempts != 2 || timerID != "niq_rl_1_2" || timerProvider != "timer" || !waiting || remaining != maxRateLimitRetries-2 {
		t.Fatalf("restored rate-limit state = attempts:%d timer:%q provider:%q waiting:%v remaining:%d", attempts, timerID, timerProvider, waiting, remaining)
	}

	// A snapshot taken mid-round records in_progress; a restarted worker has
	// no such round, so restore normalizes it to interrupted (not retryable).
	w2 := newTestWorker(&staticProvider{}, nil)
	w2.mu.Lock()
	w2.lastAttempt = lastAttempt{outcome: attemptInProgress}
	w2.mu.Unlock()
	blob, err = w2.Snapshot()
	if err != nil {
		t.Fatalf("snapshot 2: %v", err)
	}
	fresh2 := newTestWorker(&staticProvider{}, nil)
	if err := fresh2.Restore(blob); err != nil {
		t.Fatalf("restore 2: %v", err)
	}
	fresh2.mu.Lock()
	la2 := fresh2.lastAttempt
	canRetry2 := fresh2.canRetryLocked()
	fresh2.mu.Unlock()
	if la2.outcome != attemptInterrupted || la2.retryable {
		t.Fatalf("in_progress restored as %+v, want interrupted (not retryable)", la2)
	}
	if canRetry2 {
		t.Fatal("a restarted mid-round attempt must not admit a retry")
	}
}

// streamAbortOnceProvider aborts the first stream with a generic error (no
// tokens emitted) and answers successfully on later calls.
type streamAbortOnceProvider struct {
	mu    sync.Mutex
	calls int
}

func (p *streamAbortOnceProvider) CompleteStream(context.Context, *llm.CompletionRequest) (*llm.EventStream, error) {
	p.mu.Lock()
	p.calls++
	n := p.calls
	p.mu.Unlock()
	es := llm.NewEventStream()
	if n == 1 {
		es.Abort(fmt.Errorf("connection reset"))
		return es, nil
	}
	es.Push(llm.EventTextStart{})
	es.Push(llm.EventTextDelta{Delta: "ok"})
	es.Push(llm.EventTextEnd{})
	es.End(llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}})
	return es, nil
}

func (p *streamAbortOnceProvider) Complete(context.Context, *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return nil, fmt.Errorf("unexpected non-streaming call")
}

func (p *streamAbortOnceProvider) ListModels(context.Context) ([]llm.ModelInfo, error) {
	return nil, nil
}

// TestRetryableFailureAndRetry verifies the core retry contract: a retryable
// terminal failure records lastAttempt=failed{retryable:true}, advertises
// meta.retryable on the error response and writes nothing to the transcript;
// worker.retry (user source) then re-runs the same transcript and succeeds;
// after a success worker.retry is a no-op.
func TestRetryableFailureAndRetry(t *testing.T) {
	w, ch, _ := startBaseWorker(t, &streamAbortOnceProvider{})

	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hello"})
	waitCond(t, testTimeout, func() bool {
		return len(ch.eventsOf(TypeReasonResponse)) == 1
	}, "error response")

	resp := ch.eventsOf(TypeReasonResponse)[0]
	if stop, _ := resp.Payload["stop_reason"].(string); stop != "error" {
		t.Fatalf("stop_reason = %q, want error", stop)
	}
	meta, _ := resp.Payload["meta"].(map[string]any)
	if meta["retryable"] != true {
		t.Fatalf("error meta = %v, want retryable=true", meta)
	}
	if !endHasRetryable(ch, true) {
		t.Fatal("reason.end(error) must carry meta.retryable=true")
	}
	w.mu.Lock()
	la := w.lastAttempt
	w.mu.Unlock()
	if la.outcome != attemptFailed || !la.retryable {
		t.Fatalf("lastAttempt = %+v, want failed retryable", la)
	}
	if transcriptHasText(w.transcript.Render(), "connection reset") {
		t.Fatal("failure must not write the error into the transcript")
	}
	for _, m := range w.transcript.Render() {
		if m.Role == llm.RoleAssistant {
			t.Fatal("a failed round must not leave an assistant message")
		}
	}

	// A user retry has no timer id and no retry_source: it is admitted because
	// the last attempt was a retryable failure and nothing else is queued.
	ch.in <- event.New(event.TypeWorkerRetry, "webui", map[string]any{})
	waitCond(t, testTimeout, func() bool {
		return len(ch.eventsOf(TypeReasonResponse)) == 2
	}, "retried round succeeds")

	resp2 := ch.eventsOf(TypeReasonResponse)[1]
	if stop, _ := resp2.Payload["stop_reason"].(string); stop != "stop" {
		t.Fatalf("retried stop_reason = %q, want stop", stop)
	}
	w.mu.Lock()
	la = w.lastAttempt
	w.mu.Unlock()
	if la.outcome != attemptSucceeded {
		t.Fatalf("lastAttempt = %+v, want succeeded", la)
	}

	// After a success the retry admission is closed: worker.retry is a no-op.
	ch.in <- event.New(event.TypeWorkerRetry, "webui", map[string]any{})
	time.Sleep(80 * time.Millisecond)
	if got := len(ch.eventsOf(TypeReasonResponse)); got != 2 {
		t.Fatalf("retry after success must be a no-op: responses=%d, want 2", got)
	}
}

// authFailProvider always fails with a permanent classification error.
type authFailProvider struct {
	mu    sync.Mutex
	calls int
}

func (p *authFailProvider) CompleteStream(context.Context, *llm.CompletionRequest) (*llm.EventStream, error) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	return nil, &llm.LLMError{Type: llm.ErrorAuthFailed, Message: "invalid api key"}
}

func (p *authFailProvider) Complete(context.Context, *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return nil, &llm.LLMError{Type: llm.ErrorAuthFailed, Message: "invalid api key"}
}

func (p *authFailProvider) ListModels(context.Context) ([]llm.ModelInfo, error) {
	return nil, nil
}

// TestPermanentFailureIsNotRetryable verifies a classification-permanent
// failure (auth) records retryable=false, advertises it on the response and is
// not admitted by worker.retry; a new input still starts a fresh round.
func TestPermanentFailureIsNotRetryable(t *testing.T) {
	prov := &authFailProvider{}
	w, ch, _ := startBaseWorker(t, prov)

	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hello"})
	waitCond(t, testTimeout, func() bool {
		return len(ch.eventsOf(TypeReasonResponse)) == 1
	}, "error response")

	resp := ch.eventsOf(TypeReasonResponse)[0]
	meta, _ := resp.Payload["meta"].(map[string]any)
	if meta["retryable"] != false {
		t.Fatalf("error meta = %v, want retryable=false", meta)
	}
	if !endHasRetryable(ch, false) {
		t.Fatal("reason.end(error) must carry meta.retryable=false")
	}
	w.mu.Lock()
	la := w.lastAttempt
	w.mu.Unlock()
	if la.outcome != attemptFailed || la.retryable {
		t.Fatalf("lastAttempt = %+v, want failed non-retryable", la)
	}

	ch.in <- event.New(event.TypeWorkerRetry, "webui", map[string]any{})
	time.Sleep(80 * time.Millisecond)
	prov.mu.Lock()
	calls := prov.calls
	prov.mu.Unlock()
	if calls != 1 {
		t.Fatalf("provider calls = %d after refused retry, want 1", calls)
	}

	// New input is still the normal way forward.
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "try again"})
	waitCond(t, testTimeout, func() bool {
		return len(ch.eventsOf(TypeReasonResponse)) == 2
	}, "fresh round after new input")
}

// TestCanceledOpenSkipsProvider verifies a round whose context is already
// canceled when it opens (the abort/interrupt window that used to leak a
// request) closes as interrupted without ever calling the provider.
func TestCanceledOpenSkipsProvider(t *testing.T) {
	ch := newTestChannel()
	prov := &authFailProvider{}
	w := newTestWorker(prov, ch)
	w.mu.Lock()
	w.currentTraceID = "tr-abort"
	w.interruptReason = requesttracker.PreemptCauseAbort
	w.isReasoning = true
	w.mu.Unlock()

	reasonCtx, cancelReason := context.WithCancel(context.Background())
	cancelReason() // an abort already canceled the round's context
	w.reason(context.Background(), reasonCtx, cancelReason)

	prov.mu.Lock()
	calls := prov.calls
	prov.mu.Unlock()
	if calls != 0 {
		t.Fatalf("provider calls = %d, want 0 for a round canceled before sending", calls)
	}
	if len(ch.eventsOf(TypeReasonInterrupted)) != 1 {
		t.Fatalf("reason.interrupted events = %d, want 1", len(ch.eventsOf(TypeReasonInterrupted)))
	}
	if !ch.hasStopReason(string(StopReasonInterrupted)) {
		t.Fatal("expected reason.end interrupted")
	}
	w.mu.Lock()
	la := w.lastAttempt
	reasoning := w.isReasoning
	w.mu.Unlock()
	if reasoning {
		t.Fatal("a canceled round must release the reasoning gate")
	}
	if la.outcome != attemptInterrupted {
		t.Fatalf("lastAttempt = %+v, want interrupted", la)
	}
}

// TestUserRetrySkipsRateLimitWait verifies a user worker.retry during a 429
// backoff cancels the armed timer, leaves the waiting state, keeps the spent
// attempts budget and enqueues a round.
func TestUserRetrySkipsRateLimitWait(t *testing.T) {
	ch := newTestChannel()
	w := newTestWorker(nil, ch)
	announceElapse(w, "timer")
	cause := &llm.LLMError{Type: llm.ErrorRateLimit, Message: "429"}
	if err := w.scheduleRateLimitBackoff("tr", cause); !errors.Is(err, errRateLimitBackoff) {
		t.Fatalf("schedule backoff: %v", err)
	}
	w.mu.Lock()
	// The round exit records the 429 outcome (endRoundLocked); simulate it so
	// the retry admission has its fact.
	w.setLastAttemptLocked(attemptRateLimited, true)
	timerID := w.rateLimit.retry.id
	w.handleRetry(event.New(event.TypeWorkerRetry, "webui", map[string]any{}))
	attempts := w.rateLimit.attempts
	waiting := w.rateLimit.waiting()
	remaining := w.rateLimit.remaining()
	newTimer := w.rateLimit.retry.id
	unhandled := w.unhandledCount
	w.mu.Unlock()

	if newTimer != "" || waiting || remaining != 0 {
		t.Fatalf("after user retry: timerID=%q waiting=%v remaining=%d, want cleared", newTimer, waiting, remaining)
	}
	if attempts != 1 {
		t.Fatalf("rateLimitAttempts=%d after user retry, want 1 (budget kept)", attempts)
	}
	if unhandled != 1 {
		t.Fatalf("unhandled=%d after user retry, want 1 (enqueued)", unhandled)
	}
	cancels := ch.eventsOf(event.TypeRequestCancel)
	if len(cancels) != 1 {
		t.Fatalf("request.cancel events = %d, want 1", len(cancels))
	}
	if got := cancels[0].Payload["timer_id"]; got != timerID {
		t.Fatalf("cancel timer_id = %v, want %q", got, timerID)
	}
}

// ── graceful shutdown ───────────────────────────────────────────────────────

type countingProvider struct {
	*staticProvider
	calls atomic.Int32
}

func (p *countingProvider) Complete(ctx context.Context, req *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	p.calls.Add(1)
	return p.staticProvider.Complete(ctx, req)
}

func (p *countingProvider) CompleteStream(ctx context.Context, req *llm.CompletionRequest) (*llm.EventStream, error) {
	p.calls.Add(1)
	return p.staticProvider.CompleteStream(ctx, req)
}

// TestShutdownCancelsInFlightRound verifies Shutdown cancels a running round,
// waits for its executor to exit, drops its late completion, and is idempotent.
func TestShutdownCancelsInFlightRound(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	w, ch, cancel := startBaseWorker(t, prov)
	defer cancel()

	ch.in <- event.New(event.TypeWorkerInput, "user", map[string]any{"text": "hello"})
	select {
	case <-prov.started:
	case <-time.After(time.Second):
		t.Fatal("round did not reach the provider")
	}

	shCtx, cancelShutdown := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelShutdown()
	if err := w.Shutdown(shCtx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	close(prov.release)
	time.Sleep(30 * time.Millisecond)
	if got := len(ch.eventsOf(TypeReasonResponse)); got != 0 {
		t.Fatalf("canceled round emitted %d reason.response events, want 0", got)
	}
	w.mu.Lock()
	started, inbox, attempts := w.started, w.inbox, w.attempts
	w.mu.Unlock()
	if started || inbox != nil || attempts != nil {
		t.Fatalf("after Shutdown: started=%v inbox=%v attempts=%d", started, inbox, len(attempts))
	}
	if err := w.Shutdown(context.Background()); err != nil {
		t.Fatalf("second Shutdown: %v", err)
	}
}

// TestShutdownDrainsAcceptedEventsWithoutStartingNewWork blocks the lazy
// restore gate on the first delivery so a second event is already accepted in
// the mailbox when Shutdown starts. A timed-out Shutdown must report an error
// and leave the worker started; once the gate opens, retry completes and both
// accepted events have been applied while no reasoning round starts.
func TestShutdownDrainsAcceptedEventsWithoutStartingNewWork(t *testing.T) {
	prov := &countingProvider{staticProvider: &staticProvider{}}
	ch := newTestChannel()
	restoreStarted := make(chan struct{})
	releaseRestore := make(chan struct{})
	var restoreOnce sync.Once

	w := newTestWorker(prov, ch)
	w.SetRestoreTrigger(func() error {
		restoreOnce.Do(func() {
			close(restoreStarted)
			<-releaseRestore
		})
		return nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	ch.in <- event.New(event.TypeWorkerInput, "user", map[string]any{"text": "first"})
	select {
	case <-restoreStarted:
	case <-time.After(time.Second):
		t.Fatal("first delivery did not reach lazy restore")
	}
	ch.in <- event.New(event.TypeWorkerInput, "user", map[string]any{"text": "second"})
	// Give the pump time to move the second event into the mailbox queue while
	// the first delivery is still in flight (window one).
	time.Sleep(40 * time.Millisecond)

	timeoutCtx, cancelTimeout := context.WithTimeout(context.Background(), 60*time.Millisecond)
	err := w.Shutdown(timeoutCtx)
	cancelTimeout()
	if err == nil {
		t.Fatal("Shutdown should time out while a delivery is still in flight")
	}
	w.mu.Lock()
	stillStarted := w.started
	w.mu.Unlock()
	if !stillStarted {
		t.Fatal("timed-out Shutdown cleared started")
	}

	close(releaseRestore)
	shCtx, cancelShutdown := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelShutdown()
	if err := w.Shutdown(shCtx); err != nil {
		t.Fatalf("retry Shutdown: %v", err)
	}

	var foundFirst, foundSecond bool
	for _, m := range w.Messages() {
		for _, b := range m.Content {
			if strings.Contains(b.Text, "first") {
				foundFirst = true
			}
			if strings.Contains(b.Text, "second") {
				foundSecond = true
			}
		}
	}
	if !foundFirst || !foundSecond {
		t.Fatalf("drained transcript missing accepted events: first=%v second=%v", foundFirst, foundSecond)
	}
	if calls := prov.calls.Load(); calls != 0 {
		t.Fatalf("Shutdown started %d reasoning round(s), want 0", calls)
	}
}

func TestSnapshotRestoresUnhandledAndClampsUrgent(t *testing.T) {
	w := NewWorker(Config{ID: "r1", Events: newMockChannel()})
	w.mu.Lock()
	w.unhandledCount = 3
	w.urgentCount = 5
	w.mu.Unlock()
	blob, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	fresh := NewWorker(Config{ID: "r1", Events: newMockChannel()})
	if err := fresh.Restore(blob); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	fresh.mu.Lock()
	unhandled, urgent := fresh.unhandledCount, fresh.urgentCount
	fresh.mu.Unlock()
	if unhandled != 3 || urgent != 3 {
		t.Fatalf("restored unhandled/urgent = %d/%d, want 3/3", unhandled, urgent)
	}
}

// stubbornProvider ignores cancellation, to exercise Shutdown's executor-wait
// timeout and retry path.
type stubbornProvider struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (p *stubbornProvider) wait() {
	p.once.Do(func() { close(p.started) })
	<-p.release
}

func (p *stubbornProvider) Complete(context.Context, *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	p.wait()
	return &llm.CompletionResponse{Message: llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "late"}}}}, nil
}

func (p *stubbornProvider) CompleteStream(context.Context, *llm.CompletionRequest) (*llm.EventStream, error) {
	p.wait()
	es := llm.NewEventStream()
	es.Push(llm.EventTextDelta{Delta: "late"})
	es.End(llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "late"}}})
	return es, nil
}

func (p *stubbornProvider) ListModels(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

func TestShutdownExecutorTimeoutKeepsStartedAndCanRetry(t *testing.T) {
	prov := &stubbornProvider{started: make(chan struct{}), release: make(chan struct{})}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(prov.release) }) }
	defer release()

	w, ch, cancel := startBaseWorker(t, prov)
	defer cancel()
	ch.in <- event.New(event.TypeWorkerInput, "user", map[string]any{"text": "stuck turn"})
	select {
	case <-prov.started:
	case <-time.After(time.Second):
		t.Fatal("provider was never called")
	}

	timeoutCtx, cancelTimeout := context.WithTimeout(context.Background(), 60*time.Millisecond)
	err := w.Shutdown(timeoutCtx)
	cancelTimeout()
	if err == nil {
		t.Fatal("Shutdown should fail while an executor ignores cancellation")
	}
	w.mu.Lock()
	started, stopping, complete := w.started, w.stopping, w.shutdownComplete
	w.mu.Unlock()
	if !started || !stopping || complete {
		t.Fatalf("timed-out Shutdown state = started:%v stopping:%v complete:%v, want true/true/false", started, stopping, complete)
	}

	release()
	shCtx, cancelShutdown := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelShutdown()
	if err := w.Shutdown(shCtx); err != nil {
		t.Fatalf("retry Shutdown: %v", err)
	}
	time.Sleep(30 * time.Millisecond)
	if got := len(ch.eventsOf(TypeReasonResponse)); got != 0 {
		t.Fatalf("late executor completion emitted %d reason.response events", got)
	}
}

func TestShutdownWaitsForDurableLoopCallback(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	releaseFn := func() { once.Do(func() { close(release) }) }
	defer releaseFn()

	ch := newTestChannel()
	w := NewWorker(Config{
		ID:       "r1",
		Provider: &staticProvider{},
		Events:   ch,
		OnDurableChange: func() {
			close(started)
			<-release
		},
	}).BaseReasonWorker
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	w.NotifyDurableChange()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("durable callback did not start")
	}

	shCtx, cancelShutdown := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelShutdown()
	done := make(chan error, 1)
	go func() { done <- w.Shutdown(shCtx) }()
	select {
	case err := <-done:
		t.Fatalf("Shutdown returned while durable callback was still running: %v", err)
	case <-time.After(40 * time.Millisecond):
	}
	releaseFn()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Shutdown did not finish after durable callback returned")
	}
}

func TestShutdownStopsPreloadTimerAndIgnoresStaleCallback(t *testing.T) {
	ch := newMockChannel()
	w := NewWorker(Config{
		ID:             "r1",
		Provider:       &staticProvider{},
		Events:         ch,
		PreloadTargets: []string{"peer"},
	}).BaseReasonWorker
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	withTestMailbox(w)
	if err := w.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	w.mu.Lock()
	actID := w.activationID
	hasTimer := w.preloadTimer != nil
	started := w.preloadStarted
	pending := len(w.preloadPending)
	w.mu.Unlock()
	if !hasTimer || !started || pending == 0 {
		t.Fatalf("preload state = timer:%v started:%v pending:%d", hasTimer, started, pending)
	}

	shCtx, cancelShutdown := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelShutdown()
	if err := w.Shutdown(shCtx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	w.mu.Lock()
	timer, preloadStarted, pendingMap := w.preloadTimer, w.preloadStarted, w.preloadPending
	w.mu.Unlock()
	if timer != nil || preloadStarted || pendingMap != nil {
		t.Fatalf("after Shutdown: timer:%v preloadStarted:%v pendingNil:%v", timer != nil, preloadStarted, pendingMap == nil)
	}

	// A timer callback that raced with Shutdown must see stopping/activationID
	// and do nothing.
	w.finishPreloadTimeout(actID)
	w.mu.Lock()
	restarted := w.preloadStarted
	preloaded := w.preloaded
	w.mu.Unlock()
	if restarted || preloaded {
		t.Fatalf("stale preload timeout mutated stopped worker: started:%v preloaded:%v", restarted, preloaded)
	}
}

func TestShutdownMidRoundSnapshotRestoresPendingInputAndInterruptedAttempt(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	w, ch, cancel := startBaseWorker(t, prov)
	defer cancel()

	ch.in <- event.New(event.TypeWorkerInput, "user", map[string]any{"text": "MID_ROUND_INPUT"})
	select {
	case <-prov.started:
	case <-time.After(time.Second):
		t.Fatal("provider was never called")
	}
	shCtx, cancelShutdown := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelShutdown()
	if err := w.Shutdown(shCtx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	close(prov.release)

	blob, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	fresh := NewWorker(Config{ID: "r1", Provider: &staticProvider{}, Events: newMockChannel()})
	if err := fresh.Restore(blob); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	var foundInput bool
	for _, m := range fresh.Messages() {
		for _, b := range m.Content {
			if strings.Contains(b.Text, "MID_ROUND_INPUT") {
				foundInput = true
			}
			if b.Text == "hi" {
				t.Fatal("canceled round leaked partial assistant output into snapshot")
			}
		}
	}
	if !foundInput {
		t.Fatal("snapshot lost the accepted input")
	}
	fresh.mu.Lock()
	outcome := fresh.lastAttempt.outcome
	fresh.mu.Unlock()
	if outcome != attemptInterrupted {
		t.Fatalf("restored lastAttempt = %q, want interrupted", outcome)
	}
}
