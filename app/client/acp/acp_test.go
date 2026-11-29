package acp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/app/client/gateways"
	"github.com/niq-run/niq/app/standalone/contract"
)

func TestLoadConfigLocalDefault(t *testing.T) {
	t.Setenv("NIQ_HOME", t.TempDir())
	t.Setenv("NIQ_ACP_CONFIG", "")
	t.Setenv("NIQ_ACP_GATEWAY_URL", "")
	t.Setenv("NIQ_ACP_GATEWAY_AUTH", "")
	t.Setenv("NIQ_ACP_PROJECT", "")

	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.Gateway.Mode != "local" {
		t.Fatalf("mode = %q, want local", cfg.Gateway.Mode)
	}
	if cfg.Gateway.URL != "http://127.0.0.1:9527" {
		t.Fatalf("url = %q", cfg.Gateway.URL)
	}
}

func TestLoadConfigRemoteFromEnv(t *testing.T) {
	t.Setenv("NIQ_HOME", t.TempDir())
	t.Setenv("NIQ_ACP_CONFIG", "")
	t.Setenv("NIQ_ACP_GATEWAY_URL", "https://gw.example:9527/")
	t.Setenv("NIQ_ACP_GATEWAY_AUTH", "alice:s3cret")
	t.Setenv("NIQ_ACP_PROJECT", "demo")

	cfg, err := loadConfig()
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.Gateway.Mode != "remote" {
		t.Fatalf("mode = %q, want remote", cfg.Gateway.Mode)
	}
	if cfg.Gateway.URL != "https://gw.example:9527" {
		t.Fatalf("url = %q (trailing slash should be trimmed)", cfg.Gateway.URL)
	}
	if cfg.Gateway.Auth.User != "alice" || cfg.Gateway.Auth.Pass != "s3cret" {
		t.Fatalf("auth = %+v", cfg.Gateway.Auth)
	}
	if cfg.Project != "demo" {
		t.Fatalf("project = %q", cfg.Project)
	}
}

func TestLoadConfigInlineGatewayRejected(t *testing.T) {
	t.Setenv("NIQ_HOME", t.TempDir())
	t.Setenv("NIQ_ACP_CONFIG", "")
	t.Setenv("NIQ_ACP_GATEWAY", "")
	t.Setenv("NIQ_ACP_GATEWAY_URL", "")
	t.Setenv("NIQ_ACP_GATEWAY_AUTH", "")
	t.Setenv("NIQ_ACP_PROJECT", "")

	path := configPath()
	if err := writeFile(path, `{"gateway":{"mode":"remote"}}`); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(); err == nil {
		t.Fatal("the old inline gateway object should be rejected with the migration hint")
	}
}

