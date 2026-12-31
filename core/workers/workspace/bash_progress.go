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

func (w *WorkspaceWorker) trackActiveCall(callID string, cancel context.CancelFunc) {
	if callID == "" || cancel == nil {
		return
	}
	w.activeCallsMu.Lock()
	if w.activeCalls == nil {
		w.activeCalls = make(map[string]context.CancelFunc)
	}
	w.activeCalls[callID] = cancel
	w.activeCallsMu.Unlock()
}

func (w *WorkspaceWorker) untrackActiveCall(callID string) {
	if callID == "" {
		return
	}
	w.activeCallsMu.Lock()
	delete(w.activeCalls, callID)
	w.activeCallsMu.Unlock()
}

func (w *WorkspaceWorker) cancelActiveCall(callID string) bool {
	if callID == "" {
		return false
	}
	w.activeCallsMu.Lock()
	cancel := w.activeCalls[callID]
	w.activeCallsMu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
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
