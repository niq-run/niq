package program

import (
	"context"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/program"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/workers/program/pgbackend"
	"github.com/niq-run/niq/core/workers/program/quickjsexec"
)

// snapshot returns a copy of the stub channel's sent events under its lock
// (safe to call while the worker goroutine is also writing).
func (c *stubChannel) snapshot() []event.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]event.Event(nil), c.sent...)
}

// serveDirectory stands in for the directory worker: it answers the program
// worker's describe probes, reporting the ids in known as present and
// everything else as absent (request.failed), exactly like the real one.
func serveDirectory(t *testing.T, w *Worker, ch *stubChannel, known ...string) {
	t.Helper()
	present := map[string]bool{}
	for _, k := range known {
		present[k] = true
	}
	seen := map[string]bool{}
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
			}
			for _, e := range ch.snapshot() {
				if e.Type != DefaultDirectoryProbeType || e.RequestId == "" || seen[e.RequestId] {
					continue
				}
				seen[e.RequestId] = true
				id, _ := e.Payload["query"].(string)
				workers := []map[string]any{}
				if present[id] {
					workers = append(workers, map[string]any{"worker_id": id, "type": "workspace"})
				}
				reply := event.New(event.TypeRequestCompleted, "directory", map[string]any{
					"query":   id,
					"total":   len(workers),
					"workers": workers,
				})
				reply.RequestId = e.RequestId
				w.resolveReply(reply)
			}
		}
	}()
}

func waitUntil(t *testing.T, d time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting: %s", msg)
}

