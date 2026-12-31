package event

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEventExpiresAtAndAttemptJSON(t *testing.T) {
	e := New(TypeWorkerInput, "ui", map[string]any{"text": "hi"})
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "expires_at") || strings.Contains(string(b), "attempt") {
		t.Fatalf("zero fields should be omitted: %s", b)
	}

	e.ExpiresAt = 1700000000123
	e.Attempt = 2
	b, err = json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var rd Event
	if err := json.Unmarshal(b, &rd); err != nil {
		t.Fatal(err)
	}
	if rd.ExpiresAt != e.ExpiresAt || rd.Attempt != e.Attempt {
		t.Fatalf("round-trip = expires %d attempt %d, want %d / %d", rd.ExpiresAt, rd.Attempt, e.ExpiresAt, e.Attempt)
	}
}
