// Local (stdio) MCP servers as workspace content.
//
// A stdio MCP server is a local subprocess configured in params.mcp_servers.
// Like the remote mcp worker, the tool surface is progressive and fixed:
// mcp.server.list/add/remove/update manage the configured servers and
// mcp.tool.list/desc/call discover and invoke their tools on demand. Remote
// tools never become individual bus extensions, so the exposed namespace stays
// constant however many tools a server has.
//
// The workspace backend owns process startup (CommandStarter): its mounts
// constrain cwd, while the command itself runs with host privileges. Because
// spawning arbitrary local commands is equivalent to bash, server add/update
// requires readwrite mode and (when an approver is configured) the approver's
// consent unless the approver itself is the caller. The declaration is the
// source of truth: runtime changes patch params.mcp_servers through
// PatchConfig, never the state snapshot.
package workspace

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/niq-run/niq/core/itfs/elicitation"
	"github.com/niq-run/niq/core/itfs/event"
	"github.com/niq-run/niq/core/kit/baseworker"
	backend "github.com/niq-run/niq/core/kit/wsbackend"
)

// Event types served by the workspace's stdio MCP bridge. They mirror the
// remote mcp worker's progressive discovery surface; the caller addresses this
// workspace by worker id, so a reason worker sees them as workspace__mcp_*.
const (
	EvtMCPServerList   event.EventType = "mcp.server.list"
	EvtMCPServerAdd    event.EventType = "mcp.server.add"
	EvtMCPServerRemove event.EventType = "mcp.server.remove"
	EvtMCPServerUpdate event.EventType = "mcp.server.update"
	EvtMCPToolList     event.EventType = "mcp.tool.list"
	EvtMCPToolDesc     event.EventType = "mcp.tool.desc"
	EvtMCPToolCall     event.EventType = "mcp.tool.call"
)

