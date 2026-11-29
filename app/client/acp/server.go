package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"strconv"
	"strings"
	"sync"

	"github.com/niq-run/niq/app/standalone/contract"
)

// clientCaps is what the IDE declared in initialize. The IDE's fs/terminal are
// the reason an ide_worker can exist at all; without them the session is pure
// chat.
type clientCaps struct {
	ReadFile  bool
	WriteFile bool
	Terminal  bool
}

func (c clientCaps) any() bool { return c.ReadFile || c.WriteFile || c.Terminal }

// server is the ACP side of the process: it reads JSON-RPC frames from the IDE
// and dispatches them. Requests run on their own goroutine so a long prompt
// cannot block the read loop — session/cancel must be read while a prompt is in
// flight.
type server struct {
	tr     *transport
	cfg    config
	client *contract.Client
	log    *log.Logger

	ctx        context.Context
	cancel     context.CancelFunc
	instanceID string // this ACP connection; scopes workspace worker ids

	mu       sync.Mutex
	sessions map[string]*session
	caps     clientCaps

	// Outbound requests to the IDE (fs/*, terminal/*). Responses are matched
	// by id on the same read loop; ids are independent per direction.
	clientMu      sync.Mutex
	nextClientID  int
	pendingClient map[int]chan inMessage
}

// Run serves ACP on the given streams until stdin closes. Logs go to errw only:
// stdout belongs to the protocol.
func Run(in io.Reader, out, errw io.Writer) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &server{
		tr:            newTransport(in, out),
		cfg:           cfg,
		client:        cfg.client(),
		log:           log.New(errw, "niq-acp: ", log.LstdFlags),
		ctx:           ctx,
		cancel:        cancel,
		instanceID:    randomHex(4),
		sessions:      map[string]*session{},
		pendingClient: map[int]chan inMessage{},
	}
	defer s.closeAll()
	s.log.Printf("gateway=%s project=%q", cfg.Gateway.URL, cfg.Project)
	return s.serve()
}

func (s *server) serve() error {
	for {
		m, err := s.tr.read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if m.Method == "" {
			// A response to an outbound fs/terminal request.
			s.deliverClientResponse(m)
			continue
		}
		// A prompt blocks for the whole turn, so it runs off the read loop;
		// everything else (initialize, session/new, session/cancel) is quick
		// and stays in order. cancel must be read while the prompt goroutine
		// is still running.
		if m.Method == "session/prompt" {
			go s.handle(m)
			continue
		}
		s.handle(m)
	}
}

func (s *server) handle(m inMessage) {
	switch m.Method {
	case "initialize":
		s.handleInitialize(m)
	case "session/new":
		s.handleNewSession(m)
	case "session/load":
		s.handleLoadSession(m)
	case "session/prompt":
		s.handlePrompt(m)
	case "session/cancel":
		s.handleCancel(m)
	case "session/set_config_option":
		s.handleSetConfigOption(m)
	case "_session/steering":
		s.handleSteer(m)
	default:
		if len(m.ID) == 0 {
			s.log.Printf("ignoring notification %q", m.Method)
			return
		}
		_ = s.tr.fail(m.ID, codeMethodNotFound, "method not found: "+m.Method)
	}
}

func (s *server) handleInitialize(m inMessage) {
	var p struct {
		ProtocolVersion    int `json:"protocolVersion"`
		ClientCapabilities struct {
			FS struct {
				ReadTextFile  bool `json:"readTextFile"`
				WriteTextFile bool `json:"writeTextFile"`
			} `json:"fs"`
			Terminal bool `json:"terminal"`
		} `json:"clientCapabilities"`
	}
	if len(m.Params) > 0 {
		_ = json.Unmarshal(m.Params, &p)
	}
	s.mu.Lock()
	s.caps = clientCaps{
		ReadFile:  p.ClientCapabilities.FS.ReadTextFile,
		WriteFile: p.ClientCapabilities.FS.WriteTextFile,
		Terminal:  p.ClientCapabilities.Terminal,
	}
	s.mu.Unlock()

	_ = s.tr.respond(m.ID, map[string]any{
		"protocolVersion": 1,
		"agentCapabilities": map[string]any{
			"loadSession": true,
			"promptCapabilities": map[string]any{
				"image":           false,
				"audio":           false,
				"embeddedContext": false,
			},
		},
		"agentInfo":   map[string]any{"name": "niq-acp", "version": Version},
		"authMethods": []any{},
		// The _session/steering extension: mid-turn user messages without
		// cancelling the running turn (niq's input_mode "append").
		"_meta": map[string]any{
			"steering": map[string]any{"supported": true},
		},
	})
}

