// The default worker's context strategy: it shrinks this worker's transcript
// in response to the context.compress convention event. This
// is NOT a reason-package interface implementation — it is the worker's own
// strategy. The mechanism fires context.compress under window pressure; this
// package responds by forking the transcript, summarizing off-transcript, and
// folding the summarized prefix back in (see compactTranscript). A custom
// reason worker replaces this by handling the event its own way; there is no
// second, parallel compression.
package reason

import (
	"context"
	"fmt"
	"log"
	"strings"

	llm "github.com/niq-run/niq/core/itfs/llm"
	"github.com/niq-run/niq/core/workers/reason/transcript"
)

// FallbackCompactDirective is the built-in summarizer system prompt used when
// no program-provided directive is configured. The digest format is
// program-driven by design; this template is only the default fallback for
// the worker's own compress strategy.
const FallbackCompactDirective = `Summarize the following reasoning transcript for continuation.
Preserve: the task/goal, decisions made and their reasons, established facts (paths, ids, versions, errors),
open TODOs, and the latest state. Drop: process detail, failed exploration steps (keep one-line lessons),
verbose tool output. Output only the summary, in a compact structured form.`

// programDigestHint keeps the digest from becoming a second, stale copy of the
// worker's programs. Those live out of band, in the system prompt (instructions
// in full, playbooks by reference), so the summary should not reproduce them —
// except a change that so far exists only as a [system] note in the transcript:
// that note may not have reached the prompt yet (the fold happens only when a
// compression really rewrites the transcript), so its essentials must survive.
const programDigestHint = "\n\nThe worker's mounted programs live in the system prompt, supplied out of band: " +
	"do not reproduce their text in the summary. Exception: a program change recorded only " +
	"as a [system] note in the transcript may not have reached the system prompt yet — keep " +
	"the essentials of such a note (the rule it states), without copying long text verbatim."

// workspaceDigestHint mirrors programDigestHint for the workspace guides. They
// are rendered at the front of the transcript by the fold itself, so the
// summary must not carry a second copy; an attach still waiting at the tail is
// likewise re-rendered at the fold. A detach leaves no message, and the head
// re-render is the only place its removal appears.
const workspaceDigestHint = "\n\nThe worker's mounted workspaces are rendered at the front of the transcript " +
	"out of band: do not reproduce their guide messages in the summary. A workspace change recorded as a " +
	"[system] note may not have reached that head yet; keep only the fact of the change, not the guide text."

// compactionReason says why a compaction was requested. It travels WITH the
// compaction: in its request, out through its outcome's notes. It is never
// worker state — once a compaction is started, the worker does not care why,
// it only applies what the outcome says.
type compactionReason string

const (
	// ReasonModel: the model called the context_compress tool.
	ReasonModel compactionReason = "model"
	// ReasonBudget: a completed round reported usage at or above the hard line.
	ReasonBudget compactionReason = "budget"
	// ReasonPreflight: the request about to be sent does not fit the window.
	ReasonPreflight compactionReason = "preflight"
	// ReasonOverflow: the provider rejected the request with ErrorContextLength.
	ReasonOverflow compactionReason = "overflow"
)

// compactionRequest is one ask to shrink the transcript.
type compactionRequest struct {
	reason    compactionReason
	directive string
	traceID   string
	// callID is the model's tool-call id when the model asked (ReasonModel);
	// empty for a system-triggered compaction (no tool pair exists).
	callID string
}

// compactionOutcome is what one compaction did and what should happen next.
// The compaction itself decides all of it — the worker applies the notes and
// obeys wake/fatal without knowing the reason.
type compactionOutcome struct {
	applied bool
	failed  bool
	cut     int
	kept    int
	// notes are [system] lines appended to the transcript, already worded for
	// the reason that requested the compaction.
	notes []string
	// wake asks for a reasoning round after the notes are applied: the
	// transcript changed (or the model asked and must learn the outcome).
	wake bool
	// fatal is a terminal, user-visible failure: the request cannot be made to
	// fit and nothing else will retry it.
	fatal string
	// errText carries the failure text for the observation event.
	errText string
}

