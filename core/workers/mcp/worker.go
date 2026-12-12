package mcp

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
)

// Event types served by the mcp worker (agentic discovery + runtime management).
const (
	EvtServerList   event.EventType = "mcp.server.list"
	EvtServerAdd    event.EventType = "mcp.server.add"
	EvtServerRemove event.EventType = "mcp.server.remove"
	EvtServerUpdate event.EventType = "mcp.server.update"
	EvtToolList     event.EventType = "mcp.tool.list"
	EvtToolCall     event.EventType = "mcp.tool.call"
	EvtExpose       event.EventType = "mcp.expose"
)

// WorkerConfig is the worker's construction config.
type WorkerConfig struct {
	ID      string
	Bus     corebus.WorkerSideChannel
	Expose  string
	Fixed   bool           // config-only: no runtime server mutation or mode switch; no snapshot
	Servers []ServerConfig // static baseline (params.servers)
	// AllowedTools, when non-empty, restricts the exposed tools to these names
	// (see Config.AllowedTools).
	AllowedTools []string

	// Params is the declaration's raw construction params, kept only so the
	// readme can be customized per declaration (params.readme / readme_append and
	// {{key}} placeholders resolved by baseworker).
	Params map[string]any

	// Vault is the worker's credential handle (baseworker.Vault): Resolve when a
	// request is built, Seal when a header is written. Nil means the host wired
	// none, and header values fall back to `${env://VAR}` over the process env.
	Vault baseworker.Vault

	// PatchConfig writes this worker's own declaration (a merge patch of params).
	// Runtime server/expose changes go here, not into state: the declaration is
	// the single source of truth, and its write path seals credentials. Nil
	// means the host has no declaration store (tests, embedded): the change
	// stays in memory for this process.
	PatchConfig func(patch map[string]any) error
}

// Worker is the built-in "mcp" worker: agentic discovery + proxy of remote MCP.
type Worker struct {
	baseworker.BaseWorker
	cfg        WorkerConfig
	mu         sync.Mutex
	clients    map[string]*serverClient
	tools      map[string][]toolInfo        // per-server cached tool list
	toolEvents map[string][]event.EventType // ready mode: tool events bound per server
	started    bool
	runCtx     context.Context
	cancel     context.CancelFunc
}

// New creates the mcp worker. The static baseline (params.servers) seeds
// the client set; runtime add/remove mutate it. Persistence is the host's job
// through Snapshot/Restore — the worker only signals a durable change.
func New(cfg WorkerConfig) *Worker {
	w := &Worker{
		BaseWorker: baseworker.NewBaseWorker(idOrDefault(cfg.ID, "mcp"), cfg.Bus),
		cfg:        cfg,
		clients:    make(map[string]*serverClient),
		tools:      make(map[string][]toolInfo),
		toolEvents: make(map[string][]event.EventType),
	}
	w.SetConfigPatcher(cfg.PatchConfig)
	w.SetVault(cfg.Vault)
	w.SetPresence(baseworker.Presence{
		Type:        "mcp",
		Description: "MCP proxy: list configured servers and their tools, and call remote MCP tools.",
	})
	w.seedStaticServers()
	w.registerExtensions()
	return w
}

func idOrDefault(id, def string) string {
	if id == "" {
		return def
	}
	return id
}

// seedStaticServers installs the configured baseline as the initial client set.
// Runtime changes go back into the declaration through PatchConfig, so the
// params are the one source of truth and no runtime copy is persisted.
func (w *Worker) seedStaticServers() {
	for _, s := range w.cfg.Servers {
		w.clients[s.Name] = newServerClient(s, w.resolveValue)
	}
}

// serve registers an extension whose handler runs on its own goroutine.
//
// A handler may sit on the network for as long as the remote server takes —
// a tools/call is a full HTTP round trip, tools/list and server.add connect
// first — and the worker has ONE event loop: a synchronous handler would make
// every later request (including mcp.server.list, a purely local read) wait
// behind it. Dispatch therefore only starts the work; the answer travels over
// the bus as request.completed / request.failed whenever the handler actually
// finishes, so the caller still sees the usual request/response pair. The
// workspace worker's tools dispatch the same way.
func (w *Worker) serve(ext baseworker.Extension, h func(context.Context, event.Event)) {
	w.Register(ext, func(evt event.Event) {
		// Capture the run context at dispatch, not inside the goroutine: a
		// request accepted while the worker runs must be cancelled by Stop
		// even when its goroutine starts late.
		ctx := w.ctx()
		go h(ctx, evt)
	})
}

