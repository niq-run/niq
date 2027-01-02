package mcp

import (
	"context"
	"errors"
	"fmt"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
	"github.com/niq-run/niq/core/kit/secret"
)

// Event types served by the mcp worker (agentic discovery + runtime management).
const (
	EvtServerList   event.EventType = "mcp.server.list"
	EvtServerAdd    event.EventType = "mcp.server.add"
	EvtServerRemove event.EventType = "mcp.server.remove"
	EvtServerUpdate event.EventType = "mcp.server.update"
	EvtToolList     event.EventType = "mcp.tool.list"
	EvtToolDesc     event.EventType = "mcp.tool.desc"
	EvtToolCall     event.EventType = "mcp.tool.call"
)

// WorkerConfig is the worker's construction config.
type WorkerConfig struct {
	ID      string
	Events  coreworker.Outbox
	Servers []ServerConfig // static baseline (params.servers)
	// AllowedTools, when non-empty, restricts the exposed tools to these names
	// (see Config.AllowedTools).
	AllowedTools []string
	// Approver is the worker id that receives elicitation.request for MCP
	// elicitation. Empty disables the approval flow (elicitation requests are
	// declined immediately). The app builder defaults this to the user worker
	// and persists approver.set back into params.approver, mirroring workspace.
	Approver string

	// Params is the declaration's raw construction params, kept only so the
	// readme can be customized per declaration (params.readme / readme_append and
	// {{key}} placeholders resolved by baseworker).
	Params map[string]any

	// Credentials is the worker's credential handle (baseworker.Credentials):
	// Resolve when a request is built. Nil means the host wired none, and header
	// values fall back to `${env://VAR}` over the process env.
	Credentials baseworker.Credentials

	// Secrets is the read-only view of structured secrets (kind=token|oauth),
	// injected by the host. Auth configs read their token/bundle from here; the
	// credential worker writes it.
	Secrets secret.Reader
	// CredentialWorker is the bus id of the credential broker. Empty defaults to
	// "credential".
	CredentialWorker string
	// EnsureCredential is an optional direct hook (tests/embedded); nil calls
	// the credential worker over the bus.
	EnsureCredential func(context.Context, map[string]any) (map[string]any, error)

	// PatchConfig writes this worker's own declaration (a merge patch of params).
	// Runtime server changes go here, not into state: the declaration is
	// the single source of truth, and its write path seals credentials. Nil
	// means the host has no declaration store (tests, embedded): the change
	// stays in memory for this process.
	PatchConfig func(patch map[string]any) error
}

// Worker is the built-in "mcp" worker: agentic discovery + proxy of remote MCP.
type Worker struct {
	baseworker.BaseWorker
	cfg         WorkerConfig
	mu          sync.Mutex
	clients     map[string]*serverClient
	tools       map[string][]toolInfo // per-server cached tool list
	toolsExpiry map[string]time.Time  // per-server cache expiry from ttlMs (absent = no TTL expiry)
	approver    string

	eventMu  sync.Mutex
	eventSub map[string]*eventSubscription
	subSeq   uint64

	pendingMu          sync.Mutex
	pendingElicitation map[string]*pendingElicit

	started bool
	runCtx  context.Context
	cancel  context.CancelFunc
}

// New creates the mcp worker. The static baseline (params.servers) seeds
// the client set; runtime add/remove mutate it. Persistence is the host's job
// through Snapshot/Restore — the worker only signals a durable change.
func New(cfg WorkerConfig) *Worker {
	w := &Worker{
		BaseWorker:         baseworker.NewBaseWorker(idOrDefault(cfg.ID, "mcp"), cfg.Events),
		cfg:                cfg,
		clients:            make(map[string]*serverClient),
		tools:              make(map[string][]toolInfo),
		toolsExpiry:        make(map[string]time.Time),
		approver:           cfg.Approver,
		eventSub:           make(map[string]*eventSubscription),
		pendingElicitation: make(map[string]*pendingElicit),
	}
	w.SetConfigPatcher(cfg.PatchConfig)
	w.SetCredentials(cfg.Credentials)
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
		w.clients[s.Name] = w.newClient(s)
	}
}

