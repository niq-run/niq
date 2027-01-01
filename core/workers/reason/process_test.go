package reason

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/workers/reason/requesttracker"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// Tests for process.go's event-to-input translation: DefaultConverter,
// resultOutcome, and convertEvent's source-filtered converter selection.
// (EventPattern.Matches semantics are tested in core/event.)
// Watchdog fallback: a round timeout the mechanism arms itself is covered in
// capability_test (arming) and TestWatchdogFireParksTheUnansweredCall below.

// TestDefaultConverterText verifies a payload with a "text" field produces a
// user message leading with that text (without repeating the payload).
func TestDefaultConverterText(t *testing.T) {
	evt := event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hello"})
	msgs := DefaultConverter(evt)
	if len(msgs) != 1 {
		t.Fatalf("got %d messages, want 1", len(msgs))
	}
	m := msgs[0]
	if m.Role != llm.RoleUser {
		t.Fatalf("role = %q, want user", m.Role)
	}
	if len(m.Content) != 1 || m.Content[0].Type != llm.ContentText {
		t.Fatalf("expected one text block, got %+v", m.Content)
	}
	if m.Content[0].Text != "hello\n\n[Event: worker.input from hiw]" {
		t.Fatalf("unexpected text: %q", m.Content[0].Text)
	}
}

// TestDefaultConverterNoText verifies an event without a text field still
// becomes a user message with the event metadata.
func TestDefaultConverterNoText(t *testing.T) {
	evt := event.New(event.TypeWorkerReady, "workspace", map[string]any{"worker_id": "workspace"})
	msgs := DefaultConverter(evt)
	if len(msgs) != 1 {
		t.Fatalf("got %d messages, want 1", len(msgs))
	}
	if msgs[0].Role != llm.RoleUser {
		t.Fatalf("role = %q, want user", msgs[0].Role)
	}
}

// TestResultOutcome verifies resultOutcome extracts content blocks and the
// error flag from each tool-result event type.
func TestResultOutcome(t *testing.T) {
	cases := []struct {
		name    string
		evtType event.EventType
		payload map[string]any
		want    string
		isError bool
	}{
		{"completed", event.TypeRequestCompleted, map[string]any{"result": "ok"}, "ok", false},
		{"failed", event.TypeRequestFailed, map[string]any{"error": "boom"}, "Tool call failed: boom", true},
		{"rejected", event.TypeRequestRejected, map[string]any{"reason": "no"}, "Tool call rejected: no", true},
		{"canceled", event.TypeRequestCanceled, map[string]any{"status": "canceled"}, "Tool call canceled: canceled", true},
		{"canceled_result", event.TypeRequestCanceled, map[string]any{"status": "canceled", "result": "partial"}, "Tool call canceled: partial", true},
		{"missing", event.TypeRequestCompleted, map[string]any{}, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			evt := event.New(c.evtType, "workspace", c.payload)
			content, isErr := resultOutcome(evt)
			if isErr != c.isError {
				t.Fatalf("resultOutcome error flag = %v, want %v", isErr, c.isError)
			}
			want := c.want
			if want == "" {
				if len(content) != 0 {
					t.Fatalf("resultOutcome = %+v, want no blocks", content)
				}
				return
			}
			if len(content) != 1 || content[0].Type != llm.ContentText || content[0].Text != want {
				t.Fatalf("resultOutcome = %+v, want one text block %q", content, want)
			}
		})
	}
}

// TestResultOutcomeStructured verifies a tool result carrying a structured
// content array (e.g. an image) is decoded into content blocks.
func TestResultOutcomeStructured(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString([]byte("fakejpeg"))
	evt := event.New(event.TypeRequestCompleted, "workspace", map[string]any{
		"content": []any{
			map[string]any{"type": "text", "text": "screenshot"},
			map[string]any{"type": "image", "mime": "image/jpeg", "data": b64},
		},
	})
	content, isErr := resultOutcome(evt)
	if isErr {
		t.Fatal("completed result reported error")
	}
	if len(content) != 2 {
		t.Fatalf("blocks = %d, want 2: %+v", len(content), content)
	}
	if content[0].Type != llm.ContentText || content[0].Text != "screenshot" {
		t.Errorf("block0 = %+v", content[0])
	}
	if content[1].Type != llm.ContentImage || content[1].Data != b64 {
		t.Errorf("block1 = %+v", content[1])
	}
}

