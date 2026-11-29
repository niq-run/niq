package acp

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/niq-run/niq/core/impl/baseworker"
	"github.com/niq-run/niq/core/impl/eventbus/transport/httptrans"
	"github.com/niq-run/niq/core/itfs/event"
)

// ideWorker turns the IDE's declared fs/terminal into a session-scoped bus
// worker: one per ACP session, named acp_workspace_worker_<reason>, ephemeral,
// and callable only by that session's reason worker. The IDE stays the
// implementation of the workspace; this process only adapts bus tool calls into
// ACP requests and back.
type ideWorker struct {
	srv       *server
	id        string
	sessionID string // ACP session id carried by fs/terminal requests
	reasonID  string // the only worker allowed to call this one
	base      baseworker.BaseWorker
	ws        *httptrans.WorkerSide
}

// startIDEWorker provisions the session's workspace worker. It is ephemeral:
// no manifest, no durable identity, and a credential minted just for this
// connection. The project revokes it when the connection closes.
func startIDEWorker(ctx context.Context, srv *server, projectID, sessionID, reasonID string) (*ideWorker, error) {
	ci, err := srv.client.Context(projectID)
	if err != nil {
		return nil, fmt.Errorf("read project context: %w", err)
	}
	busURL := ci.BusURL
	if busURL == "" {
		busURL = strings.TrimRight(srv.cfg.Gateway.URL, "/") + "/p/" + url.PathEscape(projectID) + "/bus"
	}

	id := srv.workspaceWorkerID(reasonID)
	created, err := srv.client.CreateWorker(projectID, map[string]any{
		"id":        id,
		"type":      "ide",
		"tags":      []string{"acp"},
		"placement": "unmanaged-process",
		// One-shot: the host registers a memory-only identity and mints a fresh
		// token; the assembly revokes it on worker.gone.
		"ephemeral": true,
		// A bare string is the config spelling of "this type, any target"
		// (PublishPattern sets Target "*" when it unmarshals a string). The
		// worker.ready grant covers the presence broadcast; the health answer is
		// request.completed, covered by request.*.
		"publish": []string{"request.*", "worker.ready"},
		// The directory's worker.health probe is a broadcast request, so
		// receiving it requires subscribing to broadcasts of that type. Directed
		// events (tool calls, worker.discover) bypass the subscription ACL.
		"subscriptions": []string{"worker.health"},
	})
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", id, err)
	}
	if created.Credential == "" {
		return nil, fmt.Errorf("%s was created without a credential", id)
	}
	return newIDEWorker(ctx, srv, busURL, id, created.Credential, sessionID, reasonID, srv.clientCapabilities())
}

func newIDEWorker(ctx context.Context, srv *server, busURL, id, cred, sessionID, reasonID string, caps clientCaps) (*ideWorker, error) {
	ws := httptrans.NewWorkerSide(busURL, id, cred)
	if err := ws.Connect(ctx, busURL); err != nil {
		return nil, err
	}
	ch, err := ws.Receive(ctx)
	if err != nil {
		_ = ws.Close()
		return nil, err
	}

	w := &ideWorker{srv: srv, id: id, sessionID: sessionID, reasonID: reasonID, ws: ws}
	w.base = baseworker.NewBaseWorker(id, ws)
	w.base.SetPresence(baseworker.Presence{
		Type:        "ide",
		Description: "IDE bridge: read/write files and run terminal commands through the IDE.",
	})
	w.register(caps)
	// Announce presence so the directory's roster lists this worker: the
	// reason is told to discover peers from the directory, and program.call
	// validates every target against that roster — an invisible worker makes
	// ide.* calls fail with "unknown worker". Visibility control (who sees it
	// in the roster) is a directory-side design, tracked in the design doc;
	// until it exists the worker is publicly listed, and calling it is guarded
	// by the bus ACL alone.
	w.base.AnnounceReady()
	go w.loop(ctx, ch)
	return w, nil
}

func (w *ideWorker) loop(ctx context.Context, ch <-chan event.Event) {
	defer w.ws.Close()
	for {
		select {
		case <-ctx.Done():
			return
		case evt, ok := <-ch:
			if !ok {
				return
			}
			w.base.DispatchExtension(evt)
		}
	}
}

func (w *ideWorker) close() { _ = w.ws.Close() }

func (w *ideWorker) register(caps clientCaps) {
	if caps.ReadFile {
		w.base.Register(baseworker.Extension{
			Event:       "ide.read_text_file",
			Description: "Read a text file through the IDE. Includes unsaved editor buffers.",
			Parameters: baseworker.ObjectSchema(map[string]any{
				"path":  baseworker.StringSchema("Absolute path to read."),
				"line":  intSchema("Optional 1-based line to start from."),
				"limit": intSchema("Optional maximum number of lines."),
			}),
		}, func(evt event.Event) { go w.readFile(evt) })
	}
	if caps.WriteFile {
		w.base.Register(baseworker.Extension{
			Event:       "ide.write_text_file",
			Description: "Write a text file through the IDE (enters its action log and can be rolled back).",
			Parameters: baseworker.ObjectSchema(map[string]any{
				"path":    baseworker.StringSchema("Absolute path to write."),
				"content": baseworker.StringSchema("Full file content."),
			}),
		}, func(evt event.Event) { go w.writeFile(evt) })
	}
	if caps.Terminal {
		w.base.Register(baseworker.Extension{
			Event:       "ide.exec",
			Description: "Run a command in the IDE's terminal and return its output and exit code.",
			Parameters: baseworker.ObjectSchema(map[string]any{
				"command":    baseworker.StringSchema("Executable to run."),
				"args":       baseworker.ArraySchema(map[string]any{"type": "string"}),
				"cwd":        baseworker.StringSchema("Absolute working directory."),
				"env":        map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
				"timeout_ms": intSchema("Optional timeout in milliseconds (default 120000)."),
			}),
		}, func(evt event.Event) { go w.exec(evt) })
	}
}

