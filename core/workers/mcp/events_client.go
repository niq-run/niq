package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/niq-run/niq/core/kit/helper"
)

// MCP Events extension (io.modelcontextprotocol/events, Beta as of
// 2026-07-28). The official go-sdk does not implement it yet, so this file
// speaks the stateless Streamable HTTP RPCs directly using the serverClient's
// already-authenticated http.Client (headers are credential references resolved
// per request). Only poll delivery is implemented here; push/webhook remain
// future work.
const (
	EventsExtensionID     = "io.modelcontextprotocol/events"
	eventsProtocolVersion = "2026-07-28"
)

// EventTypeInfo mirrors one entry of events/list.
type EventTypeInfo struct {
	Name          string         `json:"name"`
	Title         string         `json:"title,omitempty"`
	Description   string         `json:"description,omitempty"`
	Delivery      []string       `json:"delivery"`
	InputSchema   any            `json:"inputSchema,omitempty"`
	PayloadSchema any            `json:"payloadSchema,omitempty"`
	Meta          map[string]any `json:"_meta,omitempty"`
}

type eventsListResult struct {
	Events     []EventTypeInfo `json:"events"`
	NextCursor string          `json:"nextCursor"`
}

// EventOccurrence is one event delivered by events/poll or events/stream.
type EventOccurrence struct {
	EventID   string         `json:"eventId"`
	Name      string         `json:"name"`
	Timestamp string         `json:"timestamp"`
	Data      any            `json:"data"`
	Cursor    *string        `json:"cursor,omitempty"`
	Meta      map[string]any `json:"_meta,omitempty"`
}

// EventsPollResult is the response to events/poll.
type EventsPollResult struct {
	Events     []EventOccurrence `json:"events"`
	Cursor     *string           `json:"cursor"`
	Truncated  bool              `json:"truncated"`
	HasMore    bool              `json:"hasMore"`
	NextPollMs int               `json:"nextPollMs"`
	ResultType string            `json:"resultType"`
}

type rpcResponseEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *mcpRPCError    `json:"error"`
}

// mcpRPCError is a JSON-RPC error returned by a remote MCP server.
type mcpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *mcpRPCError) Error() string {
	if e == nil {
		return ""
	}
	if e.Data != nil {
		return fmt.Sprintf("mcp error %d: %s (%v)", e.Code, e.Message, e.Data)
	}
	return fmt.Sprintf("mcp error %d: %s", e.Code, e.Message)
}

var statelessRPCSeq atomic.Int64

// eventsReady verifies the connected session negotiated 2026-07-28 or later
// and that the server advertised the Events extension in server/discover.
func (c *serverClient) eventsReady(ctx context.Context) error {
	sess, err := c.sessionFor(ctx)
	if err != nil {
		return err
	}
	ir := sess.InitializeResult()
	if ir == nil || ir.ProtocolVersion < eventsProtocolVersion {
		v := ""
		if ir != nil {
			v = ir.ProtocolVersion
		}
		return fmt.Errorf("mcp: %s negotiated protocol %q; MCP Events requires %s or later", c.cfg.Name, v, eventsProtocolVersion)
	}
	if ir.Capabilities == nil || ir.Capabilities.Extensions == nil {
		return fmt.Errorf("mcp: %s does not advertise the %s extension", c.cfg.Name, EventsExtensionID)
	}
	if _, ok := ir.Capabilities.Extensions[EventsExtensionID]; !ok {
		return fmt.Errorf("mcp: %s does not advertise the %s extension", c.cfg.Name, EventsExtensionID)
	}
	return nil
}