// ctx is the run context handlers give to remote calls: cancelled by Stop, so
// an in-flight call is aborted instead of outliving the worker. Background
// before Start (unit tests drive handlers directly).
func (w *Worker) ctx() context.Context {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.runCtx != nil {
		return w.runCtx
	}
	return context.Background()
}

func (w *Worker) registerExtensions() {
	obj := func(props map[string]any) map[string]any {
		return map[string]any{"type": "object", "properties": props}
	}
	str := func(desc string, required bool) map[string]any {
		m := map[string]any{"type": "string", "description": desc}
		return m
	}
	_ = str

	w.RegisterReadme(
		"Read this worker's usage guide: what it proxies, the event list, and how to discover "+
			"and call remote tools. Read it first, then drive the concrete events.",
		w.readmeText, w.cfg.Params)
	w.serve(baseworker.Extension{
		Event:    EvtServerList,
		Response: baseworker.ArraySchema(baseworker.ObjectSchema(map[string]any{"name": map[string]any{"type": "string"}, "url": map[string]any{"type": "string"}, "protocol": map[string]any{"type": "string"}, "status": map[string]any{"type": "string", "enum": []string{"configured", "connected"}}, "tools": map[string]any{"type": "number", "description": "cached tool count"}})),
		Description: "List configured MCP servers (name, url, tool count, status). " +
			"Call this first to discover what remote MCP servers are available.",
		Parameters: obj(map[string]any{}),
	}, w.handleServerList)
	w.serve(baseworker.Extension{
		Event:       EvtToolList,
		Response:    baseworker.ArraySchema(baseworker.ObjectSchema(map[string]any{"name": map[string]any{"type": "string"}, "description": map[string]any{"type": "string"}, "schema": map[string]any{"type": "object", "description": "the tool's input schema"}, "response": map[string]any{"type": "object", "description": "the tool's declared output schema, when the server declares one"}})),
		Description: "List the tools exposed by one MCP server (provide server).",
		Parameters: obj(map[string]any{
			"server": map[string]any{"type": "string", "description": "server name from mcp.server.list"},
		}),
	}, w.handleToolList)
	w.serve(baseworker.Extension{
		Event:       EvtToolCall,
		Response:    baseworker.StringSchema("the remote tool's content as text; when the server returns structured output, its JSON follows the text"),
		Description: "Call a tool on a remote MCP server. Provide server, tool, and arguments.",
		Parameters: obj(map[string]any{
			"server":    map[string]any{"type": "string"},
			"tool":      map[string]any{"type": "string"},
			"arguments": map[string]any{"type": "object"},
		}),
	}, w.handleToolCall)
	// Runtime mutation and mode switching are opt-out: a fixed worker is a
	// config-only tool provider (connect at start, expose tools, done).
	if !w.cfg.Fixed {
		w.serve(baseworker.Extension{
			Event:       EvtServerAdd,
			Response:    baseworker.StringSchema("confirmation naming the server"),
			Description: "Add an MCP server at runtime (persisted). Provide name, url, and optional headers/protocol/allowed_tools.",
			Parameters: obj(map[string]any{
				"name":          map[string]any{"type": "string"},
				"url":           map[string]any{"type": "string"},
				"headers":       map[string]any{"type": "object"},
				"protocol":      map[string]any{"type": "string"},
				"allowed_tools": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			}),
		}, w.handleServerAdd)
		w.serve(baseworker.Extension{
			Event:       EvtServerRemove,
			Response:    baseworker.StringSchema("confirmation naming the server"),
			Description: "Remove an MCP server at runtime (persisted). Provide name.",
			Parameters: obj(map[string]any{
				"name": map[string]any{"type": "string"},
			}),
		}, w.handleServerRemove)
		w.serve(baseworker.Extension{
			Event:       EvtServerUpdate,
			Response:    baseworker.StringSchema("confirmation naming the server"),
			Description: "Update an MCP server's url/headers/protocol/allowed_tools at runtime (persisted). Provide name and the fields to change.",
			Parameters: obj(map[string]any{
				"name":          map[string]any{"type": "string"},
				"url":           map[string]any{"type": "string"},
				"headers":       map[string]any{"type": "object"},
				"protocol":      map[string]any{"type": "string"},
				"allowed_tools": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			}),
		}, w.handleServerUpdate)
		w.serve(baseworker.Extension{
			Event:    EvtExpose,
			Response: baseworker.ObjectSchema(map[string]any{"mode": map[string]any{"type": "string", "enum": []any{ExposeAgentic, ExposeReady}}}),
			Description: "Get or set the exposure mode. agentic exposes a fixed discovery surface " +
				"(server.list / tool.list / tool.call); ready additionally flattens every remote tool " +
				"into its own capability. Omit mode to read the current mode.",
			Parameters: obj(map[string]any{
				"mode": map[string]any{"type": "string", "enum": []any{ExposeAgentic, ExposeReady}},
			}),
		}, w.handleExpose)
	}

	w.registerNotes()
}

