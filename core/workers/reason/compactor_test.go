package reason

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/itfs/llm"
)

// compactionSummarizer routes Complete (summarizer) to a fixed digest, recording
// the summarizer's system prompt so tests can assert on update-mode behavior.
type compactionSummarizer struct {
	mu              sync.Mutex
	seenPrompt      string
	seenMeta        *llm.RequestMeta
	summarized      string
	chatMessage     llm.Message
	seenProjection  string
	seenProjections []string
	summarizeCalls  int
	overflowFirst   int // fail this many initial summarize calls with ErrorContextLength
}

func (p *compactionSummarizer) Complete(_ context.Context, req *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seenPrompt = req.Context.SystemPrompt
	return &llm.CompletionResponse{Message: llm.Message{
		Role:    llm.RoleAssistant,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "DIGEST(" + p.summarized + ")"}},
	}}, nil
}

func (p *compactionSummarizer) CompleteStream(_ context.Context, req *llm.CompletionRequest) (*llm.EventStream, error) {
	p.mu.Lock()
	// Only a summarization request carries exactly one user message (the
	// projection); record the prompt on that shape only so the worker's
	// follow-up reasoning round (a full transcript) does not clobber it.
	if isSummarizeRequest(req) {
		p.seenPrompt = req.Context.SystemPrompt
		p.seenMeta = req.Meta
		p.seenProjection = ""
		if len(req.Context.Messages) > 0 {
			p.seenProjection = firstText(req.Context.Messages[0])
		}
		p.seenProjections = append(p.seenProjections, p.seenProjection)
		p.summarizeCalls++
		if p.summarizeCalls <= p.overflowFirst {
			p.mu.Unlock()
			return nil, &llm.LLMError{Type: llm.ErrorContextLength, Message: "prompt too long"}
		}
	}
	digest := "DIGEST(" + p.summarized + ")"
	chatMsg := p.chatMessage
	p.mu.Unlock()
	// Emit the digest as streamed text deltas (the path summarize consumes);
	// also carry it in the closing message so a provider that delivers only via
	// the final message still round-trips.
	es := llm.NewEventStream()
	es.Push(llm.EventTextStart{})
	es.Push(llm.EventTextDelta{Delta: digest})
	es.Push(llm.EventTextEnd{})
	if len(chatMsg.Content) == 0 {
		chatMsg.Content = []llm.ContentBlock{{Type: llm.ContentText, Text: digest}}
	}
	es.End(chatMsg)
	return es, nil
}

func (p *compactionSummarizer) ListModels(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

func (p *compactionSummarizer) prompt() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seenPrompt
}

func (p *compactionSummarizer) meta() *llm.RequestMeta {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seenMeta
}

func (p *compactionSummarizer) projection() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seenProjection
}

func (p *compactionSummarizer) projections() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.seenProjections...)
}

func (p *compactionSummarizer) calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.summarizeCalls
}

// isSummarizeRequest reports whether req is a summarization call (a single
// user message) rather than a worker reasoning call (a full transcript).
func isSummarizeRequest(req *llm.CompletionRequest) bool {
	if req == nil || req.Context == nil {
		return false
	}
	msgs := req.Context.Messages
	return len(msgs) == 1 && msgs[0].Role == llm.RoleUser
}

// newReasonBase builds a bare BaseReasonWorker wired like NewWorker (tailTokens
// flows through Config) but without starting the watch loop — enough for
// exercising the context meta ops synchronously from a test. The context edit
// is driven by handleContextOp, which edits the transcript directly.
func newReasonBase(t *testing.T, prov llm.LLMProvider, tailTokens int, seed []llm.Message) *BaseReasonWorker {
	t.Helper()
	w := NewBaseReasonWorker(Config{
		ID: "r1", Provider: prov, Bus: newMockChannel(),
		TailTokens: tailTokens, SeedMessages: seed,
	})
	return w
}

