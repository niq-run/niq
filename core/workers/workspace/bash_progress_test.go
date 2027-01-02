package workspace

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
	backend "github.com/niq-run/niq/core/kit/wsbackend"
)

type progressChunk struct {
	wait time.Duration
	text string
}

type bashProgressBackend struct {
	chunks  []progressChunk
	tail    time.Duration
	block   chan struct{}
	started chan struct{}
	once    sync.Once
}

func (b *bashProgressBackend) Bash(ctx context.Context, command, cwd string, limits backend.BashLimits) (backend.BashResult, error) {
	return b.BashStream(ctx, command, cwd, nil, limits)
}

func (b *bashProgressBackend) BashStream(ctx context.Context, command, cwd string, onLine func(string), limits backend.BashLimits) (backend.BashResult, error) {
	if b.started != nil {
		b.once.Do(func() { close(b.started) })
	}
	var out strings.Builder
	for _, ch := range b.chunks {
		if ch.wait > 0 {
			select {
			case <-time.After(ch.wait):
			case <-ctx.Done():
				return backend.BashResult{Stdout: out.String()}, ctx.Err()
			}
		}
		if onLine != nil {
			onLine(ch.text)
		}
		out.WriteString(ch.text)
	}
	if b.block != nil {
		select {
		case <-b.block:
		case <-ctx.Done():
			return backend.BashResult{Stdout: out.String()}, ctx.Err()
		}
	} else if b.tail > 0 {
		select {
		case <-time.After(b.tail):
		case <-ctx.Done():
			return backend.BashResult{Stdout: out.String()}, ctx.Err()
		}
	}
	return backend.BashResult{Stdout: out.String()}, nil
}

func newProgressWorker(t *testing.T, b *bashProgressBackend, window time.Duration) (*WorkspaceWorker, *stubChannel) {
	t.Helper()
	ch := &stubChannel{}
	w := New(Config{ID: "ws-progress", Events: ch, Backend: b})
	w.bashProgressWindow = window
	w.buildHandlers()
	return w, ch
}

func progressEvents(ch *stubChannel) []event.Event {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	var out []event.Event
	for _, evt := range ch.sent {
		if evt.Type == event.TypeRequestProgressed {
			out = append(out, evt)
		}
	}
	return out
}

func TestBashProgressAggregatesFromFirstDelta(t *testing.T) {
	b := &bashProgressBackend{chunks: []progressChunk{
		{wait: 0, text: "one"},
		{wait: 20 * time.Millisecond, text: "two"},
		{wait: 180 * time.Millisecond, text: "three"},
	}}
	w, ch := newProgressWorker(t, b, 120*time.Millisecond)
	w.dispatchHandler(context.Background(), baseworker.ToolCall{
		CallID: "bash-1", Name: "bash", CallerID: "caller", TraceID: "trace-1",
		Args: map[string]any{"command": "echo hi"},
	})

	progs := progressEvents(ch)
	if len(progs) != 1 {
		t.Fatalf("progress events = %d, want 1: %+v", len(progs), progs)
	}
	p := progs[0]
	if p.RequestId != "bash-1" || p.TraceID != "trace-1" || p.Transient {
		t.Fatalf("progress envelope should be durable and correlated to the call: %+v", p)
	}
	if p.Payload["text"] != "one\ntwo" {
		t.Fatalf("progress text = %#v, want one\\ntwo", p.Payload["text"])
	}
	for _, forbidden := range []string{"progress", "total", "partial"} {
		if _, ok := p.Payload[forbidden]; ok {
			t.Fatalf("progress payload unexpectedly carries %q: %#v", forbidden, p.Payload)
		}
	}
	ch.mu.Lock()
	targets := ch.targets
	sent := ch.sent
	ch.mu.Unlock()
	foundTarget := false
	completed := false
	for i, evt := range sent {
		if evt.Type == event.TypeRequestProgressed && len(targets[i]) == 1 && targets[i][0] == "caller" {
			foundTarget = true
		}
		if evt.Type == event.TypeRequestCompleted && evt.RequestId == "bash-1" {
			completed = true
		}
	}
	if !foundTarget || !completed {
		t.Fatalf("progress target=%v completed=%v", foundTarget, completed)
	}
}

