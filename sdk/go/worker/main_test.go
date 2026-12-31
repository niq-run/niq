package worker

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
)

func TestRunMainUsesEnvAndSetup(t *testing.T) {
	t.Setenv(EnvBusURL, "http://localhost:8080")
	t.Setenv(EnvWorkerID, "weather")
	t.Setenv(EnvCredential, "cred")

	ch := newFakeChannel()
	ctx, cancel := context.WithCancel(context.Background())
	runErr := make(chan error, 1)
	go func() {
		runErr <- runMain(ctx, Options{Channel: ch, Type: "weather"}, func(w *Worker) error {
			w.Register(Extension{Event: "weather.now"}, func(evt Event) {
				tc := ParseToolCall(evt)
				w.ReplyCompleted(tc.CallerID, tc.CallID, "sunny", tc.TraceID)
			})
			return nil
		})
	}()

	call := eventForTest("weather.now", "asker", "req-1")
	ch.push(call)
	reply := waitFor(t, ch, "request.completed", "req-1")
	if got := String(reply.Payload["result"]); got != "sunny" {
		t.Fatalf("reply result = %q, want sunny", got)
	}

	cancel()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("runMain: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("runMain did not stop after cancel")
	}
}

func TestRunMainRequiresConnectionWhenNoChannel(t *testing.T) {
	t.Setenv(EnvBusURL, "")
	t.Setenv(EnvWorkerID, "")
	t.Setenv(EnvCredential, "")

	err := runMain(context.Background(), Options{}, nil)
	if err == nil || !strings.Contains(err.Error(), EnvBusURL) {
		t.Fatalf("runMain error = %v, want missing environment error", err)
	}
}

func TestRunMainWrapsSetupError(t *testing.T) {
	ch := newFakeChannel()
	boom := errors.New("boom")
	err := runMain(context.Background(), Options{WorkerID: "weather", Channel: ch}, func(*Worker) error {
		return boom
	})
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "worker weather: setup") {
		t.Fatalf("runMain error = %v, want wrapped setup error", err)
	}
}

func eventForTest(typ, caller, requestID string) event.Event {
	evt := event.New(event.EventType(typ), caller, map[string]any{})
	evt.RequestId = requestID
	return evt
}
