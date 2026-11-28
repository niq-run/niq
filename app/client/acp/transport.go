package acp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

// ACP over stdio is newline-delimited JSON-RPC 2.0: one object per line, no
// Content-Length framing. Keeping stdout clean is therefore a protocol
// requirement, not a style choice — every log goes to stderr.

// inMessage is one inbound frame. Params/Result stay raw so the dispatcher
// decodes each method's shape itself.
type inMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// outMessage is one outbound frame. Params/Result are plain values: they are
// already typed when the server builds them.
type outMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// Standard JSON-RPC error codes ACP reuses.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
)

type transport struct {
	r  *bufio.Reader
	w  *bufio.Writer
	mu sync.Mutex
}

func newTransport(in io.Reader, out io.Writer) *transport {
	return &transport{
		r: bufio.NewReaderSize(in, 1<<20),
		w: bufio.NewWriter(out),
	}
}

// read returns the next frame. Blank lines are skipped; EOF ends the loop.
func (t *transport) read() (inMessage, error) {
	for {
		line, err := t.r.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			var m inMessage
			if uerr := json.Unmarshal(trimmed, &m); uerr != nil {
				return inMessage{}, fmt.Errorf("decode frame: %w", uerr)
			}
			return m, nil
		}
		if err != nil {
			return inMessage{}, err
		}
	}
}

// write sends one frame and flushes it. The mutex keeps a streaming update from
// interleaving with a response on the same pipe.
func (t *transport) write(m outMessage) error {
	m.JSONRPC = "2.0"
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, err := t.w.Write(raw); err != nil {
		return err
	}
	if err := t.w.WriteByte('\n'); err != nil {
		return err
	}
	return t.w.Flush()
}

func (t *transport) respond(id json.RawMessage, result any) error {
	return t.write(outMessage{ID: id, Result: result})
}

func (t *transport) fail(id json.RawMessage, code int, msg string) error {
	return t.write(outMessage{ID: id, Error: &rpcError{Code: code, Message: msg}})
}

func (t *transport) notify(method string, params any) error {
	return t.write(outMessage{Method: method, Params: params})
}
