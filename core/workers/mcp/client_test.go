package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
)

// channel is a minimal WorkerSideChannel used only so worker construction
// (which stores the channel without using it) does not need a real bus.
type channel struct{}

func (c channel) ID() string                                               { return "none" }
func (c channel) Send(_ context.Context, _ event.Event, _ ...string) error { return nil }
func (c channel) Broadcast(_ context.Context, _ event.Event) error         { return nil }
func (c channel) Receive(context.Context) (<-chan event.Event, error) {
	ch := make(chan event.Event)
	close(ch)
	return ch, nil
}
func (c channel) Close() error { return nil }

var _ corebus.WorkerSideChannel = channel{}

// newTestMCPServer serves a go-sdk MCP server with an "echo" tool, optionally
// requiring an Authorization header.
func newTestMCPServer(t *testing.T, requireAuth string) *httptest.Server {
	t.Helper()
	return newTestMCPServerWith(t, requireAuth, nil)
}

// newTestMCPServerWith is newTestMCPServer plus a hook to register further
// tools (a slow one, for the async-dispatch tests).
func newTestMCPServerWith(t *testing.T, requireAuth string, addTools func(*mcp.Server)) *httptest.Server {
	t.Helper()
	server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1.0"}, nil)
	server.AddTool(&mcp.Tool{
		Name:        "echo",
		Description: "echo a message",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"text": map[string]any{"type": "string"},
		}},
		// structured output: the result shape a caller can plan against, and
		// what the worker republishes as the capability's Response.
		OutputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"echoed": map[string]any{"type": "string"},
		}},
	}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var args map[string]any
		if req.Params != nil {
			_ = json.Unmarshal(req.Params.Arguments, &args)
		}
		text, _ := args["text"].(string)
		return &mcp.CallToolResult{
			Content:           []mcp.Content{&mcp.TextContent{Text: "echo: " + text}},
			StructuredContent: map[string]any{"echoed": text},
		}, nil
	})
	if addTools != nil {
		addTools(server)
	}
	handler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return server
	}, nil)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requireAuth != "" && r.Header.Get("Authorization") != requireAuth {
			http.Error(w, "missing auth", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
}

func TestServerClientListAndCall(t *testing.T) {
	ts := newTestMCPServer(t, "")
	defer ts.Close()

	cl := newServerClient(ServerConfig{Name: "test", URL: ts.URL}, nil, clientHooks{})
	defer cl.Close()
	if err := cl.EnsureConnected(context.Background()); err != nil {
		t.Fatalf("connect: %v", err)
	}
	tools, _, err := cl.ListTools(context.Background())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("tools = %+v", tools)
	}
	// The declared output schema must survive the projection: it becomes the
	// capability's Response, which is how an agent (or a PTC script) knows what
	// shape to expect back.
	if out, ok := tools[0].OutputSchema.(map[string]any); !ok || out["type"] != "object" {
		t.Fatalf("OutputSchema = %#v, want the declared schema", tools[0].OutputSchema)
	}
	out, err := cl.CallTool(context.Background(), "echo", map[string]any{"text": "hi"})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	// Text plus the structured half: the caller parses the JSON tail.
	if !strings.HasPrefix(out, "echo: hi") || !strings.Contains(out, `"echoed":"hi"`) {
		t.Fatalf("call result = %q, want the text and its structured content", out)
	}
}

// TestServerClientResolvesHeadersPerRequest is why the header transport holds a
// resolver instead of resolving once: a rotated secret must reach the next
// request without rebuilding the worker or reconnecting the session.
func TestServerClientResolvesHeadersPerRequest(t *testing.T) {
	token := "first"
	var seen []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	cl := newServerClient(
		ServerConfig{Name: "test", URL: ts.URL, Headers: map[string]string{"Authorization": "Bearer ${env://MCP_ROTATING}"}},
		func(v string) string { return strings.ReplaceAll(v, "${env://MCP_ROTATING}", token) },
		clientHooks{},
	)
	for _, want := range []string{"first", "second"} {
		token = want
		req, _ := http.NewRequest(http.MethodGet, ts.URL, nil)
		resp, err := cl.httpClient.Do(req)
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		resp.Body.Close()
	}
	if len(seen) != 2 || seen[0] != "Bearer first" || seen[1] != "Bearer second" {
		t.Fatalf("headers seen = %v, want the credential re-resolved per request", seen)
	}
}

