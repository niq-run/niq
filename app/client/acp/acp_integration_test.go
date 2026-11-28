package acp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeGateway is the minimal slice of the niq gateway the ACP server talks to:
// a running project, worker creation, input, and an SSE stream that answers one
// scripted turn.
func fakeGateway(t *testing.T) (*httptest.Server, <-chan map[string]string) {
	t.Helper()
	trigger := make(chan struct{}, 1)
	switched := make(chan map[string]string, 1)
	var mu sync.Mutex
	currentModel := "stub-model"

	mux := http.NewServeMux()
	mux.HandleFunc("/api/projects", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": "demo", "running": true},
		})
	})
	mux.HandleFunc("/p/demo/api/workers/create", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "acp-test", "type": "reason", "placement": "in-process",
		})
	})
	mux.HandleFunc("/p/demo/api/workers/acp-test/providers", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		cur := currentModel
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"providers": []map[string]any{
				{"name": "stub", "default": "stub-model", "models": []string{"stub-model", "stub-model-2"}},
			},
			"current": map[string]string{"provider": "stub", "model": cur},
		})
	})
	mux.HandleFunc("/p/demo/api/workers/acp-test/provider", func(w http.ResponseWriter, r *http.Request) {
		var sel map[string]string
		_ = json.NewDecoder(r.Body).Decode(&sel)
		mu.Lock()
		currentModel = sel["model"]
		mu.Unlock()
		select {
		case switched <- sel:
		default:
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"done": true, "provider": sel["provider"], "model": sel["model"],
		})
	})
	mux.HandleFunc("/p/demo/api/input", func(w http.ResponseWriter, r *http.Request) {
		select {
		case trigger <- struct{}{}:
		default:
		}
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("/p/demo/api/stream", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Fatal("stream: no flusher")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: watermark\ndata: 0\n\n")
		flusher.Flush()

		select {
		case <-trigger:
		case <-r.Context().Done():
			return
		}
		events := []string{
			`{"id":"e1","type":"reason.start","worker_id":"acp-test","trace_id":"t1","timestamp":1}`,
			`{"id":"e2","type":"reason.text_delta","worker_id":"acp-test","trace_id":"t1","timestamp":2,"transient":true,"payload":{"text":"hello"}}`,
			`{"id":"e3","type":"reason.response","worker_id":"acp-test","trace_id":"t1","timestamp":3,"payload":{"content":["hello"],"stop_reason":"stop"}}`,
		}
		for _, e := range events {
			fmt.Fprintf(w, "data: %s\n\n", e)
			flusher.Flush()
		}
		<-r.Context().Done()
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, switched
}

func TestSessionPromptStreamsAndEndsTurn(t *testing.T) {
	gw, _ := fakeGateway(t)
	t.Setenv("NIQ_HOME", t.TempDir())
	t.Setenv("NIQ_ACP_CONFIG", "")
	t.Setenv("NIQ_ACP_GATEWAY_URL", gw.URL)
	t.Setenv("NIQ_ACP_PROJECT", "demo")

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	defer inW.Close()
	defer outR.Close()

	var errBuf bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- Run(inR, outW, &errBuf) }()

	br := bufio.NewReader(outR)
	send := func(line string) {
		t.Helper()
		if _, err := fmt.Fprintln(inW, line); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	read := func() map[string]any {
		t.Helper()
		line, err := br.ReadBytes('\n')
		if err != nil {
			t.Fatalf("read: %v\n%s", err, errBuf.String())
		}
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatalf("decode %s: %v", line, err)
		}
		return m
	}

	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1}}`)
	if got := read(); got["id"].(float64) != 1 {
		t.Fatalf("initialize response = %v", got)
	}

	send(`{"jsonrpc":"2.0","id":2,"method":"session/new","params":{"cwd":"/tmp","mcpServers":[]}}`)
	newResp := read()
	result, _ := newResp["result"].(map[string]any)
	if result == nil || result["sessionId"] != "demo:acp-test" {
		t.Fatalf("session/new response = %v\n%s", newResp, errBuf.String())
	}

	send(`{"jsonrpc":"2.0","id":3,"method":"session/prompt","params":{"sessionId":"demo:acp-test","prompt":[{"type":"text","text":"hi"}]}}`)

	sawChunk := false
	for {
		m := read()
		if m["method"] == "session/update" {
			params, _ := m["params"].(map[string]any)
			update, _ := params["update"].(map[string]any)
			if update["sessionUpdate"] == "agent_message_chunk" {
				content, _ := update["content"].(map[string]any)
				if content["text"] == "hello" {
					sawChunk = true
				}
			}
			continue
		}
		if m["id"] == float64(3) {
			res, _ := m["result"].(map[string]any)
			if res["stopReason"] != "end_turn" {
				t.Fatalf("stopReason = %v", res["stopReason"])
			}
			break
		}
	}
	if !sawChunk {
		t.Fatalf("no agent_message_chunk with \"hello\"\n%s", errBuf.String())
	}

	_ = inW.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after EOF")
	}
}

// TestSessionPromptUnsupported prevents a silent contract drift: M1 is text
// only, so a prompt with no text must be rejected, not treated as empty input.
func TestSessionPromptUnsupported(t *testing.T) {
	gw, _ := fakeGateway(t)
	t.Setenv("NIQ_HOME", t.TempDir())
	t.Setenv("NIQ_ACP_CONFIG", "")
	t.Setenv("NIQ_ACP_GATEWAY_URL", gw.URL)
	t.Setenv("NIQ_ACP_PROJECT", "demo")

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	defer inW.Close()
	defer outR.Close()
	go func() { _ = Run(inR, outW, io.Discard) }()

	br := bufio.NewReader(outR)
	fmt.Fprintln(inW, `{"jsonrpc":"2.0","id":2,"method":"session/new","params":{"cwd":"/tmp"}}`)
	if line, err := br.ReadBytes('\n'); err != nil || !strings.Contains(string(line), "sessionId") {
		t.Fatalf("session/new: %v %s", err, line)
	}
	fmt.Fprintln(inW, `{"jsonrpc":"2.0","id":3,"method":"session/prompt","params":{"sessionId":"demo:acp-test","prompt":[{"type":"image","text":""}]}}`)
	line, err := br.ReadBytes('\n')
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(line), `"code":-32602`) {
		t.Fatalf("expected invalid params, got %s", line)
	}
}

// TestSessionSetConfigOption covers model selection: session/new advertises a
// "select" config option, and session/set_config_option switches the worker's
// provider/model and returns the refreshed options.
func TestSessionSetConfigOption(t *testing.T) {
	gw, switched := fakeGateway(t)
	t.Setenv("NIQ_HOME", t.TempDir())
	t.Setenv("NIQ_ACP_CONFIG", "")
	t.Setenv("NIQ_ACP_GATEWAY_URL", gw.URL)
	t.Setenv("NIQ_ACP_PROJECT", "demo")

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	defer inW.Close()
	defer outR.Close()
	go func() { _ = Run(inR, outW, io.Discard) }()

	br := bufio.NewReader(outR)
	send := func(v any) {
		t.Helper()
		b, _ := json.Marshal(v)
		if _, err := fmt.Fprintln(inW, string(b)); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	read := func() map[string]any {
		t.Helper()
		line, err := br.ReadBytes('\n')
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatalf("decode %s: %v", line, err)
		}
		return m
	}

	send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": 1}})
	read()
	send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "session/new", "params": map[string]any{"cwd": "/tmp"}})
	nw := read()
	result, _ := nw["result"].(map[string]any)
	opts, _ := result["configOptions"].([]any)
	if len(opts) != 1 {
		t.Fatalf("configOptions = %v, want one model option", result["configOptions"])
	}
	opt, _ := opts[0].(map[string]any)
	if opt["type"] != "select" || opt["currentValue"] != "stub\x1fstub-model" {
		t.Fatalf("model option = %v", opt)
	}

	send(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "session/set_config_option", "params": map[string]any{
		"sessionId": "demo:acp-test",
		"configId":  "model",
		"value":     "stub\x1fstub-model-2",
	}})
	resp := read()
	res, _ := resp["result"].(map[string]any)
	opts, _ = res["configOptions"].([]any)
	if len(opts) != 1 {
		t.Fatalf("set response configOptions = %v", res)
	}
	if got, _ := opts[0].(map[string]any)["currentValue"].(string); got != "stub\x1fstub-model-2" {
		t.Fatalf("currentValue = %q, want stub\\x1fstub-model-2", got)
	}

	select {
	case sel := <-switched:
		if sel["provider"] != "stub" || sel["model"] != "stub-model-2" {
			t.Fatalf("switch = %v", sel)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the provider switch never reached the gateway")
	}
}
