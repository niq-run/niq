package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
)

type recordedRPC struct {
	Method string
	Header http.Header
	Params map[string]any
}

type fakeEventsServer struct {
	ts       *httptest.Server
	mu       sync.Mutex
	requests []recordedRPC
	list     []any
	poll     func(params map[string]any, headers http.Header) (any, bool)
}

func newFakeEventsServer(t *testing.T, list []any, poll func(params map[string]any, headers http.Header) (any, bool)) *fakeEventsServer {
	t.Helper()
	f := &fakeEventsServer{list: list, poll: poll}
	f.ts = httptest.NewServer(http.HandlerFunc(f.serveHTTP))
	t.Cleanup(f.ts.Close)
	return f
}

func (f *fakeEventsServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		JSONRPC string         `json:"jsonrpc"`
		ID      any            `json:"id"`
		Method  string         `json:"method"`
		Params  map[string]any `json:"params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.requests = append(f.requests, recordedRPC{Method: req.Method, Header: r.Header.Clone(), Params: req.Params})
	f.mu.Unlock()

	// 2026-07-28 stateless request contract.
	if r.Header.Get("MCP-Protocol-Version") != "2026-07-28" {
		http.Error(w, "missing MCP-Protocol-Version", http.StatusBadRequest)
		return
	}
	if r.Header.Get("Mcp-Method") != req.Method {
		http.Error(w, "Mcp-Method mismatch", http.StatusBadRequest)
		return
	}

	var result any
	sse := false
	switch req.Method {
	case "server/discover":
		result = map[string]any{
			"resultType":        "complete",
			"supportedVersions": []string{"2026-07-28"},
			"capabilities": map[string]any{
				"extensions": map[string]any{EventsExtensionID: map[string]any{}},
			},
			"_meta": map[string]any{
				"io.modelcontextprotocol/serverInfo": map[string]any{"name": "fake-events", "version": "1.0"},
			},
			"ttlMs": 0, "cacheScope": "private",
		}
	case "events/list":
		result = map[string]any{"resultType": "complete", "events": f.list}
	case "events/poll":
		if f.poll == nil {
			result = map[string]any{"resultType": "complete", "events": []any{}, "cursor": nil}
		} else {
			result, sse = f.poll(req.Params, r.Header)
		}
	default:
		result = map[string]any{}
	}

	writeJSON := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": v})
	}
	if !sse {
		writeJSON(result)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	flusher, _ := w.(http.Flusher)
	// A request-scoped notification before the final response exercises SSE
	// response parsing.
	fmt.Fprintf(w, "data: %s\n\n", `{"jsonrpc":"2.0","method":"notifications/progress","params":{"progress":1}}`)
	if flusher != nil {
		flusher.Flush()
	}
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	fmt.Fprintf(w, "data: %s\n\n", raw)
}

func (f *fakeEventsServer) requestsByMethod(method string) []recordedRPC {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []recordedRPC
	for _, r := range f.requests {
		if r.Method == method {
			out = append(out, r)
		}
	}
	return out
}

func (f *fakeEventsServer) recorded() []recordedRPC {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedRPC, len(f.requests))
	copy(out, f.requests)
	return out
}

func TestEventsClientListAndPoll(t *testing.T) {
	var pollCalls int
	f := newFakeEventsServer(t, []any{
		map[string]any{
			"name": "incident.created", "title": "Incident", "description": "new incident",
			"delivery": []string{"poll", "push"},
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"region": map[string]any{"type": "string", "x-mcp-header": "Region"},
				},
			},
			"payloadSchema": map[string]any{"type": "object"},
		},
		// Invalid x-mcp-header (number parameter) must be excluded by the client.
		map[string]any{
			"name": "bad.event", "delivery": []string{"poll"},
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"n": map[string]any{"type": "number", "x-mcp-header": "N"},
				},
			},
		},
		// event without poll delivery is still listed; subscribe rejects it.
		map[string]any{"name": "push.only", "delivery": []string{"push"}},
	}, func(params map[string]any, headers http.Header) (any, bool) {
		pollCalls++
		switch pollCalls {
		case 1:
			return map[string]any{
				"resultType": "complete",
				"events": []any{map[string]any{
					"eventId": "evt-1", "name": "incident.created",
					"timestamp": "2026-12-19T00:00:00Z", "data": map[string]any{"id": "INC-1"},
				}},
				"cursor": "c1", "truncated": false, "hasMore": false, "nextPollMs": 1000,
			}, true // SSE response
		default:
			return map[string]any{
				"resultType": "complete", "events": []any{},
				"cursor": "c1", "truncated": false, "hasMore": false, "nextPollMs": 1000,
			}, false
		}
	})

	cl := newServerClient(ServerConfig{Name: "events", URL: f.ts.URL}, nil, clientHooks{})
	defer cl.Close()
	events, err := cl.ListEvents(context.Background())
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %+v, want 2 after excluding invalid x-mcp-header event", events)
	}
	if events[0].Name != "incident.created" || len(events[0].Delivery) != 2 {
		t.Fatalf("first event = %+v", events[0])
	}

	tooMany := 4
	cursor := "c0"
	res, err := cl.PollEvents(context.Background(), "incident.created",
		map[string]any{"region": "东北"}, events[0].InputSchema, &cursor, nil, &tooMany)
	if err != nil {
		t.Fatalf("PollEvents: %v", err)
	}
	if len(res.Events) != 1 || res.Events[0].EventID != "evt-1" || res.Cursor == nil || *res.Cursor != "c1" {
		t.Fatalf("poll result = %+v", res)
	}

	// Verify the stateless protocol metadata, cursor params and x-mcp-header.
	polls := f.requestsByMethod("events/poll")
	if len(polls) != 1 {
		t.Fatalf("events/poll requests = %d, want 1", len(polls))
	}
	p := polls[0]
	if p.Params["name"] != "incident.created" || p.Params["cursor"] != "c0" {
		t.Fatalf("poll params = %#v", p.Params)
	}
	if p.Params["maxEvents"] != float64(4) {
		t.Fatalf("maxEvents = %#v, want 4", p.Params["maxEvents"])
	}
	meta, _ := p.Params["_meta"].(map[string]any)
	if meta["io.modelcontextprotocol/protocolVersion"] != "2026-07-28" {
		t.Fatalf("_meta = %#v", meta)
	}
	caps, _ := meta["io.modelcontextprotocol/clientCapabilities"].(map[string]any)
	ext, _ := caps["extensions"].(map[string]any)
	if _, ok := ext[EventsExtensionID]; !ok {
		t.Fatalf("client capabilities missing events extension: %#v", caps)
	}
	gotHeader := p.Header.Get("Mcp-Param-Region")
	const prefix, suffix = "=?base64?", "?="
	if !strings.HasPrefix(gotHeader, prefix) || !strings.HasSuffix(gotHeader, suffix) {
		t.Fatalf("Mcp-Param-Region = %q, want base64 sentinel encoding", gotHeader)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(strings.TrimPrefix(gotHeader, prefix), suffix))
	if err != nil || string(decoded) != "东北" {
		t.Fatalf("decoded header = %q, %v", decoded, err)
	}

	// cursor nil must be sent as explicit JSON null.
	if _, err := cl.PollEvents(context.Background(), "incident.created", map[string]any{}, events[0].InputSchema, nil, nil, nil); err != nil {
		t.Fatalf("PollEvents nil cursor: %v", err)
	}
	polls = f.requestsByMethod("events/poll")
	if v, ok := polls[len(polls)-1].Params["cursor"]; !ok || v != nil {
		t.Fatalf("cursor = %#v (present=%v), want explicit null", v, ok)
	}
}

func TestEventsClientRejectsServerWithoutExtension(t *testing.T) {
	// A legacy (non-2026-07-28) server is rejected before any events RPC.
	legacy := newTestMCPServer(t, "")
	defer legacy.Close()
	old := newServerClient(ServerConfig{Name: "legacy", URL: legacy.URL}, nil, clientHooks{})
	defer old.Close()
	if _, err := old.ListEvents(context.Background()); err == nil || (!strings.Contains(err.Error(), "2026-07-28") && !strings.Contains(err.Error(), "does not advertise")) {
		t.Fatalf("ListEvents on legacy server error = %v", err)
	}
}

// captureChannel records every Send with its target(s), thread-safely.
type captureChannel struct {
	mu   sync.Mutex
	sent []sentEvent
}

type sentEvent struct {
	Event   event.Event
	Targets []string
}

func (c *captureChannel) ID() string { return "capture" }
func (c *captureChannel) Send(_ context.Context, evt event.Event, targets ...string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, sentEvent{Event: evt, Targets: append([]string(nil), targets...)})
	return nil
}
func (c *captureChannel) Broadcast(context.Context, event.Event) error { return nil }
func (c *captureChannel) Receive(context.Context) (<-chan event.Event, error) {
	ch := make(chan event.Event)
	close(ch)
	return ch, nil
}
func (c *captureChannel) Close() error { return nil }

func (c *captureChannel) snapshot() []sentEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]sentEvent, len(c.sent))
	copy(out, c.sent)
	return out
}

func waitFor(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestWorkerEventSubscribePollsAndDeliversDirected(t *testing.T) {
	pollStarted := make(chan string, 8)
	var mu sync.Mutex
	var pollCursors []any
	f := newFakeEventsServer(t, []any{
		map[string]any{
			"name": "incident.created", "delivery": []string{"poll"},
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		map[string]any{"name": "push.only", "delivery": []string{"push"}},
	}, func(params map[string]any, _ http.Header) (any, bool) {
		mu.Lock()
		pollCursors = append(pollCursors, params["cursor"])
		calls := len(pollCursors)
		mu.Unlock()
		if c, ok := params["cursor"].(string); ok {
			pollStarted <- c
		} else {
			pollStarted <- "<nil>"
		}
		switch calls {
		case 1:
			return map[string]any{
				"resultType": "complete",
				"events": []any{map[string]any{
					"eventId": "evt-1", "name": "incident.created",
					"timestamp": "2026-12-19T00:00:00Z", "data": map[string]any{"id": "INC-1"},
				}},
				"cursor": "c1", "truncated": false, "hasMore": true, "nextPollMs": 1000,
			}, false
		case 2:
			return map[string]any{
				"resultType": "complete",
				"events": []any{
					// duplicate eventId must be suppressed
					map[string]any{"eventId": "evt-1", "name": "incident.created", "timestamp": "2026-12-19T00:00:00Z", "data": map[string]any{"id": "INC-1"}},
					map[string]any{"eventId": "evt-2", "name": "incident.created", "timestamp": "2026-12-19T00:00:01Z", "data": map[string]any{"id": "INC-2"}},
				},
				"cursor": "c2", "truncated": true, "hasMore": false, "nextPollMs": 1000,
			}, false
		default:
			return map[string]any{
				"resultType": "complete", "events": []any{},
				"cursor": "c2", "truncated": false, "hasMore": false, "nextPollMs": 1000,
			}, false
		}
	})

	ch := &captureChannel{}
	w := New(WorkerConfig{
		ID: "mcp", Events: ch,
		Servers: []ServerConfig{{Name: "ev", URL: f.ts.URL}},
	})
	subEvt := event.New(EvtEventSubscribe, "watcher", map[string]any{
		"server": "ev", "event": "incident.created",
	})
	subEvt.RequestId = "sub-1"
	w.handleEventSubscribe(context.Background(), subEvt)

	var reply sentEvent
	waitFor(t, "subscribe reply", func() bool {
		for _, s := range ch.snapshot() {
			if s.Event.RequestId == "sub-1" && s.Event.Type == event.TypeRequestCompleted {
				reply = s
				return true
			}
		}
		return false
	})
	subMap, ok := reply.Event.Payload["result"].(map[string]any)
	if !ok {
		// The result is an object, so ReplyCompleted sends it as the payload itself.
		subMap = reply.Event.Payload
	}
	subID, _ := subMap["subscription_id"].(string)
	if subID == "" {
		t.Fatalf("subscribe payload = %#v", reply.Event.Payload)
	}

	waitFor(t, "two directed mcp.event deliveries", func() bool {
		n := 0
		for _, s := range ch.snapshot() {
			if s.Event.Type == EvtMcpEvent {
				n++
			}
		}
		return n == 2
	})
	time.Sleep(80 * time.Millisecond)
	var delivered []sentEvent
	for _, s := range ch.snapshot() {
		if s.Event.Type == EvtMcpEvent {
			delivered = append(delivered, s)
		}
	}
	if len(delivered) != 2 {
		t.Fatalf("mcp.event deliveries = %d, want 2 (deduplicated)", len(delivered))
	}
	for _, s := range delivered {
		if len(s.Targets) != 1 || s.Targets[0] != "watcher" {
			t.Fatalf("delivery targets = %v, want directed to watcher", s.Targets)
		}
		payload := s.Event.Payload
		if payload["server"] != "ev" || payload["subscription_id"] != subID || payload["name"] != "incident.created" {
			t.Fatalf("event payload = %#v", payload)
		}
	}
	first, second := delivered[0].Event.Payload, delivered[1].Event.Payload
	if first["event_id"] != "evt-1" || first["cursor"] != "c1" {
		t.Fatalf("first event payload = %#v", first)
	}
	if second["event_id"] != "evt-2" || second["cursor"] != "c2" || second["truncated"] != true {
		t.Fatalf("second event payload = %#v", second)
	}

	// subscriptions reports cursor/truncated state, filtered by server.
	listEvt := event.New(EvtEventSubscriptions, "watcher", map[string]any{"server": "ev"})
	listEvt.RequestId = "list-1"
	w.handleEventSubscriptions(context.Background(), listEvt)
	var listed []map[string]any
	waitFor(t, "subscriptions reply", func() bool {
		for _, s := range ch.snapshot() {
			if s.Event.RequestId == "list-1" && s.Event.Type == event.TypeRequestCompleted {
				listed, _ = s.Event.Payload["result"].([]map[string]any)
				return listed != nil || s.Event.Payload["result"] != nil
			}
		}
		return false
	})
	if len(listed) != 1 || listed[0]["subscription_id"] != subID || listed[0]["cursor"] != "c2" || listed[0]["truncated"] != true {
		t.Fatalf("subscriptions = %#v", listed)
	}

	// Only the subscriber may cancel; then the poll loop stops.
	badUnsub := event.New(EvtEventUnsubscribe, "intruder", map[string]any{"subscription_id": subID})
	badUnsub.RequestId = "unsub-bad"
	w.handleEventUnsubscribe(context.Background(), badUnsub)
	waitFor(t, "unauthorized unsubscribe failure", func() bool {
		for _, s := range ch.snapshot() {
			if s.Event.RequestId == "unsub-bad" && s.Event.Type == event.TypeRequestFailed {
				return true
			}
		}
		return false
	})
	unsub := event.New(EvtEventUnsubscribe, "watcher", map[string]any{"subscription_id": subID})
	unsub.RequestId = "unsub-ok"
	w.handleEventUnsubscribe(context.Background(), unsub)
	waitFor(t, "unsubscribe reply", func() bool {
		for _, s := range ch.snapshot() {
			if s.Event.RequestId == "unsub-ok" && s.Event.Type == event.TypeRequestCompleted {
				return true
			}
		}
		return false
	})
	w.eventMu.Lock()
	remaining := len(w.eventSub)
	w.eventMu.Unlock()
	if remaining != 0 {
		t.Fatalf("subscriptions after unsubscribe = %d, want 0", remaining)
	}

	// push-only event types are rejected.
	rej := event.New(EvtEventSubscribe, "watcher", map[string]any{"server": "ev", "event": "push.only"})
	rej.RequestId = "sub-push"
	w.handleEventSubscribe(context.Background(), rej)
	waitFor(t, "push-only rejection", func() bool {
		for _, s := range ch.snapshot() {
			if s.Event.RequestId == "sub-push" && s.Event.Type == event.TypeRequestFailed {
				msg, _ := s.Event.Payload["error"].(string)
				return strings.Contains(msg, "poll")
			}
		}
		return false
	})

	mu.Lock()
	sort.SliceStable(pollCursors, func(i, j int) bool { return false })
	n := len(pollCursors)
	firstCursor, secondCursor := any(nil), any(nil)
	if n > 0 {
		firstCursor = pollCursors[0]
	}
	if n > 1 {
		secondCursor = pollCursors[1]
	}
	mu.Unlock()
	if firstCursor != nil || secondCursor != "c1" {
		t.Fatalf("poll cursors = %#v, %#v; want nil then c1", firstCursor, secondCursor)
	}
}

func TestWorkerEventListAndGoneCleanup(t *testing.T) {
	f := newFakeEventsServer(t, []any{
		map[string]any{"name": "email.received", "delivery": []string{"poll"}},
	}, nil)
	ch := &captureChannel{}
	w := New(WorkerConfig{
		ID: "mcp", Events: ch,
		Servers: []ServerConfig{{Name: "ev", URL: f.ts.URL}},
	})
	listEvt := event.New(EvtEventList, "watcher", map[string]any{"server": "ev"})
	listEvt.RequestId = "list-events"
	w.handleEventList(context.Background(), listEvt)
	waitFor(t, "event.list reply", func() bool {
		for _, s := range ch.snapshot() {
			if s.Event.RequestId == "list-events" && s.Event.Type == event.TypeRequestCompleted {
				rows, _ := s.Event.Payload["result"].([]map[string]any)
				if len(rows) == 1 && rows[0]["name"] == "email.received" {
					return true
				}
			}
		}
		return false
	})

	sub := event.New(EvtEventSubscribe, "watcher", map[string]any{"server": "ev", "event": "email.received"})
	sub.RequestId = "sub-1"
	w.handleEventSubscribe(context.Background(), sub)
	waitFor(t, "subscription created", func() bool {
		w.eventMu.Lock()
		defer w.eventMu.Unlock()
		return len(w.eventSub) == 1
	})
	w.onWorkerGone("watcher")
	w.eventMu.Lock()
	left := len(w.eventSub)
	w.eventMu.Unlock()
	if left != 0 {
		t.Fatalf("subscriptions after worker.gone = %d, want 0", left)
	}
}
