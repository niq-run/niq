package harness

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"
)

// Frame is one decoded JSON-RPC message from the ACP agent.
type Frame map[string]any

// Result is the response's result object.
func (f Frame) Result() map[string]any {
	m, _ := f["result"].(map[string]any)
	return m
}

// Params is a notification's params object.
func (f Frame) Params() map[string]any {
	m, _ := f["params"].(map[string]any)
	return m
}

// Update is the session/update payload of a session/update notification.
func (f Frame) Update() map[string]any {
	u, _ := f.Params()["update"].(map[string]any)
	return u
}

// Error is the JSON-RPC error object, if the frame is an error response.
func (f Frame) Error() map[string]any {
	e, _ := f["error"].(map[string]any)
	return e
}

// ACPClient drives the niq-acp binary as an IDE would: newline-delimited
// JSON-RPC on stdin/stdout. A reader goroutine demultiplexes responses by id and
// queues notifications, so a prompt can stream updates while its response is
// still pending. Any non-JSON stdout line is recorded as a protocol violation.
type ACPClient struct {
	t          *testing.T
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	stderrFile *os.File
	stderrPath string

	mu      sync.Mutex
	nextID  int
	pending map[int]chan Frame
	notes   chan Frame
	// requests are agent→client calls (fs/*, terminal/*) the test must answer.
	requests chan Frame
	readErr  chan error
	badLine  string
	closed   bool
}

// NewACPClient starts niq-acp with the sandbox environment plus env overrides
// (typically NIQ_ACP_GATEWAY_URL / NIQ_ACP_PROJECT). It is closed automatically.
func NewACPClient(t *testing.T, s *Sandbox, env ...string) *ACPClient {
	t.Helper()
	cmd := exec.Command(ACPBin(t))
	cmd.Dir = s.Home
	cmd.Env = append(append([]string{}, s.Env()...), env...)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("acp stdin: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("acp stdout: %v", err)
	}
	stderrFile, err := os.CreateTemp("", "niq-acp-stderr-")
	if err != nil {
		t.Fatalf("acp stderr: %v", err)
	}
	cmd.Stderr = stderrFile

	if err := cmd.Start(); err != nil {
		stderrFile.Close()
		os.Remove(stderrFile.Name())
		t.Fatalf("start niq-acp: %v", err)
	}

	c := &ACPClient{
		t:          t,
		cmd:        cmd,
		stdin:      stdin,
		stderrFile: stderrFile,
		stderrPath: stderrFile.Name(),
		pending:    map[int]chan Frame{},
		notes:      make(chan Frame, 4096),
		requests:   make(chan Frame, 64),
		readErr:    make(chan error, 1),
	}
	go c.readLoop(stdout)
	t.Cleanup(c.Close)
	return c
}

func (c *ACPClient) readLoop(stdout io.Reader) {
	defer close(c.notes)
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var f Frame
		if err := json.Unmarshal(line, &f); err != nil {
			c.recordBad(string(line))
			return
		}
		if _, ok := f["method"]; ok {
			if _, isRequest := f["id"]; isRequest {
				// Agent→client call: the test plays the IDE and answers it.
				select {
				case c.requests <- f:
				default:
				}
			} else {
				select {
				case c.notes <- f:
				default:
					// A test that overflows 4096 notifications has a different
					// problem; dropping keeps the response path unblocked.
				}
			}
			continue
		}
		idf, ok := f["id"].(float64)
		if !ok {
			continue
		}
		id := int(idf)
		c.mu.Lock()
		ch := c.pending[id]
		delete(c.pending, id)
		c.mu.Unlock()
		if ch != nil {
			ch <- f
		}
	}
	if err := sc.Err(); err != nil {
		select {
		case c.readErr <- err:
		default:
		}
		return
	}
	select {
	case c.readErr <- io.EOF:
	default:
	}
}

func (c *ACPClient) recordBad(line string) {
	c.mu.Lock()
	c.badLine = line
	c.mu.Unlock()
	select {
	case c.readErr <- fmt.Errorf("non-protocol stdout line: %s", line):
	default:
	}
}

