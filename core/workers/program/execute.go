package program

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/program"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// defaultRunTimeout bounds one script-program session; a runaway (or unfaithful
// LLM) script is killed rather than running forever. Overridable per call via
// the timeout_seconds argument.
const defaultRunTimeout = 120 * time.Second

// callResult is the outcome of a forwarded tool call: either the
// request.completed reply value (string or structured JSON) or the
// request.failed / rejected reason.
type callResult struct {
	value any
	err   string
}

func newCallID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// delegation stamps a relayed event with who it is issued for and where it came
// from. Its zero value is the common case: the worker acts for itself, with no
// parent and no inherited trace (today's behavior).
type delegation struct {
	// delegator is the DelegatorID value: the worker that delegated this event
	// (the program.run caller). "" = the sender acts for itself.
	delegator string
	// parentID is the ParentRequestID: the program.run request id that spawned
	// this call ("" = a top-level event).
	parentID string
	// origin is the flat OriginWorkerID: the caller's conversation/branch owns
	// the indirect work. "" = no indirect attribution.
	origin string
	// traceID is propagated onto the event so nested calls stay on the caller's
	// trace ("" = no trace).
	traceID string
}

// stampDelegation writes the delegation onto an event about to be sent. It is
// the single place a relayed event acquires DelegatorID / ParentRequestID /
// OriginWorkerID / TraceID, so a script cannot forge them (it never reaches
// this layer; the handler derives the delegator from the bus-authenticated
// caller).
func stampDelegation(evt *event.Event, del delegation) {
	evt.DelegatorID = del.delegator
	evt.ParentRequestID = del.parentID
	evt.OriginWorkerID = del.origin
	evt.TraceID = del.traceID
}

// callTool implements the ToolCaller contract for a run that acts for itself:
// it turns a script's call into a bus `request` event to `target` and blocks
// until the request.completed / failed / rejected reply (matched by a minted
// request id). Concurrent-safe — each call gets its own pending slot, so a
// script may fire many calls in parallel await their results independently.
func (w *Worker) callTool(ctx context.Context, target string, eventType event.EventType, arguments map[string]any) (any, error) {
	return w.callToolFor(delegation{})(ctx, target, eventType, arguments)
}

// callToolFor returns a ToolCaller that delegates to `del`: every call it relays
// is stamped with the delegator it acts for and its parent edge, so the bus can
// shrink its rights to the delegator's and the WebUI can nest it under the run.
func (w *Worker) callToolFor(del delegation) program.ToolCaller {
	return func(ctx context.Context, target string, eventType event.EventType, arguments map[string]any) (any, error) {
		// Fail fast on a target no one can answer: the send would be routed
		// nowhere, no reply could ever resolve this call, and the script (and the
		// caller's round) would hang until the run timeout. A typo'd or
		// not-yet-started worker is the common case, so it deserves an immediate,
		// precise error.
		if err := w.checkTarget(ctx, target); err != nil {
			return "", err
		}
		return w.relayFor(ctx, target, eventType, arguments, del)
	}
}

// sendMessage implements the SDK's message() for a run that acts for itself: a
// fire-and-forget worker.input to target, delivered in append mode so it lands
// beside whatever that worker is already doing rather than interrupting it. No
// request id is set — nothing waits for a reply. The target is still validated,
// so a typo fails the script instead of vanishing into the bus.
func (w *Worker) sendMessage(ctx context.Context, target, text string) error {
	return w.sendMessageFor(delegation{})(ctx, target, text)
}

// sendMessageFor is sendMessage stamped with the delegation, for a run acting
// for a caller.
func (w *Worker) sendMessageFor(del delegation) program.MessageSender {
	return func(ctx context.Context, target, text string) error {
		if err := w.checkTarget(ctx, target); err != nil {
			return err
		}
		evt := event.New(event.TypeWorkerInput, w.ID(), map[string]any{
			"text":       text,
			"input_mode": "append",
		})
		stampDelegation(&evt, del)
		if err := w.Channel.Send(ctx, evt, target); err != nil {
			return fmt.Errorf("message %s: %w", target, err)
		}
		return nil
	}
}

