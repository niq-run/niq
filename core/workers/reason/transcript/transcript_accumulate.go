// AccumulateTranscript: the default transcript implementation. A flat
// transcript of llm.Messages. Concurrency-safe on its own: each method locks
// internally, and edits (BeginEdit..Commit) run their computation without
// holding the lock while buffering concurrent external inputs.
package transcript

import (
	"encoding/json"
	"fmt"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/niq-run/niq/core/itfs/llm"
)

// DefaultMaxPayloadBytes caps a single text payload folded into the transcript
// (a tool result, an external input message). Larger payloads are truncated to
// the head with a truncation note so one event cannot flood the context.
const DefaultMaxPayloadBytes = 20 * 1024

// AccumulateTranscript holds the working transcript messages. It is
// concurrency-safe on its own: every method locks internally, and edits
// (BeginEdit..Commit) run their computation without holding the lock while
// buffering concurrent Apply calls.
type AccumulateTranscript struct {
	mu sync.Mutex

	messages     []llm.Message
	editing      bool          // an edit is in progress
	pendingInput []llm.Message // Apply inputs buffered during the edit

	// generation increments whenever the message sequence is rewritten
	// (Commit/Restore), invalidating any insertion cursor recorded before it.
	generation uint64

	maxPayloadBytes int // per-message text cap; <= 0 means no truncation
}

// AccumulateOption configures an AccumulateTranscript at construction.
type AccumulateOption func(*AccumulateTranscript)

// WithMaxPayloadBytes caps text payloads folded into the transcript at max
// bytes; oversized payloads are truncated to their head with a truncation
// note. max <= 0 leaves the default cap.
func WithMaxPayloadBytes(max int) AccumulateOption {
	return func(b *AccumulateTranscript) {
		if max > 0 {
			b.maxPayloadBytes = max
		}
	}
}

// NewAccumulateTranscript creates an empty transcript with the default payload
// cap, optionally overridden by opts.
func NewAccumulateTranscript(opts ...AccumulateOption) *AccumulateTranscript {
	b := &AccumulateTranscript{maxPayloadBytes: DefaultMaxPayloadBytes}
	for _, opt := range opts {
		opt(b)
	}
	return b
}

// Apply folds one lifecycle fact into the transcript. If an edit is in
// progress, the input is buffered (merged on Commit), so it is neither lost
// nor torn by the edit's overwrite.
func (b *AccumulateTranscript) Apply(input TranscriptPatch) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.applyLocked(input)
}

func (b *AccumulateTranscript) applyLocked(input TranscriptPatch) {
	if b.editing {
		// During an edit, only external inputs and late results may still arrive
		// (the current round has ended; its tool calls were rejected).
		// Both are append-only additions that should survive the edit's
		// overwrite, so they are buffered and merged on commit. Any other
		// variant is a stale worker-lifecycle action and is dropped.
		switch in := input.(type) {
		case InputPatch:
			for _, m := range in.Messages {
				b.pendingInput = append(b.pendingInput, b.limitMessageText(m))
			}
		case LateResultPatch:
			if len(in.Content) > 0 {
				b.pendingInput = append(b.pendingInput,
					b.limitMessageText(lateResultMessage(in.CallID, in.Name, in.Content, in.Cause, in.Duration)))
			}
		}
		return
	}
	switch in := input.(type) {
	case InputPatch:
		msgs := make([]llm.Message, 0, len(in.Messages))
		for _, m := range in.Messages {
			msgs = append(msgs, b.limitMessageText(m))
		}
		b.messages = append(b.messages, msgs...)
	case AssistantOutputPatch:
		b.messages = insertMessages(b.messages, in.Before, in.Message)
	case PartialOutputPatch:
		b.messages = insertMessages(b.messages, in.Before, in.Message)
	case ToolPlaceholdersPatch:
		placeholders := make([]llm.Message, 0, len(in.Calls))
		for _, call := range in.Calls {
			placeholders = append(placeholders, placeholderMessage(call))
		}
		b.messages = insertMessages(b.messages, in.Before, placeholders...)
	case ToolResultPatch:
		b.messages = replacePlaceholder(b.messages, in.CallID,
			b.limitMessageText(toolResultMessage(in.CallID, in.Name, in.Content, in.IsErr, in.Duration)))
	case ToolParkedPatch:
		b.messages = replacePlaceholder(b.messages, in.CallID,
			b.limitMessageText(toolResultMessage(in.CallID, in.Name,
				[]llm.ContentBlock{{Type: llm.ContentText, Text: parkReason(in.Cause)}}, false, 0)))
	case LateResultPatch:
		if len(in.Content) > 0 {
			b.messages = append(b.messages,
				b.limitMessageText(lateResultMessage(in.CallID, in.Name, in.Content, in.Cause, in.Duration)))
		}
	default:
		// Unknown variants are ignored: the sealed algebra grows at the
		// interface, old snapshots stay readable.
	}
}

