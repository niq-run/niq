// Package directory implements the DirectoryWorker — a single, read-only
// worker that serves the fleet roster with one tool: search (the roster, or a
// keyword filter over it). It does not serve capability contracts: a caller
// that wants one asks the worker itself with worker.discover.
//
// It has NO lifecycle authority: it only LEARNS from the bus. Every worker's
// worker.ready announcement (including third-party workers connecting directly,
// not just ones the host spawned) is collected into a directory, and
// worker.gone removes a departed one. On start it sends a worker.health request so
// workers that started before it subscribed answer with a directed ready.
// Rationale for a dedicated worker rather than hanging the roster off the host:
// giving host a list tool would let a reason worker misread host as being able
// to suspend arbitrary workers (it only manages self-hosted ones) or as knowing
// only what it spawned. Directory is a neutral, permission-free observer with
// no lifecycle surface.
package directory

import (
	"context"
	"fmt"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"log"
	"sort"
	"strings"
	"sync"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// Record is one worker entry in a roster source.
type Record struct {
	WorkerID    string
	Type        string
	Description string
	State       string
}

// RosterSource is a read-only roster backend. When configured, DirectoryWorker
// serves search from it instead of accumulating its own map from worker.ready/
// worker.gone events. In standalone this is backed by the local DirectoryRegistry.
type RosterSource interface {
	Roster() []Record
}

// Config holds the construction inputs for a directory worker.
type Config struct {
	ID     string
	Events coreworker.Outbox
	// Roster, when non-nil, is the authoritative read-only roster source.
	Roster RosterSource
	// Params is the declaration's raw construction params, read only for the
	// readme customization (params.readme / readme_append and {{key}} placeholders).
	Params map[string]any
}

// workerRecord is one worker's presence learned from worker.ready: its type
// and self-description. Contracts are not cached here — ask the worker.
type workerRecord struct {
	Type        string `json:"type"`
	Description string `json:"description,omitempty"`
}

// DirectoryWorker serves search from a directory it builds by collecting
// worker.ready / worker.gone on the bus.
type DirectoryWorker struct {
	baseworker.BaseWorker
	params        map[string]any // declaration params, for the readme customization
	roster        RosterSource
	started       bool
	cancel        context.CancelFunc
	mu            sync.Mutex
	dirMu         sync.Mutex
	workers       map[string]workerRecord
	healthProbeID string // request id of the startup health probe
}

// Directory tool — its own event type (see the request-response
// convention on the bus).
const (
	// TypeSearch answers both "who is here" and "which one do I mean": with no
	// query it is the roster, with a query it is a keyword search over ids,
	// types and descriptions. One event rather than a list/search pair because
	// the two differ only in whether a filter was supplied, not in what they
	// can return.
	TypeSearch event.EventType = "search"
)

// New creates a directory worker.
func New(cfg Config) *DirectoryWorker {
	id := cfg.ID
	if id == "" {
		id = "directory"
	}
	w := &DirectoryWorker{
		BaseWorker: baseworker.NewBaseWorker(id, cfg.Events),
		params:     cfg.Params,
		roster:     cfg.Roster,
		workers:    make(map[string]workerRecord),
	}
	w.SetPresence(baseworker.Presence{
		Type:        "directory",
		Description: "Fleet roster: search workers by id, type, or description. Ask a worker itself for its contract.",
	})
	w.registerExtensions()
	return w
}

// Start begins the event loop, announces the directory worker, and broadcasts
// a worker.health REQUEST so every already-online worker answers with a
// directed request.completed carrying its presence — otherwise workers that
// announced before this one subscribed would be invisible. Workers that start
// later announce at their own start (we subscribe to worker.ready).
func (w *DirectoryWorker) Start(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.started {
		return fmt.Errorf("directory %s: already started", w.ID())
	}

	runCtx, cancelFn := context.WithCancel(ctx)
	w.cancel = cancelFn

	// Health is a request: give it an id before the watch loop starts, so a
	// reply can be matched. The id is the event id (UUIDv7), unique per start.
	// It also discovers legacy/external workers that announced before this
	// directory started; roster-backed internal workers rely on the Directory.
	probe := event.New(event.TypeWorkerHealth, w.ID(), map[string]any{})
	probe.RequestId = probe.ID
	probe.ExcludeWorkerID = w.ID()
	probe.Transient = true // presence: live-only, not durable history
	w.healthProbeID = probe.ID

	inbox, err := w.OpenInbox(runCtx)
	if err != nil {
		cancelFn()
		return err
	}
	go w.watch(runCtx, inbox)
	w.AnnounceReady()
	w.rememberSelf()
	if err := w.Events.Broadcast(context.Background(), probe); err != nil {
		log.Printf("[directory %s] health probe failed: %v", w.ID(), err)
	}

	w.started = true
	log.Printf("[directory %s] started", w.ID())
	return nil
}

// Stop terminates the worker.
func (w *DirectoryWorker) Stop() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.started {
		return nil
	}
	w.cancel()
	w.cancel = nil
	w.started = false
	w.CloseInbox()
	return nil
}

