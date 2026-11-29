package baseworker

// Capability catalogue: the peer-facing view of the extension registry, rendered
// by worker.discover in three progressive levels.
//
//	discover()                    → index:    {event, desc}
//	discover({"detail": true})    → full:     index + parameters/response
//	discover({"cap": "<event>"})  → detail:   one entry + parameters/response + notes
//
// All three reuse one envelope: worker_id / type / publishes / detail /
// responds_to, where responds_to is always an array of entries. The difference
// is which fields each entry carries and whether the list is filtered to one
// capability. A worker can attach optional prose (examples, caveats, a longer
// explanation) to any capability with RegisterCapabilityNotes; it appears as
// "notes" only in the per-capability mode, so the index stays small.

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/niq-run/niq/core/itfs/event"
)

// CapabilityNoteFunc renders optional prose for one capability. params is the
// request's selector (discover {"cap": ..., "params": {...}}) so a worker can
// return a more specific note, mirroring the retired worker.help selector. An empty
// return means "no note": the capability entry stands on its declared schema.
type CapabilityNoteFunc func(params map[string]any) string

// capabilityNotes holds the per-capability note table behind a pointer so
// BaseWorker stays copyable by value and copies share one table. It is separate
// from the extension registry because notes are documentation attached to an
// existing capability, not an event a worker serves.
type capabilityNotes struct {
	mu    sync.RWMutex
	notes map[event.EventType]CapabilityNoteFunc
}

// RegisterCapabilityNotes installs optional per-capability prose, rendered by
// discover({"cap": "<event>"}) as "notes". It does NOT register an event: notes
// attach to capabilities the worker already serves. Safe at any time; a later
// call merges its entries, replacing any note already registered for the same
// event. A nil function removes that event's note.
func (w *BaseWorker) RegisterCapabilityNotes(notes map[event.EventType]CapabilityNoteFunc) {
	if w.notes == nil {
		w.notes = &capabilityNotes{notes: make(map[event.EventType]CapabilityNoteFunc)}
	}
	w.notes.mu.Lock()
	defer w.notes.mu.Unlock()
	if w.notes.notes == nil {
		w.notes.notes = make(map[event.EventType]CapabilityNoteFunc)
	}
	for evt, fn := range notes {
		if fn == nil {
			delete(w.notes.notes, evt)
			continue
		}
		w.notes.notes[evt] = fn
	}
}

// noteFor renders the note attached to one capability, if any. The function is
// read under the lock but invoked outside it: a note may consult worker state.
func (w *BaseWorker) noteFor(evt event.EventType, params map[string]any) string {
	if w.notes == nil {
		return ""
	}
	w.notes.mu.RLock()
	fn := w.notes.notes[evt]
	w.notes.mu.RUnlock()
	if fn == nil {
		return ""
	}
	return strings.TrimSpace(fn(params))
}

// visibleExtensions returns the extensions a caller may see, sorted by event
// type so every discover rendering is byte-stable across calls.
func visibleExtensions(exts []Extension, includeInternal bool) []Extension {
	out := make([]Extension, 0, len(exts))
	for _, ext := range exts {
		if ext.Internal && !includeInternal {
			continue
		}
		out = append(out, ext)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Event < out[j].Event })
	return out
}

func visibleEventNames(exts []Extension, includeInternal bool) []string {
	visible := visibleExtensions(exts, includeInternal)
	names := make([]string, 0, len(visible))
	for _, ext := range visible {
		names = append(names, string(ext.Event))
	}
	return names
}

// CapabilityIndex renders the thin list: one {event, desc} per peer-visible
// capability, no schemas. It is the default discover answer, so the model can
// see what exists without paying for every parameter and reply schema.
func (w *BaseWorker) CapabilityIndex() []map[string]any {
	visible := visibleExtensions(w.Extensions(), false)
	out := make([]map[string]any, 0, len(visible))
	for _, e := range visible {
		out = append(out, map[string]any{"event": string(e.Event), "desc": e.Description})
	}
	return out
}