// MCPServerConfig describes one local stdio MCP server.
type MCPServerConfig struct {
	Name    string            `json:"name"`
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Cwd     string            `json:"cwd,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	// AllowedTools, when non-empty, restricts the server's callable/listed tools
	// to these names (same rule as the remote mcp worker).
	AllowedTools []string `json:"allowed_tools,omitempty"`
}

type mcpExtSpec struct {
	event  event.EventType
	desc   string
	params map[string]any
	resp   map[string]any
}

// mcpExtensionSpecs is the single contract source for the MCP bridge: used both
// to register the extensions and to render SchemaDump for reason preloading.
func mcpExtensionSpecs() []mcpExtSpec {
	obj := func(props map[string]any) map[string]any {
		return map[string]any{"type": "object", "properties": props}
	}
	return []mcpExtSpec{
		{
			event: EvtMCPServerList,
			desc: "List configured local stdio MCP servers (name, command, status configured|connected, " +
				"cached tool count). Call this first to discover which MCP servers are available.",
			params: obj(map[string]any{}),
			resp: baseworker.ArraySchema(baseworker.ObjectSchema(map[string]any{
				"name":             map[string]any{"type": "string"},
				"transport":        map[string]any{"type": "string", "enum": []string{"stdio"}},
				"command":          map[string]any{"type": "string"},
				"cwd":              map[string]any{"type": "string", "description": "configured cwd, when set"},
				"status":           map[string]any{"type": "string", "enum": []string{"configured", "connected"}},
				"tools":            map[string]any{"type": "number", "description": "cached tool count"},
				"pid":              map[string]any{"type": "number", "description": "child process id once connected"},
				"protocol_version": map[string]any{"type": "string", "description": "negotiated MCP protocol version, once connected"},
				"server_info": map[string]any{"type": "object", "properties": map[string]any{
					"name": map[string]any{"type": "string"}, "version": map[string]any{"type": "string"},
				}},
				"last_error": map[string]any{"type": "string", "description": "most recent connection/tool error, when any"},
			})),
		},
		{
			event: EvtMCPServerAdd,
			desc: "Add a local stdio MCP server at runtime and persist it in mcp_servers. " +
				"Provide name, command, and optional args/cwd/env/allowed_tools. Starts the server and lists its tools " +
				"before succeeding. Requires readwrite mode; a non-approver request waits for the approver's consent.",
			params: obj(map[string]any{
				"name":          map[string]any{"type": "string", "description": "unique server name"},
				"command":       map[string]any{"type": "string", "description": "executable to start (run directly, not through a shell)"},
				"args":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"cwd":           map[string]any{"type": "string", "description": "working directory inside a mount; defaults to the primary mount"},
				"env":           map[string]any{"type": "object", "description": "extra environment variables; values may be credential references resolved at spawn"},
				"allowed_tools": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			}),
			resp: baseworker.StringSchema("confirmation naming the server and its tool count"),
		},
		{
			event: EvtMCPServerRemove,
			desc:  "Remove a configured stdio MCP server, terminate its process, and persist the removal. Provide name.",
			params: obj(map[string]any{
				"name": map[string]any{"type": "string"},
			}),
			resp: baseworker.StringSchema("confirmation naming the server"),
		},
		{
			event: EvtMCPServerUpdate,
			desc: "Update a configured stdio MCP server (command/args/cwd/env/allowed_tools) at runtime and persist it. " +
				"Provide name and the fields to change. Requires readwrite mode; a non-approver request waits for approval.",
			params: obj(map[string]any{
				"name":          map[string]any{"type": "string"},
				"command":       map[string]any{"type": "string"},
				"args":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"cwd":           map[string]any{"type": "string"},
				"env":           map[string]any{"type": "object"},
				"allowed_tools": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			}),
			resp: baseworker.StringSchema("confirmation naming the server"),
		},
		{
			event: EvtMCPToolList,
			desc: "List the tools exposed by one stdio MCP server (provide server). Names and one-line descriptions only; " +
				"use mcp.tool.desc for the full definition. Served from the cached list; pass refresh to re-fetch.",
			params: obj(map[string]any{
				"server":  map[string]any{"type": "string", "description": "server name from mcp.server.list"},
				"refresh": map[string]any{"type": "boolean", "description": "re-fetch from the server instead of using the cached list"},
			}),
			resp: baseworker.ArraySchema(baseworker.ObjectSchema(map[string]any{
				"name": map[string]any{"type": "string"}, "description": map[string]any{"type": "string"},
			})),
		},
		{
			event: EvtMCPToolDesc,
			desc: "Describe tools: each one's input schema and declared output schema. Provide server and tools " +
				"(an array of names from mcp.tool.list).",
			params: obj(map[string]any{
				"server": map[string]any{"type": "string", "description": "server name from mcp.server.list"},
				"tools": map[string]any{"type": "array", "items": map[string]any{"type": "string"},
					"description": "tool names from mcp.tool.list; the reply is an array in the same order"},
			}),
			resp: map[string]any{
				"description": "An array of definitions in request order; an unknown or filtered-out name " +
					"becomes {\"name\", \"error\"} in its slot instead of failing the whole call.",
				"type":  "array",
				"items": mcpToolDefinitionSchema(),
			},
		},
		{
			event: EvtMCPToolCall,
			desc: "Call a tool on a local stdio MCP server. Provide server, tool, and arguments. " +
				"Requires readwrite mode.",
			params: obj(map[string]any{
				"server":    map[string]any{"type": "string"},
				"tool":      map[string]any{"type": "string"},
				"arguments": map[string]any{"type": "object"},
			}),
			resp: baseworker.StringSchema("the MCP tool's content as text; when the server returns structured output, its JSON follows the text"),
		},
	}
}

// mcpSchemaEntries is the SchemaDump contribution of the MCP bridge.
func mcpSchemaEntries() []map[string]any {
	specs := mcpExtensionSpecs()
	out := make([]map[string]any, 0, len(specs))
	for _, sp := range specs {
		entry := map[string]any{"event": string(sp.event), "desc": sp.desc}
		if len(sp.params) > 0 {
			entry["parameters"] = sp.params
		}
		if len(sp.resp) > 0 {
			entry["response"] = sp.resp
		}
		out = append(out, entry)
	}
	return out
}

func mcpToolDefinitionSchema() map[string]any {
	return baseworker.ObjectSchema(map[string]any{
		"name":        map[string]any{"type": "string"},
		"description": map[string]any{"type": "string"},
		"schema":      map[string]any{"type": "object", "description": "the tool's input schema"},
		"response":    map[string]any{"type": "object", "description": "the tool's declared output schema, when the server declares one"},
	})
}

// ── configuration parsing ──

// ParseMCPServersParam parses params.mcp_servers.
func ParseMCPServersParam(params map[string]any) ([]MCPServerConfig, error) {
	if params == nil {
		return nil, nil
	}
	return ParseMCPServers(params["mcp_servers"])
}

// ParseMCPServers validates a raw mcp_servers value (from params, a standalone
// declaration, or a restored pending approval payload).
func ParseMCPServers(raw any) ([]MCPServerConfig, error) {
	if raw == nil {
		return nil, nil
	}
	var items []any
	switch v := raw.(type) {
	case []MCPServerConfig:
		out := make([]MCPServerConfig, 0, len(v))
		seen := map[string]bool{}
		for i, sc := range v {
			cp, err := validateMCPServerConfig(sc)
			if err != nil {
				return nil, fmt.Errorf("mcp_servers[%d]: %w", i, err)
			}
			if seen[cp.Name] {
				return nil, fmt.Errorf("mcp_servers[%d]: duplicate server name %q", i, cp.Name)
			}
			seen[cp.Name] = true
			out = append(out, cp)
		}
		return out, nil
	case []any:
		items = v
	case []map[string]any:
		items = make([]any, len(v))
		for i := range v {
			items[i] = v[i]
		}
	default:
		return nil, errors.New("mcp_servers must be an array of objects")
	}
	out := make([]MCPServerConfig, 0, len(items))
	seen := map[string]bool{}
	for i, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("mcp_servers[%d] must be an object", i)
		}
		sc, err := mcpServerFromMap(m)
		if err != nil {
			return nil, fmt.Errorf("mcp_servers[%d]: %w", i, err)
		}
		if seen[sc.Name] {
			return nil, fmt.Errorf("mcp_servers[%d]: duplicate server name %q", i, sc.Name)
		}
		seen[sc.Name] = true
		out = append(out, sc)
	}
	return out, nil
}

func mcpServerFromMap(m map[string]any) (MCPServerConfig, error) {
	sc := MCPServerConfig{}
	sc.Name, _ = m["name"].(string)
	sc.Command, _ = m["command"].(string)
	sc.Cwd, _ = m["cwd"].(string)
	if raw, ok := m["args"]; ok && raw != nil {
		args, err := mcpStringList(raw)
		if err != nil {
			return sc, fmt.Errorf("args: %w", err)
		}
		sc.Args = args
	}
	if raw, ok := m["env"]; ok && raw != nil {
		env, err := mcpStringMap(raw)
		if err != nil {
			return sc, fmt.Errorf("env: %w", err)
		}
		sc.Env = env
	}
	if raw, ok := m["allowed_tools"]; ok && raw != nil {
		allowed, err := mcpStringList(raw)
		if err != nil {
			return sc, fmt.Errorf("allowed_tools: %w", err)
		}
		sc.AllowedTools = allowed
	}
	return validateMCPServerConfig(sc)
}

func validateMCPServerConfig(sc MCPServerConfig) (MCPServerConfig, error) {
	sc.Name = strings.TrimSpace(sc.Name)
	sc.Command = strings.TrimSpace(sc.Command)
	if sc.Name == "" || sc.Command == "" {
		return sc, errors.New("requires non-empty name and command")
	}
	cp := sc
	cp.Args = append([]string(nil), sc.Args...)
	cp.AllowedTools = append([]string(nil), sc.AllowedTools...)
	if len(sc.Env) > 0 {
		cp.Env = make(map[string]string, len(sc.Env))
		for k, v := range sc.Env {
			if k == "" {
				return sc, errors.New("env keys must be non-empty")
			}
			cp.Env[k] = v
		}
	}
	return cp, nil
}

func mcpStringList(raw any) ([]string, error) {
	switch v := raw.(type) {
	case []string:
		return append([]string(nil), v...), nil
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, errors.New("must be an array of strings")
			}
			out = append(out, s)
		}
		return out, nil
	default:
		return nil, errors.New("must be an array of strings")
	}
}

func mcpStringMap(raw any) (map[string]string, error) {
	switch v := raw.(type) {
	case map[string]string:
		out := make(map[string]string, len(v))
		for k, val := range v {
			out[k] = val
		}
		return out, nil
	case map[string]any:
		out := make(map[string]string, len(v))
		for k, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("value for %q must be a string", k)
			}
			out[k] = s
		}
		return out, nil
	default:
		return nil, errors.New("must be an object mapping names to strings")
	}
}

// mcpServerArg renders a config back into the params shape (env values stay as
// declared references, never resolved secrets).
func mcpServerArg(sc MCPServerConfig) map[string]any {
	m := map[string]any{"name": sc.Name, "command": sc.Command}
	if len(sc.Args) > 0 {
		args := make([]any, 0, len(sc.Args))
		for _, a := range sc.Args {
			args = append(args, a)
		}
		m["args"] = args
	}
	if sc.Cwd != "" {
		m["cwd"] = sc.Cwd
	}
	if len(sc.Env) > 0 {
		env := make(map[string]any, len(sc.Env))
		for k, v := range sc.Env {
			env[k] = v
		}
		m["env"] = env
	}
	if len(sc.AllowedTools) > 0 {
		allowed := make([]any, 0, len(sc.AllowedTools))
		for _, a := range sc.AllowedTools {
			allowed = append(allowed, a)
		}
		m["allowed_tools"] = allowed
	}
	return m
}

// mergeMCPServerArgs applies update fields onto an existing config. Fields
// absent from args are unchanged; present fields replace (an explicit empty
// args/env/allowed_tools/cwd clears it).
func mergeMCPServerArgs(cur MCPServerConfig, args map[string]any) (MCPServerConfig, error) {
	next := cur
	if v, ok := args["command"]; ok {
		s, _ := v.(string)
		next.Command = s
	}
	if v, ok := args["args"]; ok {
		list, err := mcpStringList(v)
		if err != nil {
			return next, fmt.Errorf("args: %w", err)
		}
		next.Args = list
	}
	if v, ok := args["cwd"]; ok {
		s, _ := v.(string)
		next.Cwd = s
	}
	if v, ok := args["env"]; ok {
		if v == nil {
			next.Env = nil
		} else {
			m, err := mcpStringMap(v)
			if err != nil {
				return next, fmt.Errorf("env: %w", err)
			}
			next.Env = m
		}
	}
	if v, ok := args["allowed_tools"]; ok {
		if v == nil {
			next.AllowedTools = nil
		} else {
			list, err := mcpStringList(v)
			if err != nil {
				return next, fmt.Errorf("allowed_tools: %w", err)
			}
			next.AllowedTools = list
		}
	}
	return validateMCPServerConfig(next)
}

// ── state and process wiring ──

func (w *WorkspaceWorker) newMCPClient(sc MCPServerConfig) *stdioMCPClient {
	var cl *stdioMCPClient
	cl = newStdioMCPClient(sc, w.callContext, w.startMCPCommand, func() {
		w.mcpToolsChanged(sc.Name, cl)
	})
	return cl
}

// inheritedMCPEnv lists the safe host variables passed to a stdio MCP child by
// default. Everything else (API tokens in the gateway environment, etc.) must be
// explicitly configured in the server's env, where credential references are
// resolved at spawn.
var inheritedMCPEnv = map[string]bool{
	"PATH": true, "HOME": true, "USER": true, "LOGNAME": true, "SHELL": true,
	"TMPDIR": true, "TMP": true, "TEMP": true, "LANG": true, "LC_ALL": true,
	"LC_CTYPE": true, "TERM": true,
	"SystemRoot": true, "ComSpec": true, "PATHEXT": true, "WINDIR": true,
	"APPDATA": true, "LOCALAPPDATA": true, "USERPROFILE": true,
	"HOMEDRIVE": true, "HOMEPATH": true, "PROGRAMFILES": true, "PROGRAMDATA": true,
}

func (w *WorkspaceWorker) mcpEnv(extra map[string]string) []string {
	vals := make(map[string]string, len(extra)+8)
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if ok && inheritedMCPEnv[k] {
			vals[k] = v
		}
	}
	for k, v := range extra {
		if k == "" {
			continue
		}
		vals[k] = w.resolveMCPValue(v)
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+vals[k])
	}
	return out
}

// resolveMCPValue expands a configured env value at spawn time. The app injects
// the shared credential resolver; embedded/standalone paths fall back to
// env:// references over the process environment.
func (w *WorkspaceWorker) resolveMCPValue(v string) string {
	if creds := w.Credentials(); creds != nil {
		return creds.Resolve(v)
	}
	if strings.HasPrefix(v, "env://") {
		return os.Getenv(strings.TrimPrefix(v, "env://"))
	}
	if strings.Contains(v, "${env://") {
		for _, kv := range os.Environ() {
			k, val, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			v = strings.ReplaceAll(v, "${env://"+k+"}", val)
		}
	}
	return v
}

func (w *WorkspaceWorker) startMCPCommand(ctx context.Context, sc MCPServerConfig) (backend.CommandProcess, error) {
	starter, ok := w.backend.(backend.CommandStarter)
	if !ok {
		return nil, errors.New("backend does not support starting local commands (stdio MCP unavailable)")
	}
	return starter.StartCommand(ctx, backend.CommandSpec{
		Command: sc.Command,
		Args:    append([]string(nil), sc.Args...),
		Cwd:     sc.Cwd,
		Env:     w.mcpEnv(sc.Env),
	})
}

func (w *WorkspaceWorker) mcpFullMode() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.mode == ModeFull
}

// registerMCPExtensions registers the fixed progressive MCP surface. Every
// handler runs asynchronously: a stdio server can take arbitrary time to spawn
// or answer, and the workspace's single event loop must stay free.
func (w *WorkspaceWorker) registerMCPExtensions() {
	for _, sp := range mcpExtensionSpecs() {
		spec := sp
		w.Register(baseworker.Extension{
			Event:       spec.event,
			Description: spec.desc,
			Parameters:  spec.params,
			Response:    spec.resp,
		}, func(evt event.Event) {
			go w.dispatchMCPExtension(spec.event, evt)
		})
	}
}

func (w *WorkspaceWorker) dispatchMCPExtension(typ event.EventType, evt event.Event) {
	switch typ {
	case EvtMCPServerList:
		w.handleMCPServerList(evt)
	case EvtMCPServerAdd:
		w.handleMCPServerAdd(evt)
	case EvtMCPServerRemove:
		w.handleMCPServerRemove(evt)
	case EvtMCPServerUpdate:
		w.handleMCPServerUpdate(evt)
	case EvtMCPToolList:
		w.handleMCPToolList(evt)
	case EvtMCPToolDesc:
		w.handleMCPToolDesc(evt)
	case EvtMCPToolCall:
		w.handleMCPToolCall(evt)
	}
}

// ── handlers ──

func (w *WorkspaceWorker) handleMCPServerList(evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	w.mcpMu.Lock()
	names := make([]string, 0, len(w.mcpClients))
	for name := range w.mcpClients {
		names = append(names, name)
	}
	sort.Strings(names)
	type snap struct {
		cl    *stdioMCPClient
		cfg   MCPServerConfig
		tools int
	}
	snaps := make([]snap, 0, len(names))
	for _, name := range names {
		cl := w.mcpClients[name]
		snaps = append(snaps, snap{cl: cl, cfg: cl.cfg, tools: len(w.mcpTools[name])})
	}
	w.mcpMu.Unlock()

	list := make([]map[string]any, 0, len(snaps))
	for _, s := range snaps {
		connected, pv, info, pid, lastErr := s.cl.status()
		status := "configured"
		if connected {
			status = "connected"
		}
		entry := map[string]any{
			"name":      s.cfg.Name,
			"transport": "stdio",
			"command":   s.cfg.Command,
			"status":    status,
			"tools":     s.tools,
		}
		if s.cfg.Cwd != "" {
			entry["cwd"] = s.cfg.Cwd
		}
		if pid > 0 {
			entry["pid"] = pid
		}
		if pv != "" {
			entry["protocol_version"] = pv
		}
		if info != nil {
			entry["server_info"] = map[string]any{"name": info.Name, "version": info.Version}
		}
		if lastErr != "" {
			entry["last_error"] = lastErr
		}
		list = append(list, entry)
	}
	w.ReplyCompleted(tc.CallerID, tc.CallID, list, tc.TraceID)
}

func (w *WorkspaceWorker) handleMCPServerAdd(evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	if !w.mcpFullMode() {
		w.ReplyFailed(tc.CallerID, tc.CallID,
			"mcp.server.add requires readwrite mode (starting a local MCP server is disabled in read-only mode)", tc.TraceID)
		return
	}
	sc, err := mcpServerFromMap(tc.Args)
	if err != nil {
		w.ReplyFailed(tc.CallerID, tc.CallID, "mcp.server.add: "+err.Error(), tc.TraceID)
		return
	}
	w.mcpMu.Lock()
	_, exists := w.mcpClients[sc.Name]
	w.mcpMu.Unlock()
	if exists {
		w.ReplyFailed(tc.CallerID, tc.CallID, fmt.Sprintf("MCP server %q already exists", sc.Name), tc.TraceID)
		return
	}
	if approver := w.approverID(); approver != "" && tc.CallerID != approver {
		w.requestMCPApproval(evt, tc, string(EvtMCPServerAdd), sc)
		return
	}
	result, err := w.applyMCPServerAdd(w.callContext(), sc)
	if err != nil {
		w.ReplyFailed(tc.CallerID, tc.CallID, err.Error(), tc.TraceID)
		return
	}
	w.ReplyCompleted(tc.CallerID, tc.CallID, result, tc.TraceID)
}

func (w *WorkspaceWorker) handleMCPServerRemove(evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	name, _ := tc.Args["name"].(string)
	if strings.TrimSpace(name) == "" {
		w.ReplyFailed(tc.CallerID, tc.CallID, "mcp.server.remove requires name", tc.TraceID)
		return
	}
	result, err := w.applyMCPServerRemove(name)
	if err != nil {
		w.ReplyFailed(tc.CallerID, tc.CallID, err.Error(), tc.TraceID)
		return
	}
	w.ReplyCompleted(tc.CallerID, tc.CallID, result, tc.TraceID)
}

func (w *WorkspaceWorker) handleMCPServerUpdate(evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	if !w.mcpFullMode() {
		w.ReplyFailed(tc.CallerID, tc.CallID,
			"mcp.server.update requires readwrite mode (reconfiguring a local MCP server is disabled in read-only mode)", tc.TraceID)
		return
	}
	name, _ := tc.Args["name"].(string)
	if strings.TrimSpace(name) == "" {
		w.ReplyFailed(tc.CallerID, tc.CallID, "mcp.server.update requires name", tc.TraceID)
		return
	}
	w.mcpMu.Lock()
	cl, ok := w.mcpClients[name]
	var cur MCPServerConfig
	if ok {
		cur = cl.cfg
	}
	w.mcpMu.Unlock()
	if !ok {
		w.ReplyFailed(tc.CallerID, tc.CallID, fmt.Sprintf("unknown MCP server %q", name), tc.TraceID)
		return
	}
	next, err := mergeMCPServerArgs(cur, tc.Args)
	if err != nil {
		w.ReplyFailed(tc.CallerID, tc.CallID, "mcp.server.update: "+err.Error(), tc.TraceID)
		return
	}
	if approver := w.approverID(); approver != "" && tc.CallerID != approver {
		w.requestMCPApproval(evt, tc, string(EvtMCPServerUpdate), next)
		return
	}
	result, err := w.applyMCPServerUpdate(w.callContext(), next)
	if err != nil {
		w.ReplyFailed(tc.CallerID, tc.CallID, err.Error(), tc.TraceID)
		return
	}
	w.ReplyCompleted(tc.CallerID, tc.CallID, result, tc.TraceID)
}

func (w *WorkspaceWorker) handleMCPToolList(evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	server, _ := tc.Args["server"].(string)
	if strings.TrimSpace(server) == "" {
		w.ReplyFailed(tc.CallerID, tc.CallID, "mcp.tool.list requires server", tc.TraceID)
		return
	}
	refresh, _ := tc.Args["refresh"].(bool)
	info, err := w.mcpToolsForRefresh(w.callContext(), server, refresh)
	if err != nil {
		w.ReplyFailed(tc.CallerID, tc.CallID, err.Error(), tc.TraceID)
		return
	}
	list := make([]map[string]any, 0, len(info))
	for _, t := range info {
		list = append(list, map[string]any{"name": t.Name, "description": t.Description})
	}
	w.ReplyCompleted(tc.CallerID, tc.CallID, list, tc.TraceID)
}

func (w *WorkspaceWorker) handleMCPToolDesc(evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	server, _ := tc.Args["server"].(string)
	if strings.TrimSpace(server) == "" {
		w.ReplyFailed(tc.CallerID, tc.CallID, "mcp.tool.desc requires server", tc.TraceID)
		return
	}
	names, err := mcpStringList(tc.Args["tools"])
	if err != nil || len(names) == 0 {
		w.ReplyFailed(tc.CallerID, tc.CallID, "mcp.tool.desc requires tools: a non-empty array of tool names", tc.TraceID)
		return
	}
	w.mcpMu.Lock()
	cl, known := w.mcpClients[server]
	var allowed []string
	cached := make(map[string]mcpToolInfo, len(w.mcpTools[server]))
	if known {
		allowed = append([]string(nil), cl.cfg.AllowedTools...)
		for _, t := range w.mcpTools[server] {
			cached[t.Name] = t
		}
	}
	w.mcpMu.Unlock()
	if !known {
		w.ReplyFailed(tc.CallerID, tc.CallID, fmt.Sprintf("unknown MCP server %q", server), tc.TraceID)
		return
	}
	needList := false
	for _, name := range names {
		if !mcpToolAllowed(allowed, name) {
			continue
		}
		if _, ok := cached[name]; !ok {
			needList = true
			break
		}
	}
	if needList {
		listed, err := w.mcpToolsForRefresh(w.callContext(), server, false)
		if err != nil {
			w.ReplyFailed(tc.CallerID, tc.CallID, err.Error(), tc.TraceID)
			return
		}
		for _, t := range listed {
			cached[t.Name] = t
		}
	}
	out := make([]map[string]any, 0, len(names))
	for _, name := range names {
		if !mcpToolAllowed(allowed, name) {
			out = append(out, map[string]any{"name": name, "error": fmt.Sprintf("tool %q is not allowed by config", name)})
			continue
		}
		info, ok := cached[name]
		if !ok {
			out = append(out, map[string]any{"name": name, "error": fmt.Sprintf("unknown tool %q on server %q", name, server)})
			continue
		}
		entry := map[string]any{"name": info.Name, "description": info.Description, "schema": info.Schema}
		if info.OutputSchema != nil {
			entry["response"] = info.OutputSchema
		}
		out = append(out, entry)
	}
	w.ReplyCompleted(tc.CallerID, tc.CallID, out, tc.TraceID)
}

func (w *WorkspaceWorker) handleMCPToolCall(evt event.Event) {
	tc := baseworker.ParseToolCall(evt)
	if tc.CallID == "" {
		return
	}
	if !w.mcpFullMode() {
		w.ReplyFailed(tc.CallerID, tc.CallID,
			"mcp.tool.call requires readwrite mode (calling a local MCP tool is disabled in read-only mode)", tc.TraceID)
		return
	}
	server, _ := tc.Args["server"].(string)
	tool, _ := tc.Args["tool"].(string)
	w.mcpMu.Lock()
	cl, ok := w.mcpClients[server]
	var allowed []string
	if ok {
		allowed = append([]string(nil), cl.cfg.AllowedTools...)
	}
	w.mcpMu.Unlock()
	if !ok {
		w.ReplyFailed(tc.CallerID, tc.CallID, fmt.Sprintf("unknown MCP server %q", server), tc.TraceID)
		return
	}
	if !mcpToolAllowed(allowed, tool) {
		w.ReplyFailed(tc.CallerID, tc.CallID, fmt.Sprintf("tool %q is not allowed by config", tool), tc.TraceID)
		return
	}
	args, _ := tc.Args["arguments"].(map[string]any)
	if args == nil {
		args = map[string]any{}
	}

	callCtx, cancel := context.WithCancel(w.callContext())
	defer cancel()
	active := w.trackActiveCall(tc.CallID, cancel, tc.CallerID, tc.TraceID, string(EvtMCPToolCall))
	result, err := cl.CallTool(callCtx, tool, args)
	if active != nil && active.wasCanceled() {
		payload := map[string]any{"status": "canceled"}
		if err != nil {
			payload["error"] = err.Error()
		} else if result != "" {
			payload["result"] = result
		}
		w.ReplyCanceled(tc.CallerID, tc.CallID, payload, tc.TraceID)
		return
	}
	if err != nil {
		w.ReplyFailed(tc.CallerID, tc.CallID, err.Error(), tc.TraceID)
		return
	}
	w.ReplyCompleted(tc.CallerID, tc.CallID, result, tc.TraceID)
}

// ── shared helpers ──

func mcpToolAllowed(allowed []string, name string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, n := range allowed {
		if n == name {
			return true
		}
	}
	return false
}

func filterMCPAllowed(allowed []string, info []mcpToolInfo) []mcpToolInfo {
	if len(allowed) == 0 {
		return info
	}
	out := make([]mcpToolInfo, 0, len(info))
	for _, t := range info {
		if mcpToolAllowed(allowed, t.Name) {
			out = append(out, t)
		}
	}
	return out
}

// mcpToolsForRefresh returns a server's tools cache-first; refresh forces a new
// list. In non-readwrite mode an unconnected server is never spawned: listing is
// allowed only against the cache or an already-running session.
func (w *WorkspaceWorker) mcpToolsForRefresh(ctx context.Context, server string, refresh bool) ([]mcpToolInfo, error) {
	w.mcpMu.Lock()
	cl, ok := w.mcpClients[server]
	cached := w.mcpTools[server]
	expires, hasExpiry := w.mcpToolsExpiry[server]
	w.mcpMu.Unlock()
	if !ok {
		return nil, fmt.Errorf("unknown MCP server %q", server)
	}
	if !refresh && len(cached) > 0 && (!hasExpiry || time.Now().Before(expires)) {
		return cached, nil
	}
	if !w.mcpFullMode() && !cl.isConnected() {
		return nil, fmt.Errorf("MCP server %q is not connected; readwrite mode is required to start a stdio server", server)
	}
	info, ttlMs, err := cl.ListTools(ctx)
	if err != nil {
		return nil, err
	}
	w.mcpMu.Lock()
	if w.mcpClients[server] != cl {
		w.mcpMu.Unlock()
		return nil, fmt.Errorf("MCP server %q removed or updated", server)
	}
	info = filterMCPAllowed(cl.cfg.AllowedTools, info)
	if len(info) == 0 {
		delete(w.mcpTools, server)
		delete(w.mcpToolsExpiry, server)
	} else {
		w.mcpTools[server] = info
		if ttlMs > 0 {
			w.mcpToolsExpiry[server] = time.Now().Add(time.Duration(ttlMs) * time.Millisecond)
		} else {
			delete(w.mcpToolsExpiry, server)
		}
	}
	w.mcpMu.Unlock()
	return info, nil
}

func (w *WorkspaceWorker) mcpToolsChanged(name string, cl *stdioMCPClient) {
	w.mcpMu.Lock()
	if w.mcpClients[name] != cl {
		w.mcpMu.Unlock()
		return
	}
	delete(w.mcpTools, name)
	delete(w.mcpToolsExpiry, name)
	w.mcpMu.Unlock()
	if !w.mcpFullMode() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(w.callContext(), 30*time.Second)
		defer cancel()
		if _, err := w.mcpToolsForRefresh(ctx, name, true); err != nil {
			log.Printf("[workspace %s] refresh MCP tools for %s after list_changed: %v", w.ID(), name, err)
		}
	}()
}

// ── declaration persistence ──

func (w *WorkspaceWorker) patchMCPServersConfig(patch map[string]any) error {
	err := w.PatchConfig(patch)
	if errors.Is(err, baseworker.ErrConfigUnavailable) {
		log.Printf("[workspace %s] MCP servers not persisted: %v", w.ID(), err)
		return nil
	}
	return err
}

func (w *WorkspaceWorker) persistMCPServers(skip ...string) error {
	return w.patchMCPServersConfig(map[string]any{"mcp_servers": w.mcpServersArg(skip...)})
}

func (w *WorkspaceWorker) mcpServersArg(skip ...string) []any {
	skipped := make(map[string]bool, len(skip))
	for _, n := range skip {
		skipped[n] = true
	}
	w.mcpMu.Lock()
	defer w.mcpMu.Unlock()
	names := make([]string, 0, len(w.mcpClients))
	for name := range w.mcpClients {
		if !skipped[name] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	out := make([]any, 0, len(names))
	for _, name := range names {
		out = append(out, mcpServerArg(w.mcpClients[name].cfg))
	}
	return out
}

// ── runtime mutations ──

func (w *WorkspaceWorker) applyMCPServerAdd(ctx context.Context, sc MCPServerConfig) (string, error) {
	w.mcpMu.Lock()
	_, exists := w.mcpClients[sc.Name]
	w.mcpMu.Unlock()
	if exists {
		return "", fmt.Errorf("MCP server %q already exists", sc.Name)
	}
	cl := w.newMCPClient(sc)
	info, ttlMs, err := cl.ListTools(ctx)
	if err != nil {
		cl.Close()
		return "", err
	}
	info = filterMCPAllowed(sc.AllowedTools, info)

	w.mcpMu.Lock()
	if _, exists := w.mcpClients[sc.Name]; exists {
		w.mcpMu.Unlock()
		cl.Close()
		return "", fmt.Errorf("MCP server %q already exists", sc.Name)
	}
	w.mcpClients[sc.Name] = cl
	if len(info) > 0 {
		w.mcpTools[sc.Name] = info
		if ttlMs > 0 {
			w.mcpToolsExpiry[sc.Name] = time.Now().Add(time.Duration(ttlMs) * time.Millisecond)
		} else {
			delete(w.mcpToolsExpiry, sc.Name)
		}
	} else {
		delete(w.mcpTools, sc.Name)
		delete(w.mcpToolsExpiry, sc.Name)
	}
	w.mcpMu.Unlock()

	if err := w.persistMCPServers(); err != nil {
		w.mcpMu.Lock()
		if w.mcpClients[sc.Name] == cl {
			delete(w.mcpClients, sc.Name)
			delete(w.mcpTools, sc.Name)
			delete(w.mcpToolsExpiry, sc.Name)
		}
		w.mcpMu.Unlock()
		cl.Close()
		return "", err
	}
	return fmt.Sprintf("added MCP server %s (%d tools)", sc.Name, len(info)), nil
}

func (w *WorkspaceWorker) applyMCPServerRemove(name string) (string, error) {
	w.mcpMu.Lock()
	cl, ok := w.mcpClients[name]
	w.mcpMu.Unlock()
	if !ok {
		return "", fmt.Errorf("unknown MCP server %q", name)
	}
	// Persist the set WITHOUT this server first: a failed declaration write
	// leaves both the declaration and the running worker unchanged.
	if err := w.persistMCPServers(name); err != nil {
		return "", err
	}
	w.mcpMu.Lock()
	if w.mcpClients[name] == cl {
		delete(w.mcpClients, name)
		delete(w.mcpTools, name)
		delete(w.mcpToolsExpiry, name)
	}
	w.mcpMu.Unlock()
	cl.Close()
	return fmt.Sprintf("removed MCP server %s", name), nil
}

func (w *WorkspaceWorker) applyMCPServerUpdate(ctx context.Context, sc MCPServerConfig) (string, error) {
	w.mcpMu.Lock()
	old, ok := w.mcpClients[sc.Name]
	if !ok {
		w.mcpMu.Unlock()
		return "", fmt.Errorf("unknown MCP server %q", sc.Name)
	}
	oldTools := w.mcpTools[sc.Name]
	oldExpiry, hadExpiry := w.mcpToolsExpiry[sc.Name]
	next := w.newMCPClient(sc)
	w.mcpClients[sc.Name] = next
	delete(w.mcpTools, sc.Name)
	delete(w.mcpToolsExpiry, sc.Name)
	w.mcpMu.Unlock()

	if err := w.persistMCPServers(); err != nil {
		w.mcpMu.Lock()
		if w.mcpClients[sc.Name] == next {
			w.mcpClients[sc.Name] = old
			if len(oldTools) > 0 {
				w.mcpTools[sc.Name] = oldTools
				if hadExpiry {
					w.mcpToolsExpiry[sc.Name] = oldExpiry
				}
			}
		}
		w.mcpMu.Unlock()
		next.Close()
		return "", err
	}
	old.Close()

	// Re-list against the new command off the reply path; best effort.
	go func() {
		cctx, cancel := context.WithTimeout(w.callContext(), 30*time.Second)
		defer cancel()
		if _, err := w.mcpToolsForRefresh(cctx, sc.Name, true); err != nil {
			log.Printf("[workspace %s] refresh MCP tools for %s after update: %v", w.ID(), sc.Name, err)
		}
	}()
	return fmt.Sprintf("updated MCP server %s", sc.Name), nil
}

// ── approval integration ──

func (w *WorkspaceWorker) requestMCPApproval(evt event.Event, tc baseworker.ToolCall, action string, sc MCPServerConfig) {
	approver := w.approverID()
	if approver == "" {
		w.ReplyFailed(tc.CallerID, tc.CallID, "no approver configured", tc.TraceID)
		return
	}
	apEvt := event.New(event.TypeElicitationRequest, w.ID(), map[string]any{})
	apEvt.RequestId = apEvt.ID
	apEvt.TraceID = tc.TraceID
	apEvt.ParentRequestID = tc.CallID
	apEvt.OriginWorkerID = tc.CallerID
	envKeys := make([]string, 0, len(sc.Env))
	for k := range sc.Env {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)
	req := elicitation.Request{
		Mode:    elicitation.ModeDecision,
		Purpose: elicitation.PurposeWorkspaceApproval,
		Message: fmt.Sprintf("Allow %s MCP server %q (%s) requested by %s?", action, sc.Name, sc.Command, tc.CallerID),
		Context: map[string]any{
			"origin":        tc.CallerID,
			"action":        action,
			"name":          sc.Name,
			"command":       sc.Command,
			"args":          sc.Args,
			"cwd":           sc.Cwd,
			"env_keys":      envKeys, // names only, never values
			"allowed_tools": sc.AllowedTools,
			"reply": approvalReplyHint(w.ID(), apEvt.ID,
				"the MCP server configuration is applied, persisted, and the request completes",
				"the request fails with the denial note"),
		},
	}
	apEvt.Payload = req.Payload()
	if err := w.Channel.Send(context.Background(), apEvt, approver); err != nil {
		log.Printf("[workspace %s] MCP approval request to %s: %v", w.ID(), approver, err)
		w.ReplyFailed(tc.CallerID, tc.CallID, "approval request failed: "+err.Error(), tc.TraceID)
		return
	}
	w.pendingMu.Lock()
	w.pendingApprovals[apEvt.ID] = &pendingApproval{
		ApprovalID: apEvt.ID,
		CallerID:   tc.CallerID,
		CallID:     tc.CallID,
		TraceID:    tc.TraceID,
		Approver:   approver,
		MCPAction:  action,
		MCPPayload: mcpServerArg(sc),
	}
	w.pendingMu.Unlock()
	w.NotifyDurableChange()
	log.Printf("[workspace %s] MCP approval requested from %s: %s %s (requested by %s, parked)",
		w.ID(), approver, action, sc.Name, tc.CallerID)
}

// finishApprovedMCPAction applies an approved mcp.server.add/update, answers
// the approver's capability call and replies to the original requester. Runs
// off the event loop because spawning/listing a server can block.
func (w *WorkspaceWorker) finishApprovedMCPAction(pending *pendingApproval, requestID, action string, answer func(error, map[string]any)) {
	sc, err := mcpServerFromMap(pending.MCPPayload)
	var result string
	if err == nil {
		switch pending.MCPAction {
		case string(EvtMCPServerAdd):
			result, err = w.applyMCPServerAdd(w.callContext(), sc)
		case string(EvtMCPServerUpdate):
			result, err = w.applyMCPServerUpdate(w.callContext(), sc)
		default:
			err = fmt.Errorf("unknown MCP approval action %q", pending.MCPAction)
		}
	}
	if err != nil {
		w.ReplyFailed(pending.CallerID, pending.CallID, err.Error(), pending.TraceID)
		answer(err, nil)
		return
	}
	answer(nil, map[string]any{
		"request_id": requestID,
		"action":     action,
		"resolved":   true,
		"result":     result,
	})
	w.ReplyCompleted(pending.CallerID, pending.CallID, result, pending.TraceID)
}

// mcpSummary renders a compact server list for the worker.readme guide.
func (w *WorkspaceWorker) mcpSummary() string {
	type snapshot struct {
		name  string
		cl    *stdioMCPClient
		tools int
	}
	w.mcpMu.Lock()
	items := make([]snapshot, 0, len(w.mcpClients))
	for name, cl := range w.mcpClients {
		items = append(items, snapshot{name: name, cl: cl, tools: len(w.mcpTools[name])})
	}
	w.mcpMu.Unlock()
	sort.Slice(items, func(i, j int) bool { return items[i].name < items[j].name })
	parts := make([]string, 0, len(items))
	for _, it := range items {
		status := "configured"
		if it.cl.isConnected() {
			status = "connected"
		}
		parts = append(parts, fmt.Sprintf("%s (%s, %d tools)", it.name, status, it.tools))
	}
	if len(parts) == 0 {
		return "none configured"
	}
	return strings.Join(parts, "; ")
}

// stopMCPClients terminates every live stdio MCP server session.
func (w *WorkspaceWorker) stopMCPClients() {
	w.mcpMu.Lock()
	clients := make([]*stdioMCPClient, 0, len(w.mcpClients))
	for _, cl := range w.mcpClients {
		clients = append(clients, cl)
	}
	w.mcpMu.Unlock()
	for _, cl := range clients {
		cl.Close()
	}
}
