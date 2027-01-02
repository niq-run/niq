// Package history implements a read-only introspection worker that queries the
// persisted event bus store: list a worker's historical events (with per-event
// payload truncation so a listing stays compact and bounded), and fetch the
// full detail of a specific event (by id) or an entire request→response pair
// (by request_id) without any size limit — the "drill into one event" view.
//
// The worker is deliberately a participant over the bus like any other: reason
// workers (or a human HIW) discover its tools via worker.ready and call them
// as directed tool invocations. Its read side is the event.EventStore its
// builder injects — the domain backend, a pure read service that never touches
// the bus.
package history

import (
	"context"
	"encoding/json"
	"fmt"
	"log"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/kit/helper"
)

// Default tunables for the list tool. MaxListEvents caps how many events a
// single history.list returns; MaxListItemBytes caps a single event's serialized
// payload in list mode, so a big tool result (request.completed carrying a bash
// output) degrades to a compact, flagged stub instead of blowing up the listing.
// history.get is deliberately exempt — it returns the full event, untouched.
const (
	DefaultMaxListEvents    = 50
	DefaultMaxListItemBytes = 2000
)

// Config holds the construction inputs for a history worker.
type Config struct {
	ID  string
	Bus corebus.WorkerEgressPort
	// Store is the read-only event store to query. In-process workers get the
	// project's store injected by the assembly layer (see build.go); the
	// worker never writes to it.
	Store event.EventStore
	// MaxListEvents / MaxListItemBytes tune the list tool. 0 uses the package
	// defaults. history.get ignores both.
	MaxListEvents    int
	MaxListItemBytes int
	// Params is the declaration's raw construction params, read only for the
	// readme customization (params.readme / readme_append and {{key}} placeholders).
	Params map[string]any
}

// Worker is a history worker: it embeds the shared base, holds a read-only
// event store as its domain backend, and serves the history.list /
// history.get tools over the bus.
type Worker struct {
	baseworker.BaseWorker
	store            event.EventStore
	maxListEvents    int
	maxListItemBytes int
	params           map[string]any // declaration params, for the readme customization
	started          bool
	cancelRun        context.CancelFunc
}

// History tool event types — each is a directed tool invocation whose event
// type IS the tool name (the request-response convention in the bus). Exposed
// to peers (advertised, not Internal): their whole point is cross-worker
// introspection.
const (
	TypeHistoryList event.EventType = "history.list"
	TypeHistoryGet  event.EventType = "history.get"
)

// New creates a history worker from the given Config.
func New(cfg Config) *Worker {
	me, mib := cfg.MaxListEvents, cfg.MaxListItemBytes
	if me <= 0 {
		me = DefaultMaxListEvents
	}
	if mib <= 0 {
		mib = DefaultMaxListItemBytes
	}
	w := &Worker{
		BaseWorker:       baseworker.NewBaseWorker(cfg.ID, cfg.Bus),
		store:            cfg.Store,
		maxListEvents:    me,
		maxListItemBytes: mib,
		params:           cfg.Params,
	}
	w.SetPresence(baseworker.Presence{
		Type:        "history",
		Description: "Event history: query and read past events from the bus store, across restarts.",
	})
	return w
}

// ── Lifecycle ──

// Start registers the history tools as extensions, enters the event loop, and
// announces presence. Following the workspace worker's shape: the extension
// registry is the dispatch table, and AnnounceReady tells peers (reason
// workers) what the history worker serves.
func (w *Worker) Start(ctx context.Context) error {
	if w.started {
		return fmt.Errorf("history %s: already started", w.ID())
	}
	runCtx, cancel := context.WithCancel(ctx)
	w.cancelRun = cancel

	w.registerTools()
	inbox, err := w.OpenInbox(runCtx)
	if err != nil {
		cancel()
		return err
	}
	go w.watch(runCtx, inbox)
	w.AnnounceReady()
	w.started = true
	return nil
}

// Stop terminates the worker and releases its event-loop goroutine.
func (w *Worker) Stop() error {
	if !w.started {
		return nil
	}
	w.cancelRun()
	w.cancelRun = nil
	w.started = false
	w.CloseInbox()
	return nil
}