func TestLoadConfigGatewayReference(t *testing.T) {
	setHome := t.TempDir()
	t.Setenv("NIQ_HOME", setHome)
	t.Setenv("NIQ_GATEWAYS_CONFIG", "")
	t.Setenv("NIQ_ACP_CONFIG", "")
	t.Setenv("NIQ_ACP_GATEWAY", "")
	t.Setenv("NIQ_ACP_GATEWAY_URL", "")
	t.Setenv("NIQ_ACP_GATEWAY_AUTH", "")
	t.Setenv("NIQ_ACP_GATEWAY_TOKEN", "")
	t.Setenv("NIQ_ACP_PROJECT", "")

	gws, err := gateways.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := gws.Add(gateways.Entry{ID: "work", URL: "https://gw.example:9527", Auth: gateways.Auth{Token: "niq_ref"}}); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(configPath(), `{"gateway":"work","project":"sep5"}`); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Gateway.Mode != "remote" || cfg.Gateway.URL != "https://gw.example:9527" || cfg.Gateway.Auth.Token != "niq_ref" || cfg.Project != "sep5" {
		t.Fatalf("resolved gateway = %+v project=%q", cfg.Gateway, cfg.Project)
	}

	// Env overrides still win over the referenced entry.
	t.Setenv("NIQ_ACP_GATEWAY_TOKEN", "niq_env")
	t.Setenv("NIQ_ACP_GATEWAY_URL", "https://override.example")
	cfg, err = loadConfig()
	if err != nil || cfg.Gateway.Auth.Token != "niq_env" || cfg.Gateway.URL != "https://override.example" {
		t.Fatalf("env override: %+v %v", cfg.Gateway, err)
	}

	// NIQ_ACP_GATEWAY selects another entry without touching acp.json.
	t.Setenv("NIQ_ACP_GATEWAY_TOKEN", "")
	t.Setenv("NIQ_ACP_GATEWAY_URL", "")
	if err := gws.Add(gateways.Entry{ID: "other", URL: "https://other.example"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NIQ_ACP_GATEWAY", "other")
	cfg, err = loadConfig()
	if err != nil || cfg.Gateway.URL != "https://other.example" {
		t.Fatalf("env gateway selection: %+v %v", cfg.Gateway, err)
	}

	t.Setenv("NIQ_ACP_GATEWAY", "missing")
	if _, err := loadConfig(); err == nil {
		t.Fatal("unknown gateway id accepted")
	}
}

func TestParseAuthSpec(t *testing.T) {
	if got := parseAuthSpec("alice:s3cret"); got.User != "alice" || got.Pass != "s3cret" {
		t.Fatalf("user:pass = %+v", got)
	}
	if got := parseAuthSpec("s3cret"); got.User != "niq" || got.Pass != "s3cret" {
		t.Fatalf("bare password = %+v", got)
	}
}

func TestEventText(t *testing.T) {
	cases := []struct {
		name    string
		payload map[string]any
		want    string
	}{
		{"delta text", map[string]any{"text": "hello"}, "hello"},
		{"response strings", map[string]any{"content": []any{"a", "b"}}, "ab"},
		{"response blocks", map[string]any{"content": []any{
			map[string]any{"type": "text", "text": "x"},
		}}, "x"},
		{"empty", map[string]any{}, ""},
	}
	for _, tc := range cases {
		if got := eventText(contract.Event{Payload: tc.payload}); got != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestTransportRoundTrip(t *testing.T) {
	var out bytes.Buffer
	tr := newTransport(strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"initialize","params":{}}`+"\n"), &out)

	m, err := tr.read()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(m.ID) != "7" || m.Method != "initialize" {
		t.Fatalf("decoded %+v", m)
	}
	if err := tr.respond(m.ID, map[string]any{"protocolVersion": 1}); err != nil {
		t.Fatalf("respond: %v", err)
	}
	if !strings.Contains(out.String(), `"id":7`) || !strings.Contains(out.String(), `"protocolVersion":1`) {
		t.Fatalf("response = %s", out.String())
	}
}

func TestInitializeOverStdio(t *testing.T) {
	t.Setenv("NIQ_HOME", t.TempDir())
	t.Setenv("NIQ_ACP_CONFIG", "")
	t.Setenv("NIQ_ACP_GATEWAY_URL", "")
	t.Setenv("NIQ_ACP_GATEWAY_AUTH", "")
	t.Setenv("NIQ_ACP_PROJECT", "")

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	defer inW.Close()
	defer outR.Close()

	var errBuf bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- Run(inR, outW, &errBuf) }()

	if _, err := fmt.Fprintln(inW, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1}}`); err != nil {
		t.Fatalf("write: %v", err)
	}

	line, err := bufio.NewReader(outR).ReadBytes('\n')
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	var resp struct {
		ID     int `json:"id"`
		Result struct {
			ProtocolVersion int `json:"protocolVersion"`
		} `json:"result"`
	}
	if err := json.Unmarshal(line, &resp); err != nil {
		t.Fatalf("decode %s: %v", line, err)
	}
	if resp.ID != 1 || resp.Result.ProtocolVersion != 1 {
		t.Fatalf("response = %s", line)
	}

	_ = inW.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v\n%s", err, errBuf.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after EOF")
	}
}

func writeFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

func TestWorkspaceReminder(t *testing.T) {
	sess := &session{ide: &ideWorker{id: "acp_workspace_worker_r_abcd"}}
	blocks := []contract.Block{{Type: "text", Text: "hello"}}
	got := sess.withWorkspaceReminder(blocks)
	if len(got) != 2 {
		t.Fatalf("blocks = %d, want 2", len(got))
	}
	if !strings.Contains(got[0].Text, "<system-reminder>") || !strings.Contains(got[0].Text, "acp_workspace_worker_r_abcd") {
		t.Fatalf("reminder = %q", got[0].Text)
	}
	if got[1].Text != "hello" {
		t.Fatalf("user block = %q", got[1].Text)
	}
	if plain := (&session{}).withWorkspaceReminder(blocks); len(plain) != 1 {
		t.Fatalf("no-workspace blocks = %d, want 1", len(plain))
	}
}

// TestHandleEventTraceFollowsRounds pins the event-stream mapping: the
// session's trace follows our worker's newest round (a steer mid-turn starts
// a fresh trace and the turn ends on that round), other workers' rounds are
// ignored, and a response from a preempted trace does not end the turn.
func TestHandleEventTraceFollowsRounds(t *testing.T) {
	sess := &session{id: "p:w", workerID: "w", turnStarted: true}
	sess.srv = &server{}

	// Our worker opens round A.
	if _, done := sess.handleEvent(contract.Event{Type: "reason.start", WorkerID: "w", TraceID: "A"}); done {
		t.Fatalf("round A start ended the turn")
	}
	if sess.trace != "A" {
		t.Fatalf("trace = %q, want A", sess.trace)
	}

	// Round A streamed deltas (as a streaming provider would), so responses
	// must not be forwarded wholesale.
	sess.sawText = true

	// Another worker's round must not hijack the session.
	if stop, done := sess.handleEvent(contract.Event{Type: "reason.start", WorkerID: "other", TraceID: "X"}); done || stop != "" {
		t.Fatalf("foreign reason.start ended the turn (%q)", stop)
	}
	if sess.trace != "A" || !sess.turnStarted {
		t.Fatalf("foreign round changed state: trace=%q turnStarted=%v", sess.trace, sess.turnStarted)
	}

	// A steer mid-turn: our worker opens round B with a fresh trace.
	if _, done := sess.handleEvent(contract.Event{Type: "reason.start", WorkerID: "w", TraceID: "B"}); done {
		t.Fatalf("round B start ended the turn")
	}
	if sess.trace != "B" {
		t.Fatalf("trace = %q, want B (follow the newest round)", sess.trace)
	}

	// The preempted round's response arrives late: not our turn's end.
	if _, done := sess.handleEvent(contract.Event{Type: "reason.response", WorkerID: "w", TraceID: "A", Payload: map[string]any{"content": []any{"late"}}}); done {
		t.Fatalf("stale round A response ended the turn")
	}

	// Round B's response ends the turn.
	stop, done := sess.handleEvent(contract.Event{Type: "reason.response", WorkerID: "w", TraceID: "B", Payload: map[string]any{"content": []any{"done"}}})
	if !done || stop != "end_turn" {
		t.Fatalf("round B response: done=%v stop=%q, want end_turn", done, stop)
	}
}

// TestEventTextDeltaKey pins the delta extraction: thinking_delta and
// text_delta carry their payload under "delta", not "text"/"content". Missing
// this key blanked the live stream — no thinking chunks, no streaming text —
// leaving only the durable response fallback.
func TestEventTextDeltaKey(t *testing.T) {
	d := contract.Event{Type: "reason.thinking_delta", Payload: map[string]any{"delta": "thinking…"}}
	if got := eventText(d); got != "thinking…" {
		t.Fatalf("thinking_delta text = %q", got)
	}
	td := contract.Event{Type: "reason.text_delta", Payload: map[string]any{"delta": "text…"}}
	if got := eventText(td); got != "text…" {
		t.Fatalf("text_delta text = %q", got)
	}
	resp := contract.Event{Type: "reason.response", Payload: map[string]any{"content": []any{"a", "b"}}}
	if got := eventText(resp); got != "ab" {
		t.Fatalf("response text = %q", got)
	}
}

// TestIsWatchdogNoise pins the round-watchdog filter: the reason's defensive
// timeout arm, reply and cancellation all carry the niq_wd_ request-id prefix
// and must never surface as tool cards.
func TestIsWatchdogNoise(t *testing.T) {
	arm := contract.Event{Type: "timeout", RequestID: "niq_wd_1795926212"}
	if !isWatchdogNoise(arm) {
		t.Fatal("watchdog arm not recognized")
	}
	reply := contract.Event{Type: "request.completed", RequestID: "niq_wd_1795926212"}
	if !isWatchdogNoise(reply) {
		t.Fatal("watchdog reply not recognized")
	}
	real := contract.Event{Type: "run", RequestID: "call_01"}
	if isWatchdogNoise(real) {
		t.Fatal("a real tool call flagged as watchdog noise")
	}
	anon := contract.Event{Type: "timeout"}
	if isWatchdogNoise(anon) {
		t.Fatal("request-less event flagged as watchdog noise")
	}
}

// TestReplayDropsWatchdogNoise pins the history path: worker.readme.update-era
// stores still hold watchdog `timeout` events persisted before the transient
// change; a session/load replay must not turn them into tool cards.
func TestReplayDropsWatchdogNoise(t *testing.T) {
	var buf bytes.Buffer
	srv := &server{tr: newTransport(strings.NewReader(""), &buf), log: log.New(io.Discard, "", 0), sessions: map[string]*session{}}
	sess := &session{id: "demo:r", srv: srv, workerID: "r", turnStarted: true, trace: "t1"}
	srv.sessions[sess.id] = sess

	sess.replayEvent(contract.Event{
		Type: "timeout", WorkerID: "r", RequestID: "niq_wd_1795926212", TraceID: "t1",
		Payload: map[string]any{"duration_ms": 600000},
	})
	if buf.Len() != 0 {
		t.Fatalf("watchdog replay emitted %s", buf.String())
	}

	// A real tool call in the same replay still shows.
	sess.replayEvent(contract.Event{
		Type: "run", WorkerID: "r", RequestID: "call_1", TraceID: "t1",
		Payload: map[string]any{"source": "print(1)"},
	})
	if buf.Len() == 0 {
		t.Fatal("real tool call was dropped too")
	}
}