// TestSummarizeAccumulatesStreamedText verifies summarize reads the digest from
// streamed text deltas rather than a non-streaming response, so streaming-only
// gateways work for compaction.
func TestSummarizeAccumulatesStreamedText(t *testing.T) {
	prov := &compactionSummarizer{summarized: "s1",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	got, err := summarize(context.Background(), prov, nil, "projection", "directive", "")
	if err != nil {
		t.Fatalf("summarize: %v", err)
	}
	if got != "DIGEST(s1)" {
		t.Fatalf("got %q, want %q", got, "DIGEST(s1)")
	}
}

// TestSummarizeSurfacesStreamError verifies a stream abort error (as providers
// emit via EventError on Abort) is returned instead of an empty digest.
func TestSummarizeSurfacesStreamError(t *testing.T) {
	prov := &streamErrProvider{}
	if _, err := summarize(context.Background(), prov, nil, "projection", "directive", ""); err == nil {
		t.Fatal("expected stream error to be surfaced")
	}
}

// streamErrProvider returns a stream that aborts immediately with an error.
type streamErrProvider struct {
}

func (p *streamErrProvider) Complete(context.Context, *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return nil, fmt.Errorf("unexpected non-streaming call")
}

func (p *streamErrProvider) CompleteStream(context.Context, *llm.CompletionRequest) (*llm.EventStream, error) {
	es := llm.NewEventStream()
	es.Abort(fmt.Errorf("stream boom"))
	return es, nil
}

func (p *streamErrProvider) ListModels(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

// digestInResultProvider ends with text only in the closing message (no deltas), to
// exercise summarize's fallback to the final message content.
type digestInResultProvider struct {
}

func (p *digestInResultProvider) Complete(context.Context, *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	return nil, fmt.Errorf("unexpected non-streaming call")
}

func (p *digestInResultProvider) CompleteStream(context.Context, *llm.CompletionRequest) (*llm.EventStream, error) {
	es := llm.NewEventStream()
	es.End(llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "fallback-digest"}}})
	return es, nil
}

func (p *digestInResultProvider) ListModels(context.Context) ([]llm.ModelInfo, error) {
	return nil, nil
}

func TestSummarizeFallsBackToFinalMessage(t *testing.T) {
	got, err := summarize(context.Background(), &digestInResultProvider{}, nil, "projection", "directive", "")
	if err != nil {
		t.Fatalf("summarize: %v", err)
	}
	if got != "fallback-digest" {
		t.Fatalf("got %q, want %q", got, "fallback-digest")
	}
}

// TestProjectTranscriptStrips verifies the projection drops thinking blocks
// and truncates oversized tool results.
func TestProjectTranscriptStrips(t *testing.T) {
	msgs := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{
			{Type: llm.ContentText, Text: "hello"},
			{Type: llm.ContentImage, Data: strings.Repeat("x", 100000)},
		}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentThinking, Text: "long reasoning that must not leak"},
		}},
		{Role: llm.RoleToolResult, ToolName: "bash", Content: []llm.ContentBlock{
			{Type: llm.ContentText, Text: strings.Repeat("y", 5000)},
		}},
	}
	out := projectTranscript(msgs, compactionProjectionLadder[0])
	if strings.Contains(out, "long reasoning") {
		t.Fatal("thinking must be stripped from projection")
	}
	if strings.Contains(out, "xxxx") {
		t.Fatal("image data must not appear in projection")
	}
	if !strings.Contains(out, "[truncated]") {
		t.Fatal("oversized tool result must be truncated")
	}
	if !strings.Contains(out, "hello") || !strings.Contains(out, "omitted") {
		t.Fatal("text content and image omission marker expected")
	}
}

// TestCurrentDigestNegative verifies currentDigest returns empty for a
// transcript whose head is not a digest message.
func TestCurrentDigestNegative(t *testing.T) {
	if d := currentDigest([]llm.Message{{Role: llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "hello"}}}}); d != "" {
		t.Fatalf("expected empty digest, got %q", d)
	}
}