// ── ManagedWorker lifecycle ──

func (w *Worker) Start(ctx context.Context) error {
	w.mu.Lock()
	if w.started {
		w.mu.Unlock()
		return fmt.Errorf("mcp: already started")
	}
	runCtx, cancel := context.WithCancel(ctx)
	w.cancel = cancel
	w.runCtx = runCtx
	w.started = true
	expose := w.cfg.Expose
	w.mu.Unlock()

	// Deliver checkpoint signals off the event loop (a no-op goroutine when the
	// assembly layer installed no callback).
	w.StartDurableLoop(runCtx)

	busCh, _ := w.Channel.Receive(runCtx)
	go w.watch(runCtx, busCh)
	w.AnnounceReady()

	// Ready mode exposes one capability per remote tool; the lists are fetched
	// off the start path and registered once known.
	if expose == ExposeReady {
		go w.primeReadyTools(runCtx)
	}
	return nil
}

func (w *Worker) Stop() error {
	w.mu.Lock()
	if !w.started {
		w.mu.Unlock()
		return nil
	}
	clients := make([]*serverClient, 0, len(w.clients))
	for _, c := range w.clients {
		clients = append(clients, c)
	}
	cancel := w.cancel
	w.runCtx = nil
	w.started = false
	w.mu.Unlock()

	// Cancel first, then disconnect, both OFF the worker lock: a tool call may
	// be in flight holding its client, and it must observe the cancellation
	// instead of waiting for the lock to be released.
	if cancel != nil {
		cancel()
	}
	for _, c := range clients {
		c.Close()
	}
	return nil
}

// Snapshot returns no state: servers and the exposure mode are configuration
// (params), written through PatchConfig, so the state file must not carry a
// second, conflicting copy — and never a credential.
func (w *Worker) Snapshot() ([]byte, error) { return nil, nil }

// Restore ignores any snapshot. Older builds persisted the server set (headers
// included) in the worker's state; that model is gone and those installs are
// moved into params by an operator-run migration instead of code that has to
// live here forever. A stale state file is therefore inert, not authoritative.
func (w *Worker) Restore(state []byte) error {
	return nil
}

func (w *Worker) watch(ctx context.Context, busCh <-chan event.Event) {
	for {
		select {
		case evt, ok := <-busCh:
			if !ok {
				return
			}
			w.process(evt)
		case <-ctx.Done():
			return
		}
	}
}

func (w *Worker) process(evt event.Event) {
	switch evt.Type {
	default:
		if !w.DispatchExtension(evt) {
			log.Printf("[mcp %s] no extension for event %s", w.ID(), evt.Type)
		}
	}
}

// ── agentic discovery handlers ──

func (w *Worker) handleServerList(ctx context.Context, evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	list := make([]map[string]any, 0, len(w.clients))
	for _, name := range sortedKeys(w.clients) {
		sc := w.clients[name].cfg
		status := "configured"
		if w.clients[name].connected() {
			status = "connected"
		}
		list = append(list, map[string]any{
			"name":     sc.Name,
			"url":      sc.URL,
			"protocol": firstNonEmpty(sc.Protocol, "streamable-http"),
			"status":   status,
			"tools":    len(w.tools[sc.Name]),
		})
	}
	w.reply(tc, list, "")
}