// TestConvertInputEventStructuredContent verifies a worker.input carrying a
// structured "content" array is decoded via the shared decoder and the event
// footer is appended.
func TestConvertInputEventStructuredContent(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString([]byte("fakejpeg"))
	evt := event.New(event.TypeWorkerInput, "user", map[string]any{
		"content": []any{
			map[string]any{"type": "text", "text": "图如下"},
			map[string]any{"type": "image", "name": "a.jpg", "mime": "image/jpeg", "data": b64},
			map[string]any{"type": "file", "name": "r.pdf", "path": "/tmp/uploads/r.pdf", "size": float64(42)},
		},
	})

	msgs := ConvertInputEvent(evt)
	if len(msgs) != 1 || msgs[0].Role != "user" {
		t.Fatalf("msgs = %+v", msgs)
	}
	content := msgs[0].Content
	if len(content) != 4 {
		t.Fatalf("content blocks = %d, want 4: %+v", len(content), content)
	}
	if content[0].Type != "text" || content[0].Text != "图如下" {
		t.Errorf("block0 = %+v", content[0])
	}
	if content[1].Type != "image" || content[1].MIMEType != "image/jpeg" || content[1].Data != b64 {
		t.Errorf("block1 = %+v", content[1])
	}
	if content[2].Type != "text" || !strings.Contains(content[2].Text, "/tmp/uploads/r.pdf") || !strings.Contains(content[2].Text, "42") {
		t.Errorf("block2 = %+v", content[2])
	}
	if content[3].Type != "text" || !strings.Contains(content[3].Text, "[Event: worker.input from user]") {
		t.Errorf("block3 = %+v", content[3])
	}
}

// TestConvertInputEventPlainFallsBackToDefault verifies a plain-text input
// with no content array falls back to the DefaultConverter shape.
func TestConvertInputEventPlainFallsBackToDefault(t *testing.T) {
	evt := event.New(event.TypeWorkerInput, "user", map[string]any{"text": "hello"})
	want := DefaultConverter(evt)
	got := ConvertInputEvent(evt)
	if len(got) != 1 || got[0].Content[0].Text != want[0].Content[0].Text {
		t.Errorf("plain input diverged from DefaultConverter:\n got %q\nwant %q", got[0].Content[0].Text, want[0].Content[0].Text)
	}
}

// Placeholder-family behavior (resultMessage/parkReason/unavailable/
// late-result, previously tested here) now lives in the builder package.

// TestEventPatternSourceFilter verifies source-filtered matching end to end
// through convertEvent.
func TestEventPatternSourceFilter(t *testing.T) {
	var converted bool
	marker := func(evt event.Event) []llm.Message {
		converted = true
		return []llm.Message{{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "marker"}}}}
	}
	w := &BaseReasonWorker{
		eventConverters: []EventConverter{
			{Pattern: event.EventPattern{Type: "pr.ready", SourceID: "gh"}, Converter: marker},
		},
	}

	// Matching source: marker converter selected.
	w.convertEvent(event.Event{Type: "pr.ready", WorkerId: "gh"})
	if !converted {
		t.Errorf("source match: expected marker converter to run")
	}

	// Non-matching source: marker converter NOT selected (falls back).
	converted = false
	w.convertEvent(event.Event{Type: "pr.ready", WorkerId: "gitlab"})
	if converted {
		t.Errorf("source miss: marker converter should not run")
	}
}