// relay performs one request/reply round trip, WITHOUT validating the target,
// for a run that acts for itself. callTool is relay plus the target check; the
// directory probe uses relay directly so it cannot recurse into itself.
func (w *Worker) relay(ctx context.Context, target string, eventType event.EventType, arguments map[string]any) (any, error) {
	return w.relayFor(ctx, target, eventType, arguments, delegation{})
}

// relayFor is relay stamped with the delegation.
func (w *Worker) relayFor(ctx context.Context, target string, eventType event.EventType, arguments map[string]any, del delegation) (any, error) {
	callID := newCallID()
	ch := make(chan callResult, 1)

	w.callMu.Lock()
	if w.pending == nil {
		w.pending = make(map[string]chan callResult)
	}
	w.pending[callID] = ch
	w.callMu.Unlock()
	defer func() {
		w.callMu.Lock()
		delete(w.pending, callID)
		w.callMu.Unlock()
	}()

	evt := event.New(eventType, w.ID(), arguments)
	evt.RequestId = callID
	stampDelegation(&evt, del)
	if err := w.Channel.Send(ctx, evt, target); err != nil {
		return "", fmt.Errorf("call %s/%s: %w", target, eventType, err)
	}

	select {
	case r := <-ch:
		if r.err != "" {
			// Capability-level failure reported by the peer: a typed error, so
			// checkTarget can tell "answered no" from "never answered".
			return nil, &remoteError{target: target, reason: r.err}
		}
		return r.value, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// resolveReply routes a request.completed / failed / rejected event to the
// script call that issued it, waking its blocked callTool. It returns true if
// the event matched a pending call (and so should not be dispatched as a
// worker extension).
func (w *Worker) resolveReply(evt event.Event) bool {
	w.callMu.Lock()
	ch := w.pending[evt.RequestId]
	if ch != nil {
		delete(w.pending, evt.RequestId)
	}
	w.callMu.Unlock()
	if ch == nil {
		return false
	}

	switch evt.Type {
	case event.TypeRequestCompleted:
		ch <- callResult{value: replyValue(evt.Payload)}
	case event.TypeRequestFailed:
		msg, _ := evt.Payload["error"].(string)
		ch <- callResult{err: msg}
	case event.TypeRequestRejected:
		reason, _ := evt.Payload["reason"].(string)
		ch <- callResult{err: "rejected: " + reason}
	case event.TypeRequestCanceled:
		status, _ := evt.Payload["status"].(string)
		if status == "" {
			status = "canceled"
		}
		ch <- callResult{err: "canceled: " + status}
	default:
		return false
	}
	return true
}

// replyValue is the value a script receives for a request.completed reply: the
// payload itself for an object reply (including the {"content":[…]} multi-modal
// shape), or its "result" entry for a text/scalar/array reply. Typed rather than
// encoded: the script gets what the capability declared, so it never has to
// guess whether to JSON.parse.
func replyValue(payload map[string]any) any {
	return event.ReplyValue(payload)
}

// handleRun serves the program.run tool: it resolves the script source from
// the backend, hands it to the executor, and relays every script tool call
// through callTool. It runs on its own goroutine so the worker's event loop
// stays free to receive the request.* replies those calls await.
func (w *Worker) handleRun(ctx context.Context, tc baseworker.ToolCall) {
	// path is the unified address vocabulary (load/edit/write/search/delete all
	// take path); name is the pre-accessor spelling, still accepted.
	name, _ := tc.Args["path"].(string)
	if name == "" {
		name, _ = tc.Args["name"].(string)
	}
	source, _ := tc.Args["source"].(string)

	// Two modes: run a stored script program by name (reuse), or run inline
	// source directly (ad-hoc / transient, nothing persisted). Exactly one.
	switch {
	case name == "" && source == "":
		w.ReplyFailed(tc.CallerID, tc.CallID, "provide either path (a stored script program) or source (inline script)", tc.TraceID)
		return
	case name != "" && source != "":
		w.ReplyFailed(tc.CallerID, tc.CallID, "provide only one of path or source, not both", tc.TraceID)
		return
	}
	if w.backend == nil {
		w.ReplyFailed(tc.CallerID, tc.CallID, "executor not configured", tc.TraceID)
		return
	}
	args, _ := tc.Args["args"].(map[string]any)
	if args == nil {
		args = map[string]any{}
	}

	timeout := defaultRunTimeout
	if v, ok := tc.Args["timeout_seconds"].(float64); ok && v > 0 {
		timeout = time.Duration(v) * time.Second
	}

	go func() {
		runCtx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()

		src := source
		if src == "" {
			loaded, err := w.backend.Read(ctx, name)
			if err != nil {
				w.ReplyFailed(tc.CallerID, tc.CallID, fmt.Sprintf("load %s: %v", name, err), tc.TraceID)
				return
			}
			src = loaded
		}

		// The run acts for the caller that invoked program.run: its sub-calls carry
		// DelegatorID=caller, ParentRequestID=this call, and the caller's trace, so
		// the bus can shrink their rights to the delegator's and the WebUI can nest
		// them under this run. tc.CallerID is the bus-authenticated sender — the
		// script cannot influence it.
		del := delegation{delegator: tc.CallerID, parentID: tc.CallID, origin: tc.CallerID, traceID: tc.TraceID}
		sess, err := w.backend.Start(runCtx, src, args, w.callToolFor(del), w.sendMessageFor(del))
		if errors.Is(err, program.ErrNoExecutor) {
			// A store-only environment: the worker manages content but cannot run
			// a script. Say that, rather than surfacing a start failure.
			w.ReplyFailed(tc.CallerID, tc.CallID, "executor not configured", tc.TraceID)
			return
		}
		if err != nil {
			w.ReplyFailed(tc.CallerID, tc.CallID, fmt.Sprintf("start: %v", err), tc.TraceID)
			return
		}
		// Drain the script's sdk.log lines: mirrored into this worker's log (so a
		// run is observable server-side) AND collected for the reply, so the
		// caller sees them without a second round. The session closes the stream
		// when it ends, so the drain finishes on its own.
		logs := &scriptLog{}
		drained := make(chan struct{})
		go func() {
			defer close(drained)
			for line := range sess.Logs() {
				logs.add(line)
				log.Printf("[program %s] script: %s", w.ID(), line)
			}
		}()

		// Result returns when the script finishes or the session ctx is done
		// (timeout / cancel); the executor tears the sandbox down either way.
		result, err := sess.Result(runCtx)
		// Give the drain a moment to consume the tail; the channel is already
		// closed by now, so this only covers the goroutine's hand-off.
		select {
		case <-drained:
		case <-time.After(500 * time.Millisecond):
		}
		if err != nil {
			sess.Cancel()
			// A failed run still returns what it logged: that is where the cause
			// usually is.
			w.ReplyFailed(tc.CallerID, tc.CallID, runErrorText(err, logs), tc.TraceID)
			return
		}
		// The reply is a structured object, NOT wrapped in "result" (that key is
		// reserved for non-object replies): "output" is the script's return value
		// with its type preserved, "log" the lines it emitted.
		w.ReplyCompleted(tc.CallerID, tc.CallID, runReply(result, logs), tc.TraceID)
	}()
}

// ── target validation (via the directory worker) ──

// directoryProbeWait bounds the roster probe. In-process it answers in
// microseconds; the bound only matters when the directory is slow or absent.
const directoryProbeWait = time.Second

// probeBackoffWindow is how long a failed probe suppresses further probes, so a
// project without a directory worker does not pay the probe timeout on every
// script call.
const probeBackoffWindow = 30 * time.Second

// remoteError is a capability-level failure reported by a peer
// (request.failed / rejected), as opposed to a transport or timeout problem.
// It lets callers tell "the peer answered: no" from "the peer did not answer".
type remoteError struct {
	target string
	reason string
}

func (e *remoteError) Error() string { return e.target + ": " + e.reason }

// checkTarget rejects a call to a worker the fleet does not know.
//
// The roster is NOT tracked here: the directory worker already owns it (it
// collects worker.ready / worker.gone for the whole fleet), so the program
// worker asks it on demand instead of keeping a second copy that could drift.
// Only a definitive "no such worker" fails the call — an unreachable directory
// means "cannot tell", which must not block a call that may well work.
func (w *Worker) checkTarget(ctx context.Context, target string) error {
	// An empty target cannot be routed anywhere; say so instead of sending a
	// request that would wait for the run timeout.
	if target == "" {
		return fmt.Errorf("call requires a target worker id")
	}
	if target == w.ID() || target == w.directoryID || w.directoryID == "" {
		return nil
	}
	// A recent probe came back indeterminate: skip probing for a while.
	w.mu.Lock()
	backedOff := time.Now().Before(w.probeBackoff)
	w.mu.Unlock()
	if backedOff {
		return nil
	}

	probeCtx, cancel := context.WithTimeout(ctx, directoryProbeWait)
	defer cancel()
	reply, err := w.relay(probeCtx, w.directoryID, w.probeType, map[string]any{
		"query": target,
		"limit": 100,
	})
	if err == nil {
		// Search always succeeds; the roster is the answer. A parseable reply
		// that lacks an exact id is definitive "no such worker". An
		// unparseable one is indeterminate and must not block the call.
		if found, parsed := rosterHasWorker(reply, target); parsed {
			if found {
				return nil
			}
			return fmt.Errorf("unknown worker: %s (the directory worker's search event lists the roster)", target)
		}
		return nil
	}
	var re *remoteError
	if errors.As(err, &re) {
		// The directory answered with an error. Say where the roster comes
		// from — "search" alone reads like a worker id to call.
		return fmt.Errorf("unknown worker: %s (the directory worker's search event lists the roster)", target)
	}
	// Timeout / transport / ctx cancelled: we cannot tell. Remember it so the
	// next calls are not delayed, and let them through — the run timeout still
	// bounds a genuinely dead target.
	w.mu.Lock()
	w.probeBackoff = time.Now().Add(probeBackoffWindow)
	w.mu.Unlock()
	log.Printf("[program %s] directory probe for %q indeterminate (%v) - target checks paused for %s",
		w.ID(), target, err, probeBackoffWindow)
	return nil
}

// rosterHasWorker inspects a directory search reply for an exact worker id.
// parsed=false means the reply did not have the expected {workers:[...]} shape.
func rosterHasWorker(reply any, target string) (found, parsed bool) {
	obj, ok := reply.(map[string]any)
	if !ok {
		return false, false
	}
	raw, ok := obj["workers"]
	if !ok {
		return false, false
	}
	var items []any
	switch list := raw.(type) {
	case []map[string]any:
		items = make([]any, 0, len(list))
		for _, m := range list {
			items = append(items, m)
		}
	case []any:
		items = list
	default:
		return false, false
	}
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if id, _ := m["worker_id"].(string); id == target {
			return true, true
		}
	}
	return false, true
}

// ── reply shaping ──
//
// A run replies with an OBJECT, so it reaches the caller as the payload itself:
//
//	{ "output": <the script's return value, any JSON type>,   // always present
//	  "log":    ["line", …],                                  // omitted when empty
//	  "log_truncated": <dropped line count> }                 // omitted when 0
//
// "result" is deliberately not the field name: it is reserved for non-object
// replies, and using it would make the whole payload read as that one value.
//
// The numbers below keep what the old text convention enforced: a script cannot
// flood the caller's context with its log, and a huge output does not become an
// unbounded payload.

const (
	scriptLogMaxLines = 100
	scriptLogMaxBytes = 8 * 1024

	// scriptOutputMaxBytes caps the OUTPUT text handed back to the caller, in the
	// same spirit (and roughly the same size) as the workspace tools' 20KB output
	// cap. Head and tail are kept, the middle is elided, so both the beginning and
	// the ending stay readable.
	scriptOutputMaxBytes = 20 * 1024
)

// scriptLog collects a run's sdk.log lines for the reply. It is written by the
// session's log-draining goroutine and read after the session ends, so access is
// guarded.
type scriptLog struct {
	mu      sync.Mutex
	lines   []string
	bytes   int
	dropped int
}

// add appends one log line, dropping the OLDEST lines once the caps are hit so
// the retained window is the end of the run.
func (l *scriptLog) add(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	line = strings.TrimRight(line, "\n")
	l.lines = append(l.lines, line)
	l.bytes += len(line) + 1
	for len(l.lines) > scriptLogMaxLines || (l.bytes > scriptLogMaxBytes && len(l.lines) > 1) {
		l.bytes -= len(l.lines[0]) + 1
		l.lines = l.lines[1:]
		l.dropped++
	}
}

// snapshot returns the retained lines and how many earlier ones were dropped.
func (l *scriptLog) snapshot() ([]string, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.lines) == 0 {
		return nil, 0
	}
	return append([]string(nil), l.lines...), l.dropped
}