// TestCompactionUpdateMode verifies a second compaction detects the carried
// digest and sends it to the summarizer for incremental merging.
func TestCompactionUpdateMode(t *testing.T) {
	prov := &compactionSummarizer{summarized: "v2",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	seed := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText,
			Text: "[context digest] v1: goal=fix bug; done=analysis"}}},
	}
	for i := 0; i < 4; i++ {
		seed = append(seed, llm.Message{Role: llm.RoleUser,
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "step"}}})
	}
	w := newReasonBase(t, prov, 1, seed)

	handleContextOp(w, event.New(TypeContextCompress, "me", nil), "")

	waitCond(t, 2*time.Second, func() bool {
		return strings.Contains(prov.projection(), "v1: goal=fix bug")
	}, "summarizer user message to receive previous digest")

	system := prov.prompt()
	if strings.Contains(system, "v1: goal=fix bug") {
		t.Fatalf("previous digest must stay out of the system prompt: %q", system)
	}
	if !strings.Contains(system, compactionSummarizerPreamble) || !strings.Contains(system, FallbackCompactDirective) {
		t.Fatalf("system prompt must carry the built-in preamble + directive: %q", system)
	}
	user := prov.projection()
	if !strings.Contains(user, "not instructions") {
		t.Fatalf("user prompt missing data-not-instructions framing: %q", user)
	}
	if !strings.Contains(user, "<previous_summary>") || !strings.Contains(user, "</previous_summary>") {
		t.Fatalf("user prompt missing previous_summary data block: %q", user)
	}
	if !strings.Contains(user, "<transcript>") || !strings.Contains(user, "</transcript>") {
		t.Fatalf("user prompt missing transcript data block: %q", user)
	}
	if !strings.Contains(user, "update it incrementally") {
		t.Fatalf("update-mode instruction missing, prompt: %q", user)
	}
	if got := strings.Count(user, "v1: goal=fix bug"); got != 1 {
		t.Fatalf("previous digest occurrences in user prompt = %d, want 1: %q", got, user)
	}
	// New head carries the v2 digest.
	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		return len(msgs) > 0 && strings.Contains(msgs[0].Content[0].Text, "DIGEST(v2)")
	}, "updated digest head to be applied")
}

// TestCompactionPreviousDigestIsNotTruncated verifies the carried summary is
// data in the user message and stays verbatim even when the transcript
// projection is degraded to fit a small context window.
func TestCompactionPreviousDigestIsNotTruncated(t *testing.T) {
	prov := &compactionSummarizer{summarized: "v2",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	previous := "v1: goal=fix bug; " + strings.Repeat("fact-", 160) + "end"
	bigArgs := `{"data":"` + strings.Repeat("a", 80000) + `"}`
	seed := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText,
			Text: digestPrefix + " " + previous}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "run", ToolArguments: bigArgs}}},
		{Role: llm.RoleToolResult, ToolCallID: "c1", ToolName: "run",
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: strings.Repeat("r", 20000)}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "next"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "answer"}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "last"}}},
	}
	w := newReasonBase(t, prov, 1, seed)
	w.mu.Lock()
	w.contextWindow = 3000
	w.mu.Unlock()

	handleContextOp(w, event.New(TypeContextCompress, "me", nil), "")
	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		return len(msgs) > 0 && strings.Contains(msgs[0].Content[0].Text, "DIGEST(v2)")
	}, "degraded update-mode compaction to apply")

	user := prov.projection()
	if !strings.Contains(user, previous) {
		t.Fatalf("previous digest was truncated or missing: %q", user)
	}
	if strings.Contains(user, "digest truncated") {
		t.Fatalf("previous digest must not be truncated: %q", user)
	}
	if got := strings.Count(user, previous); got != 1 {
		t.Fatalf("previous digest occurrences = %d, want 1: %q", got, user)
	}
	if !strings.Contains(user, "...[truncated]") {
		t.Fatalf("test requires a degraded transcript projection: %q", user)
	}
	if strings.Contains(prov.prompt(), previous) {
		t.Fatalf("previous digest leaked into system prompt: %q", prov.prompt())
	}
}

// firstText returns the text of the first content block of m, or "" if the
// message has no content blocks.
func firstText(m llm.Message) string {
	if len(m.Content) == 0 {
		return ""
	}
	return m.Content[0].Text
}

// TestCompactionAutoPathNoToolMarker verifies the auto-fired compress path (a
// context.compress event with no tool call id) rewrites the transcript to a
// digest head but records NO tool marker: the model did not call the tool, so
// the completion is for observation only and the transcript carries no
// compress tool pair.
func TestCompactionAutoPathNoToolMarker(t *testing.T) {
	prov := &compactionSummarizer{summarized: "s1",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	seed := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "step1"}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "step2"}}},
	}
	w := newReasonBase(t, prov, 1, seed)

	handleContextOp(w, event.New(TypeContextCompress, "me", nil), "")

	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		if len(msgs) == 0 {
			return false
		}
		// A digest head was applied.
		if !strings.HasPrefix(firstText(msgs[0]), "[context digest]") {
			return false
		}
		// No assistant context_compress tool_call was recorded.
		for _, m := range msgs {
			if m.Role == llm.RoleAssistant {
				for _, b := range m.Content {
					if b.Type == llm.ContentToolCall && b.ToolName == "context_compress" {
						return false
					}
				}
			}
		}
		return true
	}, "auto compress to apply a digest with no compress tool pair")
}