// TestAbortParksTools verifies an abort event parks pending tools and records
// the abort in the
func TestAbortParksTools(t *testing.T) {
	w, _, _ := startBaseWorker(t, &staticProvider{})
	// Simulate a pending tool call.
	w.mu.Lock()
	w.requestTracker.Add("workspace", []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"},
	})
	w.mu.Unlock()

	w.handleAbort(event.New(event.TypeWorkerAbort, "swarm", map[string]any{}))
	if !w.requestTracker.Resolved() {
		t.Fatal("abort should park all pending tools")
	}
}

// TestLateToolResult verifies a result arriving after a call was parked is
// appended as a contextualized late message, not a duplicate tool message.
func TestLateToolResult(t *testing.T) {
	w, _, _ := startBaseWorker(t, &staticProvider{})
	w.mu.Lock()
	w.requestTracker.Add("workspace", []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"},
	})
	w.requestTracker.ParkAll(requesttracker.PreemptCauseTimeout)
	w.mu.Unlock()

	late := event.New(event.TypeRequestCompleted, "workspace", map[string]any{
		"name": "bash", "result": "late-out",
	})
	late.RequestId = "c1"
	before := len(w.transcript.Render())
	w.mu.Lock()
	w.handleToolResult(late)
	w.mu.Unlock()

	msgs := w.transcript.Render()
	if len(msgs) != before+1 {
		t.Fatalf("late result should append one message, got %d->%d", before, len(msgs))
	}
	last := msgs[len(msgs)-1]
	if last.Role != llm.RoleUser {
		t.Fatalf("late result should be a user message, got role %q", last.Role)
	}
	if len(last.Content) < 2 || !strings.Contains(last.Content[1].Text, "late-out") {
		t.Fatalf("late message should carry the outcome, got %+v", last.Content)
	}
}

// TestWatchdogFireParksTheUnansweredCall pins the payoff of the round watchdog:
// when it fires, the leftover wait is parked (cause=timeout) and the next round
// runs — a request that never answers can no longer leave the worker waiting
// forever with nothing to wake it.
func TestWatchdogFireParksTheUnansweredCall(t *testing.T) {
	w, ch, _ := startBaseWorker(t, &staticProvider{})
	w.timerWorkerID = "timer"
	w.Register(baseworker.Extension{Event: TypeMessage, Internal: true, Description: "message"}, func(event.Event) {})

	// Dispatch an own call that will never be answered.
	w.mu.Lock()
	w.handleToolCalls(context.Background(), []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "message",
			ToolArguments: `{"target":"peer","text":"hi"}`},
	}, "trace1")
	watchdog := w.activeTimeout.id
	if watchdog == "" {
		t.Fatal("watchdog was not armed for the pending call")
	}

	// The timer worker fires the armed timer.
	ch.in <- event.New(TypeTimerTimeout, "timer", map[string]any{timerIDField: watchdog})

	waitCond(t, testTimeout, w.requestTracker.Resolved, "leftover wait parked after the watchdog fired")
}

// TestLateToolResultWakesReason verifies a late result for a call that an input
// (append/interrupt) parked triggers a follow-up reason round: the prompt round
// answered without the tool's outcome, and the arriving result should wake the
// worker so it can incorporate the real result instead of leaving a stale
// "interrupted" answer.
func TestLateToolResultWakesReason(t *testing.T) {
	w, ch, _ := startBaseWorker(t, &staticProvider{})
	w.mu.Lock()
	w.requestTracker.Add("workspace", []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"},
	})
	w.requestTracker.ParkAll(requesttracker.PreemptCauseInput) // append/interrupt parked it
	w.mu.Unlock()

	late := event.New(event.TypeRequestCompleted, "workspace", map[string]any{"result": "out"})
	late.RequestId = "c1"

	before := len(ch.eventsOf(TypeReasonResponse))
	w.mu.Lock()
	w.handleToolResult(late) // under the event loop this is always followed by tryReason
	queued := w.hasUnhandled()
	w.mu.Unlock()

	// The handler only *queues* the follow-up; the round-terminal gate must
	// launch it so the stale "interrupted" answer gets corrected.
	if !queued {
		t.Fatal("late result of an input-parked call should queue a follow-up round")
	}
	w.tryReason(context.Background())
	waitCond(t, testTimeout, func() bool {
		return len(ch.eventsOf(TypeReasonResponse)) > before
	}, "a follow-up reason round after the late result")
}