// Call issues a request and returns its id and the channel the response will
// arrive on, without waiting. It is how a test cancels a prompt that is still
// in flight.
func (c *ACPClient) Call(t *testing.T, method string, params any) (int, <-chan Frame) {
	t.Helper()
	c.mu.Lock()
	id := c.nextID
	c.nextID++
	ch := make(chan Frame, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	c.write(t, map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	return id, ch
}

// Await waits for a response channel returned by Call.
func (c *ACPClient) Await(t *testing.T, ch <-chan Frame, timeout time.Duration) Frame {
	t.Helper()
	select {
	case f := <-ch:
		return f
	case err := <-c.readErr:
		t.Fatalf("response: %v\n%s", err, c.Stderr())
	case <-time.After(timeout):
		t.Fatalf("response timed out\n%s", c.Stderr())
	}
	return nil
}

// Send issues a request and waits for its response frame, error included.
func (c *ACPClient) Send(t *testing.T, method string, params any) Frame {
	t.Helper()
	_, ch := c.Call(t, method, params)
	return c.Await(t, ch, 60*time.Second)
}

// Request is Send, failing the test on a JSON-RPC error.
func (c *ACPClient) Request(t *testing.T, method string, params any) Frame {
	t.Helper()
	f := c.Send(t, method, params)
	if e := f.Error(); e != nil {
		t.Fatalf("%s returned an error: %v\n%s", method, e, c.Stderr())
	}
	return f
}

// Notify sends a notification (no id, no response).
func (c *ACPClient) Notify(t *testing.T, method string, params any) {
	t.Helper()
	c.write(t, map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (c *ACPClient) write(t *testing.T, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.stdin.Write(append(raw, '\n')); err != nil {
		t.Fatalf("write frame: %v\n%s", err, c.stderr())
	}
}

// DrainNotifications returns every notification queued so far. Because the
// agent writes notifications before the prompt response on the same pipe, a
// drain right after a prompt response sees all of that turn's updates.
func (c *ACPClient) DrainNotifications() []Frame {
	var out []Frame
	for {
		select {
		case f, ok := <-c.notes:
			if !ok {
				return out
			}
			out = append(out, f)
		default:
			return out
		}
	}
}

// NextNotification waits for the next notification frame.
func (c *ACPClient) NextNotification(t *testing.T, timeout time.Duration) Frame {
	t.Helper()
	select {
	case f, ok := <-c.notes:
		if !ok {
			t.Fatalf("agent exited\n%s", c.Stderr())
		}
		return f
	case <-time.After(timeout):
		t.Fatalf("no notification within %s\n%s", timeout, c.Stderr())
	}
	return nil
}

// TryNextRequest waits up to timeout for an agent→client request; the bool is
// false on timeout, for assertions that no request should have been made.
func (c *ACPClient) TryNextRequest(timeout time.Duration) (Frame, bool) {
	select {
	case f, ok := <-c.requests:
		if !ok {
			return nil, false
		}
		return f, true
	case <-time.After(timeout):
		return nil, false
	}
}

// RequestFrames exposes the agent→client request stream, for tests that answer
// several IDE requests while a prompt response is still pending.
func (c *ACPClient) RequestFrames() <-chan Frame { return c.requests }

// NextRequest waits for the next agent→client request (fs/*, terminal/*).
func (c *ACPClient) NextRequest(t *testing.T, timeout time.Duration) Frame {
	t.Helper()
	select {
	case f, ok := <-c.requests:
		if !ok {
			t.Fatalf("agent exited\n%s", c.Stderr())
		}
		return f
	case <-time.After(timeout):
		t.Fatalf("no agent request within %s\n%s", timeout, c.Stderr())
	}
	return nil
}

// Respond answers an agent→client request, echoing its id.
func (c *ACPClient) Respond(t *testing.T, req Frame, result any) {
	t.Helper()
	c.write(t, map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
}

// RespondError answers an agent→client request with a JSON-RPC error.
func (c *ACPClient) RespondError(t *testing.T, req Frame, code int, msg string) {
	t.Helper()
	c.write(t, map[string]any{
		"jsonrpc": "2.0",
		"id":      req["id"],
		"error":   map[string]any{"code": code, "message": msg},
	})
}

// AssertClean fails when stdout ever carried a non-JSON line.
func (c *ACPClient) AssertClean(t *testing.T) {
	t.Helper()
	c.mu.Lock()
	bad := c.badLine
	c.mu.Unlock()
	if bad != "" {
		t.Fatalf("stdout carried a non-protocol line: %s\n%s", bad, c.Stderr())
	}
}

// Stderr is what the agent logged (diagnostics only; never protocol).
func (c *ACPClient) Stderr() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stderr()
}

func (c *ACPClient) stderr() string {
	b, err := os.ReadFile(c.stderrPath)
	if err != nil {
		return ""
	}
	return string(b)
}

// Close closes stdin and waits for the agent to exit. Safe to call twice (the
// test cleanup also calls it).
func (c *ACPClient) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.mu.Unlock()

	_ = c.stdin.Close()
	done := make(chan struct{})
	go func() {
		_ = c.cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		_ = c.cmd.Process.Kill()
		<-done
	}
	_ = c.stderrFile.Close()
	_ = os.Remove(c.stderrPath)
}
