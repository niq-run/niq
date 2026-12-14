package reason

import (
	"context"
	"strings"
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/workers/reason/requesttracker"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// TestUnhandledQueueCounts verifies the queue counts arrivals (not a single
// boolean), urgency is a subset, and consuming it clears both.
func TestUnhandledQueueCounts(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.mu.Lock()
	w.enqueue()
	w.enqueueUrgent()
	queued := w.hasUnhandled()
	urgent := w.hasUrgent()
	w.clearUnhandled()
	cleared := w.hasUnhandled() || w.hasUrgent()
	w.mu.Unlock()

	if !queued || !urgent {
		t.Fatalf("queued=%v urgent=%v, want both true", queued, urgent)
	}
	if cleared {
		t.Fatal("clearUnhandled must empty the queue and its urgency")
	}
}

// TestPrepareReasoningConsumesQueue verifies the request snapshot is the
// consumption point: queued work is gone after it, while work enqueued after
// the snapshot stays for the next round.
func TestPrepareReasoningConsumesQueue(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.mu.Lock()
	w.enqueue()
	w.enqueueUrgent()
	w.mu.Unlock()

	w.prepareReasoning()

	w.mu.Lock()
	left := w.hasUnhandled() || w.hasUrgent()
	w.enqueue()
	after := w.hasUnhandled()
	w.mu.Unlock()

	if left {
		t.Fatal("the rendered request should have consumed the queued work and its urgency")
	}
	if !after {
		t.Fatal("work arriving after the snapshot must stay queued")
	}
}

// TestRoundOutputAnchoredBeforeMidRoundInput verifies a round's output is
// inserted at the cursor its request was built from, so an input that arrived
// while the round was in flight stays after it. The model must not read the
// output as having been based on content it never saw.
func TestRoundOutputAnchoredBeforeMidRoundInput(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "first"}},
	}}})

	w.prepareReasoning() // cursor = 1 (the request was built from "first")

	w.mu.Lock()
	w.scheduleInput([]llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "mid"}},
	}})
	at := w.roundInsertAt()
	w.mu.Unlock()
	if at == nil {
		t.Fatal("the round should have a valid insertion anchor")
	}

	// Mirror finishReasoning: the assistant output is placed at the anchor.
	w.transcript.Apply(transcript.AssistantOutputPatch{
		Message: llm.Message{
			Role:    llm.RoleAssistant,
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "answer"}},
		},
		Before: at,
	})

	got := w.transcript.Render()
	if len(got) != 3 {
		t.Fatalf("got %d messages, want 3: %+v", len(got), got)
	}
	if got[1].Content[0].Text != "answer" || got[2].Content[0].Text != "mid" {
		t.Fatalf("order = %q, %q, %q; want first, answer, mid",
			got[0].Content[0].Text, got[1].Content[0].Text, got[2].Content[0].Text)
	}
}

// TestFinishReasoningInsertsBeforeMidRoundInput verifies the round's assistant
// message is actually placed at the anchor by finishReasoning, not appended
// after the input that arrived mid-round.
func TestFinishReasoningInsertsBeforeMidRoundInput(t *testing.T) {
	w := newTestWorker(&staticProvider{}, newTestChannel())
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "first"}},
	}}})
	w.prepareReasoning()

	// Simulate a transcript write from an event that arrived mid-round. It is
	// applied directly (not through scheduleInput) so no follow-up round is
	// queued: this test is about ordering, not scheduling.
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "mid"}},
	}}})

	w.mu.Lock()
	w.finishReasoning(context.Background(), "trace1", llm.Message{
		Role:       llm.RoleAssistant,
		StopReason: "stop",
		Content:    []llm.ContentBlock{{Type: llm.ContentText, Text: "answer"}},
	}, roundTiming{})
	// finishReasoning unlocks w.mu internally.

	got := w.transcript.Render()
	if len(got) != 3 {
		t.Fatalf("got %d messages, want 3: %+v", len(got), got)
	}
	if got[1].Content[0].Text != "answer" || got[2].Content[0].Text != "mid" {
		t.Fatalf("order = %q, %q, %q; want first, answer, mid",
			got[0].Content[0].Text, got[1].Content[0].Text, got[2].Content[0].Text)
	}
}