// TestLateToolResultWithPendingStaysQuiet verifies a late result does NOT wake
// a follow-up round while another tool call is still in flight. Waking then
// would park that in-flight call (prepareReasoning parks all pending tools),
// interrupting it too — and its own late result would then wake another round,
// so a cascade of interrupting rounds would follow. Instead the late result is
// appended to the transcript and queued; the gate opens once the in-flight call
// settles (its own result is queued too, and Resolved then turns true).
func TestLateToolResultWithPendingStaysQuiet(t *testing.T) {
	w, _, _ := startBaseWorker(t, &staticProvider{})
	w.mu.Lock()
	// c1 is parked (input-preempted), c2 is still in flight (Pending).
	w.requestTracker.Add("workspace", []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"},
		{Type: llm.ContentToolCall, ToolCallID: "c2", ToolName: "bash"},
	})
	w.requestTracker.ParkAll(requesttracker.PreemptCauseInput)
	// Bring c2 back to Pending: it is the still-awaiting in-flight call now.
	w.requestTracker.Add("workspace", []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c2", ToolName: "bash"},
	})
	w.mu.Unlock()

	// c1's result arrives late while c2 is still pending.
	late := event.New(event.TypeRequestCompleted, "workspace", map[string]any{"result": "out"})
	late.RequestId = "c1"
	w.mu.Lock()
	w.handleToolResult(late)
	w.mu.Unlock()

	// It is queued (it is new information), but the gate must not open a round
	// while c2 is still awaited.
	w.tryReason(context.Background())
	w.mu.Lock()
	started := w.isReasoning
	w.mu.Unlock()
	if started {
		t.Fatal("late result must NOT wake a round while another tool is still in flight")
	}
}

// TestLateToolResultAbortStaysQuiet verifies a late result for a call parked by
// an explicit abort does NOT wake a round: the user asked to stop, so the
// worker stays quiet until the next input.
func TestLateToolResultAbortStaysQuiet(t *testing.T) {
	w, _, _ := startBaseWorker(t, &staticProvider{})
	w.mu.Lock()
	w.requestTracker.Add("workspace", []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"},
	})
	w.requestTracker.ParkAll(requesttracker.PreemptCauseAbort)
	w.mu.Unlock()

	late := event.New(event.TypeRequestCompleted, "workspace", map[string]any{"result": "out"})
	late.RequestId = "c1"
	w.mu.Lock()
	w.handleToolResult(late)
	queued := w.hasUnhandled()
	w.mu.Unlock()

	if queued {
		t.Fatal("late result of an abort-parked call must NOT be queued")
	}
	w.tryReason(context.Background())
	w.mu.Lock()
	started := w.isReasoning
	w.mu.Unlock()
	if started {
		t.Fatal("late result of an abort-parked call must NOT wake a reason round")
	}
}

// TestInputAppendIsGentle verifies the "append" input_mode (level 2) does
// not interrupt an in-flight reasoning call, but schedules the next round and
// records the cause for parking.
func TestInputAppendIsGentle(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	w, ch, _ := startBaseWorker(t, prov)

	// Hold a reasoning round in flight.
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hello", "input_mode": "default"})
	waitCond(t, testTimeout, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "reasoning to start")

	// An append-mode input must not interrupt the in-flight call.
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "note", "input_mode": "append"})
	time.Sleep(50 * time.Millisecond)
	if ch.hasInterrupted() {
		t.Fatal("append-mode input must not interrupt in-flight reasoning")
	}

	// The append input records the cause for the next round's parking.
	waitCond(t, testTimeout, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.immediateReasoningCause == requesttracker.PreemptCauseInput
	}, "append input to record cause")
}