// Snapshot reports no durable state: a history worker is stateless (its whole
// domain is the shared event store), so nothing needs to be persisted.
func (w *Worker) Snapshot() ([]byte, error) { return nil, nil }

// Restore is a no-op for a stateless worker.
func (w *Worker) Restore(_ []byte) error { return nil }

// ── Event loop ──

func (w *Worker) watch(ctx context.Context, inbox *baseworker.Inbox) {
	w.ServeInbox(ctx, inbox, w.process)
}

func (w *Worker) process(ctx context.Context, evt event.Event) {
	switch evt.Type {
	default:
		if !w.DispatchExtension(evt) {
			log.Printf("[history %s] no extension for event %s", w.ID(), evt.Type)
		}
	}
}

// registerTools binds the history.list / history.get extension handlers.
func (w *Worker) registerTools() {
	obj := func(props map[string]any) map[string]any {
		return map[string]any{"type": "object", "properties": props}
	}

	w.RegisterReadme(
		"Read this worker's usage guide: what history answers, its two tools, and how to query them.",
		w.readmeText, w.params)

	w.Register(baseworker.Extension{
		Event: TypeHistoryList,
		Response: baseworker.ObjectSchema(map[string]any{
			"count":           map[string]any{"type": "number"},
			"payload_omitted": map[string]any{"type": "boolean", "description": "at least one event's payload exceeded the per-item budget and was left out (history.get returns it in full)"},
			"events":          map[string]any{"type": "array", "description": "matching events; each carries payload as an object, or payload_omitted + payload_preview when it did not fit"},
			"next_cursor": map[string]any{"type": "string",
				"description": "pass it back as the next_cursor_param argument to fetch the next page; absent when the page is not full"},
			"next_cursor_param": map[string]any{"type": "string", "enum": []string{"before", "after"}},
		}),
		Description: "Recall PAST events from the event bus store (your own or another worker's) across time and restarts. USE this only to recover/verify historical facts NOT already in your current context — e.g. after a restart you lost your working memory, or you need a tool result you sent/ran turns ago. Each call the store returns any number of events, so always narrow with worker + types + limit (default 50) and keep the page small; the bus also appends continuously, so don't page through a whole history you only cursor-checked once. DON'T use it for present state (send the directory worker search, or ask the worker itself), for anything your current context already answers, or to satisfy idle curiosity — it costs tokens and a large listing wastes them. Events come back with the payload as an object; one that exceeds the per-item budget is left out (payload_omitted, plus a payload_preview) — history.get returns it in full, in the same shape. A page that comes back full carries next_cursor — pass it back as next_cursor_param to continue in the same direction.",
		Parameters: obj(map[string]any{
			"worker": map[string]any{"type": "string",
				"description": "Worker ID to filter by source, target, or recipient. Use \"*\" (default) for all workers."},
			"role": map[string]any{"type": "string", "enum": []string{"sent", "received"},
				"description": "Which side of the worker's traffic matches: sent (it is the source) or received (target/recipient). Omit for both."},
			"since": map[string]any{"type": "integer",
				"description": "Unix timestamp in milliseconds (same unit as the ts fields in results); only events at or after this time. A seconds value is accepted too."},
			"types": map[string]any{"type": "array", "items": map[string]any{"type": "string"},
				"description": "Restrict to exact event types — one or more, e.g. [\"bash\", \"request.completed\"]. A single string (\"bash\") is accepted too. Filtering happens in the store, so it stays efficient."},
			"trace_id": map[string]any{"type": "string",
				"description": "Only events in this reasoning trace."},
			"request_id": map[string]any{"type": "string",
				"description": "Only events carrying this request id (a tool call + its reply echo it)."},
			"before": map[string]any{"type": "string",
				"description": "Pagination anchor: only events strictly before this event id. Walks backwards in time, so pair it with desc=true (the default)."},
			"after": map[string]any{"type": "string",
				"description": "Pagination anchor: only events strictly after this event id. Walks forwards in time, so pair it with desc=false."},
			"limit": map[string]any{"type": "integer",
				"description": "Max events to return (default 50)."},
			"desc": map[string]any{"type": "boolean",
				"description": "True = newest first (default), false = oldest first."},
			"max_bytes": map[string]any{"type": "integer",
				"description": "Per-event payload truncation cap in bytes for this call. Omitted/0 uses the worker default (config max_list_item_bytes). Set it higher to keep more content in the listing, lower to shrink it."},
			"truncate": map[string]any{"type": "boolean",
				"description": "Whether to truncate large payloads. True (default) caps each event's payload at max_bytes. False returns every payload in full — use only when you need the content and accept a large listing (history.get is still the drill-in tool)."},
		}),
	}, func(evt event.Event) {
		tc := baseworker.ParseToolCall(evt)
		w.handleList(tc)
	})

	w.Register(baseworker.Extension{
		Event:       TypeHistoryGet,
		Response:    baseworker.ArraySchema(map[string]any{"type": "object"}),
		Description: "Drill into the FULL content of specific historical events. USE this only after history.list has shown you an omitted payload or given you an exact id/request_id you need — pass 'id' for one event, or 'request_id' for its whole request→response pair (the tool call and whichever request.* reply echoed it). DON'T fetch many events by hand here (that's history.list's narrowing job), and don't call it without a specific id/request_id in hand. A single result can be large (e.g. a big tool output) and is returned verbatim, so only fetch what you genuinely need — not deducible from what you already have.",
		Parameters: obj(map[string]any{
			"id": map[string]any{"type": "string",
				"description": "Event ID to fetch in full (as shown by history.list)."},
			"request_id": map[string]any{"type": "string",
				"description": "Fetch every event carrying this request id (request + its replies)."},
		}),
	}, func(evt event.Event) {
		tc := baseworker.ParseToolCall(evt)
		w.handleGet(tc)
	})

	w.registerNotes()
}

