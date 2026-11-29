package acp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/niq-run/niq/app/standalone/contract"
)

var errSessionBusy = errors.New("session is busy: a prompt is already running")

// session is one ACP conversation: one reason worker on one project, plus the
// live event subscription that feeds its turn.
type session struct {
	id        string
	srv       *server
	projectID string
	workerID  string

	stream       *contract.Stream
	streamCancel context.CancelFunc
	events       chan contract.Event
	streamErr    chan error

	// ide is this session's ephemeral workspace worker (nil when the IDE
	// declared no fs/terminal). It is closed with the session.
	ide *ideWorker

	cancelRequested chan struct{}

	mu            sync.Mutex
	busy          bool
	sawText       bool
	turnStarted   bool
	cancelPending bool
	trace         string

	// turnEnd is closed once when the turn's owner returns, with turnStop
	// holding the stop reason. Mode-carrying inputs that ride a running turn
	// wait on it instead of competing with the owner for stream events.
	turnEnd  chan struct{}
	turnStop string
}

// newSession ensures the project is running, creates a reason worker, opens the
// event stream, and registers the session. The reason worker is durable; the
// session's acp_workspace_worker is ephemeral and goes away with the connection.
func (s *server) newSession(ctx context.Context, cwd string) (string, error) {
	projectID, err := s.resolveProject(ctx, s.cfg.Project)
	if err != nil {
		return "", err
	}
	if err := s.ensureProject(ctx, projectID); err != nil {
		return "", err
	}

	spec := map[string]any{
		"type": "reason",
		"id":   "acp-" + randomHex(4),
	}
	if p := s.cfg.reasonParams(); len(p) > 0 {
		spec["params"] = p
	}
	created, err := s.client.CreateWorker(projectID, spec)
	if err != nil {
		return "", fmt.Errorf("create reason worker (is an LLM provider configured for project %q?): %w", projectID, err)
	}
	sid := projectID + ":" + created.ID

	streamCtx, cancel := context.WithCancel(context.Background())
	stream, err := s.client.Follow(streamCtx, projectID)
	if err != nil {
		cancel()
		return "", fmt.Errorf("open event stream: %w", err)
	}

	sess := &session{
		id:              sid,
		srv:             s,
		projectID:       projectID,
		workerID:        created.ID,
		stream:          stream,
		streamCancel:    cancel,
		events:          make(chan contract.Event, 256),
		streamErr:       make(chan error, 1),
		cancelRequested: make(chan struct{}, 1),
	}

	// The IDE's fs/terminal are the workspace; if it declared them, give this
	// session its own one-shot workspace worker, callable only by this reason.
	if s.clientCapabilities().any() {
		iw, err := startIDEWorker(ctx, s, projectID, sid, created.ID)
		if err != nil {
			cancel()
			_ = stream.Close()
			return "", err
		}
		sess.ide = iw
	}

	go sess.readLoop(streamCtx)

	s.mu.Lock()
	s.sessions[sess.id] = sess
	s.mu.Unlock()

	// cwd is accepted for protocol completeness; the project comes from config.
	_ = cwd
	return sess.id, nil
}

func (s *session) readLoop(ctx context.Context) {
	for {
		ev, err := s.stream.Next()
		if err != nil {
			select {
			case s.streamErr <- err:
			default:
			}
			return
		}
		// The stream carries the whole project; keep the session's own worker
		// (as sender or target) and drop everything else.
		if ev.WorkerID != s.workerID && ev.TargetWorkerID != s.workerID {
			continue
		}
		select {
		case s.events <- ev:
		case <-ctx.Done():
			return
		}
	}
}