// ── notes ──
//
// They are the only in-context record of an auto compaction (there is no tool
// pair to carry the outcome), and the notification the model is promised by the
// "started" ack on the model-invoked path.

const compactionStartedNote = "[system] context compaction started: older history is being summarized in the " +
	"background. Work continues meanwhile; a [system] note will report the outcome."

const compactionStartedAck = "[system] context compaction started: older history is being summarized in the " +
	"background. You do not need to wait — continue with other work or handle new events; a [system] note " +
	"will report the outcome when it completes."

const compactionAlreadyAck = "[system] a context compaction is already running; this call was not started. " +
	"The running compaction's [system] note will report the outcome."

const compactionJoinedNote = "[system] a context compaction is already running; this request was joined to it " +
	"and will be covered when it completes."

const compactionUnavailableAck = "[system] context compaction is unavailable: recent attempts failed. " +
	"This call was not started; continue without compaction, or report the failure."

const autoCompressDoneNote = "[system] context compaction completed: %d older messages were folded into a " +
	"digest; the %d most recent messages were kept. Continue the task with the recent context."

func compactionSkippedNote(usedTokens, tailTokens int) string {
	return fmt.Sprintf("[system] context compaction was skipped: the transcript is ~%d tokens, within the "+
		"%d-token tail budget, so nothing was folded.", usedTokens, tailTokens)
}

const compactionStaleNote = "[system] a context compaction finished but its result was discarded: the " +
	"transcript had been rewritten in the meantime."

func compactionFailedNote(err error) string {
	return fmt.Sprintf("[system] context compaction failed: %v. The transcript is unchanged.", err)
}

func compactionFatalNote(contextWindow, usedTokens, tailTokens int) string {
	if contextWindow <= 0 {
		return fmt.Sprintf("the context cannot be shrunk enough to fit: the transcript is ~%d tokens and the "+
			"retained tail budget is %d, so compression has nothing left to fold",
			usedTokens, tailTokens)
	}
	return fmt.Sprintf("the context cannot be shrunk enough to fit the selected model's %d-token window: the "+
		"transcript is ~%d tokens and the retained tail budget is %d, so compression has nothing left to "+
		"fold; switch to a model with a larger context window (or lower tail_tokens)",
		contextWindow, usedTokens, tailTokens)
}

// compactTranscript runs one compaction: fork, summarize off-transcript, fold
// the summarized prefix back in. The live transcript keeps accepting writes
// for the whole summarization, so inputs, tool results and round outputs that
// arrive meanwhile are preserved by the fold rather than buffered or dropped.
func (w *BaseReasonWorker) compactTranscript(ctx context.Context, c *compaction) compactionOutcome {
	req := c.req
	tr := w.Transcript()
	fork := c.fork

	directive := req.directive
	if directive == "" {
		directive = FallbackCompactDirective
	}
	projection := projectTranscript(fork.Messages())
	previousDigest := currentDigest(fork.Messages())

	prov, err := w.newClient()
	if err != nil {
		return w.failedOutcome(req, fmt.Errorf("no LLM provider available for summarization: %w", err))
	}
	digest, err := summarize(ctx, prov, w.requestMeta(req.traceID, "compaction"), projection, directive, previousDigest)
	if err != nil {
		return w.failedOutcome(req, fmt.Errorf("summarize: %w", err))
	}

	res := w.foldCompactedTranscript(fork, digest)
	used := tr.EstimatedTokens()
	if res.Stale {
		log.Printf("[reason %s] compaction result discarded: the transcript was rewritten mid-flight", w.ID())
		return compactionOutcome{notes: []string{compactionStaleNote}, kept: res.Kept}
	}
	if !res.Applied {
		// Nothing folded: the whole transcript already fits the tail budget.
		// Report the numbers so the model can judge its tail_tokens, and do not
		// pull it back for a fruitless round.
		out := compactionOutcome{
			notes: []string{compactionSkippedNote(used, w.TailTokens())},
			kept:  res.Kept,
			wake:  req.reason == ReasonModel,
		}
		if req.reason == ReasonPreflight || req.reason == ReasonOverflow {
			out.fatal = compactionFatalNote(w.ContextWindow(), used, w.TailTokens())
		}
		return out
	}

	log.Printf("[reason %s] transcript compacted (tailTokens=%d, digest=%d chars, cut=%d, kept=%d, reason=%s)",
		w.ID(), w.TailTokens(), len(digest), res.Cut, res.Kept, req.reason)
	return compactionOutcome{
		applied: true,
		cut:     res.Cut,
		kept:    res.Kept,
		notes:   []string{fmt.Sprintf(autoCompressDoneNote, res.Cut, res.Kept)},
		wake:    true,
	}
}