// historyReadme is the agent-facing usage guide returned by worker.readme.
const historyReadme = `# history — past events from the event store

This worker reads the persisted event bus: what already happened, across
restarts. Use it to recover facts your current context no longer holds — not to
inspect present state (for that, use the directory worker).

## Tools

- history.list { worker?, role?, since?, types?, trace_id?, request_id?,
  before?, after?, limit?, desc?, max_bytes?, truncate? } — a compact, per-item
  truncated page of past events (default limit 50). Narrow aggressively with
  worker + types + limit.
- history.get { "id": "<event id>" | "request_id": "<id>" } — the full,
  untruncated event, or a whole request→response pair. Drill in only after
  history.list showed you the id.

## Notes

- A payload over the per-item budget is omitted from a listing (payload_omitted
  plus a payload_preview); history.get returns it in full. Both tools return the
  same record shape.
- A full page carries next_cursor: pass it back as the argument named by
  next_cursor_param (before when descending, after when ascending) to continue
  in the same direction. A short page is the end of the walk. before and after
  also work as explicit anchors — set both to read the window between them.
- The store is append-only and live. Don't page through a whole history you only
  cursor-checked once.`

// readmeText is the guide plus the worker's list defaults.
func (w *Worker) readmeText() string {
	return fmt.Sprintf("%s\n\n## Current\n\n- list default: %d events/page, %d bytes/item\n",
		historyReadme, w.maxListEvents, w.maxListItemBytes)
}

// ── history.list ──

// listItem is one event as history.list and history.get both return it: the same
// field names, and the payload as an object. The only difference between the two
// tools is the per-item budget — a listing omits a payload that does not fit
// (payload_omitted + payload_preview) instead of handing back a half-cut JSON
// string no caller could parse.
type listItem struct {
	ID         string   `json:"id"`
	Type       string   `json:"type"`
	Worker     string   `json:"worker"`
	Target     string   `json:"target,omitempty"`
	Recipients []string `json:"recipients,omitempty"`
	TS         int64    `json:"ts"`
	TraceID    string   `json:"trace_id,omitempty"`
	RequestID  string   `json:"request_id,omitempty"`
	Async      bool     `json:"async,omitempty"`
	// Payload is the event's payload AS AN OBJECT, identical in history.list and
	// history.get, so one piece of caller code reads both. When it does not fit
	// the per-item budget it is absent (never a half-cut JSON string, which no
	// caller could parse) and PayloadOmitted marks it; PayloadPreview carries the
	// leading bytes for recognition only.
	Payload        map[string]any `json:"payload,omitempty"`
	PayloadOmitted bool           `json:"payload_omitted,omitempty"`
	PayloadPreview string         `json:"payload_preview,omitempty"`
}