// reply answers a bus tool call with request.completed. The send error is
// logged rather than dropped: a rejected reply is otherwise a silent timeout
// for the caller.
func (w *ideWorker) reply(tc baseworker.ToolCall, payload map[string]any) {
	evt := event.New(event.TypeRequestCompleted, w.id, payload)
	evt.RequestId = tc.CallID
	evt.TraceID = tc.TraceID
	if err := w.ws.Send(w.srv.ctx, evt, tc.CallerID); err != nil {
		w.srv.log.Printf("ide reply to %s failed: %v", tc.CallerID, err)
	}
}

func (w *ideWorker) fail(tc baseworker.ToolCall, msg string) {
	evt := event.New(event.TypeRequestFailed, w.id, map[string]any{"error": msg})
	evt.RequestId = tc.CallID
	evt.TraceID = tc.TraceID
	if err := w.ws.Send(w.srv.ctx, evt, tc.CallerID); err != nil {
		w.srv.log.Printf("ide failure reply to %s failed: %v", tc.CallerID, err)
	}
}

func (w *ideWorker) readFile(evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	path := baseworker.ArgString(tc.Args, "path")
	if path == "" {
		w.fail(tc, "path is required")
		return
	}
	params := map[string]any{"sessionId": w.sessionID, "path": path}
	if n := baseworker.ArgInt(tc.Args, "line", 0); n > 0 {
		params["line"] = n
	}
	if n := baseworker.ArgInt(tc.Args, "limit", 0); n > 0 {
		params["limit"] = n
	}
	ctx, cancel := context.WithTimeout(w.srv.ctx, 30*time.Second)
	defer cancel()
	var out struct {
		Content string `json:"content"`
	}
	if err := w.srv.callClient(ctx, "fs/read_text_file", params, &out); err != nil {
		w.fail(tc, err.Error())
		return
	}
	w.reply(tc, map[string]any{"content": out.Content})
}

func (w *ideWorker) writeFile(evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	path := baseworker.ArgString(tc.Args, "path")
	if path == "" {
		w.fail(tc, "path is required")
		return
	}
	params := map[string]any{
		"sessionId": w.sessionID,
		"path":      path,
		"content":   baseworker.ArgString(tc.Args, "content"),
	}
	ctx, cancel := context.WithTimeout(w.srv.ctx, 30*time.Second)
	defer cancel()
	if err := w.srv.callClient(ctx, "fs/write_text_file", params, nil); err != nil {
		w.fail(tc, err.Error())
		return
	}
	w.reply(tc, map[string]any{"ok": true})
}

func (w *ideWorker) exec(evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	command := baseworker.ArgString(tc.Args, "command")
	if command == "" {
		w.fail(tc, "command is required")
		return
	}
	timeout := time.Duration(baseworker.ArgInt(tc.Args, "timeout_ms", 120000)) * time.Millisecond
	ctx, cancel := context.WithTimeout(w.srv.ctx, timeout)
	defer cancel()

	params := map[string]any{
		"sessionId": w.sessionID,
		"command":   command,
		"args":      baseworker.ArgStrings(tc.Args, "args"),
	}
	if cwd := baseworker.ArgString(tc.Args, "cwd"); cwd != "" {
		params["cwd"] = cwd
	}
	if env := envArray(tc.Args["env"]); len(env) > 0 {
		params["env"] = env
	}
	var created struct {
		TerminalID string `json:"terminalId"`
	}
	if err := w.srv.callClient(ctx, "terminal/create", params, &created); err != nil {
		w.fail(tc, err.Error())
		return
	}
	if created.TerminalID == "" {
		w.fail(tc, "terminal/create returned no terminalId")
		return
	}
	release := func() {
		rctx, rcancel := context.WithTimeout(w.srv.ctx, 10*time.Second)
		defer rcancel()
		_ = w.srv.callClient(rctx, "terminal/release", map[string]any{
			"sessionId": w.sessionID, "terminalId": created.TerminalID,
		}, nil)
	}

	var exited struct {
		ExitCode *int    `json:"exitCode"`
		Signal   *string `json:"signal"`
	}
	if err := w.srv.callClient(ctx, "terminal/wait_for_exit", map[string]any{
		"sessionId": w.sessionID, "terminalId": created.TerminalID,
	}, &exited); err != nil {
		release()
		w.fail(tc, err.Error())
		return
	}
	var output struct {
		Output    string `json:"output"`
		Truncated bool   `json:"truncated"`
	}
	_ = w.srv.callClient(ctx, "terminal/output", map[string]any{
		"sessionId": w.sessionID, "terminalId": created.TerminalID,
	}, &output)
	release()

	result := map[string]any{"output": output.Output, "truncated": output.Truncated}
	if exited.ExitCode != nil {
		result["exit_code"] = *exited.ExitCode
	}
	if exited.Signal != nil {
		result["signal"] = *exited.Signal
	}
	w.reply(tc, result)
}

// intSchema is the integer counterpart to baseworker.StringSchema.
func intSchema(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func envArray(v any) []map[string]string {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]map[string]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, map[string]string{"name": k, "value": fmt.Sprint(m[k])})
	}
	return out
}