// TestDefaultInputIsGentle verifies that the default stance (an input with no
// input_mode field, or a legacy "default") is append — a gentle wake-up that
// does not interrupt an in-flight reasoning call. Interrupting is opt-in via an
// explicit "interrupt" input_mode.
func TestDefaultInputIsGentle(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	w, ch, _ := startBaseWorker(t, prov)

	// Hold a reasoning round in flight by providing an explicit interrupt.
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hello", "input_mode": "interrupt"})
	waitCond(t, testTimeout, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "reasoning to start")

	// A default input (absent input_mode) must NOT interrupt the in-flight call.
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "note"})
	time.Sleep(50 * time.Millisecond)
	if ch.hasInterrupted() {
		t.Fatal("default-mode input must not interrupt in-flight reasoning")
	}

	// The default input records the cause for the next round's parking.
	waitCond(t, testTimeout, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.immediateReasoningCause == requesttracker.PreemptCauseInput
	}, "default input to record cause")
}

// TestInterruptInputStillInterrupts verifies an explicit "interrupt" input_mode
// still cancels an in-flight reasoning call — interrupt is opt-in, not lost.
func TestInterruptInputStillInterrupts(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	_, ch, _ := startBaseWorker(t, prov)

	// Hold a reasoning round in flight.
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "go", "input_mode": "interrupt"})
	waitCond(t, testTimeout, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "reasoning to start")

	// An explicit interrupt input must cancel the in-flight call.
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "stop", "input_mode": "interrupt"})
	waitCond(t, testTimeout, ch.hasInterrupted, "reason.end(interrupted)")
}

// elapsedFooter returns the trailing elapsed footer text of a message, or "".
func elapsedFooter(m llm.Message) string {
	for _, b := range m.Content {
		if strings.Contains(b.Text, "[elapsed ") {
			return b.Text
		}
	}
	return ""
}

// TestToolResultCarriesElapsed verifies the reasoner measures a call's span
// (dispatch -> result) and hands it to the transcript on both paths: the
// normal resolution gets a plain footer, the late result a "since dispatch"
// one (its span may include parked time). Persistence of the dispatch stamp
// across a restart is covered in the requesttracker package.
func TestToolResultCarriesElapsed(t *testing.T) {
	w, _, _ := startBaseWorker(t, &staticProvider{})
	calls := []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"},
		{Type: llm.ContentToolCall, ToolCallID: "c2", ToolName: "read"},
	}
	w.mu.Lock()
	w.requestTracker.Add("workspace", calls)
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: calls})
	w.mu.Unlock()

	time.Sleep(5 * time.Millisecond)

	done := event.New(event.TypeRequestCompleted, "workspace", map[string]any{"result": "ok"})
	done.RequestId = "c1"
	w.mu.Lock()
	w.handleToolResult(done)
	w.mu.Unlock()

	msgs := w.transcript.Render()
	var normal llm.Message
	for _, m := range msgs {
		if m.ToolCallID == "c1" {
			normal = m
		}
	}
	if f := elapsedFooter(normal); f == "" || strings.Contains(f, "since dispatch") {
		t.Fatalf("normal result footer = %q, want a plain elapsed footer", f)
	}

	// Park c2, then let its result land late.
	w.mu.Lock()
	w.requestTracker.ParkAll(requesttracker.PreemptCauseTimeout)
	w.mu.Unlock()
	time.Sleep(5 * time.Millisecond)
	late := event.New(event.TypeRequestCompleted, "workspace", map[string]any{"result": "late"})
	late.RequestId = "c2"
	w.mu.Lock()
	w.handleToolResult(late)
	w.mu.Unlock()

	msgs = w.transcript.Render()
	if f := elapsedFooter(msgs[len(msgs)-1]); !strings.Contains(f, "since dispatch") {
		t.Fatalf("late result footer = %q, want the since-dispatch wording", f)
	}
}