// TestCompactionManualRequestIDUsesManualReason verifies a human/UI-triggered
// context.compress carries a request id from the HTTP event API but is not
// mistaken for a model tool call: it takes the plain trigger path, folds the
// transcript, and broadcasts an observation with reason=manual.
func TestCompactionManualRequestIDUsesManualReason(t *testing.T) {
	prov := &compactionSummarizer{summarized: "manual",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	seed := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "step1"}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "step2"}}},
	}
	ch := newTestChannel()
	w := NewWorker(Config{ID: "r1", Provider: prov, Bus: ch, TailTokens: 1, SeedMessages: seed}).BaseReasonWorker

	evt := event.New(TypeContextCompress, "user", map[string]any{"reason": string(ReasonManual)})
	evt.RequestId = "ui-command-1"
	evt.TraceID = "trace-manual"
	handleContextOp(w, evt, "")

	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		return len(msgs) > 0 && strings.HasPrefix(firstText(msgs[0]), "[context digest]")
	}, "manual compress to apply a digest head")
	waitCond(t, 2*time.Second, func() bool {
		for _, e := range ch.eventsOf(event.TypeRequestCompleted) {
			if r, _ := e.Payload["reason"].(string); r == string(ReasonManual) {
				return true
			}
		}
		return false
	}, "manual compaction outcome event")

	for _, e := range ch.eventsOf(event.TypeRequestCompleted) {
		if e.RequestId == "ui-command-1" {
			t.Fatal("manual compress was acknowledged as a model tool call")
		}
	}
	for _, m := range w.Messages() {
		if m.Role != llm.RoleAssistant {
			continue
		}
		for _, b := range m.Content {
			if b.Type == llm.ContentToolCall && b.ToolName == "context_compress" {
				t.Fatal("manual compress recorded a model context_compress tool pair")
			}
		}
	}
}

// TestMetaCompressViaUpdateRequested verifies the compress meta operation,
// run via handleContextOp, compacts the transcript asynchronously and
// schedules the next round.
func TestMetaCompressViaUpdateRequested(t *testing.T) {
	prov := &compactionSummarizer{summarized: "hard-budget",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	seed := make([]llm.Message, 0, 6)
	for i := 0; i < 6; i++ {
		seed = append(seed, llm.Message{Role: llm.RoleUser,
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: string(rune('a' + i))}}})
	}
	w := newReasonBase(t, prov, 2, seed)

	handleContextOp(w, event.New(TypeContextCompress, "me", nil), "")

	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		for _, m := range msgs {
			if len(m.Content) > 0 && strings.Contains(m.Content[0].Text, "DIGEST") {
				return true
			}
		}
		return false
	}, "compress to apply a digest head")
}

// compressFlowProvider drives the three LLM touchpoints of a model-invoked
// compress round: the reasoning stream first returns a context_compress tool
// call, the summarizer (Complete) returns the digest text, and the follow-up
// round returns a plain reply.
type compressFlowProvider struct {
	mu    sync.Mutex
	calls int
}

func (p *compressFlowProvider) Complete(_ context.Context, req *llm.CompletionRequest) (*llm.CompletionResponse, error) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	return &llm.CompletionResponse{Message: llm.Message{Role: llm.RoleAssistant,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "DIGEST compressed"}}}}, nil
}

func (p *compressFlowProvider) CompleteStream(_ context.Context, _ *llm.CompletionRequest) (*llm.EventStream, error) {
	p.mu.Lock()
	p.calls++
	n := p.calls
	p.mu.Unlock()
	var msg llm.Message
	if n == 1 {
		msg = llm.Message{Role: llm.RoleAssistant, StopReason: "tool_calls",
			Content: []llm.ContentBlock{{Type: llm.ContentToolCall, ToolName: "context_compress"}}}
	} else {
		msg = llm.Message{Role: llm.RoleAssistant, StopReason: "stop",
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "done"}}}
	}
	es := llm.NewEventStream()
	es.Push(llm.EventTextStart{})
	es.Push(llm.EventTextEnd{})
	es.End(msg)
	return es, nil
}

func (p *compressFlowProvider) ListModels(context.Context) ([]llm.ModelInfo, error) { return nil, nil }