// Prompt sends one user turn and blocks until it ends. It returns the ACP stop
// reason ("end_turn" or "cancelled").
//
// mode passes niq's input_mode through ("", "append", "interrupt" or
// "schedule"; see the reason worker's handleInput for the semantics). With a
// mode set the call is allowed on a busy session — the message rides the
// running turn instead of owning it, waiting for its owner to finish — while
// an empty mode keeps the strict one-prompt-at-a-time rule ACP v1 clients
// expect.
func (s *session) Prompt(ctx context.Context, blocks []contract.Block, mode string) (string, error) {
	s.mu.Lock()
	if s.busy {
		if mode == "" {
			s.mu.Unlock()
			return "", errSessionBusy
		}
		// A mode-carrying input supplements the running turn: it must not
		// reset the turn's bookkeeping (trace, sawText) or steal the busy
		// flag, and it must not join the owner's event loop — two waiters on
		// one stream would compete for events, and the rider would never see
		// the turn end. It waits for the owner's broadcast instead.
		done := s.turnEnd
		s.mu.Unlock()
		if err := s.sendInput(blocks, mode); err != nil {
			return "", err
		}
		if done == nil { // the owner finished between the check and here
			return "end_turn", nil
		}
		select {
		case <-done:
			s.mu.Lock()
			stop := s.turnStop
			s.mu.Unlock()
			return stop, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}

	end := make(chan struct{})
	s.busy, s.sawText, s.turnStarted, s.trace = true, false, false, ""
	s.turnEnd, s.turnStop = end, ""
	cancelledEarly := s.cancelPending
	s.cancelPending = false
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy = false
		s.turnEnd = nil
		s.mu.Unlock()
	}()
	if cancelledEarly {
		s.finishTurn(end, "cancelled")
		return "cancelled", nil
	}
	if err := s.sendInput(blocks, mode); err != nil {
		s.finishTurn(end, "end_turn")
		return "", err
	}

	for {
		select {
		case <-ctx.Done():
			s.finishTurn(end, "cancelled")
			return "", ctx.Err()
		case <-s.cancelRequested:
			_ = s.srv.client.Abort(s.projectID, s.workerID)
			s.finishTurn(end, "cancelled")
			return "cancelled", nil
		case err := <-s.streamErr:
			s.finishTurn(end, "end_turn")
			return "", fmt.Errorf("event stream: %w", err)
		case ev := <-s.events:
			stop, done := s.handleEvent(ev)
			if done {
				s.finishTurn(end, stop)
				return stop, nil
			}
		}
	}
}

// finishTurn publishes the owner's stop reason to any riders and releases the
// turn. Call this on every owner exit path.
func (s *session) finishTurn(end chan struct{}, stop string) {
	s.mu.Lock()
	s.turnStop = stop
	s.mu.Unlock()
	close(end)
}

// withWorkspaceReminder tells the model which connection-scoped workspace
// worker belongs to this IDE. The reminder rides in the user message (the
// reason's input converter keeps <system-reminder> text as-is), so it is
// persisted with the turn and survives a session/load replay.
func (s *session) withWorkspaceReminder(blocks []contract.Block) []contract.Block {
	if s.ide == nil {
		return blocks
	}
	text := fmt.Sprintf(`<system-reminder>
这条消息来自一个 ACP 客户端（编辑器）。该客户端同时提供了 id 为 %q 的 acp_workspace_worker，用于读写文件和执行命令；如果用户要求查看/编辑文件或运行命令，请通过 request 调用这个 worker（event 为 ide.read_text_file / ide.write_text_file / ide.exec）。
</system-reminder>`, s.ide.id)
	return append([]contract.Block{{Type: "text", Text: text}}, blocks...)
}

// sendInput posts one user message to the reason worker. mode passes niq's
// input_mode through; "" keeps the worker's default (append).
func (s *session) sendInput(blocks []contract.Block, mode string) error {
	blocks = s.withWorkspaceReminder(blocks)
	if err := s.srv.client.SendInput(s.projectID, contract.Input{
		Content:   blocks,
		Targets:   []string{s.workerID},
		InputMode: mode,
	}); err != nil {
		return fmt.Errorf("send input: %w", err)
	}
	return nil
}