// mcpReadme is the agent-facing usage guide returned by worker.readme: the
// worker's "skill card". Read once, then drive the concrete events.
const mcpReadme = `# mcp — remote MCP proxy

This worker connects to remote MCP servers (Streamable HTTP) and proxies their
tools onto the bus, so you can reach external MCP tool providers.

## Workflow

1. mcp.server.list — list the configured servers (name, url, protocol, status,
   tool count).
2. mcp.tool.list { "server": "<name>" } — list one server's tools: name,
   description and JSON-schema parameters.
3. mcp.tool.call { "server": "<name>", "tool": "<tool>", "arguments": { ... } }
   — invoke a tool. The result arrives in the request.completed payload (text,
   usually JSON for structured results).

## Exposure modes

- agentic (default): only the discovery/management events are offered; discover
  tools on demand with the workflow above.
- ready: every remote tool is ALSO exposed as its own capability named
  mcp.<server>.<tool>, discovered like any other worker tool. If you see those
  flat names, call them directly with the tool's argument object (no
  server/tool wrapper).

## Runtime management (dynamic mode only)

- mcp.server.add { name, url, headers?, protocol? } — add and persist a server
  (connect + list).
- mcp.server.remove { name } — remove it, disconnect, withdraw its tools.
- mcp.server.update { name, url?, headers?, protocol? } — change it, reconnect,
  re-list.
- mcp.expose { mode? } — read (no mode) or switch ("agentic" | "ready").

Adding a server is privileged: it connects to an arbitrary URL and turns that
server's tools into callable capabilities.

## Notes

- Header values are credential REFERENCES, not secrets: env://NAME, vault://NAME or
  file://PATH as the whole value, or inside a template such as
  "Bearer ${env://GITHUB_TOKEN}". The host resolves them when a request is sent,
  so a rotated secret applies without a restart.
- A call that fails on a dropped session reconnects on the next call.
- The tool surface may be narrowed per server (allowed_tools on a server); tools
  absent from mcp.tool.list are not callable.`

// readmeText is the guide plus a short snapshot of the current state, so an
// agent can see the mode and the available servers without an extra call.
func (w *Worker) readmeText() string {
	w.mu.Lock()
	expose := w.cfg.Expose
	fixed := w.cfg.Fixed
	allowed := append([]string(nil), w.cfg.AllowedTools...)
	type srvInfo struct {
		name  string
		tools int
	}
	servers := make([]srvInfo, 0, len(w.clients))
	for _, name := range sortedKeys(w.clients) {
		servers = append(servers, srvInfo{name: name, tools: len(w.tools[name])})
	}
	w.mu.Unlock()

	mode := "dynamic"
	if fixed {
		mode = "fixed"
	}
	var b strings.Builder
	b.WriteString(mcpReadme)
	b.WriteString("\n\n## Current\n\n")
	fmt.Fprintf(&b, "- mode: %s\n", mode)
	fmt.Fprintf(&b, "- exposure: %s\n", expose)
	if len(allowed) > 0 {
		fmt.Fprintf(&b, "- allowed tools: %s\n", strings.Join(allowed, ", "))
	} else {
		b.WriteString("- allowed tools: all\n")
	}
	if fixed {
		b.WriteString("- management: disabled (fixed mode)\n")
	} else {
		b.WriteString("- management: mcp.server.add / mcp.server.remove / mcp.server.update / mcp.expose\n")
	}
	if len(servers) == 0 {
		b.WriteString("- servers: (none configured)\n")
	} else {
		b.WriteString("- servers:\n")
		for _, s := range servers {
			fmt.Fprintf(&b, "  - %s — %d tool(s)\n", s.name, s.tools)
		}
	}
	return b.String()
}

func (w *Worker) handleToolList(ctx context.Context, evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	server := argString(tc.Args, "server")
	info, err := w.toolsFor(ctx, server)
	if err != nil {
		w.reply(tc, "", err.Error())
		return
	}
	list := make([]map[string]any, 0, len(info))
	for _, t := range info {
		entry := map[string]any{"name": t.Name, "description": t.Description, "schema": t.Schema}
		// The result shape, when the remote server declares one: the caller
		// needs it to interpret the reply (and a PTC script to parse it).
		if t.OutputSchema != nil {
			entry["response"] = t.OutputSchema
		}
		list = append(list, entry)
	}
	w.reply(tc, list, "")
}