// TestCallToolAwaitsReply verifies the core relay: callTool emits a request
// event with a minted id, and resolveReply wakes it with the reply text.
func TestCallToolAwaitsReply(t *testing.T) {
	ch := &stubChannel{}
	root := t.TempDir()
	w := New(Config{ID: "program", Events: ch, Backend: program.Compose(pgbackend.New(root), nil)})
	serveDirectory(t, w, ch, "ws")

	out := make(chan string, 1)
	go func() {
		value, err := w.callTool(context.Background(), "ws", "bash", map[string]any{"cmd": "ls"})
		if err != nil {
			out <- "ERR:" + err.Error()
			return
		}
		out <- fmt.Sprintf("%v", value)
	}()

	var callID string
	waitUntil(t, 2*time.Second, func() bool {
		for _, e := range ch.snapshot() {
			if string(e.Type) == "bash" && e.RequestId != "" {
				callID = e.RequestId
				return true
			}
		}
		return false
	}, "bash request sent")

	reply := event.New(event.TypeRequestCompleted, "ws", map[string]any{"result": "LS-OUT"})
	reply.RequestId = callID
	w.resolveReply(reply)

	select {
	case r := <-out:
		if r != "LS-OUT" {
			t.Fatalf("callTool returned %q, want LS-OUT", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("callTool did not return after reply")
	}
}

// replaySession runs the received ToolCaller once and returns it composed into
// its final result, proving the handleRun → executor → callTool → resolveReply
// round-trip sustains a real tool call.
type replaySession struct {
	call   program.ToolCaller
	result string
}

func (s *replaySession) Logs() <-chan string {
	c := make(chan string)
	close(c)
	return c
}
func (s *replaySession) Result(ctx context.Context) (any, error) {
	value, err := s.call(ctx, "ws", "bash", map[string]any{"cmd": "ls"})
	if err != nil {
		return "ERR:" + err.Error(), nil
	}
	return s.result + ":" + fmt.Sprintf("%v", value), nil
}
func (s *replaySession) Cancel() {}

type replayExecutor struct {
	session *replaySession
	gotSrc  chan string // optional: receives the script source (test observation)
}

// blockingSession blocks in Result until its context is done, to exercise the
// per-run timeout (the worker must cancel and reply failed, not hang).
type blockingSession struct{}

func (blockingSession) Logs() <-chan string { c := make(chan string); close(c); return c }
func (blockingSession) Result(ctx context.Context) (any, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (blockingSession) Cancel() {}

type blockingExecutor struct{}

func (blockingExecutor) Start(context.Context, string, map[string]any, program.ToolCaller, program.MessageSender) (program.ScriptSession, error) {
	return blockingSession{}, nil
}

// TestReadmeExposed verifies the worker answers a worker.readme call with its
// self-description guide.
func TestReadmeExposed(t *testing.T) {
	ch := &stubChannel{}
	w := New(Config{ID: "program", Events: ch, Backend: program.Compose(pgbackend.New(t.TempDir()), nil)})

	evt := event.New(event.TypeWorkerReadme, "asker", map[string]any{})
	evt.RequestId = "r1"
	w.DispatchExtension(evt)

	waitUntil(t, time.Second, func() bool {
		for _, e := range ch.snapshot() {
			if e.Type == event.TypeRequestCompleted && e.RequestId == "r1" {
				r, _ := e.Payload["result"].(string)
				return strings.Contains(r, "Program worker") && strings.Contains(r, "run")
			}
		}
		return false
	}, "worker.readme reply")
}

// TestHandleRunInlineSource verifies mode B: an inline source runs without any
// stored program.
func TestHandleRunInlineSource(t *testing.T) {
	ch := &stubChannel{}
	sess := &replaySession{result: "INLINE-DONE"}
	gotSrc := make(chan string, 1)
	w := New(Config{ID: "program", Events: ch, Backend: program.Compose(pgbackend.New(t.TempDir()), &replayExecutor{session: sess, gotSrc: gotSrc})})

	go w.handleRun(context.Background(), baseworker.ToolCall{
		CallerID: "caller", CallID: "c2", Name: "run",
		Args: map[string]any{"source": "sdk.result('x')"}, TraceID: "t",
	})

	select {
	case s := <-gotSrc:
		if s != "sdk.result('x')" {
			t.Fatalf("executor got %q, want the inline source", s)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("executor not started for inline source")
	}
}

// TestHandleRunRejectsBothModes verifies exactly one of name / source is allowed.
func TestHandleRunRejectsBothModes(t *testing.T) {
	ch := &stubChannel{}
	w := New(Config{ID: "program", Events: ch, Backend: program.Compose(pgbackend.New(t.TempDir()), blockingExecutor{})})

	w.handleRun(context.Background(), baseworker.ToolCall{
		CallerID: "caller", CallID: "c3", Name: "run",
		Args: map[string]any{"name": "a", "source": "b"}, TraceID: "t",
	})
	waitUntil(t, time.Second, func() bool {
		for _, e := range ch.snapshot() {
			if e.Type == event.TypeRequestFailed && e.RequestId == "c3" {
				return true
			}
		}
		return false
	}, "both-modes rejection")
}

// TestHandleRunTimesOut verifies a session that never returns is killed by the
// per-run timeout and the worker replies failed instead of hanging.
func TestHandleRunTimesOut(t *testing.T) {
	root := t.TempDir()
	writeProgram(t, root, "hang", "hang", "demo", "// never returns")
	ch := &stubChannel{}
	w := New(Config{ID: "program", Events: ch, Backend: program.Compose(pgbackend.New(root), blockingExecutor{})})

	go w.handleRun(context.Background(), baseworker.ToolCall{
		CallerID: "caller", CallID: "c9", Name: "run",
		Args: map[string]any{"name": "hang", "timeout_seconds": 0.05}, TraceID: "t",
	})

	waitUntil(t, 3*time.Second, func() bool {
		for _, e := range ch.snapshot() {
			if e.Type == event.TypeRequestFailed && e.RequestId == "c9" {
				return true
			}
		}
		return false
	}, "timeout reply")
}

func (e *replayExecutor) Start(_ context.Context, src string, args map[string]any, call program.ToolCaller, msg program.MessageSender) (program.ScriptSession, error) {
	if e.gotSrc != nil {
		e.gotSrc <- src
	}
	e.session.call = call
	return e.session, nil
}

// TestHandleRunRelaysAndReplies drives the whole path: program.run loads the
// script, the executor's session calls a tool through the ToolCaller (which
// becomes a request event), the reply is resolved, and the worker replies with
// the composed result.
func TestHandleRunRelaysAndReplies(t *testing.T) {
	root := t.TempDir()
	writeProgram(t, root, "hello", "hello", "demo", "// script source placeholder")

	ch := &stubChannel{}
	sess := &replaySession{result: "DONE"}
	gotSrc := make(chan string, 1)
	w := New(Config{ID: "program", Events: ch, Backend: program.Compose(pgbackend.New(root), &replayExecutor{session: sess, gotSrc: gotSrc})})
	serveDirectory(t, w, ch, "ws")

	go w.handleRun(context.Background(), baseworker.ToolCall{
		CallerID: "caller", CallID: "c1", Name: "run",
		Args: map[string]any{"name": "hello"}, TraceID: "t",
	})

	// Executor received the script source.
	select {
	case s := <-gotSrc:
		if s == "" {
			t.Fatal("executor got empty script source")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("executor not started")
	}

	// The session's tool call goes out as a bash request.
	var callID string
	waitUntil(t, 2*time.Second, func() bool {
		for _, e := range ch.snapshot() {
			if string(e.Type) == "bash" && e.RequestId != "" {
				callID = e.RequestId
				return true
			}
		}
		return false
	}, "bash request sent")

	reply := event.New(event.TypeRequestCompleted, "ws", map[string]any{"result": "LS-OUT"})
	reply.RequestId = callID
	w.resolveReply(reply)

	// The worker replies to program.run with the composed result.
	waitUntil(t, 2*time.Second, func() bool {
		for _, e := range ch.snapshot() {
			if e.Type == event.TypeRequestCompleted && e.RequestId == "c1" {
				if out, ok := e.Payload["output"].(string); ok && out == "DONE:LS-OUT" {
					return true
				}
			}
		}
		return false
	}, "program.run reply")
}

// TestHandleRunStampsDelegation verifies a script's relayed call carries the
// caller that delegated it (DelegatorID), the program.run request id it came
// from (ParentRequestID), and the caller's trace — the data the bus uses to
// shrink its rights to the delegator and the WebUI uses to nest it under the run.
func TestHandleRunStampsDelegation(t *testing.T) {
	root := t.TempDir()
	writeProgram(t, root, "hello", "hello", "demo", "// script source placeholder")

	ch := &stubChannel{}
	sess := &replaySession{result: "DONE"}
	gotSrc := make(chan string, 1)
	w := New(Config{ID: "program", Events: ch, Backend: program.Compose(pgbackend.New(root), &replayExecutor{session: sess, gotSrc: gotSrc})})
	serveDirectory(t, w, ch, "ws")

	go w.handleRun(context.Background(), baseworker.ToolCall{
		CallerID: "caller", CallID: "c1", Name: "run",
		Args: map[string]any{"name": "hello"}, TraceID: "t",
	})

	var rel event.Event
	waitUntil(t, 2*time.Second, func() bool {
		for _, e := range ch.snapshot() {
			if string(e.Type) == "bash" && e.RequestId != "" {
				rel = e
				return true
			}
		}
		return false
	}, "bash request sent")

	if rel.DelegatorID != "caller" {
		t.Fatalf("DelegatorID = %q, want caller", rel.DelegatorID)
	}
	if rel.ParentRequestID != "c1" {
		t.Fatalf("ParentRequestID = %q, want c1", rel.ParentRequestID)
	}
	if rel.OriginWorkerID != "caller" {
		t.Fatalf("OriginWorkerID = %q, want caller", rel.OriginWorkerID)
	}
	if rel.TraceID != "t" {
		t.Fatalf("TraceID = %q, want t", rel.TraceID)
	}
}

// scriptedSession emits a script's log lines and then a result, so the reply
// path can be asserted end to end.
type scriptedSession struct {
	lines  []string
	result string
	logs   chan string
}

func (s *scriptedSession) Logs() <-chan string { return s.logs }
func (s *scriptedSession) Result(ctx context.Context) (any, error) {
	for _, l := range s.lines {
		s.logs <- l
	}
	close(s.logs)
	return s.result, nil
}
func (s *scriptedSession) Cancel() {}

type scriptedExecutor struct{ sess *scriptedSession }

func (e scriptedExecutor) Start(context.Context, string, map[string]any, program.ToolCaller, program.MessageSender) (program.ScriptSession, error) {
	e.sess.logs = make(chan string)
	return e.sess, nil
}

// replyResult returns the result text of the first request.completed/failed for
// the given call id.
// replyEvent returns the terminal reply event for a call id.
func replyEvent(t *testing.T, ch *stubChannel, callID string) (event.Event, bool) {
	t.Helper()
	for _, e := range ch.snapshot() {
		if e.RequestId == callID &&
			(e.Type == event.TypeRequestCompleted || e.Type == event.TypeRequestFailed) {
			return e, true
		}
	}
	return event.Event{}, false
}

// replyFor renders the reply's value as its JSON-ish text (object replies are
// the payload itself; text replies sit under "result").
func replyFor(t *testing.T, ch *stubChannel, callID string) (string, bool) {
	t.Helper()
	e, ok := replyEvent(t, ch, callID)
	if !ok {
		return "", false
	}
	return event.ReplyText(e.Payload), e.Type == event.TypeRequestCompleted
}

// runOutput returns the "output" of a completed run reply and its log lines.
func runOutput(t *testing.T, ch *stubChannel, callID string) (any, []string, bool) {
	t.Helper()
	e, ok := replyEvent(t, ch, callID)
	if !ok || e.Type != event.TypeRequestCompleted {
		return nil, nil, false
	}
	var lines []string
	if raw, ok := e.Payload["log"].([]any); ok {
		for _, l := range raw {
			if s, ok := l.(string); ok {
				lines = append(lines, s)
			}
		}
	} else if raw, ok := e.Payload["log"].([]string); ok {
		lines = raw
	}
	return e.Payload["output"], lines, true
}

// TestHandleRunReturnsScriptLog verifies a script's sdk.log lines come back to
// the CALLER inside the run reply (not just to the worker's own log): the
// result stays first and the log follows under its own header.
func TestHandleRunReturnsScriptLog(t *testing.T) {
	ch := &stubChannel{}
	sess := &scriptedSession{lines: []string{"step 1", "step 2"}, result: "THE-RESULT"}
	w := New(Config{ID: "program", Events: ch, Backend: program.Compose(pgbackend.New(t.TempDir()), scriptedExecutor{sess: sess})})

	go w.handleRun(context.Background(), baseworker.ToolCall{
		CallerID: "coder", CallID: "call-log", TraceID: "tr",
		Args: map[string]any{"source": "sdk.log('x'); return 1"},
	})

	waitUntil(t, 3*time.Second, func() bool {
		_, ok := replyFor(t, ch, "call-log")
		return ok
	}, "program.run reply")

	out, lines, ok := runOutput(t, ch, "call-log")
	if !ok || out != "THE-RESULT" {
		t.Fatalf("output = %#v, want the script's return value", out)
	}
	if len(lines) != 2 || lines[0] != "step 1" || lines[1] != "step 2" {
		t.Fatalf("log = %#v, want the emitted lines", lines)
	}
}

// TestHandleRunOmitsEmptyScriptLog verifies a silent run replies with exactly
// its result (no empty log section).
func TestHandleRunOmitsEmptyScriptLog(t *testing.T) {
	ch := &stubChannel{}
	sess := &scriptedSession{result: "ONLY-RESULT"}
	w := New(Config{ID: "program", Events: ch, Backend: program.Compose(pgbackend.New(t.TempDir()), scriptedExecutor{sess: sess})})

	go w.handleRun(context.Background(), baseworker.ToolCall{
		CallerID: "coder", CallID: "call-quiet", TraceID: "tr",
		Args: map[string]any{"source": "return 'ONLY-RESULT'"},
	})

	waitUntil(t, 3*time.Second, func() bool {
		_, ok := replyFor(t, ch, "call-quiet")
		return ok
	}, "program.run reply")
	out, lines, ok := runOutput(t, ch, "call-quiet")
	if !ok || out != "ONLY-RESULT" {
		t.Fatalf("output = %#v, want the script's return value", out)
	}
	if len(lines) != 0 {
		t.Fatalf("log = %#v, want no log field for a silent run", lines)
	}
}

// TestHandleRunOnQuickJS is the counterpart of the scripted-executor tests
// above: the same reply shaping, but driven by the real executor instead of a
// stub, so the seam between the worker and quickjsexec is covered end to end.
func TestHandleRunOnQuickJS(t *testing.T) {
	ch := &stubChannel{}
	w := New(Config{
		ID:      "program",
		Events:  ch,
		Backend: program.Compose(pgbackend.New(t.TempDir()), quickjsexec.New(quickjsexec.Options{})),
	})

	go w.handleRun(context.Background(), baseworker.ToolCall{
		CallerID: "coder", CallID: "call-qjs", TraceID: "tr",
		Args: map[string]any{"source": `sdk.log("step 1"); return { n: 2, list: ["a", "b"] }`},
	})

	waitUntil(t, 10*time.Second, func() bool {
		_, ok := replyFor(t, ch, "call-qjs")
		return ok
	}, "program.run reply from quickjs")

	out, lines, ok := runOutput(t, ch, "call-qjs")
	if !ok {
		t.Fatal("no reply")
	}
	obj, isObj := out.(map[string]any)
	if !isObj {
		t.Fatalf("output = %#v, want the script's object", out)
	}
	if obj["n"] != float64(2) {
		t.Fatalf("output.n = %#v, want 2", obj["n"])
	}
	if len(lines) != 1 || lines[0] != "step 1" {
		t.Fatalf("log = %#v, want [step 1]", lines)
	}
}

// TestScriptLogCapsTail verifies the retained window is the END of the run and
// that dropped lines are reported.
func TestScriptLogCapsTail(t *testing.T) {
	var l scriptLog
	for i := 0; i < scriptLogMaxLines+5; i++ {
		l.add("line " + strconv.Itoa(i))
	}
	text := l.text()
	if !strings.Contains(text, "[5 earlier line(s) dropped]") {
		t.Fatalf("want a dropped-lines note, got %q", text[:60])
	}
	if !strings.Contains(text, "line "+strconv.Itoa(scriptLogMaxLines+4)) {
		t.Fatal("want the tail of the log retained")
	}
	if strings.Contains(text, "line 0\n") {
		t.Fatal("head of the log should have been dropped")
	}
}

// TestCallToolUnknownWorkerFailsFast verifies a call to a worker that is not on
// the bus is rejected immediately instead of waiting for a reply that can never
// arrive (which used to burn the whole run timeout, or hang the caller's round).
func TestCallToolUnknownWorkerFailsFast(t *testing.T) {
	ch := &stubChannel{}
	w := New(Config{ID: "program", Events: ch, Backend: program.Compose(pgbackend.New(t.TempDir()), nil)})
	serveDirectory(t, w, ch, "ws")
	// Keep the discovery round out of the timing: no peer answers, so the call
	// must give up after rosterDiscoverWait at the latest.
	start := time.Now()
	_, err := w.callTool(context.Background(), "no_such_worker", "bash", map[string]any{})
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "unknown worker: no_such_worker") {
		t.Fatalf("err = %v, want unknown worker", err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("unknown target took %s, want a fast failure", elapsed)
	}
}

// TestTargetValidationUsesDirectory verifies the roster is NOT tracked locally:
// a target the directory does not know is rejected, and one it reports is let
// through to the real dispatch.
func TestTargetValidationUsesDirectory(t *testing.T) {
	ch := &stubChannel{}
	w := New(Config{ID: "program", Events: ch, Backend: program.Compose(pgbackend.New(t.TempDir()), nil)})
	serveDirectory(t, w, ch, "ws")

	if err := w.checkTarget(context.Background(), "ws"); err != nil {
		t.Fatalf("known target rejected: %v", err)
	}
	if err := w.checkTarget(context.Background(), "ghost"); err == nil || !strings.Contains(err.Error(), "unknown worker: ghost") {
		t.Fatalf("unknown target = %v, want unknown worker", err)
	}
	// The worker itself and the directory are never probed (no recursion).
	if err := w.checkTarget(context.Background(), "program"); err != nil {
		t.Fatalf("self must not be probed: %v", err)
	}
	if err := w.checkTarget(context.Background(), "directory"); err != nil {
		t.Fatalf("the directory must not be probed: %v", err)
	}
}

// TestTargetValidationDegradesWithoutDirectory verifies an absent directory
// (nothing answers) does not block calls: after the first indeterminate probe,
// checks are backed off so later calls go straight through.
func TestTargetValidationDegradesWithoutDirectory(t *testing.T) {
	ch := &stubChannel{}
	w := New(Config{ID: "program", Events: ch, Backend: program.Compose(pgbackend.New(t.TempDir()), nil)})
	if err := w.checkTarget(context.Background(), "ws"); err != nil {
		t.Fatalf("no directory must not reject the call, got %v", err)
	}
	// Backed off: the second check returns instantly without another probe.
	before := len(ch.snapshot())
	start := time.Now()
	if err := w.checkTarget(context.Background(), "other"); err != nil {
		t.Fatalf("backed-off check must pass, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("backed-off check took %s, want an immediate pass", elapsed)
	}
	if after := len(ch.snapshot()); after != before {
		t.Fatalf("backed-off check sent %d extra event(s)", after-before)
	}
}

// TestHandleRunAcceptsPath verifies the unified address spelling: path runs a
// stored program (name stays accepted as the legacy alias).
func TestHandleRunAcceptsPath(t *testing.T) {
	ch := &stubChannel{}
	root := t.TempDir()
	writeProgramAs(t, root, "ptc-path", "ptc-path", "script", "stored script", "return 1")
	sess := &scriptedSession{result: "VIA-PATH"}
	w := New(Config{ID: "program", Events: ch, Backend: program.Compose(pgbackend.New(root), scriptedExecutor{sess: sess})})

	go w.handleRun(context.Background(), baseworker.ToolCall{
		CallerID: "coder", CallID: "call-path", TraceID: "tr",
		Args: map[string]any{"path": "ptc-path"},
	})
	waitUntil(t, 3*time.Second, func() bool {
		_, ok := replyFor(t, ch, "call-path")
		return ok
	}, "program.run reply")
	if out, _, ok := runOutput(t, ch, "call-path"); !ok || out != "VIA-PATH" {
		t.Fatalf("output = %#v, want the program's return value", out)
	}
}

// TestCapScriptOutput verifies the output cap: a long string is elided in the
// middle with a note, a small one passes through untouched, and an oversized
// STRUCTURED output degrades to a bounded note (the type cannot be kept without
// breaking the cap).
func TestCapScriptOutput(t *testing.T) {
	big := strings.Repeat("A", scriptOutputMaxBytes) + strings.Repeat("B", scriptOutputMaxBytes)
	got, _ := capScriptOutput(big).(string)
	if len(got) > scriptOutputMaxBytes+200 {
		t.Fatalf("capped length %d exceeds the cap by too much", len(got))
	}
	if !strings.HasPrefix(got, "A") || !strings.HasSuffix(got, "B") {
		t.Fatal("cap must keep the head and the tail")
	}
	if !strings.Contains(got, "bytes elided") {
		t.Fatal("cap must report the elided amount")
	}
	if small, _ := capScriptOutput("short").(string); small != "short" {
		t.Fatalf("small output must pass through, got %q", small)
	}
	obj := map[string]any{"blob": strings.Repeat("x", scriptOutputMaxBytes*2)}
	if note, ok := capScriptOutput(obj).(string); !ok || !strings.Contains(note, "elided") {
		t.Fatalf("oversized structured output = %v, want a bounded note", capScriptOutput(obj))
	}
	if got := capScriptOutput(map[string]any{"ok": true}); got == nil {
		t.Fatal("a small structured output must pass through as the value")
	}
}

// TestReplyValueKeepsType verifies a script receives the reply value with the
// type the capability declared: prose as a string, a structured reply as the
// object itself (no JSON.parse guesswork), and a content-block payload (which
// has no result field) as the payload.
func TestReplyValueKeepsType(t *testing.T) {
	if got := replyValue(map[string]any{"result": "Exit code: 0"}); got != "Exit code: 0" {
		t.Fatalf("text reply = %v (%T), want the string", got, got)
	}
	mounts := map[string]any{"mounts": []any{"/a"}}
	if got := replyValue(map[string]any{"result": mounts}); !reflect.DeepEqual(got, mounts) {
		t.Fatalf("structured reply = %#v, want the value itself", got)
	}
	if got := replyValue(map[string]any{"result": []any{"a", "b"}}); !reflect.DeepEqual(got, []any{"a", "b"}) {
		t.Fatalf("array reply = %#v, want the array itself", got)
	}
	blocks := map[string]any{"content": []any{map[string]any{"type": "image"}}}
	if got := replyValue(blocks); !reflect.DeepEqual(got, blocks) {
		t.Fatalf("content-block payload = %#v, want the payload", got)
	}
}