// limitMessageText truncates oversized text blocks in a message to the
// transcript's payload cap, keeping the head of each and appending a
// truncation note. Only payload-carrying messages (tool results, external
// inputs) are routed through here; model-produced output is applied verbatim.
// The caller's message is never mutated: truncation copies message and content
// blocks (copy-on-write), so concurrent producers sharing a slice stay intact.
func (b *AccumulateTranscript) limitMessageText(m llm.Message) llm.Message {
	if b.maxPayloadBytes <= 0 {
		return m
	}
	truncated := false
	for _, blk := range m.Content {
		if blk.Type == llm.ContentText && len(blk.Text) > b.maxPayloadBytes {
			truncated = true
			break
		}
	}
	if !truncated {
		return m
	}
	out := m
	out.Content = append([]llm.ContentBlock(nil), m.Content...)
	for i := range out.Content {
		if out.Content[i].Type == llm.ContentText && len(out.Content[i].Text) > b.maxPayloadBytes {
			out.Content[i].Text = truncateText(out.Content[i].Text, b.maxPayloadBytes)
		}
	}
	return out
}

// truncateNote is appended to a truncated payload; both %d placeholders are
// byte counts (kept, original).
const truncateNote = "...[truncated, kept %d of %d bytes]"

// truncateText keeps the head of a text under a byte cap and appends a note
// carrying the original size. The cut falls on a rune boundary so multi-byte
// UTF-8 (e.g. Chinese) is never split mid-character. Room for the note is
// reserved up front (sized for the worst-case kept digit count), so the kept
// head plus note fit within maxBytes; for absurdly small caps the head shrinks
// instead of the note overflowing the entire budget.
func truncateText(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	noteLen := len("...[truncated, kept ") + len(strconv.Itoa(maxBytes)) +
		len(" of ") + len(strconv.Itoa(len(text))) + len(" bytes]")
	room := maxBytes - noteLen
	if room < 1 {
		room = maxBytes/2 + 1
	}
	if room > len(text) {
		room = len(text)
	}
	for room > 0 && !utf8.RuneStart(text[room]) {
		room--
	}
	return text[:room] + fmt.Sprintf(truncateNote, room, len(text))
}

// Render returns the transcript for the next LLM round. The returned slice
// must not be mutated.
func (b *AccumulateTranscript) Render() []llm.Message {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.messages
}

// Snapshot returns the transcript together with the cursor and generation of
// exactly that view, so a round can anchor its output to it.
func (b *AccumulateTranscript) Snapshot() ([]llm.Message, int, uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.messages, len(b.messages), b.generation
}

// Mark returns the current message count and generation. Both come from one
// locked read so an insertion anchor cannot straddle a rewrite.
func (b *AccumulateTranscript) Mark() (int, uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.messages), b.generation
}