// Steer implements the `_session/steering` extension's outcome machine: send a
// user message without cancelling whatever is running. A busy session gets the
// message appended — niq's input_mode "append" supplements the ongoing thought
// and schedules a fresh round without interrupting the in-flight call, which is
// exactly steer semantics. An idle session starts a new turn like
// session/prompt, unless the client asked to be told to use session/prompt
// instead (idleBehavior "promptRequired").
func (s *session) Steer(ctx context.Context, blocks []contract.Block, idleBehavior string) (string, error) {
	s.mu.Lock()
	busy := s.busy
	s.mu.Unlock()
	if busy {
		if err := s.sendInput(blocks, "append"); err != nil {
			return "", err
		}
		// Delivery confirmation, as the extension prescribes: echo the text
		// so the client sees the message land in the running turn.
		var text strings.Builder
		for _, b := range blocks {
			text.WriteString(b.Text)
		}
		s.srv.sendUpdate(s.id, "user_message_chunk", "", text.String())
		return "injected", nil
	}
	if idleBehavior == "promptRequired" {
		return "promptRequired", nil
	}
	// A new turn, but the steering request returns at once; the turn's output
	// arrives as session/update notifications and the eventual stopReason has
	// no requester.
	go func() {
		_, _ = s.Prompt(ctx, blocks, "")
	}()
	return "startedNewTurn", nil
}

// handleEvent folds one bus event into the turn. The trace is latched from
// reason.start; input events are published with trace_id == their own event id,
// and the reason worker carries that trace for the whole round.
func (s *session) handleEvent(ev contract.Event) (stop string, done bool) {
	// Bus tool calls are ordinary events with a RequestId: the reason worker
	// dispatches the capability type, and the owner answers with request.*.
	if s.turnStarted && s.matches(ev) {
		switch ev.Type {
		case "request.completed", "request.failed", "request.rejected", "request.progressed":
			s.srv.sendToolUpdate(s.id, ev)
			return "", false
		}
		if ev.RequestID != "" && ev.WorkerID == s.workerID {
			s.srv.sendToolCall(s.id, ev)
			return "", false
		}
	}

	switch ev.Type {
	case "reason.start":
		s.turnStarted = true
		if s.trace == "" {
			s.trace = ev.TraceID
		}
	case "reason.thinking_delta":
		if s.turnStarted && s.matches(ev) {
			if text := eventText(ev); text != "" {
				s.srv.sendThought(s.id, ev.TraceID, text)
			}
		}
	case "reason.text_delta":
		if s.turnStarted && s.matches(ev) {
			if text := eventText(ev); text != "" {
				s.sawText = true
				s.srv.sendMessage(s.id, ev.TraceID, text)
			}
		}
	case "reason.response":
		// Requiring reason.start first makes a cancelled turn's late events
		// harmless: they arrive before the next turn's start and are ignored.
		if !s.turnStarted || !s.matches(ev) {
			return "", false
		}
		// A provider that does not stream sends no deltas: forward the whole
		// response as one chunk. A streaming one already sent it.
		if !s.sawText {
			if text := eventText(ev); text != "" {
				s.srv.sendMessage(s.id, ev.TraceID, text)
			}
		}
		return "end_turn", true
	case "reason.interrupted":
		if s.turnStarted && s.matches(ev) {
			return "cancelled", true
		}
	}
	return "", false
}

// matches reports whether an event belongs to the current turn. An empty trace
// is accepted while the turn is still latching one.
func (s *session) matches(ev contract.Event) bool {
	return s.trace == "" || ev.TraceID == "" || ev.TraceID == s.trace
}

// Cancel interrupts the running turn, if any. A cancel that arrives just before
// the prompt goroutine starts is remembered and applied when it does; a cancel
// while fully idle cannot leak into a later prompt because prompt and cancel
// are ordered by the client.
func (s *session) Cancel() {
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		select {
		case s.cancelRequested <- struct{}{}:
		default:
		}
		return
	}
	s.cancelPending = true
	s.mu.Unlock()
}

func (s *session) close() {
	if s.ide != nil {
		s.ide.close()
	}
	s.streamCancel()
	_ = s.stream.Close()
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "00000000"
	}
	return hex.EncodeToString(b)
}