// statelessCall sends one self-contained 2026-07-28 JSON-RPC request over
// Streamable HTTP. Every request carries the per-request _meta triple, the
// protocol version and method headers, and accepts either a JSON response or an
// SSE stream carrying notifications followed by the response.
func (c *serverClient) statelessCall(ctx context.Context, method string, params map[string]any, extraHeaders map[string]string, out any) error {
	if err := c.eventsReady(ctx); err != nil {
		return err
	}
	p := make(map[string]any, len(params)+1)
	for k, v := range params {
		p[k] = v
	}
	p["_meta"] = map[string]any{
		"io.modelcontextprotocol/protocolVersion": eventsProtocolVersion,
		"io.modelcontextprotocol/clientInfo": map[string]any{
			"name":    "niq-mcp-worker",
			"version": "0.1.0",
		},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{
			"elicitation": map[string]any{
				"form": map[string]any{},
				"url":  map[string]any{},
			},
			"extensions": map[string]any{
				EventsExtensionID: map[string]any{},
			},
		},
	}

	id := statelessRPCSeq.Add(1)
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  p,
	})
	if err != nil {
		return fmt.Errorf("mcp: %s %s: encode request: %w", c.cfg.Name, method, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.URL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("mcp: %s %s: build request: %w", c.cfg.Name, method, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", eventsProtocolVersion)
	req.Header.Set("Mcp-Method", method)
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("mcp: %s %s: %w", c.cfg.Name, method, err)
	}
	defer resp.Body.Close()

	var env rpcResponseEnvelope
	if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		env, err = readSSEResponse(resp.Body, id)
		if err != nil {
			return fmt.Errorf("mcp: %s %s: %w", c.cfg.Name, method, err)
		}
	} else {
		raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		if rerr != nil {
			return fmt.Errorf("mcp: %s %s: read response: %w", c.cfg.Name, method, rerr)
		}
		if uerr := json.Unmarshal(raw, &env); uerr != nil {
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				return fmt.Errorf("mcp: %s %s: HTTP %d: %s", c.cfg.Name, method, resp.StatusCode, snippet(raw))
			}
			return fmt.Errorf("mcp: %s %s: decode response: %w", c.cfg.Name, method, uerr)
		}
	}

	if env.Error != nil {
		return fmt.Errorf("mcp: %s %s: %w", c.cfg.Name, method, env.Error)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("mcp: %s %s: HTTP %d", c.cfg.Name, method, resp.StatusCode)
	}
	if out != nil && len(env.Result) > 0 {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return fmt.Errorf("mcp: %s %s: decode result: %w", c.cfg.Name, method, err)
		}
	}
	return nil
}

// readSSEResponse scans a request-scoped SSE stream until the JSON-RPC
// response with the matching numeric id arrives. Notifications are ignored.
func readSSEResponse(r io.Reader, wantID int64) (rpcResponseEnvelope, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	var (
		dataLines []string
		found     *rpcResponseEnvelope
	)
	dispatch := func() error {
		if len(dataLines) == 0 {
			return nil
		}
		payload := strings.Join(dataLines, "\n")
		dataLines = dataLines[:0]
		var env rpcResponseEnvelope
		if err := json.Unmarshal([]byte(payload), &env); err != nil {
			return fmt.Errorf("decode SSE event: %w", err)
		}
		if len(env.ID) == 0 || string(env.ID) == "null" {
			return nil // notification
		}
		var gotID int64
		if err := json.Unmarshal(env.ID, &gotID); err != nil || gotID != wantID {
			return nil
		}
		cp := env
		found = &cp
		return nil
	}
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			if err := dispatch(); err != nil {
				return rpcResponseEnvelope{}, err
			}
			if found != nil {
				return *found, nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "data:") {
			v := strings.TrimPrefix(line, "data:")
			v = strings.TrimPrefix(v, " ")
			dataLines = append(dataLines, v)
		}
	}
	if err := scanner.Err(); err != nil {
		return rpcResponseEnvelope{}, err
	}
	if err := dispatch(); err != nil {
		return rpcResponseEnvelope{}, err
	}
	if found != nil {
		return *found, nil
	}
	return rpcResponseEnvelope{}, fmt.Errorf("SSE stream closed without a response")
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if keep, cut := helper.TruncateRunes(s, 256); cut {
		return keep + "…"
	}
	return s
}

// ListEvents fetches all event types advertised by the server (following
// pagination). It fails if the server does not support the Events extension.
func (c *serverClient) ListEvents(ctx context.Context) ([]EventTypeInfo, error) {
	var all []EventTypeInfo
	cursor := ""
	for pages := 0; pages < 100; pages++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var res eventsListResult
		if err := c.statelessCall(ctx, "events/list", params, nil, &res); err != nil {
			return nil, err
		}
		for _, ev := range res.Events {
			if invalidEventHeaderSchema(ev.InputSchema) {
				// Per the Events extension, clients MUST exclude event types
				// with invalid x-mcp-header annotations.
				continue
			}
			all = append(all, ev)
		}
		if res.NextCursor == "" || res.NextCursor == cursor {
			break
		}
		cursor = res.NextCursor
	}
	return all, nil
}