func (s *server) handleNewSession(m inMessage) {
	var p struct {
		Cwd string `json:"cwd"`
	}
	if len(m.Params) > 0 {
		if err := json.Unmarshal(m.Params, &p); err != nil {
			_ = s.tr.fail(m.ID, codeInvalidParams, "invalid session/new params: "+err.Error())
			return
		}
	}
	id, err := s.newSession(s.ctx, p.Cwd)
	if err != nil {
		s.log.Printf("session/new: %v", err)
		_ = s.tr.fail(m.ID, codeInternal, err.Error())
		return
	}
	resp := map[string]any{"sessionId": id}
	if sess, ok := s.session(id); ok {
		if opts := s.modelConfigOptions(sess.projectID, sess.workerID); len(opts) > 0 {
			resp["configOptions"] = opts
		}
		addWorkspaceMeta(resp, sess)
	}
	_ = s.tr.respond(m.ID, resp)
}

func (s *server) handlePrompt(m inMessage) {
	var p struct {
		SessionID string `json:"sessionId"`
		Prompt    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"prompt"`
		Meta struct {
			Niq struct {
				InputMode string `json:"input_mode"`
			} `json:"niq.run"`
		} `json:"_meta"`
	}
	if err := json.Unmarshal(m.Params, &p); err != nil {
		_ = s.tr.fail(m.ID, codeInvalidParams, "invalid session/prompt params: "+err.Error())
		return
	}
	mode := p.Meta.Niq.InputMode
	switch mode {
	case "", "append", "interrupt", "schedule":
	default:
		_ = s.tr.fail(m.ID, codeInvalidParams,
			`_meta["niq.run"].input_mode must be "append", "interrupt" or "schedule", got `+mode)
		return
	}
	sess, ok := s.session(p.SessionID)
	if !ok {
		_ = s.tr.fail(m.ID, codeInvalidParams, "unknown session: "+p.SessionID)
		return
	}
	blocks := make([]contract.Block, 0, len(p.Prompt))
	for _, b := range p.Prompt {
		if b.Type == "text" && b.Text != "" {
			blocks = append(blocks, contract.Block{Type: "text", Text: b.Text})
		}
	}
	if len(blocks) == 0 {
		_ = s.tr.fail(m.ID, codeInvalidParams, "prompt has no text content (M1 supports text only)")
		return
	}

	stop, err := sess.Prompt(s.ctx, blocks, mode)
	if err != nil {
		switch {
		case errors.Is(err, errSessionBusy):
			_ = s.tr.fail(m.ID, codeInvalidRequest, err.Error())
		case errors.Is(err, context.Canceled):
			_ = s.tr.fail(m.ID, codeInternal, "agent is shutting down")
		default:
			s.log.Printf("session/prompt: %v", err)
			_ = s.tr.fail(m.ID, codeInternal, err.Error())
		}
		return
	}
	_ = s.tr.respond(m.ID, map[string]any{"stopReason": stop})
}

func (s *server) handleCancel(m inMessage) {
	var p struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(m.Params, &p); err != nil {
		s.log.Printf("session/cancel: %v", err)
		return
	}
	if sess, ok := s.session(p.SessionID); ok {
		sess.Cancel()
	}
}

// modelValueSep separates provider from model inside a config-option value.
// The value is opaque to the IDE; the display name is what the user sees.
const modelValueSep = "\x1f"

// modelConfigOptions builds the ACP "select" config option for a reason
// worker's provider+model. It returns nil when the worker reports none, so the
// session/new response simply omits the field.
func (s *server) modelConfigOptions(projectID, workerID string) []any {
	list, err := s.client.WorkerProviders(projectID, workerID)
	if err != nil {
		s.log.Printf("providers for %s: %v", workerID, err)
		return nil
	}
	var options []any
	first := ""
	current := ""
	for _, p := range list.Providers {
		for _, m := range p.Models {
			v := p.Name + modelValueSep + m
			if first == "" {
				first = v
			}
			options = append(options, map[string]any{"value": v, "name": p.Name + " / " + m})
			if p.Name == list.Current.Provider && m == list.Current.Model {
				current = v
			}
		}
	}
	if len(options) == 0 {
		return nil
	}
	if current == "" {
		current = first
	}
	return []any{map[string]any{
		"id":           "model",
		"name":         "Model",
		"type":         "select",
		"currentValue": current,
		"options":      options,
	}}
}

func (s *server) handleSetConfigOption(m inMessage) {
	var p struct {
		SessionID string          `json:"sessionId"`
		ConfigID  string          `json:"configId"`
		Type      string          `json:"type"`
		Value     json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(m.Params, &p); err != nil {
		_ = s.tr.fail(m.ID, codeInvalidParams, "invalid session/set_config_option params: "+err.Error())
		return
	}
	if p.ConfigID != "model" || p.Type == "boolean" {
		_ = s.tr.fail(m.ID, codeInvalidParams, "unsupported config option: "+p.ConfigID)
		return
	}
	var value string
	if err := json.Unmarshal(p.Value, &value); err != nil {
		_ = s.tr.fail(m.ID, codeInvalidParams, "model value must be a string")
		return
	}
	provider, model, ok := strings.Cut(value, modelValueSep)
	if !ok || provider == "" || model == "" {
		_ = s.tr.fail(m.ID, codeInvalidParams, "invalid model value")
		return
	}
	sess, ok := s.session(p.SessionID)
	if !ok {
		_ = s.tr.fail(m.ID, codeInvalidParams, "unknown session: "+p.SessionID)
		return
	}
	sw, err := s.client.SetWorkerProvider(sess.projectID, sess.workerID, provider, model)
	if err != nil {
		_ = s.tr.fail(m.ID, codeInternal, err.Error())
		return
	}
	if !sw.Done {
		msg := sw.Error
		if msg == "" {
			msg = "the worker did not apply the switch"
		}
		_ = s.tr.fail(m.ID, codeInternal, msg)
		return
	}
	resp := map[string]any{}
	opts := s.modelConfigOptions(sess.projectID, sess.workerID)
	if opts == nil {
		opts = []any{}
	}
	resp["configOptions"] = opts
	_ = s.tr.respond(m.ID, resp)
}

func (s *server) session(id string) (*session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[id]
	return sess, ok
}

func (s *server) closeAll() {
	s.cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.sessions {
		sess.close()
	}
}

func (s *server) deliverClientResponse(m inMessage) {
	var id int
	if err := json.Unmarshal(m.ID, &id); err != nil {
		return
	}
	s.clientMu.Lock()
	ch := s.pendingClient[id]
	s.clientMu.Unlock()
	if ch != nil {
		ch <- m
	}
}

// callClient sends a request to the IDE (fs/*, terminal/*) and waits for its
// response. It is only called after initialize declared the capability.
func (s *server) callClient(ctx context.Context, method string, params, out any) error {
	s.clientMu.Lock()
	id := s.nextClientID
	s.nextClientID++
	ch := make(chan inMessage, 1)
	s.pendingClient[id] = ch
	s.clientMu.Unlock()
	defer func() {
		s.clientMu.Lock()
		delete(s.pendingClient, id)
		s.clientMu.Unlock()
	}()

	if err := s.tr.write(outMessage{
		ID:     json.RawMessage(strconv.Itoa(id)),
		Method: method,
		Params: params,
	}); err != nil {
		return err
	}
	select {
	case resp := <-ch:
		if resp.Error != nil {
			return fmt.Errorf("%s: %s", method, resp.Error.Message)
		}
		if out != nil && len(resp.Result) > 0 {
			return json.Unmarshal(resp.Result, out)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// workspaceWorkerID is the connection-scoped id of this session's workspace
// worker. Two ACP clients on the same reason get different ids.
func (s *server) workspaceWorkerID(reasonID string) string {
	return "acp_workspace_worker_" + reasonID + "_" + s.instanceID
}

// addWorkspaceMeta exposes the (otherwise invisible) workspace worker id to the
// IDE. It is informational; the agent reaches the worker by this id.
func addWorkspaceMeta(resp map[string]any, sess *session) {
	if sess != nil && sess.ide != nil {
		resp["_meta"] = map[string]any{"niq.run/workspace_worker_id": sess.ide.id}
	}
}

func (s *server) clientCapabilities() clientCaps {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.caps
}

func (s *server) sendMessage(sessionID, trace, text string) {
	s.sendUpdate(sessionID, "agent_message_chunk", trace, text)
}

func (s *server) sendUserMessage(sessionID, text string) {
	s.sendUpdate(sessionID, "user_message_chunk", "", text)
}

func (s *server) sendThought(sessionID, trace, text string) {
	id := trace
	if id != "" {
		id += "-thought"
	}
	s.sendUpdate(sessionID, "agent_thought_chunk", id, text)
}

func (s *server) sendUpdate(sessionID, kind, messageID, text string) {
	if text == "" {
		return
	}
	update := map[string]any{
		"sessionUpdate": kind,
		"content":       map[string]any{"type": "text", "text": text},
	}
	if messageID != "" {
		update["messageId"] = messageID
	}
	if err := s.tr.notify("session/update", map[string]any{
		"sessionId": sessionID,
		"update":    update,
	}); err != nil {
		s.log.Printf("send %s: %v", kind, err)
	}
}