// TestAsyncProgressConvertsToUserMessage verifies request.progressed for a
// parked async call becomes a trailing user message with free-form progress
// text, queues the next gate gently, and leaves the call parked for its final
// late result.
func TestAsyncProgressConvertsToUserMessage(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.requestTracker.AddEvent("workspace", "bash", []llm.ContentBlock{{
		Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "request",
	}})
	w.requestTracker.Park("c1", requesttracker.PreemptCauseAsync)

	evt := event.New(event.TypeRequestProgressed, "workspace", map[string]any{
		"message": "step 1: compiling",
	})
	evt.RequestId = "c1"
	before := len(w.transcript.Render())
	w.process(context.Background(), evt)

	msgs := w.transcript.Render()
	if len(msgs) != before+1 {
		t.Fatalf("async progress should append one message, got %d -> %d", before, len(msgs))
	}
	last := msgs[len(msgs)-1]
	if last.Role != llm.RoleUser || len(last.Content) != 1 || last.Content[0].Type != llm.ContentText {
		t.Fatalf("progress message = %+v, want one user text block", last)
	}
	for _, want := range []string{"async task progress", "call c1", "bash", "workspace", "step 1: compiling"} {
		if !strings.Contains(last.Content[0].Text, want) {
			t.Fatalf("progress message missing %q: %q", want, last.Content[0].Text)
		}
	}
	if w.requestTracker.LookupParkedAsync("c1") == nil {
		t.Fatal("progress must not resolve the async call")
	}
	w.mu.Lock()
	unhandled := w.unhandledCount
	w.mu.Unlock()
	if unhandled != 1 {
		t.Fatalf("async progress queued unhandled = %d, want 1", unhandled)
	}

	// The final result still resolves as a late result after the progress note.
	late := event.New(event.TypeRequestCompleted, "workspace", map[string]any{"result": "done"})
	late.RequestId = "c1"
	w.process(context.Background(), late)
	if w.requestTracker.LookupParkedAsync("c1") != nil {
		t.Fatal("final result should retire the async call")
	}
	msgs = w.transcript.Render()
	last = msgs[len(msgs)-1]
	if last.Role != llm.RoleUser {
		t.Fatalf("late async result should be a user message: %+v", last)
	}
	foundDone := false
	for _, b := range last.Content {
		if strings.Contains(b.Text, "done") {
			foundDone = true
		}
	}
	if !foundDone {
		t.Fatalf("late async result missing after progress: %+v", last)
	}
}

// TestProgressIgnoredUnlessAsyncParked verifies sync pending calls, non-async
// parked calls and unknown ids ignore request.progressed without writing the
// transcript or queueing work.
func TestProgressIgnoredUnlessAsyncParked(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.requestTracker.AddEvent("workspace", "bash", []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "pending", ToolName: "bash"},
		{Type: llm.ContentToolCall, ToolCallID: "timeout", ToolName: "bash"},
	})
	w.requestTracker.Park("timeout", requesttracker.PreemptCauseTimeout)

	before := len(w.transcript.Render())
	for _, id := range []string{"pending", "timeout", "unknown"} {
		evt := event.New(event.TypeRequestProgressed, "workspace", map[string]any{"text": "nope"})
		evt.RequestId = id
		w.process(context.Background(), evt)
	}
	if got := len(w.transcript.Render()); got != before {
		t.Fatalf("ignored progress wrote transcript: %d -> %d", before, got)
	}
	w.mu.Lock()
	unhandled := w.unhandledCount
	w.mu.Unlock()
	if unhandled != 0 {
		t.Fatalf("ignored progress queued %d unhandled item(s)", unhandled)
	}
}

// ── process_internal_test.go ──