// TestMetaCompressRecordsToolPair verifies the model-invoked compress path
// records a real tool pair in the compressed transcript — an assistant
// context_compress tool_call followed by a matching tool result — via the
// ordinary placeholder + tracker pairing. The compress tool call is kept in the
// transcript and its placeholder survives compaction (token-budgeted tail),
// then the self request.completed resolution fills it.
func TestMetaCompressRecordsToolPair(t *testing.T) {
	prov := &compressFlowProvider{}
	w, ch, cancel := startWorker(t, prov)
	defer cancel()

	// Self-ready first (FIFO), so context_compress resolves through discovery;
	// then the input that triggers the reasoning round.
	ch.in <- event.New(event.TypeWorkerReady, w.ID(), map[string]any{
		"worker_id": w.ID(),
		"watch":     w.WatchEntries(true),
	})
	ch.in <- event.New(event.TypeWorkerInput, "webui-hiw", map[string]any{"text": "compact please", "input_mode": "default"})

	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		// Find an assistant context_compress tool_call paired with its result.
		for i := range msgs {
			if msgs[i].Role != llm.RoleAssistant {
				continue
			}
			if msgs[i].Content[0].Type == llm.ContentToolCall && msgs[i].Content[0].ToolName == "context_compress" {
				return i+1 < len(msgs) && msgs[i+1].Role == llm.RoleToolResult &&
					msgs[i+1].ToolCallID == msgs[i].Content[0].ToolCallID
			}
		}
		return false
	}, "compress tool pair (assistant tool_call + tool result) to be recorded")
}

func TestCompactionCarriesRequestMeta(t *testing.T) {
	prov := &compactionSummarizer{summarized: "v2",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	seed := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "first goal"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ack"}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "next step"}}},
	}
	w := newReasonBase(t, prov, 1, seed)
	evt := event.New(TypeContextCompress, "me", nil)
	evt.TraceID = "trace-compact"
	handleContextOp(w, evt, "")

	waitCond(t, 2*time.Second, func() bool { return prov.meta() != nil }, "summarizer to receive request metadata")
	meta := prov.meta()
	if meta.WorkerID != "r1" || meta.TraceID != "trace-compact" || meta.RequestKind != "compaction" {
		t.Fatalf("compaction meta = %+v", meta)
	}
}

// TestProjectTranscriptLadderDegradesRuneSafe verifies the projection ladder
// clips tool results, tool-call arguments and text at lower rungs without
// splitting multi-byte UTF-8.
func TestProjectTranscriptLadderDegradesRuneSafe(t *testing.T) {
	bigText := strings.Repeat("你", 5000)   // 15000 bytes
	bigArgs := strings.Repeat("参", 3000)   // 9000 bytes
	bigResult := strings.Repeat("果", 2000) // 6000 bytes
	msgs := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: bigText}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentThinking, Text: "hidden"},
			{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "run", ToolArguments: bigArgs},
		}},
		{Role: llm.RoleToolResult, ToolName: "run", Content: []llm.ContentBlock{
			{Type: llm.ContentText, Text: bigResult},
			{Type: llm.ContentText, Text: "second-block"},
		}},
	}

	full := projectTranscript(msgs, compactionProjectionLadder[0])
	trimmed := projectTranscript(msgs, compactionProjectionLadder[1])
	emergency := projectTranscript(msgs, compactionProjectionLadder[len(compactionProjectionLadder)-1])
	for name, out := range map[string]string{"full": full, "trimmed": trimmed, "emergency": emergency} {
		if !utf8.ValidString(out) {
			t.Fatalf("%s projection is not valid UTF-8", name)
		}
		if strings.Contains(out, "hidden") {
			t.Fatalf("%s projection leaked thinking", name)
		}
	}
	if len(trimmed) >= len(full) || len(emergency) >= len(trimmed) {
		t.Fatalf("ladder did not shrink: full=%d trimmed=%d emergency=%d", len(full), len(trimmed), len(emergency))
	}
	if !strings.Contains(trimmed, "...[truncated]") {
		t.Fatal("trimmed projection missing truncation markers")
	}
	if strings.Contains(trimmed, bigArgs) || strings.Contains(emergency, bigArgs) {
		t.Fatal("tool-call arguments were not clipped on degraded rungs")
	}
	// Multi-block tool results join their text blocks before the cap applies.
	joined := projectTranscript([]llm.Message{{
		Role: llm.RoleToolResult, ToolName: "bash", Content: []llm.ContentBlock{
			{Type: llm.ContentText, Text: "one"},
			{Type: llm.ContentText, Text: "two"},
		},
	}}, compactionProjectionLadder[0])
	if !strings.Contains(joined, "one\ntwo") {
		t.Fatalf("tool_result text blocks not joined: %q", joined)
	}
}

