// One-time, prefix-stable capability preload.
//
// Before the first reasoning round, the worker seeds the transcript with its
// own capability schema plus the schemas of the peers named in
// Config.PreloadTargets, so the model starts knowing their tools without
// spending a discovery round. The peers' schemas are fetched with a real
// worker.discover over the bus ("found or not, no big deal"); the worker's own
// schema is read locally from its registry.
//
// It runs exactly once and must complete before the first round: the seed is
// part of the prompt prefix, so a later injection would invalidate the prompt
// cache. Hence tryReason holds the first round until preloaded is true, and the
// wait is bounded by preloadTimeout. A restored transcript already carrying the
// seed markers skips the whole thing (idempotent across restarts).
package reason

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// preloadTimeout bounds how long the first round waits for discover replies
// before seeding whatever has arrived.
const preloadTimeout = 3 * time.Second

// preloadMarker prefixes each seeded message, so a restored transcript can be
// recognized (idempotency) without a snapshot schema change.
const preloadMarker = "[preloaded worker: "

func preloadRequestID(target string) string { return "preload:" + target }

// beginPreloadLocked starts the one-time preload. Caller holds w.mu. It sends a
// worker.discover to each target and, when there are no targets, seeds the
// worker's own schema immediately. A transcript that already carries a preload
// marker (a restored worker) is left untouched.
func (w *BaseReasonWorker) beginPreloadLocked(ctx context.Context) {
	if w.preloadStarted {
		return
	}
	w.preloadStarted = true
	if w.transcriptHasPreloadLocked() {
		w.preloaded = true
		return
	}
	if len(w.preloadTargets) == 0 {
		w.finishPreloadLocked()
		return
	}
	w.preloadPending = make(map[string]string, len(w.preloadTargets))
	w.preloadEntries = make(map[string][]map[string]any, len(w.preloadTargets))
	for _, t := range w.preloadTargets {
		if t == "" {
			continue
		}
		rid := preloadRequestID(t)
		w.preloadPending[rid] = t
		evt := event.New(event.TypeWorkerDiscover, w.ID(), map[string]any{})
		evt.RequestId = rid
		evt.TraceID = w.currentTraceID
		if err := w.Channel.Send(ctx, evt, t); err != nil {
			delete(w.preloadPending, rid)
		}
	}
	if len(w.preloadPending) == 0 {
		w.finishPreloadLocked()
		return
	}
	if w.preloadTimer != nil {
		w.preloadTimer.Stop()
	}
	actID := w.activationID
	w.preloadTimer = time.AfterFunc(preloadTimeout, func() { w.finishPreloadTimeout(actID) })
}

// finishPreloadTimeout finalizes the preload after the timeout with whatever
// replies arrived, then runs a deferred round if one was waiting.
func (w *BaseReasonWorker) finishPreloadTimeout(actID uint64) {
	w.mu.Lock()
	if w.stopping || w.activationID != actID {
		w.mu.Unlock()
		return
	}
	w.preloadTimer = nil
	w.finishPreloadLocked()
	w.mu.Unlock()
	// The gate decides: it no-ops when nothing was queued while preloading.
	w.tryReason(context.Background())
}

// dispatchPreloadReply handles a discover reply for a preload target. Caller
// holds w.mu (called from process). Returns true when the event was consumed.
func (w *BaseReasonWorker) dispatchPreloadReply(evt event.Event) bool {
	if w.preloadPending == nil {
		return false
	}
	target, ok := w.preloadPending[evt.RequestId]
	if !ok {
		return false
	}
	delete(w.preloadPending, evt.RequestId)
	if evt.Type == event.TypeRequestCompleted {
		if entries := coerceEntries(evt.Payload["responds_to"]); len(entries) > 0 {
			w.preloadEntries[target] = entries
		}
	}
	if len(w.preloadPending) == 0 {
		w.finishPreloadLocked()
	}
	return true
}

// finishPreloadLocked seeds the transcript with the worker's own schema plus the
// collected peer schemas, then marks the preload done. Caller holds w.mu.
func (w *BaseReasonWorker) finishPreloadLocked() {
	if w.preloaded {
		return
	}
	var msgs []llm.Message
	if entries := coerceEntries(w.Contract()["responds_to"]); len(entries) > 0 {
		msgs = append(msgs, preloadMessage(w.ID(), entries))
	}
	for _, t := range w.preloadTargets {
		if entries := w.preloadEntries[t]; len(entries) > 0 {
			msgs = append(msgs, preloadMessage(t, entries))
		}
	}
	if len(msgs) > 0 {
		w.transcript.Apply(transcript.InputPatch{Messages: msgs})
	}
	w.preloadPending = nil
	w.preloadEntries = nil
	w.preloaded = true
	if w.preloadTimer != nil {
		w.preloadTimer.Stop()
		w.preloadTimer = nil
	}
}

// transcriptHasPreloadLocked reports whether the transcript already carries a
// preload seed (a restored worker), so preload is not run twice. Caller holds mu.
func (w *BaseReasonWorker) transcriptHasPreloadLocked() bool {
	for _, m := range w.transcript.Render() {
		for _, b := range m.Content {
			if b.Type == llm.ContentText && strings.Contains(b.Text, preloadMarker) {
				return true
			}
		}
	}
	return false
}

func preloadMessage(id string, entries []map[string]any) llm.Message {
	text := preloadMarker + id + "]\n\n"
	if schema, err := json.MarshalIndent(entries, "", "  "); err == nil {
		text += "```json\n" + string(schema) + "\n```"
	}
	return llm.Message{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: text}},
	}
}

// coerceEntries accepts responds_to in either shape: the in-process
// []map[string]any, or the []any a JSON bus round-trip produces.
func coerceEntries(v any) []map[string]any {
	switch entries := v.(type) {
	case []map[string]any:
		return entries
	case []any:
		out := make([]map[string]any, 0, len(entries))
		for _, it := range entries {
			if m, ok := it.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	return nil
}

// ensurePreload kicks off the one-time capability preload once the worker is
// restored and started. A lazy worker defers preload until then so the seed
// lands in the restored transcript instead of an empty one that Restore would
// replace.
func (w *BaseReasonWorker) ensurePreload() {
	if !w.Restored() {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.started && !w.stopping && !w.preloadStarted {
		w.beginPreloadLocked(w.runCtx)
	}
}