func (w *Worker) handleList(tc baseworker.ToolCall) {
	opts, err := w.listOpts(tc.Args)
	if err != nil {
		w.ReplyFailed(tc.CallerID, tc.CallID, err.Error(), tc.TraceID)
		return
	}
	workerID := "*"
	if wid, _ := tc.Args["worker"].(string); wid != "" && wid != "*" {
		workerID = wid
		opts.WorkerIDs = []string{wid}
		opts.WorkerRoles = roleToStore(tc.Args["role"])
	}

	events, err := w.store.List(context.Background(), workerID, opts)
	if err != nil {
		w.ReplyFailed(tc.CallerID, tc.CallID, fmt.Sprintf("history.list: %v", err), tc.TraceID)
		return
	}

	// Per-call truncation control: max_bytes overrides the worker default;
	// truncate=false disables the cap entirely (full payloads in the listing).
	capBytes := w.maxListItemBytes
	truncate := true
	if mb := baseworker.ArgInt(tc.Args, "max_bytes", -1); mb >= 0 {
		capBytes = mb
	}
	if v, ok := tc.Args["truncate"].(bool); ok {
		truncate = v
	}

	type result struct {
		Count           int        `json:"count"`
		PayloadOmitted  bool       `json:"payload_omitted,omitempty"`
		Events          []listItem `json:"events"`
		NextCursor      string     `json:"next_cursor,omitempty"`
		NextCursorParam string     `json:"next_cursor_param,omitempty"`
	}
	res := result{Events: make([]listItem, 0, len(events))}
	var anyOmitted bool
	for _, e := range events {
		item, omitted := w.trim(e, capBytes, !truncate)
		if omitted {
			anyOmitted = true
		}
		res.Events = append(res.Events, item)
	}
	res.Count = len(res.Events)
	res.PayloadOmitted = anyOmitted

	// A full page may have more behind it. The cursor is the LAST event in
	// traversal order — the one the next page must start past — and the argument
	// to hand it back as is the anchor that continues in the same direction:
	// desc walks backwards (before), ascending walks forwards (after). A short
	// page ends the walk, so it carries no cursor.
	if res.Count > 0 && res.Count == opts.Limit {
		res.NextCursor = res.Events[res.Count-1].ID
		res.NextCursorParam = "after"
		if opts.Desc {
			res.NextCursorParam = "before"
		}
	}

	w.ReplyCompleted(tc.CallerID, tc.CallID, res, tc.TraceID)
	log.Printf("[history %s] history.list → %d events (caller=%s)", w.ID(), res.Count, tc.CallerID)
}

// listOpts builds the store query opts for a history.list invocation, mapping
// the tool args onto event.QueryOpts. `desc` defaults open (true): a listing is
// a display view, newest first. result is that reason workers paging through a
// worker's history get the most recent activity.
func (w *Worker) listOpts(args map[string]any) (event.QueryOpts, error) {
	opts := event.QueryOpts{
		Desc:  true,
		Limit: baseworker.ArgInt(args, "limit", w.maxListEvents),
		// Milliseconds, like every timestamp in the domain. The argument is a
		// model's number, though, and a model reading `date +%s` hands over
		// seconds: normalize lifts those instead of filtering the page empty.
		Since:   event.NormalizeTimestamp(int64(baseworker.ArgInt(args, "since", 0))),
		TraceID: baseworker.ArgString(args, "trace_id"),
	}
	if v, ok := args["desc"].(bool); ok {
		opts.Desc = v
	}
	if rid := baseworker.ArgString(args, "request_id"); rid != "" {
		opts.RequestID = rid
	}
	// Pagination anchors. Both are ids, and the store compares by insertion
	// order, so they compose with Desc: before+desc walks backwards, after+asc
	// walks forwards. Setting both narrows to a window between them.
	if before := baseworker.ArgString(args, "before"); before != "" {
		opts.BeforeID = before
	}
	if after := baseworker.ArgString(args, "after"); after != "" {
		opts.AfterID = after
	}
	// Event-type filter: one list, passed to the store so filtering happens at
	// query time. ArgStrings takes a string or an array, which is why there is no
	// separate single-type shorthand to keep in sync.
	if types := baseworker.ArgStrings(args, "types"); len(types) > 0 {
		opts.Types = types
	}
	if opts.Limit <= 0 || opts.Limit > w.maxListEvents {
		opts.Limit = w.maxListEvents
	}
	return opts, nil
}

