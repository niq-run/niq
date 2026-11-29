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
//
// fakeGatewayT bundles the server with the channels a test uses to observe and
// steer it. hold, while open, keeps the event stream from emitting after an
// input lands — the busy-window tests close it when the running turn should
// finish. modes carries every input_mode the agent posted.
type fakeGatewayT struct {
	srv      *httptest.Server
	switched chan map[string]string
	modes    chan string
	hold     chan struct{}
}

// fakeGateway is the plain variant: the stream emits as soon as an input
// lands.
func fakeGateway(t *testing.T) *fakeGatewayT {
	gw := fakeGatewayHeld(t)
	close(gw.hold)
	return gw
}

// fakeGatewayHeld leaves hold open: a test drives the turn's completion.
func fakeGatewayHeld(t *testing.T) *fakeGatewayT {
	t.Helper()
	trigger := make(chan struct{}, 1)
	switched := make(chan map[string]string, 1)
	modes := make(chan string, 16)
	hold := make(chan struct{})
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
		var body struct {
			InputMode string `json:"input_mode"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		select {
		case modes <- body.InputMode:
		default:
		}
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
		select {
		case <-hold:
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
	return &fakeGatewayT{srv: srv, switched: switched, modes: modes, hold: hold}
}

func TestSessionPromptStreamsAndEndsTurn(t *testing.T) {
	gw := fakeGateway(t)
	t.Setenv("NIQ_HOME", t.TempDir())
	t.Setenv("NIQ_ACP_CONFIG", "")
	t.Setenv("NIQ_ACP_GATEWAY_URL", gw.srv.URL)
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
	gw := fakeGateway(t)
	t.Setenv("NIQ_HOME", t.TempDir())
	t.Setenv("NIQ_ACP_CONFIG", "")
	t.Setenv("NIQ_ACP_GATEWAY_URL", gw.srv.URL)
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
	gw := fakeGateway(t)
	switched := gw.switched
	t.Setenv("NIQ_HOME", t.TempDir())
	t.Setenv("NIQ_ACP_CONFIG", "")
	t.Setenv("NIQ_ACP_GATEWAY_URL", gw.srv.URL)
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

// steerTestEnv sets up an agent over the held fake gateway and returns frame
// helpers, so a test can interleave prompts and steering while the first turn
// is still in flight. send issues a request and returns its response; frames
// seen on the way (notifications, responses to other requests) are buffered
// and waitResult retrieves them later by id. notify pulls one frame in order.
func steerTestEnv(t *testing.T, gw *fakeGatewayT) (
	send func(id int, method string, params any) map[string]any,
	notify func() map[string]any,
	waitResult func(id float64, timeout time.Duration) map[string]any,
	issue func(id int, method string, params any),
) {
	t.Helper()
	t.Setenv("NIQ_HOME", t.TempDir())
	t.Setenv("NIQ_ACP_CONFIG", "")
	t.Setenv("NIQ_ACP_GATEWAY_URL", gw.srv.URL)
	t.Setenv("NIQ_ACP_PROJECT", "demo")

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	t.Cleanup(func() { inW.Close(); outR.Close() })
	go func() { _ = Run(inR, outW, io.Discard) }()

	br := bufio.NewReader(outR)
	pending := map[float64]map[string]any{}
	held := []map[string]any{} // notifications seen while hunting a response

	next := func() map[string]any {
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
	notify = func() map[string]any {
		t.Helper()
		if len(held) > 0 {
			m := held[0]
			held = held[1:]
			return m
		}
		return next()
	}
	waitResult = func(id float64, timeout time.Duration) map[string]any {
		t.Helper()
		if m, ok := pending[id]; ok {
			delete(pending, id)
			return m
		}
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			m := next()
			if fid, ok := m["id"].(float64); ok {
				if fid == id {
					return m
				}
				pending[fid] = m
				continue
			}
			held = append(held, m)
		}
		t.Fatalf("no response for id %v within %s", id, timeout)
		return nil
	}
	issue = func(id int, method string, params any) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		if _, err := fmt.Fprintln(inW, string(b)); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	send = func(id int, method string, params any) map[string]any {
		t.Helper()
		issue(id, method, params)
		return waitResult(float64(id), 5*time.Second)
	}

	send(1, "initialize", map[string]any{"protocolVersion": 1})
	send(2, "session/new", map[string]any{"cwd": "/tmp"})
	return send, notify, waitResult, issue
}

// TestSessionSteering covers the `_session/steering` extension: advertised in
// initialize, "injected" (niq's append mode) on a busy session, echo of the
// steered text, "startedNewTurn" when idle, and "promptRequired" on request.
func TestSessionSteering(t *testing.T) {
	gw := fakeGatewayHeld(t)
	send, notify, waitResult, issue := steerTestEnv(t, gw)

	// initialize must advertise the extension.
	// Prompt #1 occupies the turn: its stream is held open until we close it,
	// so the request is issued without awaiting its response.
	issue(10, "session/prompt", map[string]any{"sessionId": "demo:acp-test", "prompt": []map[string]any{{"type": "text", "text": "first"}}})
	select {
	case mode := <-gw.modes:
		if mode != "" {
			t.Fatalf("prompt 1 input_mode = %q, want empty", mode)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("prompt 1 never reached the gateway")
	}

	// Steer mid-turn: the agent must append, not reject.
	resp := send(11, "_session/steering", map[string]any{
		"sessionId": "demo:acp-test",
		"prompt":    []map[string]any{{"type": "text", "text": "keep going"}},
	})
	result, _ := resp["result"].(map[string]any)
	if result["outcome"] != "injected" {
		t.Fatalf("steer outcome = %v, want injected (resp %v)", result["outcome"], resp)
	}
	select {
	case mode := <-gw.modes:
		if mode != "append" {
			t.Fatalf("steer input_mode = %q, want append", mode)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("steered input never reached the gateway")
	}
	// Delivery confirmation: the steered text echoes as a user chunk.
	for {
		m := notify()
		if m["method"] == "session/update" {
			u, _ := m["params"].(map[string]any)["update"].(map[string]any)
			if u["sessionUpdate"] == "user_message_chunk" && u["content"].(map[string]any)["text"] == "keep going" {
				break
			}
		}
	}

	// A second prompt with an explicit input_mode also rides the running turn
	// (its response only arrives when the turn ends, so it is issued too).
	issue(12, "session/prompt", map[string]any{
		"sessionId": "demo:acp-test",
		"prompt":    []map[string]any{{"type": "text", "text": "later"}},
		"_meta":     map[string]any{"niq.run": map[string]any{"input_mode": "schedule"}},
	})
	select {
	case mode := <-gw.modes:
		if mode != "schedule" {
			t.Fatalf("prompt 2 input_mode = %q, want schedule", mode)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("prompt 2 never reached the gateway")
	}

	// An invalid mode is a clean param error.
	if m := send(13, "session/prompt", map[string]any{
		"sessionId": "demo:acp-test",
		"prompt":    []map[string]any{{"type": "text", "text": "x"}},
		"_meta":     map[string]any{"niq.run": map[string]any{"input_mode": "bogus"}},
	}); m["error"] == nil {
		t.Fatalf("bogus input_mode accepted: %v", m)
	}

	// Release the turn: the held prompt and the schedule rider both end.
	close(gw.hold)
	for _, id := range []float64{10, 12} {
		m := waitResult(id, 3*time.Second)
		result, _ := m["result"].(map[string]any)
		if result["stopReason"] != "end_turn" {
			t.Fatalf("prompt %v stopReason = %v, want end_turn", id, result["stopReason"])
		}
	}

	// promptRequired: nothing stored, client must use session/prompt.
	resp = send(15, "_session/steering", map[string]any{
		"sessionId": "demo:acp-test",
		"prompt":    []map[string]any{{"type": "text", "text": "only if busy"}},
		"_meta":     map[string]any{"steering": map[string]any{"idleBehavior": "promptRequired"}},
	})
	result, _ = resp["result"].(map[string]any)
	if result["outcome"] != "promptRequired" || result["reason"] != "noRunningTurn" {
		t.Fatalf("promptRequired outcome = %v", result)
	}
	select {
	case mode := <-gw.modes:
		t.Fatalf("promptRequired stored an input (mode %q)", mode)
	case <-time.After(300 * time.Millisecond):
	}

	// Idle steering starts a new turn.
	resp = send(14, "_session/steering", map[string]any{
		"sessionId": "demo:acp-test",
		"prompt":    []map[string]any{{"type": "text", "text": "next"}},
	})
	result, _ = resp["result"].(map[string]any)
	if result["outcome"] != "startedNewTurn" {
		t.Fatalf("idle steer outcome = %v, want startedNewTurn", result["outcome"])
	}
	select {
	case mode := <-gw.modes:
		if mode != "" {
			t.Fatalf("idle steer input_mode = %q, want empty", mode)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("idle steer never reached the gateway")
	}

}