// TestRoundAnchorInvalidatedByRewrite verifies a compaction rewrite during a
// round invalidates the cursor: the output falls back to append instead of
// being inserted at a position that now means something else.
func TestRoundAnchorInvalidatedByRewrite(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "first"}},
	}}})
	w.prepareReasoning()

	w.tailTokens = 1
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "second"}},
	}}})
	w.foldTranscript(w.transcript.Fork(-1), digestForTest("digest"))

	w.mu.Lock()
	at := w.roundInsertAt()
	w.mu.Unlock()
	if at != nil {
		t.Fatal("a rewritten transcript must invalidate the round anchor")
	}
}

// TestRoundAnchorHonoredDuringCompaction verifies a round built before a
// compaction started keeps its anchor: its output is inserted at the cursor it
// was built from, and the compaction's fence keeps that region intact.
func TestRoundAnchorHonoredDuringCompaction(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "first"}},
	}}})
	w.prepareReasoning() // cursor 1

	// A new input lands after the request was built; the in-flight round will
	// insert its output at cursor 1, so a compaction must not fold past it.
	w.transcript.Apply(transcript.InputPatch{Messages: []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "second"}},
	}}})
	w.mu.Lock()
	w.compaction = &compaction{fork: w.transcript.Fork(w.roundCursor)}
	at := w.roundInsertAt()
	fork := w.compaction.fork
	w.compaction = nil
	w.mu.Unlock()

	if at == nil || *at != 1 {
		t.Fatalf("the round's anchor must be honored during a compaction, got %v", at)
	}
	if fork.Safe() != 1 {
		t.Fatalf("the fence must stop at the round cursor, got %d", fork.Safe())
	}
}

// TestScheduleInputDuringReasoningSchedulesFollowup verifies the gentle sibling
// of the late-result case: a schedule-mode input that arrives while a round is
// streaming is queued, and when that round ends text-only the gate opens a
// follow-up for it. It must not be urgent (no pending tool is parked).
func TestScheduleInputDuringReasoningSchedulesFollowup(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	w, ch, _ := startBaseWorker(t, prov)

	// Start a round and hold it in flight.
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{
		"text": "hello", "input_mode": "append",
	})
	waitCond(t, testTimeout, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "the first round to start")

	// A schedule input arrives mid-round: queued, not urgent.
	ch.in <- event.New(event.TypeWorkerInput, "hiw", map[string]any{
		"text": "later", "input_mode": "schedule",
	})
	waitCond(t, testTimeout, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.hasUnhandled() && !w.hasUrgent()
	}, "the schedule input to queue without urgency")

	// End the first round text-only. The gate must open a follow-up for the
	// queued input.
	close(prov.release)
	waitCond(t, testTimeout, func() bool {
		return len(ch.eventsOf(TypeReasonStart)) >= 2
	}, "a follow-up round after the text-only end")
}

// TestToolResultsOpenRoundOnlyAfterLastPending verifies a tool result is queued
// immediately but the gate waits for the last Pending call, then opens.
func TestToolResultsOpenRoundOnlyAfterLastPending(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(prov.release) })
	w := newTestWorker(prov, newTestChannel())

	calls := []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"},
		{Type: llm.ContentToolCall, ToolCallID: "c2", ToolName: "bash"},
	}
	w.mu.Lock()
	w.requestTracker.Add("workspace", calls)
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: calls})
	w.mu.Unlock()

	result := func(id string) event.Event {
		evt := event.New(event.TypeRequestCompleted, "workspace", map[string]any{"result": "ok"})
		evt.RequestId = id
		return evt
	}

	w.mu.Lock()
	w.handleToolResult(result("c1"))
	w.mu.Unlock()
	w.tryReason(context.Background())
	w.mu.Lock()
	started := w.isReasoning
	w.mu.Unlock()
	if started {
		t.Fatal("a round must not open while another call is still Pending")
	}

	w.mu.Lock()
	w.handleToolResult(result("c2"))
	w.mu.Unlock()
	w.tryReason(context.Background())
	waitCond(t, testTimeout, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "round after the last pending tool result")
}

