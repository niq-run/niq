// Package mcp implements the built-in "mcp" worker: a Go worker that proxies
// remote MCP endpoints (Streamable HTTP) onto the niq bus. Configured servers
// are exposed as agentic discovery tools (mcp.server.list / mcp.tool.list /
// mcp.tool.call) and can be managed at runtime (mcp.server.add/remove/update),
// with the dynamic set persisted to the worker's own state.
package mcp

import (
	"fmt"
	"os"
	"strings"
)

// ServerConfig describes one remote MCP endpoint to proxy.
type ServerConfig struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	// Headers are extra HTTP request headers (e.g. Authorization). Values are
	// kept as declared — a credential REFERENCE, never the secret itself:
	//   "Authorization": "Bearer ${env://GITHUB_TOKEN}"   // inline placeholder
	//   "Authorization": "env://github/token"             // whole-string ref
	//   "Authorization": "Bearer ${vault://github/token}" // reference inside a template
	// The host's resolver expands them when a request is built, so a rotated
	// vault entry or a changed environment variable applies without a restart.
	// A literal is accepted for a server with no auth, and runtime add/update
	// seals a literal header into the vault instead of persisting it here.
	Headers map[string]string `json:"headers,omitempty"`
	// Protocol is carried through and shown by mcp.server.list; the client
	// currently always speaks Streamable HTTP.
	Protocol string `json:"protocol,omitempty"`
	// AllowedTools, when non-empty, restricts THIS server's tool surface to
	// these names. It is the per-server form; the worker-level AllowedTools is
	// a legacy fallback used when a server declares none.
	AllowedTools []string `json:"allowed_tools,omitempty"`
}

// Config is the mcp worker's construction config (from params).
//
// A worker is always runtime-manageable and always progressive (agentic):
// tools are discovered on demand through mcp.server.list / mcp.tool.list /
// mcp.tool.call. There is no fixed/dynamic or exposure mode to configure.
type Config struct {
	Servers []ServerConfig
	// AllowedTools is the legacy worker-wide allowlist. A server's own
	// AllowedTools wins; this list is the fallback for servers that declare none.
	// Tools outside the effective list are filtered from the cached list and
	// mcp.tool.call rejects them.
	AllowedTools []string
}

// ParseConfig extracts the mcp worker config from worker Params. The config is
// flat — params.servers / params.allowed_tools — matching the other workers'
// flat key style. The legacy nested params.mcp.{...} form is still accepted for
// existing projects, with the flat keys winning on a conflict. Header values
// are kept as declared; the worker's resolver expands them per request, so the
// secret never has to be written into the config.
func ParseConfig(params map[string]any) (Config, error) {
	cfg := Config{}
	m := params
	if raw, ok := params["mcp"]; ok && raw != nil {
		nested, ok := raw.(map[string]any)
		if !ok {
			return Config{}, fmt.Errorf("mcp: params.mcp must be an object")
		}
		// Legacy form: start from the nested map, then let the flat keys win.
		m = make(map[string]any, len(nested)+3)
		for k, v := range nested {
			m[k] = v
		}
		for _, k := range []string{"servers", "allowed_tools"} {
			if v, ok := params[k]; ok {
				m[k] = v
			}
		}
	}
	cfg.AllowedTools = stringList(m["allowed_tools"])
	sl, ok := m["servers"].([]any)
	if !ok {
		return cfg, nil
	}
	for i, s := range sl {
		sm, ok := s.(map[string]any)
		if !ok {
			continue
		}
		sc := ServerConfig{}
		sc.Name, _ = sm["name"].(string)
		sc.URL, _ = sm["url"].(string)
		sc.Protocol, _ = sm["protocol"].(string)
		sc.AllowedTools = stringList(sm["allowed_tools"])
		if hm, ok := sm["headers"].(map[string]any); ok {
			sc.Headers = make(map[string]string, len(hm))
			for k, v := range hm {
				sc.Headers[k] = valueString(v)
			}
		}
		if sc.Name == "" || sc.URL == "" {
			return Config{}, fmt.Errorf("mcp: server[%d] requires non-empty name and url", i)
		}
		cfg.Servers = append(cfg.Servers, sc)
	}
	return cfg, nil
}

func valueString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// stringList coerces a params value into a non-empty string slice. It accepts
// both []string (built in Go) and []any (decoded from JSON).
func stringList(v any) []string {
	switch l := v.(type) {
	case []string:
		return l
	case []any:
		out := make([]string, 0, len(l))
		for _, x := range l {
			if s, ok := x.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// resolveEnv is the fallback resolver for a host that injects none: it expands
// `${env://VAR}` against the process environment, the only form this worker used to
// understand. The assembly passes the shared vault resolver instead, which also
// handles `env:` / `vault:` / `file:`.
func resolveEnv(v string) string {
	if !strings.Contains(v, "${") {
		return v
	}
	for _, kv := range os.Environ() {
		i := strings.IndexByte(kv, '=')
		if i < 0 {
			continue
		}
		k := kv[:i]
		v = strings.ReplaceAll(v, "${"+k+"}", kv[i+1:])
	}
	return v
}