// Snapshot/Restore: the directory is rebuilt from the bus on start, so nothing
// durable needs persisting.
func (w *DirectoryWorker) Snapshot() ([]byte, error) { return nil, nil }
func (w *DirectoryWorker) Restore([]byte) error      { return nil }

func (w *DirectoryWorker) watch(ctx context.Context, inbox *baseworker.Inbox) {
	w.ServeInbox(ctx, inbox, func(_ context.Context, evt event.Event) { w.process(evt) })
}

func (w *DirectoryWorker) process(evt event.Event) {
	switch evt.Type {
	case event.TypeWorkerReady:
		w.rememberPresence(evt)
	case event.TypeRequestCompleted:
		// The health probe's answers: one request.completed per responder.
		if evt.RequestId == w.healthProbeID {
			w.rememberPresence(evt)
		}
	case event.TypeWorkerGone:
		// A gone notice about this worker would be a mistake: the directory is
		// always in its own roster.
		if evt.WorkerId != "" && evt.WorkerId != w.ID() {
			w.dirMu.Lock()
			delete(w.workers, evt.WorkerId)
			w.dirMu.Unlock()
		}
	default:
		if !w.DispatchExtension(evt) {
			log.Printf("[directory %s] no extension for event %s", w.ID(), evt.Type)
		}
	}
}

// rememberSelf records this worker in its own roster. Peers learn the directory
// from its ready broadcast, which excludes the sender — so without this entry a
// caller asking "who is here" would not find the one worker it is already
// talking to.
func (w *DirectoryWorker) rememberSelf() {
	p := w.PresenceInfo()
	w.dirMu.Lock()
	w.workers[w.ID()] = workerRecord{Type: p.Type, Description: p.Description}
	w.dirMu.Unlock()
}

// rememberPresence records (or replaces) a worker in the directory from its
// presence. The proactive ready broadcast and the request.completed answer to
// the health probe both carry {type, description}, so they share this parser.
// This worker itself is ignored (its ready broadcast excludes it; rememberSelf
// covers it).
func (w *DirectoryWorker) rememberPresence(evt event.Event) {
	id := evt.WorkerId
	if id == "" || id == w.ID() {
		return
	}
	rec := workerRecord{}
	if typ, _ := evt.Payload["type"].(string); typ != "" {
		rec.Type = typ
	}
	rec.Description, _ = evt.Payload["description"].(string)
	w.dirMu.Lock()
	w.workers[id] = rec
	w.dirMu.Unlock()
	log.Printf("[directory %s] learned %s (%s)", w.ID(), id, rec.Type)
}

// registerExtensions binds the directory tool.
func (w *DirectoryWorker) registerExtensions() {
	obj := func(props map[string]any) map[string]any {
		return map[string]any{"type": "object", "properties": props}
	}

	w.RegisterReadme(
		"Read this worker's usage guide: the fleet roster, its search tool, and how to use them.",
		w.readmeText, w.params)

	w.Register(baseworker.Extension{
		Event: TypeSearch,
		Response: obj(map[string]any{
			"query": map[string]any{"type": "string"},
			"total": map[string]any{"type": "number", "description": "matches before the limit is applied"},
			"workers": map[string]any{"type": "array",
				"items": obj(map[string]any{
					"worker_id": map[string]any{"type": "string"},
					"type":      map[string]any{"type": "string"},
					"matched":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "where the query matched (absent for the unfiltered roster)"},
				})},
		}),
		Description: "Look up workers on the bus. With no query it is the roster: every worker as worker_id + type — the cheap answer to who exists, including peer reason workers and third-party workers that connected directly. With a query it is a keyword search over ids, types, and descriptions (case-insensitive; every whitespace-separated term must match somewhere). Hits are slim — id, type, where it matched — so read the candidate's worker.readme or ask it worker.discover for its contract. Peer reason workers are listed but are NOT callable tools; reach them with message.",
		Parameters: obj(map[string]any{
			"query": map[string]any{"type": "string",
				"description": "Optional keywords, e.g. \"fish\", \"web search\". Omit for the full roster."},
			"limit": map[string]any{"type": "integer",
				"description": "Max hits when a query is given (default 20, max 100); ignored for the roster. The response's total counts all matches."},
			"types": map[string]any{"type": "array", "items": map[string]any{"type": "string"},
				"description": "Only workers of these types (e.g. [\"workspace\", \"program\"]). Case-insensitive; combines with exclude_types."},
			"exclude_types": map[string]any{"type": "array", "items": map[string]any{"type": "string"},
				"description": "Drop workers of these types (e.g. [\"reason\"]). Useful when looking for a capability and the other thinkers are noise."},
		}),
	}, func(evt event.Event) {
		tc := baseworker.ParseToolCall(evt)
		w.handleSearch(evt, tc)
	})

	w.registerNotes()
}