// EstimatedTokens returns a rough estimate of the current transcript's token
// size (messages only). See the package-level estimateMessageTokens heuristic.
func (b *AccumulateTranscript) EstimatedTokens() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	var n int
	for _, m := range b.messages {
		n += estimateMessageTokens(m)
	}
	return n
}

// BeginEdit starts an edit: marks the transcript as editing and returns a
// snapshot. The lock is released before returning, so the caller can compute
// off-transcript (e.g. an LLM summary); Apply calls during the edit are
// buffered.
func (b *AccumulateTranscript) BeginEdit() []llm.Message {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.editing = true
	return b.messages
}

// Commit applies an edit: it rewrites the transcript to the caller-supplied
// head messages followed by the caller-selected retained tail, then merges the
// Apply inputs buffered during the edit and strips dangling tool calls. How the
// tail is chosen (by TailTokensBudget) and what head to prepend (a digest the
// caller built) are the caller's policy, not this method's. It returns true if
// an edit was in progress (the rewrite was applied); false if no edit is in
// progress.
func (b *AccumulateTranscript) Commit(head []llm.Message, tail []llm.Message) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.editing {
		return false
	}
	b.editing = false

	msgs := make([]llm.Message, 0, len(head)+len(tail)+len(b.pendingInput))
	msgs = append(msgs, head...)
	msgs = append(msgs, tail...)
	if len(b.pendingInput) > 0 {
		msgs = append(msgs, b.pendingInput...)
		b.pendingInput = nil
	}
	sanitizeDanglingToolCalls(msgs)
	b.messages = msgs
	b.generation++
	return true
}

// sanitizeDanglingToolCalls strips tool_calls from assistant messages that
// have no following tool_result. Compaction can orphan a tool call two ways:
// a cut landing between an assistant tool_calls and its results, or a meta
// tool call (compress) that never produces a result. A dangling tool_calls
// message is rejected by providers ("assistant with tool_calls must be
// followed by tool messages"), so the call is dropped while the
// message's text/thinking is kept.
func sanitizeDanglingToolCalls(msgs []llm.Message) {
	for i := range msgs {
		if msgs[i].Role != llm.RoleAssistant {
			continue
		}
		hasToolCalls := false
		for _, b := range msgs[i].Content {
			if b.Type == llm.ContentToolCall {
				hasToolCalls = true
				break
			}
		}
		if !hasToolCalls {
			continue
		}
		if i+1 < len(msgs) && msgs[i+1].Role == llm.RoleToolResult {
			continue // paired with a following tool result
		}
		kept := msgs[i].Content[:0]
		for _, b := range msgs[i].Content {
			if b.Type != llm.ContentToolCall {
				kept = append(kept, b)
			}
		}
		msgs[i].Content = kept
	}
}

// AbortEdit cancels an edit without applying it: clears the editing state
// and leaves buffered inputs unmerged (the main transcript stays as it was;
// buffered inputs are preserved here so a later commit does not lose them, and
// they are appended by the next successful commit). No-op if no edit is in
// progress.
func (b *AccumulateTranscript) AbortEdit() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.editing {
		return
	}
	b.editing = false
	// Keep pendingInput as-is; a later commit will merge it. This preserves
	// inputs received during an aborted edit rather than dropping them.
}

// tailTokensCut returns the cut index (start of the retained tail) for a
// compaction under a tailTokens token budget. The most recent message is
// always kept; older messages are added while the running token estimate stays
// within budget. The cut is then snapped backward so it never opens a tail
// with an orphan tool_result: a tool call and its results are kept together
// even when that pushes the tail slightly over budget, so a pairing is never
// truncated by the cut.
func tailTokensCut(msgs []llm.Message, tailTokens int) int {
	n := len(msgs)
	if n == 0 || tailTokens <= 0 {
		return n // keep nothing (fresh episode / digest only)
	}

	cut := n - 1 // start by keeping the newest message
	tokens := estimateMessageTokens(msgs[cut])
	for cut > 0 {
		mt := estimateMessageTokens(msgs[cut-1])
		if tokens+mt > tailTokens {
			break
		}
		tokens += mt
		cut--
	}

	// Never let the tail open with an orphan tool_result: if the budget ran out
	// right after an assistant tool_call (its results would be kept but its
	// assistant compacted), pull the assistant in so the pairing survives. A
	// tool_result always immediately follows its assistant tool_call (the
	// placeholders are inserted together), so stepping back to the first
	// non-tool_result lands on the owning assistant and keeps its whole group.
	for cut < n && msgs[cut].Role == llm.RoleToolResult {
		cut--
	}
	if cut < 0 {
		cut = 0
	}
	return cut
}