// TestRestartLateResultQueuesFollowup verifies the original park cause is
// authoritative: restart-parked late results are handled (unlike abort), so a
// restarted worker no longer silently ignores them.
func TestRestartLateResultQueuesFollowup(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(prov.release) })
	w := newTestWorker(prov, newTestChannel())

	w.mu.Lock()
	w.requestTracker.Add("workspace", []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"},
	})
	w.requestTracker.ParkAll(requesttracker.PreemptCauseRestart)
	w.mu.Unlock()

	late := event.New(event.TypeRequestCompleted, "workspace", map[string]any{"result": "out"})
	late.RequestId = "c1"
	w.mu.Lock()
	w.handleToolResult(late)
	queued := w.hasUnhandled()
	w.mu.Unlock()
	if !queued {
		t.Fatal("a restart late result must be queued")
	}

	w.tryReason(context.Background())
	waitCond(t, testTimeout, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "round after a restart late result")
}

// TestAbortDropsUnhandledQueue verifies abort clears the queued intent while
// still recording the abort note in the transcript (the note is not work).
func TestAbortDropsUnhandledQueue(t *testing.T) {
	w := newTestWorker(&staticProvider{}, newTestChannel())
	w.mu.Lock()
	w.enqueueUrgent()
	w.requestTracker.Add("workspace", []llm.ContentBlock{
		{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"},
	})
	w.mu.Unlock()

	w.mu.Lock()
	w.handleAbort(event.New(event.TypeWorkerAbort, "swarm", map[string]any{}))
	queued := w.hasUnhandled()
	urgent := w.hasUrgent()
	w.mu.Unlock()

	if queued || urgent {
		t.Fatalf("abort must drop queued work: queued=%v urgent=%v", queued, urgent)
	}
	found := false
	for _, m := range w.transcript.Render() {
		for _, b := range m.Content {
			if b.Type == llm.ContentText && strings.Contains(b.Text, "reasoning was aborted") {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("abort note missing from the transcript")
	}
}

// TestScheduleInputQueuesWithoutUrgent verifies the gentle input mode queues
// work but does not open a round while a tool is still awaited.
func TestScheduleInputQueuesWithoutUrgent(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.mu.Lock()
	w.scheduleInput([]llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "later"}},
	}})
	queued := w.hasUnhandled()
	urgent := w.hasUrgent()
	w.mu.Unlock()

	if !queued || urgent {
		t.Fatalf("schedule input: queued=%v urgent=%v, want queued and not urgent", queued, urgent)
	}
}

// TestTryReasonQueuesContextEdit verifies a completed context edit is treated
// as unhandled work and opens a round.
func TestTryReasonQueuesContextEdit(t *testing.T) {
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(prov.release) })
	w := newTestWorker(prov, newTestChannel())

	w.TryReason(context.Background())

	waitCond(t, testTimeout, func() bool {
		select {
		case <-prov.started:
			return true
		default:
			return false
		}
	}, "round after a context edit")
}

// TestBudgetReminderQueuesFollowup verifies the inline soft-budget reminder is
// queued (so a text-only round does not end with it unseen).
func TestBudgetReminderQueuesFollowup(t *testing.T) {
	prov := &summarizeProvider{summarized: "unused"}
	w := NewBaseReasonWorker(Config{ID: "r1", Provider: prov, Bus: newTestChannel(),
		Providers: windowSources(prov, 1000), ProviderName: "p", ProviderModel: "m",
		BudgetSoft: 0.85, BudgetHard: 0.97})

	w.mu.Lock()
	w.handleContextBudget(context.Background(), llm.Message{
		Usage: &llm.Usage{InputTokens: 900, OutputTokens: 10},
	})
	queued := w.hasUnhandled()
	w.mu.Unlock()

	if !queued {
		t.Fatal("a soft-budget reminder should queue a follow-up round")
	}
}