// failedOutcome classifies a failed (or timed-out) compaction. A model-triggered
// failure wakes the worker so the model learns its call did not succeed; an
// auto-triggered one stays quiet (a failing summarizer must not drive a retry
// loop). A request that was never sent (preflight/overflow) ends in a fatal
// note, because nothing else will ever retry it.
func (w *BaseReasonWorker) failedOutcome(req compactionRequest, err error) compactionOutcome {
	out := compactionOutcome{
		failed:  true,
		notes:   []string{compactionFailedNote(err)},
		errText: err.Error(),
		wake:    req.reason == ReasonModel,
	}
	if req.reason == ReasonPreflight || req.reason == ReasonOverflow {
		out.fatal = compactionFatalNote(w.ContextWindow(), w.Transcript().EstimatedTokens(), w.TailTokens())
	}
	return out
}

// foldTranscript folds a fork into the live transcript and, when the fold
// actually rewrote the front, records the prompt-cache reset it pays for: the
// front of the transcript is gone, so the round that follows is also where the
// program ledger reaches the system prompt. A no-op fold changes no bytes and
// therefore arms nothing.
func (w *BaseReasonWorker) foldTranscript(fork transcript.Fork, head []llm.Message) transcript.FoldResult {
	res := w.transcript.FoldHead(fork, head, w.tailTokens)
	if res.Applied && len(head) > 0 {
		w.mu.Lock()
		w.programs.ApplyPending = true
		w.mu.Unlock()
	}
	return res
}

// foldCompactedTranscript is the compaction path's fold: it settles the
// workspace ledger and renders every effective workspace guide at the very
// front, followed by the digest. The ledger is only committed when the fold
// really rewrites the transcript; a no-op leaves pending attach/detach (and the
// warm prompt cache) untouched.
func (w *BaseReasonWorker) foldCompactedTranscript(fork transcript.Fork, digest string) transcript.FoldResult {
	w.mu.Lock()
	defer w.mu.Unlock()
	applied := w.workspaces.Effective()
	head := workspaceGuideMessagesFor(applied)
	head = append(head, digestMessage(digest))
	res := w.transcript.FoldHead(fork, head, w.tailTokens)
	if res.Applied {
		w.workspaces.Apply()
		w.programs.ApplyPending = true
	}
	return res
}

