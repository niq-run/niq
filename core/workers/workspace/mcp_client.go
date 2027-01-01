package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	backend "github.com/niq-run/niq/core/kit/wsbackend"
)

// mcpToolInfo is the minimal projection of one stdio MCP server's tool that the
// workspace exposes through mcp.tool.list / mcp.tool.desc / mcp.tool.call.
type mcpToolInfo struct {
	Name         string
	Description  string
	Schema       any
	OutputSchema any
}

// stdioMCPClient wraps one MCP stdio server process behind the official
// go-sdk client session. A server is connected lazily, shared by concurrent
// callers (the SDK multiplexes JSON-RPC requests), and re-spawned on the next
// call after a failure. Process lifetime is owned by the client's Close.
type stdioMCPClient struct {
	cfg     MCPServerConfig
	runCtx  func() context.Context
	start   func(context.Context, MCPServerConfig) (backend.CommandProcess, error)
	onTools func()

	mu      sync.Mutex
	client  *sdk.Client
	session *sdk.ClientSession
	proc    backend.CommandProcess
	lastErr string
}

func newStdioMCPClient(cfg MCPServerConfig, runCtx func() context.Context, start func(context.Context, MCPServerConfig) (backend.CommandProcess, error), onTools func()) *stdioMCPClient {
	return &stdioMCPClient{cfg: cfg, runCtx: runCtx, start: start, onTools: onTools}
}

// status reports the live connection state without connecting. protocolVersion
// and serverInfo are populated once the MCP initialize/discover handshake
// completed.
func (c *stdioMCPClient) status() (connected bool, protocolVersion string, serverInfo *sdk.Implementation, pid int, lastErr string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	lastErr = c.lastErr
	if c.proc != nil {
		pid = c.proc.PID()
	}
	if c.session == nil {
		return false, "", nil, pid, lastErr
	}
	connected = true
	if ir := c.session.InitializeResult(); ir != nil {
		protocolVersion = ir.ProtocolVersion
		if ir.ServerInfo != nil {
			cp := *ir.ServerInfo
			serverInfo = &cp
		}
	}
	return connected, protocolVersion, serverInfo, pid, lastErr
}

func (c *stdioMCPClient) isConnected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.session != nil
}

func (c *stdioMCPClient) setLastErr(msg string) {
	c.mu.Lock()
	c.lastErr = msg
	c.mu.Unlock()
}

// sessionFor returns a live session, spawning/connecting the child process on
// first use. The returned session is used outside the lock.
func (c *stdioMCPClient) sessionFor(ctx context.Context) (*sdk.ClientSession, error) {
	c.mu.Lock()
	if c.session != nil {
		sess := c.session
		c.mu.Unlock()
		return sess, nil
	}
	err := c.connectLocked()
	sess := c.session
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return sess, nil
}

// connectLocked starts the process and performs the MCP handshake. Caller
// holds c.mu. The connection is bound to the worker's run context, not to any
// one tool-call context, because the session is shared across callers.
func (c *stdioMCPClient) connectLocked() error {
	runCtx := context.Background()
	if c.runCtx != nil {
		runCtx = c.runCtx()
	}
	proc, err := c.start(runCtx, c.cfg)
	if err != nil {
		msg := fmt.Sprintf("mcp: connect %s: %v", c.cfg.Name, err)
		c.lastErr = msg
		return fmt.Errorf("%s", msg)
	}

	opts := &sdk.ClientOptions{
		// Deliberately empty: the workspace does not advertise roots, sampling
		// or elicitation to local stdio servers in the first version, matching
		// the remote mcp worker's decoupled stance.
		Capabilities: &sdk.ClientCapabilities{},
	}
	if c.onTools != nil {
		opts.ToolListChangedHandler = func(context.Context, *sdk.ToolListChangedRequest) {
			c.onTools()
		}
	}
	client := sdk.NewClient(&sdk.Implementation{Name: "niq-workspace-mcp", Version: "0.1.0"}, opts)
	transport := &sdk.IOTransport{Reader: proc.Stdout(), Writer: proc.Stdin()}
	sess, err := client.Connect(runCtx, transport, nil)
	if err != nil {
		stderr := proc.StderrText()
		_ = proc.Close()
		msg := fmt.Sprintf("mcp: connect %s: %v", c.cfg.Name, err)
		if stderr != "" {
			msg += " (stderr: " + stderr + ")"
		}
		c.lastErr = msg
		return fmt.Errorf("%s", msg)
	}
	c.client = client
	c.session = sess
	c.proc = proc
	c.lastErr = ""
	return nil
}