// TailTokensBudget returns the most recent messages of msgs that fit within a
// tailTokens token budget within which a tool call and its results are never
// split — the retained tail a caller passes to Commit for a budget-capped edit.
// It returns msgs[tailTokensCut(msgs, tailTokens):], i.e. the pairing-safe
// suffix to keep; the older messages dropped are msgs[:cut]. tailTokens <= 0
// keeps nothing (fresh episode).
func TailTokensBudget(msgs []llm.Message, tailTokens int) []llm.Message {
	cut := tailTokensCut(msgs, tailTokens)
	return msgs[cut:]
}

// accumulateState is the serializable projection cache. The field set must
// only grow (older blobs stay readable).
type accumulateState struct {
	Messages []llm.Message `json:"messages"`
}

// State serializes the projection cache.
func (b *AccumulateTranscript) State() ([]byte, error) {
	return json.Marshal(accumulateState{Messages: b.messages})
}

// Restore rehydrates the transcript from a State blob.
func (b *AccumulateTranscript) Restore(state []byte) error {
	var s accumulateState
	if err := json.Unmarshal(state, &s); err != nil {
		return fmt.Errorf("transcript restore: %w", err)
	}
	b.messages = s.Messages
	b.generation++
	return nil
}

// parkReason returns the explanatory text shown in the [pending] placeholder
// when a call is parked, describing why the reasoner stopped waiting on it.
// The wording is deliberate: only "input" (and "reminder") attributes the stop
// to the user. "nodispatch" / "superseded" are neutral — the wait was dropped by
// the reasoner's own round scheduling, not by anything the user did.
func parkReason(cause string) string {
	switch cause {
	case "timeout":
		return "Tool call timed out; reasoner proceeded without waiting"
	case "input":
		return "Tool call interrupted by new input; reasoner proceeded without waiting"
	case "abort":
		return "Tool call aborted"
	case "reminder":
		return "Tool call interrupted by reminder; reasoner proceeded without waiting"
	case "restart":
		return "Tool call did not survive the restart; reasoner is no longer waiting"
	case "nodispatch":
		return "Tool call superseded by a follow-up round; reasoner proceeded without waiting"
	case "superseded":
		return "Tool call superseded by the next round; reasoner proceeded without waiting"
	case "async":
		return "Tool call parked: async execution chosen; reasoner proceeded without waiting"
	default:
		return "Tool call parked; reasoner proceeded"
	}
}

// toolResultMessage builds a tool_result message for a tool call with the
// given outcome content blocks and error flag. Content may be multi-modal; an
// empty content list is represented as a plain empty-text block so the
// tool_result always has a body. A measured duration is appended as its own
// trailing text block; zero adds nothing.
func toolResultMessage(callID, name string, content []llm.ContentBlock, isError bool, dur time.Duration) llm.Message {
	if len(content) == 0 {
		content = []llm.ContentBlock{{Type: llm.ContentText, Text: ""}}
	}
	content = append(content[:len(content):len(content)], elapsedBlocks(dur, "")...)
	return llm.Message{
		Role:       llm.RoleToolResult,
		ToolCallID: callID,
		ToolName:   name,
		IsError:    isError,
		Content:    content,
	}
}

