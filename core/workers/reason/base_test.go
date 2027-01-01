package reason

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/workers/reason/requesttracker"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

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
		Bus:      ch,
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
		Bus:      newTestChannel(),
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
		Bus:      newTestChannel(),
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
		Bus:      ch,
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
		Bus:      newTestChannel(),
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
		ID: "r1", Bus: newMockChannel(),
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
	w := NewWorker(Config{ID: "r1", Provider: &staticProvider{}, Bus: ch})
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
		ID: "r1", Bus: newMockChannel(),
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
	w := NewWorker(Config{ID: "r1", Bus: newMockChannel()})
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