// ListTools returns a server's tools and its cache TTL hint in milliseconds.
func (c *stdioMCPClient) ListTools(ctx context.Context) ([]mcpToolInfo, int, error) {
	sess, err := c.sessionFor(ctx)
	if err != nil {
		return nil, 0, err
	}
	res, err := sess.ListTools(ctx, nil)
	if err != nil {
		msg := fmt.Sprintf("mcp: %s tools/list: %v", c.cfg.Name, err)
		c.setLastErr(msg)
		c.dropSession(sess)
		return nil, 0, fmt.Errorf("%s", msg)
	}
	c.setLastErr("")
	out := make([]mcpToolInfo, 0, len(res.Tools))
	for _, t := range res.Tools {
		out = append(out, mcpToolInfo{
			Name:         t.Name,
			Description:  t.Description,
			Schema:       t.InputSchema,
			OutputSchema: t.OutputSchema,
		})
	}
	return out, res.GetTTLMs(), nil
}

// CallTool invokes a tool on the server. A remote isError result is reported
// as an error so the bus surfaces request.failed, matching the mcp worker.
func (c *stdioMCPClient) CallTool(ctx context.Context, name string, args map[string]any) (string, error) {
	sess, err := c.sessionFor(ctx)
	if err != nil {
		return "", err
	}
	res, err := sess.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		msg := fmt.Sprintf("mcp: %s tools/call %s: %v", c.cfg.Name, name, err)
		c.setLastErr(msg)
		c.dropSession(sess)
		return "", fmt.Errorf("%s", msg)
	}
	if res == nil {
		return "", fmt.Errorf("mcp: %s tools/call %s: empty result", c.cfg.Name, name)
	}
	if res.IsError {
		return "", fmt.Errorf("mcp: %s tools/call %s failed: %s", c.cfg.Name, name, renderMCPResult(res))
	}
	c.setLastErr("")
	return renderMCPResult(res), nil
}

// renderMCPResult flattens a CallToolResult into text plus structuredContent,
// matching the remote mcp worker's reply rendering.
func renderMCPResult(res *sdk.CallToolResult) string {
	if res == nil {
		return ""
	}
	var sb strings.Builder
	for _, content := range res.Content {
		switch ct := content.(type) {
		case *sdk.TextContent:
			sb.WriteString(ct.Text)
		default:
			if b, err := json.Marshal(ct); err == nil {
				sb.Write(b)
			}
		}
		sb.WriteString("\n")
	}
	if res.StructuredContent != nil {
		if b, err := json.Marshal(res.StructuredContent); err == nil {
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			sb.Write(b)
		}
	}
	return strings.TrimSpace(sb.String())
}

// dropSession forgets sess after a failed request so the next call reconnects.
func (c *stdioMCPClient) dropSession(sess *sdk.ClientSession) {
	c.mu.Lock()
	if c.session != sess {
		c.mu.Unlock()
		return
	}
	proc := c.proc
	c.session, c.client, c.proc = nil, nil, nil
	c.mu.Unlock()
	if sess != nil {
		_ = sess.Close()
	}
	if proc != nil {
		_ = proc.Close()
	}
}

// Close terminates the session and child process.
func (c *stdioMCPClient) Close() {
	c.mu.Lock()
	sess := c.session
	proc := c.proc
	c.session, c.client, c.proc = nil, nil, nil
	c.mu.Unlock()
	if sess != nil {
		_ = sess.Close()
	}
	if proc != nil {
		_ = proc.Close()
	}
}
