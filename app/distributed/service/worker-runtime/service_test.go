package workerruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/niq-run/niq/app/distributed/pkg/contract"
	"github.com/niq-run/niq/app/distributed/pkg/runtimehost"
	"github.com/niq-run/niq/app/distributed/pkg/store/memory"
	"github.com/niq-run/niq/app/distributed/pkg/worker"
	coreworker "github.com/niq-run/niq/core/itfs/worker"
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

func TestActivateDeactivateWireHandlers(t *testing.T) {
	ctx := context.Background()
	rtHost := runtimehost.New(runtimehost.Config{
		RuntimeID: "rt-1",
		Endpoint:  "rt-1:9000",
		Logf:      func(string, ...any) {},
	})
	defer rtHost.Shutdown()
	s := &service{
		hosted:    memory.New(),
		instances: map[string]worker.Instance{},
		runtime:   rtHost,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /activate", s.handleActivate)
	mux.HandleFunc("POST /deactivate", s.handleDeactivate)
	mux.HandleFunc("GET /activations", s.handleActivations)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	body := `{"worker_id":"w1","epoch":3,"spec":{"id":"w1","type":"reason"}}`
	resp, err := http.Post(srv.URL+"/activate", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("activate status = %d", resp.StatusCode)
	}
	var got coreworker.Activation
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.WorkerID != "w1" || got.RuntimeID != "rt-1" || got.Epoch != 3 {
		t.Fatalf("activation = %+v", got)
	}

	resp2, err := http.Post(srv.URL+"/deactivate", "application/json", strings.NewReader(`{"worker_id":"w1"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusNoContent {
		t.Fatalf("deactivate status = %d", resp2.StatusCode)
	}
	if list := rtHost.List(); len(list) != 0 {
		t.Fatalf("activations after deactivate = %+v", list)
	}
	_ = ctx
}