func (w *Worker) handleToolCall(ctx context.Context, evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	server := argString(tc.Args, "server")
	tool := argString(tc.Args, "tool")
	if !w.toolAllowed(server, tool) {
		w.reply(tc, "", fmt.Sprintf("tool %q is not allowed by config", tool))
		return
	}
	args, _ := tc.Args["arguments"].(map[string]any)
	if args == nil {
		args = map[string]any{}
	}

	w.mu.Lock()
	cl, ok := w.clients[server]
	w.mu.Unlock()
	if !ok {
		w.reply(tc, "", fmt.Sprintf("unknown server %q", server))
		return
	}
	// A failed call drops the session, so the next call reconnects.
	result, err := cl.CallTool(ctx, tool, args)
	if err != nil {
		w.reply(tc, "", err.Error())
		return
	}
	w.reply(tc, result, "")
}

// ── runtime management handlers (persisted) ──

func (w *Worker) handleServerAdd(ctx context.Context, evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	sc, perr := serverFromArgs(tc.Args)
	if perr != nil {
		w.reply(tc, "", perr.Error())
		return
	}

	w.mu.Lock()
	if _, exists := w.clients[sc.Name]; exists {
		w.mu.Unlock()
		w.reply(tc, "", fmt.Sprintf("server %q already exists", sc.Name))
		return
	}
	cl := newServerClient(sc, w.resolveValue)
	w.clients[sc.Name] = cl
	w.mu.Unlock()

	// Prime the tool cache (and, in ready mode, the dynamic watch contract). On
	// failure, roll back (the server may be offline) and surface the error.
	if _, err := w.toolsFor(ctx, sc.Name); err != nil {
		w.dropClient(sc.Name, cl)
		w.reply(tc, "", err.Error())
		return
	}
	// The declaration is the source of truth: persist the new set (the control
	// plane seals again, idempotently) and only then report success. A failed
	// write rolls the in-memory addition back.
	if err := w.persistServers(); err != nil {
		w.dropClient(sc.Name, cl)
		w.reply(tc, "", err.Error())
		return
	}
	w.reply(tc, fmt.Sprintf("added server %s (%d tools)", sc.Name, w.toolsForCached(sc.Name)), "")
}

func (w *Worker) handleServerRemove(ctx context.Context, evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	name := argString(tc.Args, "name")
	w.mu.Lock()
	cl, ok := w.clients[name]
	w.mu.Unlock()
	if !ok {
		w.reply(tc, "", fmt.Sprintf("unknown server %q", name))
		return
	}
	// Persist the set WITHOUT this server first: a failed write leaves both the
	// declaration and the running worker unchanged.
	if err := w.persistServers(name); err != nil {
		w.reply(tc, "", err.Error())
		return
	}
	w.mu.Lock()
	if w.clients[name] == cl {
		delete(w.clients, name)
		w.setTools(name, nil)
	}
	w.mu.Unlock()
	// Close off the lock: disconnecting is a network round trip, and the event
	// loop no longer has to wait for it either.
	cl.Close()
	w.reply(tc, fmt.Sprintf("removed server %s", name), "")
}