// trim renders one event as a listItem. includePayload=false applies the
// per-item budget: a payload that fits comes back as the object, one that does
// not is omitted and previewed. includePayload=true (history.get, and
// truncate=false) always carries the whole object. Returns whether the payload
// was omitted.
func (w *Worker) trim(e event.Event, capBytes int, includePayload bool) (listItem, bool) {
	item := listItem{
		ID:         e.ID,
		Type:       string(e.Type),
		Worker:     e.WorkerId,
		Target:     e.TargetWorkerID,
		Recipients: e.Recipients,
		TS:         e.Timestamp,
		TraceID:    e.TraceID,
		RequestID:  e.RequestId,
		Async:      e.Async,
	}
	if includePayload {
		item.Payload = e.Payload
		return item, false
	}

	raw, err := json.Marshal(e.Payload)
	if err != nil || raw == nil {
		raw = []byte("null")
	}
	if len(raw) <= capBytes {
		item.Payload = e.Payload
		return item, false
	}
	// Too big for this page: omit the payload entirely rather than cutting the
	// JSON text (a half object is parseable by nothing). The preview is for
	// recognising the event; history.get returns the real thing.
	item.PayloadOmitted = true
	keep, _ := helper.TruncateRunes(string(raw), capBytes)
	item.PayloadPreview = keep + " …"
	return item, true
}

// ── history.get ──

func (w *Worker) handleGet(tc baseworker.ToolCall) {
	id := baseworker.ArgString(tc.Args, "id")
	req := baseworker.ArgString(tc.Args, "request_id")

	ctx := context.Background()
	var events []event.Event

	switch {
	case id != "":
		evt, found, err := w.store.Get(ctx, id)
		if err != nil {
			w.ReplyFailed(tc.CallerID, tc.CallID, fmt.Sprintf("history.get: %v", err), tc.TraceID)
			return
		}
		if !found {
			w.ReplyFailed(tc.CallerID, tc.CallID, fmt.Sprintf("history.get: no event with id %q", id), tc.TraceID)
			return
		}
		events = []event.Event{evt}
	case req != "":
		var err error
		events, err = w.store.List(ctx, "*", event.QueryOpts{RequestID: req})
		if err != nil {
			w.ReplyFailed(tc.CallerID, tc.CallID, fmt.Sprintf("history.get: %v", err), tc.TraceID)
			return
		}
		if len(events) == 0 {
			w.ReplyFailed(tc.CallerID, tc.CallID, fmt.Sprintf("history.get: no events carry request_id %q", req), tc.TraceID)
			return
		}
	default:
		w.ReplyFailed(tc.CallerID, tc.CallID, "history.get requires 'id' (one event) or 'request_id' (a request→response pair)", tc.TraceID)
		return
	}

	// Full detail, in the SAME item shape history.list returns: same field names,
	// same payload type (an object), only without the per-item budget. A caller
	// can therefore read both replies with one piece of code.
	items := make([]listItem, 0, len(events))
	for _, e := range events {
		item, _ := w.trim(e, 0, true)
		items = append(items, item)
	}
	w.ReplyCompleted(tc.CallerID, tc.CallID, items, tc.TraceID)
	log.Printf("[history %s] history.get → %d event(s) (caller=%s)", w.ID(), len(events), tc.CallerID)
}

// roleToStore maps a history.list "role" arg to the store role filter. "sent" /
// "received" translate directly; anything else (empty etc.) means both.
func roleToStore(v any) []string {
	switch r, _ := v.(string); r {
	case event.RoleSent:
		return []string{event.RoleSent}
	case event.RoleReceived:
		return []string{event.RoleReceived}
	}
	return nil
}

// Shutdown implements worker.ManagedWorker by delegating to Stop. This worker
// has no additional tracked outbound tasks yet; reason-family workers
// override Shutdown with their full drain sequence.
func (w *Worker) Shutdown(context.Context) error { return w.Stop() }
