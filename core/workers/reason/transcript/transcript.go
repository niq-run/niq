// Package transcript is the context-construction core of a reasoning worker:
// the Transcript interface and the sealed TranscriptPatch algebra (the inputs
// that fold into it), plus the default AccumulateTranscript implementation in
// transcript_accumulate.go. This file is the interface plus the patch variants
// and the tool-pairing invariant that constrains them.
package transcript

import (
	"time"

	"github.com/niq-run/niq/core/itfs/llm"
)

// Transcript is the working "notes" of a reasoning worker: a self-synchronized
// data structure that folds lifecycle facts (TranscriptPatch) into a working
// transcript and renders it into LLM messages per reasoning round.
//
// It is concurrency-safe by itself: a caller that must rewrite the transcript
// over a long, off-transcript computation (an LLM summary) takes a Fork — a
// plain read-only snapshot — computes freely without holding any lock, then
// FoldHead to replace the *stable* prefix with the digest it produced. The live
// transcript keeps accepting Apply while the forked computation runs, and a
// live fork changes nothing about how Apply behaves.
//
// "Stable" is the only boundary that matters, and it is a fact, not a policy:
// a message is stable when no later Apply can change it. Within the sealed
// patch algebra only two writes are ever owed against existing history — an
// in-flight round inserting its output at the cursor it was built from, and a
// tool result replacing a [pending] placeholder. Everything else appends. The
// stable prefix therefore ends at the earliest of those two positions, and
// FoldHead refuses to cut past it.
//
// Design invariants:
//   - Each method acquires and releases its lock internally; methods never
//     call back into the worker (so an external caller can never hold the
//     transcript lock while acquiring another lock — the lock lifetime is
//     bounded by a single method call).
//   - The transcript is a projection of the fact layer (the event store), not
//     the worker's identity. Operations transform the projection; facts remain.
//   - Inputs are sealed, data-only variants: the worker translates its
//     lifecycle into these variants.
//   - Render is an identity projection of the state: the system prompt comes
//     from the worker's programs (not here); the transcript renders only
//     messages, verbatim. Prefix stability (prompt cache) holds because
//     messages only append, and rewrites happen only via FoldHead.
//
// The interface is evolving: a single implementation (Accumulate) for now.
type Transcript interface {
	// Apply folds one lifecycle fact into the transcript. It always takes
	// effect, in arrival order; a live fork changes nothing about that.
	Apply(input TranscriptPatch)

	// Render returns the message list for the next LLM round. The returned
	// slice is a copy and must not be mutated.
	Render() []llm.Message

	// Snapshot returns the message list together with the cursor (message
	// count) and generation of exactly that view. A round records this cursor
	// so its output can be placed before events that arrive while it is in
	// flight.
	Snapshot() (msgs []llm.Message, cursor int, generation uint64)

	// Mark returns the current cursor and generation. It is the atomic pair a
	// round uses to validate its recorded anchor before inserting its output.
	Mark() (cursor int, generation uint64)

	// Fork takes a read-only snapshot for off-transcript work (e.g. an LLM
	// summary).
	//
	// writeAt is the caller's promise about the one positional write it may
	// still owe: the cursor an in-flight round will insert its output at. Pass
	// -1 when the caller owes no such write. The fork records the stable
	// boundary as min(writeAt, firstPendingPlaceholder): nothing at or after
	// that position may be folded, because it can still change.
	//
	// A fork is a pure read: it is not released, it pins nothing, and dropping
	// it leaves no trace.
	Fork(writeAt int) Fork

	// FoldHead ends a forked computation by replacing the live transcript's
	// stable prefix with head:
	//
	//	cut = min(tailCut(live, tailTokens), fork.Safe())
	//	cut snapped back so the retained tail never opens on an orphan tool_result
	//	new = head + live[cut:]
	//
	// Only the LIVE transcript is sliced, so everything at or after the stable
	// boundary — the current turn, a pending tool result, everything that
	// arrived during the fork — is preserved verbatim. The fold applies only
	// while the live generation still equals fork.Generation(); a transcript
	// rewritten in the meantime makes the fork's view meaningless, so the
	// result is dropped (Stale) instead of corrupting the history.
	//
	// A cut of 0 is a no-op: nothing is folded, no bytes change, and the
	// generation does NOT advance (a no-op must not invalidate a warm prompt
	// cache).
	FoldHead(f Fork, head []llm.Message, tailTokens int) FoldResult

	// EstimatedTokens returns a rough estimate of the current transcript's token
	// size (messages only, excluding the system prompt). It is a heuristic used
	// for budget sizing and reporting (e.g. to tell a caller how much headroom
	// remains before a compress would become a no-op), not an exact count.
	EstimatedTokens() int

	// State returns the serializable snapshot (a cache of the projection).
	State() ([]byte, error)

	// Restore rehydrates from a State blob.
	Restore(state []byte) error
}

