package baseworker

import (
	"testing"
	"time"

	"github.com/niq-run/niq/core/itfs/event"
)

// TestReplyCompletedShapes pins the helper's convenience contract: an object
// reply IS the payload (no wrapper, so the event log shows the reply), while a
// text/number/array reply is wrapped under "result" (a payload cannot be a bare
// non-object). Workers may still build a request.completed payload by hand.
func TestReplyCompletedShapes(t *testing.T) {
	cases := []struct {
		name  string
		reply any
		check func(t *testing.T, payload map[string]any)
	}{
		{"object", map[string]any{"mounts": []any{"/a"}, "primary": "/a"}, func(t *testing.T, p map[string]any) {
			if _, wrapped := p["result"]; wrapped {
				t.Fatalf("object reply must not be wrapped: %+v", p)
			}
			if p["primary"] != "/a" {
				t.Fatalf("payload = %+v, want the object itself", p)
			}
		}},
		{"text", "Exit code: 0", func(t *testing.T, p map[string]any) {
			if p["result"] != "Exit code: 0" {
				t.Fatalf("payload = %+v, want {result: text}", p)
			}
		}},
		{"array", []any{"a", "b"}, func(t *testing.T, p map[string]any) {
			if _, ok := p["result"].([]any); !ok {
				t.Fatalf("payload = %+v, want the array under result", p)
			}
		}},
		{"number", 42, func(t *testing.T, p map[string]any) {
			if p["result"] != 42 {
				t.Fatalf("payload = %+v, want the number under result", p)
			}
		}},
		{"content blocks", map[string]any{"content": []any{map[string]any{"type": "image"}}}, func(t *testing.T, p map[string]any) {
			if _, ok := p["content"]; !ok {
				t.Fatalf("payload = %+v, want the content payload itself", p)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ch := &recordingChannel{}
			w := NewBaseWorker("w1", ch)
			w.ReplyCompleted("caller", "call-1", c.reply, "trace")
			if len(ch.sent) != 1 {
				t.Fatalf("sent = %d events, want 1", len(ch.sent))
			}
			evt := ch.sent[0]
			if evt.Type != event.TypeRequestCompleted || evt.RequestId != "call-1" || evt.TraceID != "trace" {
				t.Fatalf("envelope = %+v", evt)
			}
			c.check(t, evt.Payload)
		})
	}
}

// TestTouchActiveStampsAndNotifies verifies the shared activity contract: a
// stamp moves forward, the sink sees the same moment, and an older stamp is
// ignored.
func TestTouchActiveStampsAndNotifies(t *testing.T) {
	var got []time.Time
	w := NewBaseWorker("w1", nil)
	w.SetOnActive(func(at time.Time) { got = append(got, at) })

	if !w.LastActive().IsZero() {
		t.Fatalf("a fresh worker reports activity %v", w.LastActive())
	}

	newest := time.Date(2026, 12, 3, 4, 5, 6, 0, time.UTC)
	w.TouchActiveAt(newest)
	if !w.LastActive().Equal(newest) {
		t.Fatalf("LastActive = %v, want %v", w.LastActive(), newest)
	}

	w.TouchActiveAt(newest.Add(-time.Hour))
	if !w.LastActive().Equal(newest) {
		t.Fatalf("stamp moved backwards to %v", w.LastActive())
	}
	if len(got) != 1 {
		t.Fatalf("sink calls = %d, want 1 (the older stamp must not be reported)", len(got))
	}
	if !got[0].Equal(newest) {
		t.Fatalf("sink saw %v, want %v", got[0], newest)
	}
}

// TestTouchActiveWithoutSinkStaysInMemory verifies a worker with no persistence
// hook still answers LastActive — the sink is optional, the stamp is not.
func TestTouchActiveWithoutSinkStaysInMemory(t *testing.T) {
	w := NewBaseWorker("w1", nil)
	w.TouchActive()
	if w.LastActive().IsZero() {
		t.Fatal("TouchActive did not stamp the worker")
	}
}

// TestTouchActiveOnZeroValue verifies a BaseWorker built as a struct literal
// (the embedding/test shape) lazily gets its state instead of panicking.
func TestTouchActiveOnZeroValue(t *testing.T) {
	var w BaseWorker
	w.SetOnActive(func(time.Time) {})
	w.TouchActiveAt(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC))
	if w.LastActive().IsZero() {
		t.Fatal("zero-value BaseWorker did not record activity")
	}
}