func (w *Worker) handleServerUpdate(ctx context.Context, evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	name := argString(tc.Args, "name")

	headers, hasHeaders := map[string]string(nil), false
	if hm, ok := tc.Args["headers"].(map[string]any); ok {
		headers, hasHeaders = stringMap(hm), true
	}

	w.mu.Lock()
	cl, ok := w.clients[name]
	if !ok {
		w.mu.Unlock()
		w.reply(tc, "", fmt.Sprintf("unknown server %q", name))
		return
	}
	sc := cl.cfg
	if u := argString(tc.Args, "url"); u != "" {
		sc.URL = u
	}
	if p := argString(tc.Args, "protocol"); p != "" {
		sc.Protocol = p
	}
	if raw, ok := tc.Args["allowed_tools"]; ok {
		sc.AllowedTools = stringList(raw)
	}
	if hasHeaders {
		sc.Headers = headers
	}
	next := newServerClient(sc, w.resolveValue)
	w.clients[name] = next
	w.setTools(name, nil) // stale until re-listed against the new endpoint
	w.mu.Unlock()

	// Persist before dropping the old client: a failed declaration write must
	// leave the running worker on the endpoint it actually has.
	if err := w.persistServers(); err != nil {
		w.mu.Lock()
		if w.clients[name] == next {
			w.clients[name] = cl
		}
		w.mu.Unlock()
		w.reply(tc, "", err.Error())
		return
	}
	cl.Close()

	// Re-list against the new endpoint off the reply path, then register the refreshed tools;
	// best-effort — an unreachable server simply has no tools until it recovers.
	go func() {
		if _, err := w.toolsFor(ctx, name); err != nil {
			log.Printf("[mcp %s] refresh tools for %s: %v", w.ID(), name, err)
		}
	}()
	w.reply(tc, fmt.Sprintf("updated server %s", name), "")
}

func (w *Worker) handleExpose(ctx context.Context, evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	mode := argString(tc.Args, "mode")
	if mode == "" {
		w.mu.Lock()
		cur := w.cfg.Expose
		w.mu.Unlock()
		w.reply(tc, map[string]any{"mode": cur}, "")
		return
	}
	if !validExpose(mode) {
		w.reply(tc, "", fmt.Sprintf("unknown expose mode %q (want %s or %s)", mode, ExposeAgentic, ExposeReady))
		return
	}
	// Persist first: the mode lives in the declaration, and a failed write must
	// not switch the surface the worker actually serves.
	if err := w.patchConfig(map[string]any{"expose": mode}); err != nil {
		w.reply(tc, "", err.Error())
		return
	}
	w.applyExpose(mode)
	w.reply(tc, map[string]any{"mode": mode}, "")
}

// applyExpose switches the exposed capability surface. The declaration was
// already written by the caller; withdrawing ready-mode tools happens under the
// lock, and registering them again requires re-listing, so it is primed off the
// event path.
func (w *Worker) applyExpose(mode string) {
	w.mu.Lock()
	changed := w.cfg.Expose != mode
	w.cfg.Expose = mode
	if changed && mode == ExposeAgentic {
		w.withdrawToolsLocked()
	}
	started := w.started
	w.mu.Unlock()
	if !changed {
		return
	}

	if mode == ExposeReady && started {
		go w.primeReadyTools(w.ctx())
	}
}

// withdrawToolsLocked unregisters every ready-mode tool extension, leaving the
// cached tool lists in place for a later re-registration. Caller holds w.mu.
func (w *Worker) withdrawToolsLocked() {
	for server := range w.toolEvents {
		w.unregisterToolEvents(server)
	}
}

// ── helpers ──

// toolsFor returns the tool list for a server, connecting + listing + (re)caching.
func (w *Worker) toolsFor(ctx context.Context, server string) ([]toolInfo, error) {
	w.mu.Lock()
	cl, ok := w.clients[server]
	w.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("unknown server %q", server)
	}
	info, err := cl.ListTools(ctx)
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	// The server may have been removed while we were listing; never resurrect
	// tools for a server that is no longer present.
	if _, ok := w.clients[server]; !ok {
		w.mu.Unlock()
		return nil, fmt.Errorf("server %q removed", server)
	}
	info = w.filterAllowedLocked(server, info)
	w.setTools(server, info)
	w.mu.Unlock()
	return info, nil
}

func (w *Worker) toolsForCached(server string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.tools[server])
}

// allowlistLocked returns the allowlist in force for one server: its own list,
// falling back to the worker-level list (the legacy form) when the server
// declares none. Caller holds w.mu.
func (w *Worker) allowlistLocked(server string) []string {
	if cl, ok := w.clients[server]; ok && len(cl.cfg.AllowedTools) > 0 {
		return cl.cfg.AllowedTools
	}
	return w.cfg.AllowedTools
}

