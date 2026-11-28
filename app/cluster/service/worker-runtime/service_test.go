package workerruntime

import (
	"testing"

	"github.com/niq-run/niq/app/cluster/pkg/contract"
	"github.com/niq-run/niq/app/cluster/pkg/store/memory"
)

func TestStartIsIdempotentPerGeneration(t *testing.T) {
	s := &service{hosted: memory.New()}
	w := contract.WorkerView{WorkerID: "niq", Type: "reason", Generation: 7}
	if !s.hosted.Start(w) {
		t.Fatal("first start should be accepted")
	}
	if s.hosted.Start(w) {
		t.Fatal("same generation should be ignored")
	}
	w.Generation = 8
	if !s.hosted.Start(w) {
		t.Fatal("newer generation should be accepted")
	}
	if got := s.hosted.ListWorkers(); len(got) != 1 || got[0].Generation != 8 {
		t.Fatalf("unexpected workers: %+v", got)
	}
}