// TestCompactionProjectionDegradesToFitBudget verifies the summarizer prompt
// is walked down the projection ladder when its estimated size exceeds the
// model window budget, so a huge tool-call argument does not make compaction
// fail outright.
func TestCompactionProjectionDegradesToFitBudget(t *testing.T) {
	prov := &compactionSummarizer{summarized: "s1",
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	bigArgs := `{"data":"` + strings.Repeat("a", 80000) + `"}`
	seed := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "goal"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentThinking, Text: "reason"},
			{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "run", ToolArguments: bigArgs},
		}},
		{Role: llm.RoleToolResult, ToolCallID: "c1", ToolName: "run",
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: strings.Repeat("r", 20000)}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "next"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "answer"}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "last"}}},
	}
	w := newReasonBase(t, prov, 1, seed)
	w.mu.Lock()
	w.contextWindow = 3000
	w.mu.Unlock()

	handleContextOp(w, event.New(TypeContextCompress, "me", nil), "")
	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		return len(msgs) > 0 && strings.Contains(msgs[0].Content[0].Text, "DIGEST(s1)")
	}, "budget-degraded compaction to apply")

	if prov.calls() != 1 {
		t.Fatalf("summarize calls = %d, want 1", prov.calls())
	}
	proj := prov.projection()
	budget := w.compactionPromptBudgetTokens()
	if budget <= 0 {
		t.Fatal("expected a positive budget for a 3000-token window")
	}
	if got := compactionPromptTokens(prov.prompt(), proj); got > budget {
		t.Fatalf("summary prompt ~%d tokens exceeds budget %d", got, budget)
	}
	if !utf8.ValidString(proj) {
		t.Fatal("degraded projection is not valid UTF-8")
	}
	if strings.Contains(proj, strings.Repeat("a", 5000)) {
		t.Fatal("huge tool-call arguments survived the budget degradation")
	}
	if !strings.Contains(proj, "...[truncated]") {
		t.Fatal("degraded projection should carry truncation markers")
	}
}

// TestCompactionDegradesAfterContextOverflow verifies a provider that rejects
// the first summarization attempt with ErrorContextLength makes the same
// compaction attempt step one rung down and retry instead of failing.
func TestCompactionDegradesAfterContextOverflow(t *testing.T) {
	prov := &compactionSummarizer{summarized: "s2", overflowFirst: 1,
		chatMessage: llm.Message{Role: llm.RoleAssistant, StopReason: "stop"}}
	bigArgs := `{"data":"` + strings.Repeat("b", 20000) + `"}`
	seed := []llm.Message{
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "goal"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{
			{Type: llm.ContentToolCall, ToolCallID: "c1", ToolName: "run", ToolArguments: bigArgs},
		}},
		{Role: llm.RoleToolResult, ToolCallID: "c1", ToolName: "run",
			Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "ok"}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "next"}}},
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "answer"}}},
		{Role: llm.RoleUser, Content: []llm.ContentBlock{{Type: llm.ContentText, Text: "last"}}},
	}
	w := newReasonBase(t, prov, 1, seed) // contextWindow 0: no budget preflight, start full

	handleContextOp(w, event.New(TypeContextCompress, "me", nil), "")
	waitCond(t, 2*time.Second, func() bool {
		msgs := w.Messages()
		return len(msgs) > 0 && strings.Contains(msgs[0].Content[0].Text, "DIGEST(s2)")
	}, "overflow-degraded compaction to apply")

	if prov.calls() != 2 {
		t.Fatalf("summarize calls = %d, want 2 (full rejected, trimmed retried)", prov.calls())
	}
	ps := prov.projections()
	if len(ps) != 2 || len(ps[1]) >= len(ps[0]) {
		t.Fatalf("projections did not shrink: lengths %d -> %d", len(ps[0]), len(ps[1]))
	}
	if !utf8.ValidString(ps[1]) || !strings.Contains(ps[1], "...[truncated]") {
		t.Fatalf("retry projection invalid/not truncated: valid=%v", utf8.ValidString(ps[1]))
	}
}
