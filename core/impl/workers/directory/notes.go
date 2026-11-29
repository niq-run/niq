package directory

import (
	"github.com/niq-run/niq/core/impl/baseworker"
	"github.com/niq-run/niq/core/itfs/event"
)

// registerNotes attaches the optional prose that discover({"cap": "search"})
// renders as "notes". The guide carries what the single-line tool description
// cannot — the two modes of search and how the type filters compose.
func (w *DirectoryWorker) registerNotes() {
	w.RegisterCapabilityNotes(map[event.EventType]baseworker.CapabilityNoteFunc{
		TypeSearch: staticNote(searchHelp),
	})
}

// staticNote adapts a fixed guide to a CapabilityNoteFunc.
func staticNote(text string) baseworker.CapabilityNoteFunc {
	return func(map[string]any) string { return text }
}

const searchHelp = `# search

The entry point to everyone else: this worker's whole business is telling you
who exists. One event, two modes, chosen by whether you pass a query.

## Mode 1 — the roster (no query)

` + "`" + `json
{"types": ["workspace", "program"]}
` + "`" + `


Every worker on the bus as worker_id + type, sorted by id. No schemas, no
descriptions — this is the cheap answer to "who is here", including peer reason
workers and this worker itself.

## Mode 2 — a keyword search (query given)

` + "`" + `json
{"query": "web search", "limit": 10}
` + "`" + `


Case-insensitive search over worker ids, types, and descriptions. Every
whitespace-separated term must match somewhere, so more terms narrow the
result. Hits are slim — id, type, and where it matched — and the matched field
tells you WHY a worker surfaced.

## Arguments

- query — keywords. Omit for the roster.
- limit — max hits, query mode only (default 20, max 100). Ignored for the
  roster: the roster is never truncated, it is already minimal.
- types — only these worker types, e.g. ["workspace"]. Empty means any.
- exclude_types — drop these types, e.g. ["reason", "coding"] when you are
  looking for a capability and the other thinkers are noise.

types and exclude_types combine, and exclusion wins: a type in both lists is
dropped. Matching is case-insensitive either way.

## Reply

{query, total, workers[]}. total counts every match before limit; workers[] is
the page. query is "" and matched is absent in roster mode.

## After search

Search results are pointers, not contracts. Read the candidate's worker.readme
to learn what it is for, then ask the worker itself with worker.discover:
no arguments for its capability index, {"detail": true} for every schema, or
{"cap": "<event>"} for one capability's schema and guide.
`
