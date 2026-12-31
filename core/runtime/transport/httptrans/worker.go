package httptrans

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	stdhttp "net/http"
	"net/url"
	"strings"
	"sync"

	corebus "github.com/niq-run/niq/core/itfs/bus"
	"github.com/niq-run/niq/core/itfs/event"
)

// WorkerSide implements WorkerSideChannel over HTTP transport.
//
// It connects to the bus via SSE, sends events via POST /publish,
// and receives events via the SSE stream. Every request carries its
// own credential — there is no session token.
type WorkerSide struct {
	baseURL    string
	workerID   string
	credential string
	client     *stdhttp.Client
	// streaming is the client used for the SSE GET (fresh connection per stream).
	streaming *stdhttp.Client

	mu        sync.Mutex
	connCh    chan event.Event
	connected bool
	cancel    context.CancelFunc
	closed    bool
}

// NewWorkerSide creates a new HTTP transport WorkerSideChannel.
// Call Connect to establish the connection to the bus.
func NewWorkerSide(baseURL, workerID, credential string) *WorkerSide {
	// The SSE stream owns its connection: a pooled one that the server (or a hop)
	// already closed makes net/http transparently retry the GET, and the retried
	// request becomes a SECOND attach on the bus. The bus replaces the older
	// connection for the id, which kills the stream this client is actually
	// reading — so the worker "reconnects" forever. Keep-alives must be off for
	// the streaming side; /publish requests still pool normally.
	streaming := &stdhttp.Transport{
		Proxy:             stdhttp.ProxyFromEnvironment,
		DisableKeepAlives: true,
	}
	return &WorkerSide{
		baseURL:    strings.TrimRight(baseURL, "/"),
		workerID:   workerID,
		credential: credential,
		client:     &stdhttp.Client{},
		streaming:  &stdhttp.Client{Transport: streaming},
	}
}

func (w *WorkerSide) ID() string { return w.workerID }

// Connect establishes the connection to the bus by opening an SSE stream.
// The credential travels in Authorization: Bearer; the gateway or bus validates
// it before creating the BusSideChannel.
func (w *WorkerSide) Connect(ctx context.Context, endpoint string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.connected {
		return nil
	}

	connCtx, cancel := context.WithCancel(ctx)
	ch, err := w.openSSE(connCtx)
	if err != nil {
		cancel()
		return fmt.Errorf("httptrans: connect: %w", err)
	}

	w.connCh = ch
	w.cancel = cancel
	w.connected = true
	return nil
}

func (w *WorkerSide) openSSE(ctx context.Context) (chan event.Event, error) {
	q := url.Values{}
	q.Set("worker_id", w.workerID)
	req, err := stdhttp.NewRequestWithContext(ctx, "GET", w.baseURL+"/events?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	if w.credential != "" {
		req.Header.Set("Authorization", "Bearer "+w.credential)
	}

	client := w.streaming
	if client == nil {
		client = w.client
	}
	log.Printf("[httptrans] %s dialing SSE", w.workerID)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("SSE connect failed (%d): %s", resp.StatusCode, string(body))
	}

	ch := make(chan event.Event, 64)
	go w.readSSE(ctx, resp.Body, ch)
	return ch, nil
}

func (w *WorkerSide) readSSE(ctx context.Context, r io.ReadCloser, ch chan event.Event) {
	defer r.Close()
	defer close(ch)

	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		payload := strings.TrimPrefix(line, "data: ")
		var evt event.Event
		if err := json.Unmarshal([]byte(payload), &evt); err != nil {
			continue
		}
		select {
		case ch <- evt:
		case <-ctx.Done():
			return
		}
	}
	// A non-EOF scanner error (truncated / malformed stream) ends the read;
	// ignore it when we were cancelled anyway.
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		log.Printf("[httptrans] worker %s SSE read error: %v", w.workerID, err)
	}
}

func (w *WorkerSide) Send(ctx context.Context, evt event.Event, targets ...string) error {
	if !w.connected {
		return fmt.Errorf("httptrans: worker %s not connected", w.workerID)
	}
	if len(targets) == 0 {
		return fmt.Errorf("httptrans: Send requires at least one target")
	}
	return w.publish(ctx, "send", evt, targets)
}

func (w *WorkerSide) Broadcast(ctx context.Context, evt event.Event) error {
	if !w.connected {
		return fmt.Errorf("httptrans: worker %s not connected", w.workerID)
	}
	return w.publish(ctx, "broadcast", evt, nil)
}

func (w *WorkerSide) publish(ctx context.Context, typ string, evt event.Event, targets []string) error {
	body, _ := json.Marshal(publishRequest{
		WorkerID: w.workerID,
		Type:     typ,
		Events:   []event.Event{evt},
		Targets:  targets,
	})
	req, err := stdhttp.NewRequestWithContext(ctx, "POST",
		w.baseURL+"/publish", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if w.credential != "" {
		req.Header.Set("Authorization", "Bearer "+w.credential)
	}

	resp, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		body, _ := io.ReadAll(resp.Body)
		return remoteAuthError(resp.StatusCode, string(body))
	}
	return nil
}

// ErrRemoteTokenExpired is returned (wrapped) when the bus reports that the
// presented token has expired — a distinct signal so a caller can tell
// “re-provision a fresh token” from a request bug.
var ErrRemoteTokenExpired = errors.New("remote token expired")

// remoteAuthError is ErrRemoteTokenExpired when the bus reported the presented
// token as expired, otherwise a plain error carrying the status, body and any
// auth code.
func remoteAuthError(status int, body string) error {
	code := authCodeFromBody(body)
	if code == "expired" {
		return fmt.Errorf("%w: %s", ErrRemoteTokenExpired, strings.TrimSpace(body))
	}
	msg := fmt.Sprintf("bus refused (%d): %s", status, strings.TrimSpace(body))
	if code != "" {
		msg = fmt.Sprintf("bus refused (%d) code=%s: %s", status, code, strings.TrimSpace(body))
	}
	return errors.New(msg)
}

// authCodeFromBody extracts the bus-issued auth error code from a 401 JSON
// body ({"error":"expired"}), returning "" when there is none.
func authCodeFromBody(body string) string {
	var m struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &m); err == nil {
		return m.Error
	}
	return ""
}

func (w *WorkerSide) Receive(ctx context.Context) (<-chan event.Event, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.connected {
		return nil, fmt.Errorf("httptrans: worker %s not connected", w.workerID)
	}
	return w.connCh, nil
}

func (w *WorkerSide) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	w.connected = false
	if w.cancel != nil {
		w.cancel()
	}
	return nil
}

// Compile-time check.
var _ corebus.WorkerSideChannel = (*WorkerSide)(nil)