// summarize calls the LLM over a stream and accumulates the digest from the
// streamed text. Some gateways only support streaming (rejecting non-streaming
// requests outright), so summarization must go through CompleteStream rather
// than Complete. With a previous digest present it runs in update mode: merge
// new progress into the old summary instead of rebuilding from scratch, so
// early goals and constraints survive repeated compactions.
func summarize(ctx context.Context, prov llm.LLMProvider, meta *llm.RequestMeta, projection, directive, previousDigest string) (string, error) {
	if previousDigest != "" {
		directive = directive + "\n\nA previous summary exists; update it incrementally: merge new progress " +
			"into it, move finished items, keep earlier goals and constraints. Previous summary:\n" + previousDigest
	}
	stream, err := prov.CompleteStream(ctx, &llm.CompletionRequest{
		Meta: meta,
		Context: &llm.Context{
			SystemPrompt: directive,
			Messages:     []llm.Message{{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: projection}}}},
		},
	})
	if err != nil {
		return "", err
	}

	var text strings.Builder
	var streamErr error
	for {
		evt, ok := stream.Next()
		if !ok {
			break
		}
		switch e := evt.(type) {
		case llm.EventTextDelta:
			text.WriteString(e.Delta)
		case llm.EventError:
			streamErr = e.Err
		}
	}
	if streamErr != nil {
		return "", streamErr
	}
	if strings.TrimSpace(text.String()) != "" {
		return text.String(), nil
	}
	// Fallback for providers that deliver the digest in the closing message
	// rather than as text deltas. End/Abort always populate the result channel
	// before closing events, so Result returns promptly here.
	msg, err := stream.Result(ctx)
	if err != nil {
		return "", err
	}
	for _, block := range msg.Content {
		if block.Type == llm.ContentText && block.Text != "" {
			return block.Text, nil
		}
	}
	return "", fmt.Errorf("summarizer returned no text")
}

// digestPrefix marks the head message produced by a compaction.
const digestPrefix = "[context digest]"

// digestMessage wraps a compacted transcript summary as the head message of
// the new projection. User role: it must read as system-provided context to
// the model without violating any pairing invariant. The [context digest]
// prefix marks the message so update-mode summarization can detect a carried
// digest (currentDigest parses it back). This head construction is the
// compactor's policy, not the transcript's — the transcript only assembles the
// head + tail it is handed.
func digestMessage(digest string) llm.Message {
	return llm.Message{
		Role: llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText,
			Text: digestPrefix + " " + digest}},
	}
}

// currentDigest extracts the carried digest text from a transcript whose head
// is a digest message (the result of a previous compaction), if any.
func currentDigest(msgs []llm.Message) string {
	// The head may open with the workspace guide block before the digest.
	i := 0
	for i < len(msgs) && isWorkspaceGuideMessage(msgs[i]) {
		i++
	}
	if i >= len(msgs) {
		return ""
	}
	m := msgs[i]
	if m.Role != llm.RoleUser || len(m.Content) == 0 || m.Content[0].Type != llm.ContentText {
		return ""
	}
	if !strings.HasPrefix(m.Content[0].Text, digestPrefix) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(m.Content[0].Text, digestPrefix))
}

// projectTranscript renders a lossy-but-faithful projection of the transcript
// for summarization: images and thinking stripped, tool results truncated,
// one line per message.
func projectTranscript(msgs []llm.Message) string {
	const maxToolResult = 2000

	var b strings.Builder
	for i, m := range msgs {
		switch m.Role {
		case llm.RoleToolResult:
			text := ""
			if len(m.Content) > 0 && m.Content[0].Text != "" {
				text = m.Content[0].Text
			}
			if len(text) > maxToolResult {
				text = text[:maxToolResult] + "...[truncated]"
			}
			fmt.Fprintf(&b, "[%d] tool_result %s: %s\n", i, m.ToolName, text)
		default:
			for _, block := range m.Content {
				switch block.Type {
				case llm.ContentText:
					fmt.Fprintf(&b, "[%d] %s: %s\n", i, m.Role, block.Text)
				case llm.ContentToolCall:
					fmt.Fprintf(&b, "[%d] %s tool_call %s(%s)\n", i, m.Role, block.ToolName, block.ToolArguments)
				case llm.ContentImage:
					fmt.Fprintf(&b, "[%d] %s image(%d bytes, omitted)\n", i, m.Role, len(block.Data))
				case llm.ContentThinking:
					// stripped: reasoning process, not carried into digests
				}
			}
		}
	}
	return b.String()
}