// newClient builds a server client wired to this worker. The tools-changed
// callback is bound to the created client so a notification from a replaced
// client cannot touch the cache of its successor.
func (w *Worker) newClient(sc ServerConfig) *serverClient {
	var cl *serverClient
	hooks := clientHooks{
		onToolsChanged: func() { w.toolsChanged(sc.Name, cl) },
		onElicit:       w.handleElicit,
	}
	if sc.Auth != nil {
		authCfg := *sc.Auth
		serverName := sc.Name
		serverURL := sc.URL
		hooks.authorize = func(ctx context.Context, force bool) (string, error) {
			return w.authorizationHeader(ctx, serverName, serverURL, &authCfg, force)
		}
	}
	cl = newServerClient(sc, w.resolveValue, hooks)
	return cl
}

// toolsChanged handles notifications/tools/list_changed: drop the stale cache
// immediately and refresh it in the background. The SDK has already
// invalidated its own list cache by the time this handler runs.
func (w *Worker) toolsChanged(name string, cl *serverClient) {
	w.mu.Lock()
	if w.clients[name] != cl {
		w.mu.Unlock()
		return
	}
	w.setTools(name, nil)
	w.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(w.ctx(), 30*time.Second)
		defer cancel()
		if _, err := w.toolsForRefresh(ctx, name, true); err != nil {
			log.Printf("[mcp %s] refresh tools for %s after list_changed: %v", w.ID(), name, err)
		}
	}()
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
		Event: EvtServerList,
		Response: baseworker.ArraySchema(baseworker.ObjectSchema(map[string]any{
			"name":             map[string]any{"type": "string"},
			"url":              map[string]any{"type": "string"},
			"protocol":         map[string]any{"type": "string"},
			"status":           map[string]any{"type": "string", "enum": []string{"configured", "connected"}},
			"tools":            map[string]any{"type": "number", "description": "cached tool count"},
			"protocol_version": map[string]any{"type": "string", "description": "negotiated MCP protocol version, once connected"},
			"server_info": map[string]any{"type": "object", "description": "remote server identity from initialize/server/discover", "properties": map[string]any{
				"name": map[string]any{"type": "string"}, "version": map[string]any{"type": "string"},
			}},
		})),
		Description: "List configured MCP servers (name, url, tool count, status). " +
			"Call this first to discover what remote MCP servers are available.",
		Parameters: obj(map[string]any{}),
	}, w.handleServerList)
	w.serve(baseworker.Extension{
		Event:       EvtToolList,
		Response:    baseworker.ArraySchema(baseworker.ObjectSchema(map[string]any{"name": map[string]any{"type": "string"}, "description": map[string]any{"type": "string"}})),
		Description: "List the tools exposed by one MCP server (provide server). Names and one-line descriptions only; use mcp.tool.desc for the full definition. Served from the cached list; pass refresh to re-fetch.",
		Parameters: obj(map[string]any{
			"server":  map[string]any{"type": "string", "description": "server name from mcp.server.list"},
			"refresh": map[string]any{"type": "boolean", "description": "re-fetch from the server instead of using the cached list"},
		}),
	}, w.handleToolList)
	w.serve(baseworker.Extension{
		Event: EvtToolDesc,
		Response: map[string]any{
			"description": "An array of definitions in request order; a name that is unknown or filtered out " +
				"becomes {\"name\", \"error\"} in its slot instead of failing the whole call.",
			"type":  "array",
			"items": toolDefinitionSchema(),
		},
		Description: "Describe tools: each one's input schema and declared output schema. " +
			"Provide server and tools (an array of names from mcp.tool.list).",
		Parameters: obj(map[string]any{
			"server": map[string]any{"type": "string", "description": "server name from mcp.server.list"},
			"tools": map[string]any{"type": "array", "items": map[string]any{"type": "string"},
				"description": "tool names from mcp.tool.list; the reply is an array in the same order"},
		}),
	}, w.handleToolDesc)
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
	// Runtime mutation is always available: a worker's server set is
	// configuration, and the control plane owns the declaration write.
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
			"auth":          map[string]any{"type": "object", "description": "token|oauth acquisition config; credentials live in the secret store"},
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
			"auth":          map[string]any{"type": "object", "description": "token|oauth acquisition config; null clears"},
		}),
	}, w.handleServerUpdate)

	w.registerEventExtensions()
	w.registerElicitationExtensions()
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
	w.mu.Unlock()

	// Deliver checkpoint signals off the event loop (a no-op goroutine when the
	// assembly layer installed no callback).
	w.StartDurableLoop(runCtx)

	inbox, err := w.OpenInbox(runCtx)
	if err != nil {
		cancel()
		w.mu.Lock()
		w.started = false
		w.cancel = nil
		w.runCtx = nil
		w.mu.Unlock()
		return err
	}
	go w.watch(runCtx, inbox)
	w.AnnounceReady()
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
	w.CloseInbox()
	w.stopAllEventSubscriptions("worker stopped")
	w.rejectPendingElicitations()
	for _, c := range clients {
		c.Close()
	}
	return nil
}