func TestBashProgressStartsNewWindowAfterFlush(t *testing.T) {
	b := &bashProgressBackend{
		chunks: []progressChunk{
			{wait: 0, text: "a"},
			{wait: 10 * time.Millisecond, text: "b"},
			{wait: 150 * time.Millisecond, text: "c"},
			{wait: 10 * time.Millisecond, text: "d"},
		},
		tail: 200 * time.Millisecond,
	}
	w, ch := newProgressWorker(t, b, 100*time.Millisecond)
	w.dispatchHandler(context.Background(), baseworker.ToolCall{
		CallID: "bash-2", Name: "bash", CallerID: "caller", TraceID: "trace-2",
		Args: map[string]any{"command": "echo hi"},
	})

	progs := progressEvents(ch)
	if len(progs) != 2 {
		t.Fatalf("progress events = %d, want 2: %+v", len(progs), progs)
	}
	if progs[0].Payload["text"] != "a\nb" || progs[1].Payload["text"] != "c\nd" {
		t.Fatalf("progress texts = %#v, %#v", progs[0].Payload["text"], progs[1].Payload["text"])
	}
}

func TestBashProgressShortCommandSendsNone(t *testing.T) {
	b := &bashProgressBackend{chunks: []progressChunk{{text: "fast"}}}
	w, ch := newProgressWorker(t, b, 100*time.Millisecond)
	w.dispatchHandler(context.Background(), baseworker.ToolCall{
		CallID: "bash-3", Name: "bash", CallerID: "caller", TraceID: "trace-3",
		Args: map[string]any{"command": "echo fast"},
	})
	if progs := progressEvents(ch); len(progs) != 0 {
		t.Fatalf("short command emitted progress: %+v", progs)
	}
	ch.mu.Lock()
	defer ch.mu.Unlock()
	if len(ch.sent) != 1 || ch.sent[0].Type != event.TypeRequestCompleted {
		t.Fatalf("short command replies = %+v, want one completed", ch.sent)
	}
}

func TestRequestCancelCancelsBash(t *testing.T) {
	b := &bashProgressBackend{
		chunks:  []progressChunk{{text: "partial"}},
		block:   make(chan struct{}),
		started: make(chan struct{}),
	}
	w, ch := newProgressWorker(t, b, time.Hour)
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.dispatchHandler(context.Background(), baseworker.ToolCall{
			CallID: "bash-cancel", Name: "bash", CallerID: "caller", TraceID: "trace-cancel",
			Args: map[string]any{"command": "sleep 30"},
		})
	}()
	select {
	case <-b.started:
	case <-time.After(time.Second):
		t.Fatal("bash did not start")
	}
	cancel := event.New(event.TypeRequestCancel, "reason", nil)
	cancel.RequestId = "bash-cancel"
	w.process(context.Background(), cancel)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("bash was not cancelled")
	}
	ch.mu.Lock()
	defer ch.mu.Unlock()
	var reply *event.Event
	for i := range ch.sent {
		if ch.sent[i].RequestId == "bash-cancel" {
			reply = &ch.sent[i]
		}
	}
	if reply == nil || reply.Type != event.TypeRequestCanceled {
		t.Fatalf("cancelled bash reply = %+v, want request.canceled", reply)
	}
	if status, _ := reply.Payload["status"].(string); status != "canceled" {
		t.Fatalf("cancelled bash status = %q, want canceled", status)
	}
	if result, _ := reply.Payload["result"].(string); !strings.Contains(result, "cancelled") {
		t.Fatalf("cancelled bash result = %q", result)
	}
}

func TestRequestCancelNoActiveRepliesOriginalCaller(t *testing.T) {
	w, ch := newProgressWorker(t, &bashProgressBackend{}, time.Hour)
	cancel := event.New(event.TypeRequestCancel, "user", map[string]any{
		"caller_id": "reason-worker",
		"trace_id":  "trace-cancel",
	})
	cancel.RequestId = "missing-call"
	w.process(context.Background(), cancel)

	ch.mu.Lock()
	defer ch.mu.Unlock()
	if len(ch.sent) != 1 {
		t.Fatalf("no-active cancel sent %d events, want 1: %+v", len(ch.sent), ch.sent)
	}
	reply := ch.sent[0]
	if reply.Type != event.TypeRequestCanceled || reply.RequestId != "missing-call" || reply.TraceID != "trace-cancel" {
		t.Fatalf("no-active cancel reply = %+v", reply)
	}
	if status, _ := reply.Payload["status"].(string); status != "not_active" {
		t.Fatalf("no-active cancel status = %q, want not_active", status)
	}
}