// directoryReadme is the agent-facing usage guide returned by worker.readme.
const directoryReadme = `# directory — fleet roster

This worker is a read-only roster view. In standalone it reads the local Directory
registry; without a roster backend it falls back to learning from worker.ready and
worker.gone broadcasts. It has no lifecycle authority.

## Tools

- search { query?, limit? } — no query: the roster (worker_id + type only).
  With a query: keyword search over worker ids, types and descriptions —
  case-insensitive, every whitespace-separated term must match somewhere. Hits
  are slim (id, type, where it matched).

## How to use

1. search { query } — recall a worker by what it does when you do not know its
   id; search {} returns the whole roster.
2. worker.readme on a candidate — read what it is responsible for and what it
   has recently been working on.
3. worker.discover on a candidate — no arguments for its capability index,
   {"cap": ["<event>", ...]} for the named capabilities and their notes.

## Notes

- Search covers presence only (id, type, description). A worker's readme is NOT
  searched — read it with worker.readme once you have a shortlist.
- Peer reason workers appear in the roster but are NOT callable tools; reach
  them with message.
- The roster is rebuilt from the bus at start; it is never persisted. This
  worker is in its own roster too, so "who is here" includes the directory.`

// readmeText is the guide plus the number of workers currently in the roster.
func (w *DirectoryWorker) readmeText() string {
	n := len(w.rosterSnapshot())
	return fmt.Sprintf("%s\n\n## Current\n\n- workers known: %d\n", directoryReadme, n)
}

// rosterSnapshot returns the current roster view. A configured RosterSource is
// authoritative (standalone DirectoryRegistry); otherwise the worker falls back
// to presence learned from worker.ready/gone on the bus.
func (w *DirectoryWorker) rosterSnapshot() map[string]workerRecord {
	w.dirMu.Lock()
	observed := make(map[string]workerRecord, len(w.workers))
	for id, rec := range w.workers {
		observed[id] = rec
	}
	w.dirMu.Unlock()
	if w.roster == nil {
		return observed
	}
	// The roster source is authoritative for every id it knows: active entries
	// are included, inactive/archived entries are hidden even if a stale ready
	// was observed. Bus-observed entries fill the gap for legacy external
	// workers that do not yet have a local Directory activation.
	out := make(map[string]workerRecord, len(observed))
	for id, rec := range observed {
		out[id] = rec
	}
	for _, rec := range w.roster.Roster() {
		if rec.State == "active" || rec.State == "running" {
			out[rec.WorkerID] = workerRecord{Type: rec.Type, Description: rec.Description}
		} else {
			delete(out, rec.WorkerID)
		}
	}
	return out
}