// Snapshot returns no state: servers are configuration (params), written through
// PatchConfig, so the state file must not carry a second, conflicting copy — and
// never a credential.
func (w *Worker) Snapshot() ([]byte, error) { return nil, nil }

// Restore ignores any snapshot. Older builds persisted the server set (headers
// included) in the worker's state; that model is gone and those installs are
// moved into params by an operator-run migration instead of code that has to
// live here forever. A stale state file is therefore inert, not authoritative.
func (w *Worker) Restore(state []byte) error {
	return nil
}

func (w *Worker) watch(ctx context.Context, inbox *baseworker.Inbox) {
	w.ServeInbox(ctx, inbox, func(_ context.Context, evt event.Event) { w.process(evt) })
}

func (w *Worker) process(evt event.Event) {
	// A human-worker acknowledgement of our elicitation.request is not a tool
	// reply; the real answer arrives later as elicitation.response.
	if evt.Type == event.TypeRequestCompleted {
		if _, ok := evt.Payload["elicitation_id"]; ok {
			return
		}
	}
	switch evt.Type {
	case event.TypeWorkerGone:
		// Recycle event subscriptions whose subscriber left the bus.
		w.onWorkerGone(evt.WorkerId)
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
		cl := w.clients[name]
		sc := cl.cfg
		connected, protocolVersion, serverInfo := cl.status()
		status := "configured"
		if connected {
			status = "connected"
		}
		entry := map[string]any{
			"name":     sc.Name,
			"url":      sc.URL,
			"protocol": firstNonEmpty(sc.Protocol, "streamable-http"),
			"status":   status,
			"tools":    len(w.tools[sc.Name]),
		}
		if protocolVersion != "" {
			entry["protocol_version"] = protocolVersion
		}
		if serverInfo != nil {
			entry["server_info"] = map[string]any{
				"name":    serverInfo.Name,
				"version": serverInfo.Version,
			}
		}
		list = append(list, entry)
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
2. mcp.tool.list { "server": "<name>" } — list one server's tools by name and
   one-line description. Deliberately no schemas: a whole registry of full
   definitions is usually too large for a prompt.
3. mcp.tool.desc { "server": "<name>", "tools": ["<tool>", ...] } — the chosen
   tools' input schemas (and their declared output schemas, when present). The
   reply is an array in request order. Call this only for the tools you are
   about to invoke.
4. mcp.tool.call { "server": "<name>", "tool": "<tool>", "arguments": { ... } }
   — invoke a tool. The result arrives in the request.completed payload (text,
   usually JSON for structured results).

## Runtime management

- mcp.server.add { name, url, headers?, protocol?, allowed_tools? } — add and
  persist a server (connect + list).
- mcp.server.remove { name } — remove it, disconnect, withdraw its tools.
- mcp.server.update { name, url?, headers?, protocol?, allowed_tools? } — change
  it, reconnect, re-list.

Adding a server is privileged: it connects to an arbitrary URL and turns that
server's tools into callable capabilities.

## MCP Events (poll)

When a remote server negotiates 2026-07-28+ and advertises
io.modelcontextprotocol/events:

- mcp.event.list { server } — list that server's event types.
- mcp.event.subscribe { server, event, arguments?, cursor?, max_age_ms?, max_events? }
  — poll for events and deliver each one DIRECTED to the subscribing worker as
  an mcp.event notification {server, subscription_id, event_id, name, timestamp,
  data, cursor}; duplicates by event_id are suppressed and gaps carry truncated:true.
- mcp.event.unsubscribe { subscription_id } — stop one of your subscriptions.
- mcp.event.subscriptions { server? } — inspect active subscriptions.

Only poll delivery is supported; subscriptions are runtime state (a restart
starts from now) and belong to one server + one subscriber.

## Elicitation approval

Remote elicitation/create requests are routed to the configured approver
(params.approver; the app defaults it to the user worker, explicit "" disables
the flow) as elicitation.request {purpose:"mcp.elicitation", ...}. The responder
answers with elicitation.response {request_id, action, content?}; action=accept
returns accept (form content optional) and retries the original call, false
declines. approver.set { approver } hands the role to another worker.

## Auth (token / oauth)

A server may configure "auth" instead of static Authorization headers:
{"type":"token","name":"token/github"} or an OAuth config (type:"oauth",
token_endpoint, client_id, optional device_authorization_endpoint,
client_secret_ref as a credential reference, resource, issuer, scopes).
Missing/expired credentials are obtained through the credential worker on the
bus (credential.ensure); the credential worker writes a structured secret
(kind=token or kind=oauth) into the shared secret store and returns its
vault:// reference. This worker reads the secret through its read-only view
and sends Authorization: Bearer ...; secret values never travel on the bus.
A token prompt or OAuth device-code prompt appears in the WebUI; after a
401/403 the worker asks once for refresh/re-authorization and retries.

## Notes

- Header values are credential REFERENCES, not secrets: env://NAME, vault://NAME or
  file://PATH as the whole value, or inside a template such as
  "Bearer ${env://GITHUB_TOKEN}". The host resolves them when a request is sent,
  so a rotated secret applies without a restart.
- A call that fails on a dropped session reconnects on the next call.
- The tool surface may be narrowed per server (allowed_tools on a server); tools
  absent from mcp.tool.list are not callable.`

// readmeText is the guide plus a short snapshot of the current state, so an
// agent can see the available servers without an extra call.
func (w *Worker) readmeText() string {
	w.mu.Lock()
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

	var b strings.Builder
	b.WriteString(mcpReadme)
	b.WriteString("\n\n## Current\n\n")
	b.WriteString("- management: mcp.server.add / mcp.server.remove / mcp.server.update\n")
	approver := w.approverID()
	if approver == "" {
		approver = "(disabled)"
	}
	fmt.Fprintf(&b, "- approver: %s\n", approver)
	if len(allowed) > 0 {
		b.WriteString("- default allowed tools (servers without their own list): " + strings.Join(allowed, ", ") + "\n")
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
	refresh, _ := tc.Args["refresh"].(bool)
	info, err := w.toolsForRefresh(ctx, server, refresh)
	if err != nil {
		w.reply(tc, "", err.Error())
		return
	}
	// The list is deliberately lightweight: name and one-line description only.
	// A registry of fully described tools is often far too large for a prompt,
	// so the schema half is fetched on demand with mcp.tool.desc (single or
	// batch).
	list := make([]map[string]any, 0, len(info))
	for _, t := range info {
		list = append(list, map[string]any{"name": t.Name, "description": t.Description})
	}
	w.reply(tc, list, "")
}

// toolDefinitionSchema is the reply shape of one described tool: each item of
// the tool.desc array.
func toolDefinitionSchema() map[string]any {
	return baseworker.ObjectSchema(map[string]any{
		"name":        map[string]any{"type": "string"},
		"description": map[string]any{"type": "string"},
		"schema":      map[string]any{"type": "object", "description": "the tool's input schema"},
		"response":    map[string]any{"type": "object", "description": "the tool's declared output schema, when the server declares one"},
	})
}

// toolDescEntry renders one cached tool as a definition object.
func toolDescEntry(info toolInfo) map[string]any {
	entry := map[string]any{"name": info.Name, "description": info.Description, "schema": info.Schema}
	if info.OutputSchema != nil {
		entry["response"] = info.OutputSchema
	}
	return entry
}

func (w *Worker) handleToolDesc(ctx context.Context, evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	server := argString(tc.Args, "server")
	if server == "" {
		w.reply(tc, "", "tool.desc requires server")
		return
	}
	names := stringList(tc.Args["tools"])
	if len(names) == 0 {
		w.reply(tc, "", "tool.desc requires tools: a non-empty array of tool names")
		return
	}
	w.describeTools(ctx, tc, server, names)
}

// describeTools answers tool.desc, preserving request order. One re-list covers
// every miss in the batch. An unknown or filtered-out name is reported in its
// own slot instead of failing the whole call: the caller can use the
// definitions it did get and see exactly which names were bad.
func (w *Worker) describeTools(ctx context.Context, tc baseworker.ToolCall, server string, names []string) {
	w.mu.Lock()
	_, serverKnown := w.clients[server]
	cached := make(map[string]toolInfo, len(w.tools[server]))
	for _, t := range w.tools[server] {
		cached[t.Name] = t
	}
	w.mu.Unlock()
	if !serverKnown {
		w.reply(tc, "", fmt.Sprintf("unknown server %q", server))
		return
	}

	needList := false
	for _, name := range names {
		if !w.toolAllowed(server, name) {
			continue
		}
		if _, ok := cached[name]; !ok {
			needList = true
			break
		}
	}
	if needList {
		listed, err := w.toolsFor(ctx, server)
		if err != nil {
			w.reply(tc, "", err.Error())
			return
		}
		for _, t := range listed {
			cached[t.Name] = t
		}
	}

	out := make([]map[string]any, 0, len(names))
	for _, name := range names {
		if !w.toolAllowed(server, name) {
			out = append(out, map[string]any{"name": name,
				"error": fmt.Sprintf("tool %q is not allowed by config", name)})
			continue
		}
		info, ok := cached[name]
		if !ok {
			out = append(out, map[string]any{"name": name,
				"error": fmt.Sprintf("unknown tool %q on server %q", name, server)})
			continue
		}
		out = append(out, toolDescEntry(info))
	}
	w.reply(tc, out, "")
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
	callCtx := withElicitMeta(ctx, elicitMeta{
		Server: server,
		Tool:   tool,
		Origin: tc.CallerID,
		CallID: tc.CallID,
		Trace:  tc.TraceID,
	})
	result, err := cl.CallTool(callCtx, tool, args)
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
	cl := w.newClient(sc)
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
	w.stopEventSubscriptionsForServer(name, "server removed")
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
	if rawAuth, ok := tc.Args["auth"]; ok {
		if rawAuth == nil {
			sc.Auth = nil
		} else if a, perr := parseAuthConfig(rawAuth); perr != nil {
			w.mu.Unlock()
			w.reply(tc, "", perr.Error())
			return
		} else {
			sc.Auth = a
		}
	}
	next := w.newClient(sc)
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
	w.stopEventSubscriptionsForServer(name, "server updated")

	// Re-list against the new endpoint off the reply path, then register the refreshed tools;
	// best-effort — an unreachable server simply has no tools until it recovers.
	go func() {
		if _, err := w.toolsFor(ctx, name); err != nil {
			log.Printf("[mcp %s] refresh tools for %s: %v", w.ID(), name, err)
		}
	}()
	w.reply(tc, fmt.Sprintf("updated server %s", name), "")
}

// ── helpers ──

// toolsFor returns the tool list for a server, connecting + listing + (re)caching.
// toolsFor returns a server's tool list, cache-first. The remote tools/list is
// a full HTTP round trip (seconds against a large remote registry), so a list
// already fetched is reused; refresh forces a new one.
func (w *Worker) toolsFor(ctx context.Context, server string) ([]toolInfo, error) {
	return w.toolsForRefresh(ctx, server, false)
}

// toolsForRefresh is toolsFor with an explicit refresh: when false and a list
// is cached, the remote is not contacted at all. A cached list is invalidated
// by mcp.server.update / remove (the client is replaced or dropped).
func (w *Worker) toolsForRefresh(ctx context.Context, server string, refresh bool) ([]toolInfo, error) {
	w.mu.Lock()
	cl, ok := w.clients[server]
	cached := w.tools[server]
	expires, hasExpiry := w.toolsExpiry[server]
	w.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("unknown server %q", server)
	}
	if !refresh && len(cached) > 0 && (!hasExpiry || time.Now().Before(expires)) {
		return cached, nil
	}
	info, ttlMs, err := cl.ListTools(ctx)
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	// The server may have been removed or replaced while we were listing;
	// never resurrect tools for a client that is no longer current.
	if w.clients[server] != cl {
		w.mu.Unlock()
		return nil, fmt.Errorf("server %q removed or updated", server)
	}
	info = w.filterAllowedLocked(server, info)
	w.setToolsWithTTL(server, info, ttlMs)
	w.mu.Unlock()
	return info, nil
}

func (w *Worker) toolsForCached(server string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.tools[server])
}

// cachedTool returns one tool from a server's cached list. Caller must not hold
// w.mu.
func (w *Worker) cachedTool(server, name string) (toolInfo, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, t := range w.tools[server] {
		if t.Name == name {
			return t, true
		}
	}
	return toolInfo{}, false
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

// setTools caches a server's tool list. Tools are discovered on demand, so the
// cache is data for mcp.tool.list and the allowlist filter, not a set of bus
// extensions. Caller holds w.mu.
func (w *Worker) setTools(server string, info []toolInfo) {
	w.setToolsWithTTL(server, info, 0)
}

// setToolsWithTTL caches a tool list and, when the server supplied a positive
// ttlMs hint, expires it at that point. A zero TTL keeps the cached list until
// an explicit refresh, update, or tools/list_changed notification. Caller
// holds w.mu.
func (w *Worker) setToolsWithTTL(server string, info []toolInfo, ttlMs int) {
	if len(info) == 0 {
		delete(w.tools, server)
		delete(w.toolsExpiry, server)
		return
	}
	w.tools[server] = info
	if ttlMs > 0 {
		w.toolsExpiry[server] = time.Now().Add(time.Duration(ttlMs) * time.Millisecond)
	} else {
		delete(w.toolsExpiry, server)
	}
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
		if sc.Auth != nil {
			m["auth"] = authArg(sc.Auth)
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
	if v := w.Credentials(); v != nil {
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
	if rawAuth, ok := args["auth"]; ok && rawAuth != nil {
		a, err := parseAuthConfig(rawAuth)
		if err != nil {
			return sc, err
		}
		sc.Auth = a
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

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Shutdown implements worker.ManagedWorker by delegating to Stop. This worker
// has no additional tracked outbound tasks yet; reason-family workers
// override Shutdown with their full drain sequence.
func (w *Worker) Shutdown(context.Context) error { return w.Stop() }