// filterAllowedLocked drops tools not in the server's allowlist (all pass when
// it is unset). Applied to the freshly listed tools so the cache — and thus the
// ready surface and mcp.tool.list — only ever holds allowed tools. Caller holds
// w.mu.
func (w *Worker) filterAllowedLocked(server string, info []toolInfo) []toolInfo {
	allowList := w.allowlistLocked(server)
	if len(allowList) == 0 {
		return info
	}
	allow := make(map[string]bool, len(allowList))
	for _, n := range allowList {
		allow[n] = true
	}
	out := make([]toolInfo, 0, len(info))
	for _, t := range info {
		if allow[t.Name] {
			out = append(out, t)
		}
	}
	return out
}

// filterAllowed is filterAllowedLocked for callers outside the event loop.
func (w *Worker) filterAllowed(server string, info []toolInfo) []toolInfo {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.filterAllowedLocked(server, info)
}

// toolAllowed reports whether a tool is callable on one server under that
// server's allowlist (or the worker-level fallback).
func (w *Worker) toolAllowed(server, name string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	allowList := w.allowlistLocked(server)
	if len(allowList) == 0 {
		return true
	}
	for _, n := range allowList {
		if n == name {
			return true
		}
	}
	return false
}

// setTools caches a server's tool list and, in ready mode, binds one extension
// per tool (mcp.<server>.<tool>), replacing whatever was bound before. A server
// with no tools has its extensions withdrawn. Caller holds w.mu.
func (w *Worker) setTools(server string, info []toolInfo) {
	w.unregisterToolEvents(server)
	if len(info) == 0 {
		delete(w.tools, server)
		return
	}
	w.tools[server] = info
	if w.cfg.Expose != ExposeReady {
		return
	}
	events := make([]event.EventType, 0, len(info))
	for _, t := range info {
		evt := toolEventName(server, t.Name)
		if reservedEvent(evt) {
			log.Printf("[mcp %s] tool %s/%s not exposed: event %s is reserved", w.ID(), server, t.Name, evt)
			continue
		}
		serverName, toolName := server, t.Name
		ext := baseworker.Extension{
			Event:       evt,
			Description: firstNonEmpty(t.Description, t.Name),
			Parameters:  mapToStringSchema(t.Schema),
		}
		if t.OutputSchema != nil {
			// Republish the remote tool's declared result shape as the capability's
			// response half, so peers (and the directory roster) can see it before
			// calling.
			ext.Response = mapToStringSchema(t.OutputSchema)
		}
		w.serve(ext, func(ctx context.Context, e event.Event) { w.handleDirectCall(ctx, e, serverName, toolName) })
		events = append(events, evt)
	}
	w.toolEvents[server] = events
}

// unregisterToolEvents withdraws the tool extensions bound to one server.
// Caller holds w.mu.
func (w *Worker) unregisterToolEvents(server string) {
	if evts := w.toolEvents[server]; len(evts) > 0 {
		w.Unregister(evts...)
	}
	delete(w.toolEvents, server)
}

// reservedEvent reports whether an event type belongs to the fixed management
// group. Register replaces by event type, so a remote tool must never be
// allowed to overwrite one.
func reservedEvent(evt event.EventType) bool {
	switch evt {
	case EvtServerList, EvtServerAdd, EvtServerRemove, EvtServerUpdate, EvtToolList, EvtToolCall, EvtExpose, event.TypeWorkerReadme:
		return true
	}
	return false
}

// toolEventName is the ready-mode event type for one remote tool.
func toolEventName(server, tool string) event.EventType {
	return event.EventType("mcp." + sanitizeEvent(server) + "." + sanitizeEvent(tool))
}

// primeReadyTools fetches every server's tool list so the per-tool surface is
// registered. Runs off the start path because listing is a network call.
func (w *Worker) primeReadyTools(ctx context.Context) {
	w.mu.Lock()
	names := sortedKeys(w.clients)
	w.mu.Unlock()
	for _, name := range names {
		if ctx.Err() != nil {
			return
		}
		if _, err := w.toolsFor(ctx, name); err != nil {
			log.Printf("[mcp %s] prime %s: %v", w.ID(), name, err)
		}
	}
}