// handleSearch answers both "who is here" and "which one do I mean". With no
// query it returns the whole roster (worker_id + type); with a query it narrows
// by presence (id/type/description). One event instead of a list/search pair:
// the two differ only in whether a filter was supplied, and neither carries a
// contract — the worker itself answers that with worker.discover.
func (w *DirectoryWorker) handleSearch(evt event.Event, tc baseworker.ToolCall) {
	query := strings.TrimSpace(baseworker.ArgString(tc.Args, "query"))
	allowType := typeFilter(tc.Args)

	if query == "" {
		snapshot := w.rosterSnapshot()
		roster := make([]searchHit, 0, len(snapshot))
		for id, rec := range snapshot {
			if !allowType(rec.Type) {
				continue
			}
			roster = append(roster, searchHit{WorkerID: id, Type: rec.Type})
		}
		sort.Slice(roster, func(i, j int) bool { return roster[i].WorkerID < roster[j].WorkerID })

		w.ReplyCompleted(evt.WorkerId, tc.CallID, map[string]any{
			"query":   "",
			"total":   len(roster),
			"workers": roster,
		}, tc.TraceID)
		log.Printf("[directory %s] search (roster) → %d worker(s)", w.ID(), len(roster))
		return
	}

	lowerQuery := strings.ToLower(query)
	terms := strings.Fields(lowerQuery)
	limit := baseworker.ArgInt(tc.Args, "limit", 20)
	if limit <= 0 {
		limit = 20
	} else if limit > 100 {
		limit = 100
	}

	snapshot := w.rosterSnapshot()
	hits := make([]searchHit, 0)
	for id, rec := range snapshot {
		if !allowType(rec.Type) {
			continue
		}
		if hit, ok := matchWorker(id, rec, terms, lowerQuery); ok {
			hits = append(hits, hit)
		}
	}

	total := len(hits)
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].WorkerID < hits[j].WorkerID
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	w.ReplyCompleted(evt.WorkerId, tc.CallID, map[string]any{
		"query":   query,
		"total":   total,
		"workers": hits,
	}, tc.TraceID)
	log.Printf("[directory %s] search %q → %d/%d hit(s)", w.ID(), query, len(hits), total)
}

// typeFilter builds the predicate behind search's "types" / "exclude_types"
// arguments: an include list (empty = any) minus an exclude list. Matching is
// case-insensitive, and an excluded type always wins over an included one so the
// two arguments compose predictably.
func typeFilter(args map[string]any) func(string) bool {
	include := make(map[string]bool)
	for _, t := range baseworker.ArgStrings(args, "types") {
		include[strings.ToLower(strings.TrimSpace(t))] = true
	}
	exclude := make(map[string]bool)
	for _, t := range baseworker.ArgStrings(args, "exclude_types") {
		exclude[strings.ToLower(strings.TrimSpace(t))] = true
	}
	return func(workerType string) bool {
		t := strings.ToLower(workerType)
		if exclude[t] {
			return false
		}
		if len(include) > 0 && !include[t] {
			return false
		}
		return true
	}
}

// searchHit is one slim search result: the identity plus the fields the query
// matched, so the caller can tell why it surfaced without a second call.
// score is ranking-only and never serialized.
type searchHit struct {
	WorkerID string   `json:"worker_id"`
	Type     string   `json:"type"`
	Matched  []string `json:"matched,omitempty"`
	score    int
}

// matchWorker reports whether every term occurs somewhere in the worker's
// presence and, if so, the slim hit. matched lists at most 5 labels (id, type,
// description) so a broad keyword cannot bloat the result.
func matchWorker(id string, rec workerRecord, terms []string, lowerQuery string) (searchHit, bool) {
	type field struct{ label, text string }
	lid := strings.ToLower(id)
	fields := make([]field, 0, 3)
	fields = append(fields, field{"id", lid})
	if ltype := strings.ToLower(rec.Type); ltype != "" {
		fields = append(fields, field{"type", ltype})
	}
	if desc := strings.ToLower(rec.Description); desc != "" {
		fields = append(fields, field{"description", desc})
	}

	matched := make([]string, 0, 3)
	seen := make(map[string]bool, 3)
	for _, term := range terms {
		found := false
		for _, f := range fields {
			if !strings.Contains(f.text, term) {
				continue
			}
			found = true
			if !seen[f.label] && len(matched) < 5 {
				seen[f.label] = true
				matched = append(matched, f.label)
			}
		}
		if !found {
			return searchHit{}, false
		}
	}

	score := 0
	switch {
	case lid == lowerQuery:
		score += 100
	case strings.HasPrefix(lid, lowerQuery):
		score += 40
	case strings.Contains(lid, lowerQuery):
		score += 20
	}
	if strings.Contains(strings.ToLower(rec.Type), lowerQuery) {
		score += 10
	}
	if strings.Contains(strings.ToLower(rec.Description), lowerQuery) {
		score += 2
	}
	score += 2 * len(matched)
	return searchHit{WorkerID: id, Type: rec.Type, Matched: matched, score: score}, true
}

// stringField reads a string field from a decoded watch/publishes entry.
func stringField(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

// Shutdown implements worker.ManagedWorker by delegating to Stop. This worker
// has no additional tracked outbound tasks yet; reason-family workers
// override Shutdown with their full drain sequence.
func (w *DirectoryWorker) Shutdown(context.Context) error { return w.Stop() }