// placeholderMessage builds the initial [pending] tool_result entry.
func placeholderMessage(call llm.ContentBlock) llm.Message {
	return llm.Message{
		Role:       llm.RoleToolResult,
		ToolCallID: call.ToolCallID,
		ToolName:   call.ToolName,
		Content:    []llm.ContentBlock{{Type: llm.ContentText, Text: "[pending]"}},
	}
}

// lateResultMessage appends a plain user message for a late-arriving tool
// result on a parked call. Adding a RoleToolResult message would create a
// duplicate [tool] entry for the same call_id, which LLM APIs reject.
// A leading text block labels the late result; the outcome's content blocks
// (which may be multi-modal) follow. A measured duration is appended last,
// worded "since dispatch" because the wait may include parked time.
func lateResultMessage(callID, name string, content []llm.ContentBlock, cause string, dur time.Duration) llm.Message {
	if len(content) == 0 {
		content = []llm.ContentBlock{{Type: llm.ContentText, Text: ""}}
	}
	label := "Late result for tool call"
	switch cause {
	case "timeout":
		label = "Timed-out tool call"
	case "input":
		label = "Interrupted tool call"
	case "abort":
		label = "Aborted tool call"
	case "reminder":
		label = "Interrupted tool call"
	case "restart":
		label = "Tool call interrupted by restart"
	case "nodispatch", "superseded":
		label = "Superseded tool call"
	case "async":
		label = "Async tool call"
	}
	msg := llm.Message{
		Role: llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText,
			Text: fmt.Sprintf("[%s %s (%s) returned late]:", label, callID, name)}},
	}
	msg.Content = append(msg.Content, content...)
	msg.Content = append(msg.Content, elapsedBlocks(dur, " since dispatch")...)
	return msg
}

// elapsedBlocks renders a measured call span as a trailing text block, or nil
// when the duration is unknown (zero). It is a separate block, not folded into
// the result text: providers concatenate text blocks with no separator (so the
// leading blank line keeps it off the result's last line), and the transcript's
// payload truncation only trims oversized blocks, so a huge result loses its
// head but never its timing footer.
func elapsedBlocks(d time.Duration, suffix string) []llm.ContentBlock {
	if d <= 0 {
		return nil
	}
	return []llm.ContentBlock{{Type: llm.ContentText,
		Text: "\n\n[elapsed " + formatDuration(d) + suffix + "]"}}
}

// formatDuration renders a span compactly for the model: milliseconds under a
// second, one-decimal seconds under a minute, then m/s (and h/m beyond an
// hour). Precision is bounded on purpose — the footer is context, not data.
func formatDuration(d time.Duration) string {
	switch {
	case d < time.Second:
		if ms := d.Milliseconds(); ms > 0 {
			return fmt.Sprintf("%dms", ms)
		}
		return "<1ms"
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	case d < time.Hour:
		return fmt.Sprintf("%dm%ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// replacePlaceholder replaces the tool_result placeholder for callID, if any.
// No-op when no placeholder matches.
func replacePlaceholder(msgs []llm.Message, callID string, msg llm.Message) []llm.Message {
	for i := range msgs {
		if msgs[i].Role == llm.RoleToolResult && msgs[i].ToolCallID == callID {
			msgs[i] = msg
			return msgs
		}
	}
	return msgs
}

// insertMessages inserts add at before, or appends when before is nil or out
// of range. It never mutates the input slice in place: the caller may be
// holding a rendered view (the transcript's read-only contract).
func insertMessages(msgs []llm.Message, before *int, add ...llm.Message) []llm.Message {
	if len(add) == 0 {
		return msgs
	}
	if before == nil || *before < 0 || *before > len(msgs) {
		return append(msgs, add...)
	}
	at := *before
	out := make([]llm.Message, 0, len(msgs)+len(add))
	out = append(out, msgs[:at]...)
	out = append(out, add...)
	out = append(out, msgs[at:]...)
	return out
}
