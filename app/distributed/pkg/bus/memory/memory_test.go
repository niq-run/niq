package memory

import (
	"context"
	"testing"

	"github.com/niq-run/niq/app/distributed/pkg/contract"
)

func TestPublishTargetsOnly(t *testing.T) {
	tr := New()
	chA, _, _ := tr.Subscribe(context.Background(), "a")
	chB, _, _ := tr.Subscribe(context.Background(), "b")
	evt := contract.EventView{ID: "1", Type: "worker.input"}
	if err := tr.Publish(context.Background(), evt, "a"); err != nil {
		t.Fatal(err)
	}
	if len(chA) != 1 {
		t.Fatalf("target should receive the event, got %d", len(chA))
	}
	if len(chB) != 0 {
		t.Fatalf("non-target must not receive the event, got %d", len(chB))
	}
}