// PollEvents calls events/poll for one subscription. cursor nil means "start
// from now" (sent as JSON null).
func (c *serverClient) PollEvents(ctx context.Context, name string, args map[string]any, inputSchema any, cursor *string, maxAgeMs, maxEvents *int) (*EventsPollResult, error) {
	if args == nil {
		args = map[string]any{}
	}
	params := map[string]any{
		"name":      name,
		"arguments": args,
		"cursor":    nil,
	}
	if cursor != nil {
		params["cursor"] = *cursor
	}
	if maxAgeMs != nil {
		params["maxAgeMs"] = *maxAgeMs
	}
	if maxEvents != nil {
		params["maxEvents"] = *maxEvents
	}
	var res EventsPollResult
	if err := c.statelessCall(ctx, "events/poll", params, eventArgumentHeaders(inputSchema, args), &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// ── x-mcp-header extraction for event subscription arguments ──

func invalidEventHeaderSchema(inputSchema any) bool {
	root, ok := inputSchema.(map[string]any)
	if !ok {
		return false
	}
	seen := map[string]bool{}
	return invalidHeaderProps(root, seen)
}

func invalidHeaderProps(schema map[string]any, seen map[string]bool) bool {
	props, _ := schema["properties"].(map[string]any)
	for _, raw := range props {
		prop, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if h, ok := prop["x-mcp-header"]; ok {
			name, ok := h.(string)
			if !ok || name == "" || !validHeaderToken(name) {
				return true
			}
			lower := strings.ToLower(name)
			if seen[lower] {
				return true
			}
			seen[lower] = true
			typ, _ := prop["type"].(string)
			switch typ {
			case "string", "integer", "boolean":
			default:
				return true
			}
		}
		if sub, ok := prop["properties"].(map[string]any); ok {
			if invalidHeaderProps(sub, seen) {
				return true
			}
		}
	}
	return false
}

func validHeaderToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c >= 0x7f {
			return false
		}
		switch c {
		case '(', ')', '<', '>', '@', ',', ';', ':', '\\', '"', '/', '[', ']', '?', '=', '{', '}':
			return false
		}
	}
	return true
}

func eventArgumentHeaders(inputSchema any, args map[string]any) map[string]string {
	if inputSchema == nil || len(args) == 0 {
		return nil
	}
	root, ok := inputSchema.(map[string]any)
	if !ok {
		return nil
	}
	headers := map[string]string{}
	collectArgumentHeaders(root, args, headers)
	if len(headers) == 0 {
		return nil
	}
	return headers
}

func collectArgumentHeaders(schema map[string]any, args map[string]any, out map[string]string) {
	props, _ := schema["properties"].(map[string]any)
	for key, raw := range props {
		prop, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		val, present := args[key]
		if present && val != nil {
			if name, ok := prop["x-mcp-header"].(string); ok && name != "" {
				if encoded, ok := encodeHeaderValue(val); ok {
					out["Mcp-Param-"+name] = encoded
				}
			}
		}
		if nested, ok := val.(map[string]any); ok {
			if sub, ok := prop["properties"].(map[string]any); ok {
				collectArgumentHeaders(map[string]any{"properties": sub}, nested, out)
			}
		}
	}
}

func encodeHeaderValue(v any) (string, bool) {
	var s string
	switch x := v.(type) {
	case string:
		s = x
	case bool:
		s = strconv.FormatBool(x)
	case float64:
		if x != float64(int64(x)) {
			return "", false
		}
		s = strconv.FormatInt(int64(x), 10)
	case int:
		s = strconv.Itoa(x)
	case int64:
		s = strconv.FormatInt(x, 10)
	case json.Number:
		s = x.String()
	default:
		return "", false
	}
	if !safeHeaderValue(s) || (strings.HasPrefix(s, "=?base64?") && strings.HasSuffix(s, "?=")) {
		return "=?base64?" + base64.StdEncoding.EncodeToString([]byte(s)) + "?=", true
	}
	return s, true
}

func safeHeaderValue(s string) bool {
	if s == "" || strings.TrimSpace(s) != s || !utf8.ValidString(s) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\t' || (c >= 0x20 && c <= 0x7e) {
			continue
		}
		return false
	}
	return true
}