// text renders the retained lines as a block (used by the failure path, which
// must stay a plain error string).
func (l *scriptLog) text() string {
	lines, dropped := l.snapshot()
	if len(lines) == 0 {
		return ""
	}
	var b strings.Builder
	if dropped > 0 {
		b.WriteString("[")
		b.WriteString(strconv.Itoa(dropped))
		b.WriteString(" earlier line(s) dropped]\n")
	}
	b.WriteString(strings.Join(lines, "\n"))
	return b.String()
}

// runReply builds the structured reply object for a completed run.
func runReply(output any, logs *scriptLog) map[string]any {
	payload := map[string]any{"output": capScriptOutput(output)}
	if lines, dropped := logs.snapshot(); len(lines) > 0 {
		payload["log"] = lines
		if dropped > 0 {
			payload["log_truncated"] = dropped
		}
	}
	return payload
}

// runErrorText renders a failed run for request.failed (always a string), with
// the log collected so far appended: a failing script is diagnosed from it.
func runErrorText(err error, logs *scriptLog) string {
	text := "run: " + err.Error()
	if log := logs.text(); log != "" {
		text += "\n\n--- script log ---\n" + log
	}
	return text
}

// capScriptOutput keeps a run's output within scriptOutputMaxBytes. A string
// output is elided in the middle (the note states how much was dropped); a
// structured output is measured as JSON and, only when it exceeds the cap,
// replaced by a truncation note so the reply stays bounded.
func capScriptOutput(output any) any {
	s, isString := output.(string)
	if !isString {
		b, err := json.Marshal(output)
		if err != nil {
			return output
		}
		if len(b) <= scriptOutputMaxBytes {
			return output
		}
		return "[structured output of " + strconv.Itoa(len(b)) + " bytes elided: too large for a reply]"
	}
	if len(s) <= scriptOutputMaxBytes {
		return s
	}
	head := scriptOutputMaxBytes / 2
	tail := scriptOutputMaxBytes - head
	// Cut on rune boundaries so the kept text stays valid UTF-8.
	headEnd := head
	for headEnd > 0 && !utf8.RuneStart(s[headEnd]) {
		headEnd--
	}
	tailStart := len(s) - tail
	for tailStart < len(s) && !utf8.RuneStart(s[tailStart]) {
		tailStart++
	}
	elided := tailStart - headEnd
	return s[:headEnd] +
		"\n\n[... " + strconv.Itoa(elided) + " bytes elided ...]\n\n" +
		s[tailStart:]
}