func TestServerClientHeaders(t *testing.T) {
	ts := newTestMCPServer(t, "Bearer sekret")
	defer ts.Close()

	cl := newServerClient(ServerConfig{Name: "test", URL: ts.URL, Headers: map[string]string{"Authorization": "Bearer sekret"}}, nil, clientHooks{})
	defer cl.Close()
	if _, _, err := cl.ListTools(context.Background()); err != nil {
		t.Fatalf("list with auth header: %v", err)
	}
}

func TestServerClientRejectsMissingAuth(t *testing.T) {
	ts := newTestMCPServer(t, "Bearer sekret")
	defer ts.Close()

	cl := newServerClient(ServerConfig{Name: "test", URL: ts.URL}, nil, clientHooks{})
	defer cl.Close()
	if _, _, err := cl.ListTools(context.Background()); err == nil {
		t.Fatal("expected error without auth header when server requires it")
	}
}

// TestServerClientStatelessProtocol exercises the 2026-07-28 stateless path:
// server/discover negotiation, no deprecated roots capability, and the
// required MCP-Protocol-Version header on every POST.
func TestServerClientStatelessProtocol(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "stateless-test", Version: "2.0"}, nil)
	server.AddTool(&mcp.Tool{
		Name:        "echo",
		Description: "echo a message",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"text": map[string]any{"type": "string"},
		}},
	}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: "ok"}},
		}, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})

	type captured struct {
		method  string
		version string
		body    map[string]any
	}
	var mu sync.Mutex
	var seen []captured
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		seen = append(seen, captured{
			method:  r.Header.Get("Mcp-Method"),
			version: r.Header.Get("MCP-Protocol-Version"),
			body:    body,
		})
		mu.Unlock()
		r.Body = io.NopCloser(strings.NewReader(string(raw)))
		handler.ServeHTTP(w, r)
	}))
	defer ts.Close()

	cl := newServerClient(ServerConfig{Name: "stateless", URL: ts.URL}, nil, clientHooks{})
	defer cl.Close()
	if err := cl.EnsureConnected(context.Background()); err != nil {
		t.Fatalf("connect: %v", err)
	}
	connected, proto, info := cl.status()
	if !connected || proto != "2026-07-28" {
		t.Fatalf("status = connected:%v protocol=%q, want 2026-07-28", connected, proto)
	}
	if info == nil || info.Name != "stateless-test" {
		t.Fatalf("server info = %+v, want stateless-test", info)
	}
	if _, _, err := cl.ListTools(context.Background()); err != nil {
		t.Fatalf("list: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	var sawDiscover, sawList bool
	for _, req := range seen {
		if req.version != "2026-07-28" {
			t.Errorf("%s MCP-Protocol-Version = %q, want 2026-07-28", req.body["method"], req.version)
		}
		method, _ := req.body["method"].(string)
		if method == "server/discover" {
			sawDiscover = true
		}
		if method == "tools/list" {
			sawList = true
		}
		// The client must not advertise the deprecated roots capability.
		if params, ok := req.body["params"].(map[string]any); ok {
			if meta, ok := params["_meta"].(map[string]any); ok {
				if caps, ok := meta["io.modelcontextprotocol/clientCapabilities"].(map[string]any); ok {
					if _, hasRoots := caps["roots"]; hasRoots {
						t.Errorf("%s advertised deprecated roots capability: %v", method, caps)
					}
				}
			}
		}
	}
	if !sawDiscover || !sawList {
		t.Fatalf("methods seen: discover=%v tools/list=%v", sawDiscover, sawList)
	}
}

// TestServerClientPropagatesRemoteToolError keeps MCP's isError results from
// being flattened into a successful reply.
func TestServerClientPropagatesRemoteToolError(t *testing.T) {
	ts := newTestMCPServerWith(t, "", func(s *mcp.Server) {
		s.AddTool(&mcp.Tool{
			Name:        "fail",
			Description: "always fails",
			InputSchema: map[string]any{"type": "object"},
		}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: "bad input"}},
				IsError: true,
			}, nil
		})
	})
	defer ts.Close()

	cl := newServerClient(ServerConfig{Name: "test", URL: ts.URL}, nil, clientHooks{})
	defer cl.Close()
	if _, err := cl.CallTool(context.Background(), "fail", map[string]any{}); err == nil {
		t.Fatal("expected a remote tool error, got nil")
	} else if !strings.Contains(err.Error(), "bad input") {
		t.Fatalf("error = %q, want the remote tool error text", err)
	}
}
