package workspace

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/kit/helper"
)

// bashProgressWindow is how long output is accumulated from the first delta
// before one request.progressed stage update is published. A new window starts
// on the next delta after a flush.
const bashProgressWindow = 3 * time.Second

// maxBashProgressBytes caps a single progress update so a burst of output cannot
// flood the caller's transcript.
const maxBashProgressBytes = 4096

func (w *WorkspaceWorker) effectiveBashProgressWindow() time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.bashProgressWindow > 0 {
		return w.bashProgressWindow
	}
	return bashProgressWindow
}

// callContext returns the worker's run context when started, or Background for
// direct handler tests. Tool calls inherit it so Stop cancels in-flight work.
func (w *WorkspaceWorker) callContext() context.Context {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.runCtx != nil {
		return w.runCtx
	}
	return context.Background()
}

// activeToolCall is one in-flight workspace tool invocation. The original
// caller/trace are kept here (not only a cancel func) so a request.cancel from
// a third party (the WebUI) can still deliver the terminal request.canceled
// reply to the ORIGINAL caller.
type activeToolCall struct {
	cancel   context.CancelFunc
	callerID string
	traceID  string
	tool     string

	mu       sync.Mutex
	canceled bool
}

func (c *activeToolCall) markCanceled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.canceled {
		return false
	}
	c.canceled = true
	return true
}

func (c *activeToolCall) wasCanceled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.canceled
}

func (w *WorkspaceWorker) trackActiveCall(callID string, cancel context.CancelFunc, callerID, traceID, tool string) *activeToolCall {
	if callID == "" || cancel == nil {
		return nil
	}
	active := &activeToolCall{cancel: cancel, callerID: callerID, traceID: traceID, tool: tool}
	w.activeCallsMu.Lock()
	if w.activeCalls == nil {
		w.activeCalls = make(map[string]*activeToolCall)
	}
	w.activeCalls[callID] = active
	w.activeCallsMu.Unlock()
	return active
}

func (w *WorkspaceWorker) untrackActiveCall(callID string) {
	if callID == "" {
		return
	}
	w.activeCallsMu.Lock()
	delete(w.activeCalls, callID)
	w.activeCallsMu.Unlock()
}

func (w *WorkspaceWorker) cancelActiveCall(callID string) *activeToolCall {
	if callID == "" {
		return nil
	}
	w.activeCallsMu.Lock()
	active := w.activeCalls[callID]
	w.activeCallsMu.Unlock()
	if active == nil {
		return nil
	}
	active.markCanceled()
	active.cancel()
	return active
}

// bashProgressReporter batches BashStream callbacks into one stage update per
// window. The timer starts on the first delta; output arriving before the timer
// fires is joined into that window. A partial tail shorter than a full window
// is dropped when the command finishes because the final result carries it.
type bashProgressReporter struct {
	w      *WorkspaceWorker
	tc     baseworker.ToolCall
	window time.Duration

	mu     sync.Mutex
	buf    strings.Builder
	timer  *time.Timer
	closed bool
}

func newBashProgressReporter(w *WorkspaceWorker, tc baseworker.ToolCall, window time.Duration) *bashProgressReporter {
	if window <= 0 {
		window = bashProgressWindow
	}
	return &bashProgressReporter{w: w, tc: tc, window: window}
}

func (r *bashProgressReporter) Add(chunk string) {
	if strings.TrimSpace(chunk) == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	if r.buf.Len() > 0 && !strings.HasSuffix(r.buf.String(), "\n") {
		r.buf.WriteByte('\n')
	}
	r.buf.WriteString(chunk)
	if r.timer == nil {
		r.timer = time.AfterFunc(r.window, r.flush)
	}
}

func (r *bashProgressReporter) flush() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	chunk := r.buf.String()
	r.buf.Reset()
	r.timer = nil
	r.mu.Unlock()
	if strings.TrimSpace(chunk) != "" {
		r.w.publishBashProgress(r.tc, chunk)
	}
}

func (r *bashProgressReporter) Close() {
	r.mu.Lock()
	r.closed = true
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	r.buf.Reset()
	r.mu.Unlock()
}

func (w *WorkspaceWorker) publishBashProgress(tc baseworker.ToolCall, chunk string) {
	if w.Channel == nil || tc.CallerID == "" || tc.CallID == "" || strings.TrimSpace(chunk) == "" {
		return
	}
	if keep, cut := helper.TruncateRunes(chunk, maxBashProgressBytes); cut {
		chunk = keep + "\n… (progress truncated)"
	}
	evt := event.New(event.TypeRequestProgressed, w.ID(), map[string]any{"text": chunk})
	evt.RequestId = tc.CallID
	evt.TraceID = tc.TraceID
	// Stage progress is meaningful process information, not a streaming frame:
	// keep it durable alongside the call and its final result.
	if err := w.Channel.Send(context.Background(), evt, tc.CallerID); err != nil {
		log.Printf("[workspace %s] publish progress %s failed: %v", w.ID(), tc.CallID, err)
	}
}