func TestInternalReasonCompletionIgnoresStaleAttempt(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.mu.Lock()
	w.isReasoning = true
	w.roundAttemptID = "reason-live"
	w.mu.Unlock()
	act := w.activationID

	w.processInternal(context.Background(), coreworker.InternalEvent{
		Kind:         internalReasonCompleted,
		ActivationID: act,
		AttemptID:    "reason-stale",
		Payload: reasonAttemptResult{
			TraceID:  "tr",
			FinalMsg: llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "stale"}}},
		},
	})

	w.mu.Lock()
	reasoning := w.isReasoning
	attempt := w.roundAttemptID
	w.mu.Unlock()
	if !reasoning || attempt != "reason-live" {
		t.Fatalf("stale completion changed round state: reasoning=%v attempt=%q", reasoning, attempt)
	}
	if msgs := w.Messages(); len(msgs) != 0 {
		t.Fatalf("stale completion wrote transcript: %+v", msgs)
	}
}

func TestInternalCompletionIgnoresOldActivation(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.activationID = 7
	w.mu.Lock()
	w.isReasoning = true
	w.roundAttemptID = "reason-live"
	w.mu.Unlock()

	w.processInternal(context.Background(), coreworker.InternalEvent{
		Kind:         internalReasonCompleted,
		ActivationID: 6,
		AttemptID:    "reason-live",
		Payload: reasonAttemptResult{
			TraceID:  "tr",
			FinalMsg: llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "old"}}},
		},
	})

	if msgs := w.Messages(); len(msgs) != 0 {
		t.Fatalf("old activation completion wrote transcript: %+v", msgs)
	}
}

func TestInternalCompactionCompletionIgnoresStaleAttempt(t *testing.T) {
	w := newTestWorker(nil, nil)
	c := &compaction{req: compactionRequest{reason: ReasonBudget}, attemptID: "comp-live"}
	w.compaction = c

	w.processInternal(context.Background(), coreworker.InternalEvent{
		Kind:         internalCompactionCompleted,
		ActivationID: w.activationID,
		AttemptID:    "comp-stale",
		Payload:      compactionTaskResult{digest: "stale"},
	})

	w.mu.Lock()
	got := w.compaction
	w.mu.Unlock()
	if got != c {
		t.Fatalf("stale compaction completion retired live flight: %p != %p", got, c)
	}
	if msgs := w.Messages(); len(msgs) != 0 {
		t.Fatalf("stale compaction wrote transcript: %+v", msgs)
	}
}

// deltaProvider streams a text delta before finishing, exercising the
// self-inbound progress path.
type deltaProvider struct{}

func (p *deltaProvider) Complete(context.Context, *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return nil, nil
}
func (p *deltaProvider) CompleteStream(context.Context, *llm.CompletionRequest) (*llm.EventStream, error) {
	es := llm.NewEventStream()
	es.Push(llm.EventTextStart{})
	es.Push(llm.EventTextDelta{Delta: "hello"})
	es.Push(llm.EventTextEnd{})
	es.End(llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hello"}}})
	return es, nil
}
func (p *deltaProvider) ListModels(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

func TestStreamingProgressTravelsSelfInboundBeforeCompletion(t *testing.T) {
	_, ch, _ := startBaseWorker(t, &deltaProvider{})
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{"text": "hello"})

	waitCond(t, 2*time.Second, func() bool {
		return len(ch.eventsOf(TypeReasonResponse)) > 0
	}, "reason.response")

	ch.mu.Lock()
	defer ch.mu.Unlock()
	deltaAt, responseAt := -1, -1
	for i, e := range ch.out {
		switch e.Type {
		case TypeReasonTextDelta:
			if deltaAt < 0 {
				deltaAt = i
			}
		case TypeReasonResponse:
			if responseAt < 0 {
				responseAt = i
			}
		}
	}
	if deltaAt < 0 {
		t.Fatal("expected a reason.text_delta event from stream progress")
	}
	if responseAt < 0 || deltaAt > responseAt {
		t.Fatalf("progress must be processed before completion: deltaAt=%d responseAt=%d", deltaAt, responseAt)
	}
}