func (w *Worker) handleDirectCall(ctx context.Context, evt event.Event, server, tool string) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	args := evt.Payload
	if args == nil {
		args = map[string]any{}
	}
	w.mu.Lock()
	cl, ok := w.clients[server]
	w.mu.Unlock()
	if !ok {
		w.reply(tc, "", fmt.Sprintf("unknown server %q", server))
		return
	}
	result, err := cl.CallTool(ctx, tool, args)
	if err != nil {
		w.reply(tc, "", err.Error())
		return
	}
	w.reply(tc, result, "")
}

// patchConfig writes this worker's declaration. A host that injected no
// declaration store (tests, embedded use) simply keeps the change in memory:
// ErrConfigUnavailable is not an error here.
func (w *Worker) patchConfig(patch map[string]any) error {
	err := w.PatchConfig(patch)
	if errors.Is(err, baseworker.ErrConfigUnavailable) {
		return nil
	}
	return err
}

// persistServers writes the current server set into the declaration. Skipping a
// name lets a removal persist the set it is about to have without mutating
// memory first.
func (w *Worker) persistServers(skip ...string) error {
	return w.patchConfig(map[string]any{"servers": w.serversArg(skip...)})
}

// serversArg renders the current servers in the params shape. Header values are
// references (they were sealed on the way in); this never writes a secret.
func (w *Worker) serversArg(skip ...string) []any {
	skipped := make(map[string]bool, len(skip))
	for _, n := range skip {
		skipped[n] = true
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]any, 0, len(w.clients))
	for _, name := range sortedKeys(w.clients) {
		if skipped[name] {
			continue
		}
		sc := w.clients[name].cfg
		m := map[string]any{"name": sc.Name, "url": sc.URL}
		if sc.Protocol != "" {
			m["protocol"] = sc.Protocol
		}
		if len(sc.Headers) > 0 {
			headers := make(map[string]any, len(sc.Headers))
			for k, v := range sc.Headers {
				headers[k] = v
			}
			m["headers"] = headers
		}
		if len(sc.AllowedTools) > 0 {
			allowed := make([]any, 0, len(sc.AllowedTools))
			for _, name := range sc.AllowedTools {
				allowed = append(allowed, name)
			}
			m["allowed_tools"] = allowed
		}
		out = append(out, m)
	}
	return out
}

// dropClient removes the client this goroutine added, unless a concurrent
// remove/update already replaced it, then closes it.
func (w *Worker) dropClient(name string, cl *serverClient) {
	w.mu.Lock()
	if w.clients[name] == cl {
		delete(w.clients, name)
		w.setTools(name, nil)
	}
	w.mu.Unlock()
	cl.Close()
}

// reply answers a tool call: result is a value (a list of servers/tools, an
// object, or text) and ReplyCompleted decides how it travels.
func (w *Worker) reply(tc baseworker.ToolCall, result any, errStr string) {
	if errStr != "" {
		w.ReplyFailed(tc.CallerID, tc.CallID, errStr, tc.TraceID)
		return
	}
	w.ReplyCompleted(tc.CallerID, tc.CallID, result, tc.TraceID)
}

// resolveValue expands one header value through the injected credential handle.
// It is passed to the HTTP transport, which calls it per request: editing a
// vault entry applies to the next call without reconnecting.
func (w *Worker) resolveValue(value string) string {
	if v := w.Vault(); v != nil {
		return v.Resolve(value)
	}
	return resolveEnv(value)
}

func serverFromArgs(args map[string]any) (ServerConfig, error) {
	sc := ServerConfig{}
	sc.Name = argString(args, "name")
	sc.URL = argString(args, "url")
	sc.Protocol = argString(args, "protocol")
	sc.AllowedTools = stringList(args["allowed_tools"])
	if hm, ok := args["headers"].(map[string]any); ok {
		sc.Headers = stringMap(hm)
	}
	if sc.Name == "" || sc.URL == "" {
		return sc, fmt.Errorf("server add requires name and url")
	}
	return sc, nil
}

func stringMap(m map[string]any) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}

func argString(args map[string]any, key string) string {
	if s, ok := args[key].(string); ok {
		return s
	}
	return ""
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sanitizeEvent(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '.', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "tool"
	}
	return b.String()
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func mapToStringSchema(s any) map[string]any {
	if s == nil {
		return map[string]any{"type": "object"}
	}
	if m, ok := s.(map[string]any); ok {
		return m
	}
	return map[string]any{"type": "object", "schema": s}
}