// Fork is a read-only view of the transcript taken for off-transcript work,
// tagged with the cursor, generation and stable boundary it was taken at. Its
// fields are unexported so a caller cannot fabricate one.
type Fork struct {
	id   uint64
	msgs []llm.Message
	base int
	gen  uint64
	safe int
}

// Messages returns the fork's message snapshot. The slice is the fork's own
// copy (a shallow copy of the message structs at fork time); callers must not
// mutate it.
func (f Fork) Messages() []llm.Message { return f.msgs }

// Base is the message count at fork time: what the digest covers.
func (f Fork) Base() int { return f.base }

// Generation is the transcript generation at fork time. A fold applies only
// while the live generation still matches it.
func (f Fork) Generation() uint64 { return f.gen }

// Safe is the stable boundary: messages before it may be folded, at or after
// it may still change (see Transcript.Fork).
func (f Fork) Safe() int { return f.safe }

// Valid reports whether the handle came from Fork (a zero Fork is invalid).
func (f Fork) Valid() bool { return f.id != 0 }

// FoldResult reports what a FoldHead call did. It is the caller's only input
// for wording a note and deciding whether the worker should run again: a no-op
// must not pull the model back for a fruitless round, and a stale result is not
// a success.
type FoldResult struct {
	// Applied is true when the transcript was rewritten (head installed and at
	// least one message folded away).
	Applied bool
	// Stale is true when the live generation no longer matched the fork: the
	// digest describes history that has since been rewritten, so it was dropped.
	Stale bool
	// Cut is the number of leading messages folded away (0 when nothing folded).
	Cut int
	// Kept is the number of messages retained after the fold.
	Kept int
}

// TranscriptPatch is a sealed lifecycle fact translated by the reason worker.
// Exactly one variant is carried per Apply call; Apply order is history.
type TranscriptPatch interface{ isTranscriptPatch() }

// InputPatch carries externally-sourced messages (user input, reminders,
// timeout notices, abort records) into the transcript.
type InputPatch struct {
	Messages []llm.Message
}

// AssistantOutputPatch records a completed reasoning round's final message.
// Before inserts it at that transcript index instead of appending; nil means
// append. A round sets it to the cursor its request was built from, so the
// output lands before events that arrived while the round was in flight.
type AssistantOutputPatch struct {
	Message llm.Message
	Before  *int
}

// PartialOutputPatch records content preserved from an interrupted round.
// Before has the same anchoring meaning as in AssistantOutputPatch.
type PartialOutputPatch struct {
	Message llm.Message
	Before  *int
}

// ToolPlaceholdersPatch inserts [pending] tool_result entries for dispatched
// tool calls, preserving transcript ordering. Replaced in place later. Before
// anchors the block (normally immediately after the round's assistant message).
type ToolPlaceholdersPatch struct {
	Calls  []llm.ContentBlock
	Before *int
}

// ToolResultPatch replaces the placeholder for a resolved tool call. Content
// carries the outcome's llm content blocks (which may be multi-modal, e.g. an
// image), plus the error flag. Duration is the call's span (dispatch →
// result); zero means unknown and adds no footer.
type ToolResultPatch struct {
	CallID   string
	Name     string
	Content  []llm.ContentBlock
	IsErr    bool
	Duration time.Duration
}

// ToolParkedPatch replaces the placeholder for a parked (no longer awaited) call.
type ToolParkedPatch struct {
	CallID string
	Name   string
	Cause  string // why the call was parked (timeout / input / abort / reminder)
}

// LateResultPatch appends a contextualized user message for a late-arriving
// result on a parked call (a second tool_result for the same call_id would
// violate the pairing invariant). Content carries the outcome's llm content
// blocks (which may be multi-modal). Duration is the span since dispatch; zero
// means unknown and adds no footer.
type LateResultPatch struct {
	CallID   string
	Name     string
	Content  []llm.ContentBlock
	Cause    string
	Duration time.Duration
}

func (InputPatch) isTranscriptPatch()            {}
func (AssistantOutputPatch) isTranscriptPatch()  {}
func (PartialOutputPatch) isTranscriptPatch()    {}
func (ToolPlaceholdersPatch) isTranscriptPatch() {}
func (ToolResultPatch) isTranscriptPatch()       {}
func (ToolParkedPatch) isTranscriptPatch()       {}
func (LateResultPatch) isTranscriptPatch()       {}