// capabilityEntries renders the full list: every peer-visible capability with
// its request parameters and reply schema when declared.
func (w *BaseWorker) capabilityEntries() []map[string]any {
	visible := visibleExtensions(w.Extensions(), false)
	out := make([]map[string]any, 0, len(visible))
	for _, e := range visible {
		out = append(out, capabilityEntry(e))
	}
	return out
}

// CapabilityDetail renders one peer-visible capability, with its note when a
// RegisterCapabilityNotes entry matches. ok=false means the worker does not
// serve that capability (or it is Internal).
func (w *BaseWorker) CapabilityDetail(name string, params map[string]any) (map[string]any, bool) {
	name = strings.TrimSpace(name)
	for _, e := range visibleExtensions(w.Extensions(), false) {
		if string(e.Event) != name {
			continue
		}
		entry := capabilityEntry(e)
		if note := w.noteFor(e.Event, params); note != "" {
			entry["notes"] = note
		}
		return entry, true
	}
	return nil, false
}

func capabilityEntry(e Extension) map[string]any {
	entry := map[string]any{"event": string(e.Event), "desc": e.Description}
	if len(e.Parameters) > 0 {
		entry["parameters"] = e.Parameters
	}
	if len(e.Response) > 0 {
		entry["response"] = e.Response
	}
	return entry
}

// WatchEntries renders the full peer-facing capability list. Kept as the
// historical name used by callers that want the unfiltered catalogue (help
// indexes, tests); discover's own rendering goes through renderDiscover.
func (w *BaseWorker) WatchEntries(includeInternal bool) []map[string]any {
	visible := visibleExtensions(w.Extensions(), includeInternal)
	out := make([]map[string]any, 0, len(visible))
	for _, e := range visible {
		out = append(out, capabilityEntry(e))
	}
	return out
}

// Contract renders the full capability contract (discover with detail:true). It
// is live and uncached: every call reads the registry.
func (w *BaseWorker) Contract() map[string]any {
	return w.discoverPayload(true, "", w.capabilityEntries())
}

// renderDiscover builds the answer for a directed worker.discover. args is the
// request payload: {"detail": true} asks for schemas, {"cap": "<event>"} asks
// for one capability (plus its note), and an empty object asks for the index.
func (w *BaseWorker) renderDiscover(args map[string]any) (map[string]any, error) {
	if args == nil {
		args = map[string]any{}
	}
	detail, _ := args["detail"].(bool)
	name := strings.TrimSpace(ArgString(args, "cap"))
	if name != "" {
		params, _ := args["params"].(map[string]any)
		entry, ok := w.CapabilityDetail(name, params)
		if !ok {
			return nil, fmt.Errorf("%s does not serve capability %q; it serves: %s",
				w.ID(), name, w.servedNamesForError())
		}
		return w.discoverPayload(true, name, []map[string]any{entry}), nil
	}
	if detail {
		return w.discoverPayload(true, "", w.capabilityEntries()), nil
	}
	return w.discoverPayload(false, "", w.CapabilityIndex()), nil
}

func (w *BaseWorker) discoverPayload(detail bool, capName string, entries []map[string]any) map[string]any {
	p := w.presenceSnapshot()
	if entries == nil {
		entries = []map[string]any{}
	}
	publishes := p.Publishes
	if publishes == nil {
		publishes = []map[string]any{}
	}
	out := map[string]any{
		"worker_id":   w.ID(),
		"type":        p.Type,
		"responds_to": entries,
		"publishes":   publishes,
		"detail":      detail,
	}
	if capName != "" {
		out["cap"] = capName
	}
	return out
}

// servedNamesForError names what the worker does serve, capped so a failure
// reply stays a pointer rather than a catalogue.
func (w *BaseWorker) servedNamesForError() string {
	names := visibleEventNames(w.Extensions(), false)
	if len(names) == 0 {
		return "(none)"
	}
	if len(names) > maxServedEventsInError {
		names = append(names[:maxServedEventsInError:maxServedEventsInError], "…")
	}
	return strings.Join(names, ", ")
}
