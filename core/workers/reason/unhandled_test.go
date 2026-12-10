package reason

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
	llm "github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/workers/reason/requesttracker"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// TestUnhandledQueueAccumulates verifies the queue holds one entry per arrival
// (not a single boolean), that only urgent items are offered to a park
// explanation, and that consuming it clears both.
func TestUnhandledQueueAccumulates(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.mu.Lock()
	w.enqueue("late result (bash c1)")
	w.enqueueUrgent(`user input "hello"`)
	labels := w.urgentLabels()
	queued := w.hasUnhandled()
	urgent := w.hasUrgent()
	w.clearUnhandled()
	cleared := w.hasUnhandled() || w.hasUrgent()
	w.mu.Unlock()

	if len(labels) != 1 || labels[0] != `user input "hello"` {
		t.Fatalf("urgent labels = %v, want only the input", labels)
	}
	if !queued || !urgent {
		t.Fatalf("queued=%v urgent=%v, want both true", queued, urgent)
	}
	if cleared {
		t.Fatal("clearUnhandled must empty the queue and its urgency")
	}
}

// TestUnhandledQueueCapsDetail verifies the label list is bounded while the
// queue and urgency still read as non-empty beyond the cap.
func TestUnhandledQueueCapsDetail(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.mu.Lock()
	for i := 0; i < maxUnhandledDetail+2; i++ {
		w.enqueueUrgent(fmt.Sprintf("urgent %d", i))
	}
	labels := w.urgentLabels()
	queued := w.hasUnhandled()
	urgent := w.hasUrgent()
	w.clearUnhandled()
	w.mu.Unlock()

	if len(labels) != maxUnhandledDetail+1 {
		t.Fatalf("labels = %d, want %d + overflow entry", len(labels), maxUnhandledDetail)
	}
	if !strings.Contains(labels[len(labels)-1], "2 more") {
		t.Fatalf("last label = %q, want the overflow count", labels[len(labels)-1])
	}
	if !queued || !urgent {
		t.Fatalf("overflowed queue: queued=%v urgent=%v, want both true", queued, urgent)
	}
}

// TestPrepareReasoningConsumesQueue verifies the request snapshot is the
// consumption point: queued work is gone after it, while work enqueued after
// the snapshot stays for the next round.
func TestPrepareReasoningConsumesQueue(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.mu.Lock()
	w.enqueue("late result (bash c1)")
	w.enqueueUrgent(`user input "hello"`)
	w.mu.Unlock()

	w.prepareReasoning()

	w.mu.Lock()
	left := w.hasUnhandled() || w.hasUrgent()
	w.enqueue("late result (bash c2)")
	after := w.hasUnhandled()
	w.mu.Unlock()

	if left {
		t.Fatal("the rendered request should have consumed the queued work and its urgency")
	}
	if !after {
		t.Fatal("work arriving after the snapshot must stay queued")
	}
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
	w.enqueueUrgent(`user input "stop"`)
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

// TestParkNoteNamesOnlyUrgentTriggers verifies a parked call explains the
// urgent update that preempted the wait — and does not blame gentle items that
// merely shared the queue.
func TestParkNoteNamesOnlyUrgentTriggers(t *testing.T) {
	w := newTestWorker(nil, nil)
	w.mu.Lock()
	w.currentTraceID = "trace1"
	call := llm.ContentBlock{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "bash"}
	w.requestTracker.Add("workspace", []llm.ContentBlock{call})
	w.transcript.Apply(transcript.ToolPlaceholdersPatch{Calls: []llm.ContentBlock{call}})
	// A gentle late result is queued alongside the urgent input, but it did not
	// cause the park and must not be named as the reason.
	w.enqueue("late result (bash c2)")
	w.appendInput([]llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "please stop and review the build"}},
	}}, requesttracker.PreemptCauseInput)
	w.mu.Unlock()

	w.prepareReasoning()

	var parked string
	for _, m := range w.transcript.Render() {
		if m.ToolCallID == "c1" && len(m.Content) > 0 {
			parked = m.Content[0].Text
		}
	}
	if !strings.Contains(parked, "please stop and review the build") {
		t.Fatalf("park note = %q, want the urgent input named", parked)
	}
	if strings.Contains(parked, "late result") {
		t.Fatalf("park note = %q, gentle item must not be blamed for the park", parked)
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
		ProviderSources: windowSources(prov, 1000), ProviderName: "p", ProviderModel: "m",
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
