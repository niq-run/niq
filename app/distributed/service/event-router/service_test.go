package eventrouter

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	busmem "github.com/niq-run/niq/app/distributed/pkg/bus/memory"
	"github.com/niq-run/niq/app/distributed/pkg/contract"
	"github.com/niq-run/niq/app/distributed/pkg/store/memory"
)

func TestPublishAndQuery(t *testing.T) {
	s := &service{
		events:    memory.New(),
		transport: busmem.New(),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /publish", s.handlePublish)
	mux.HandleFunc("GET /events", s.handleEvents)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	body := `{"worker_id":"hiw","type":"worker.input","payload":{"text":"hello"},"targets":["niq"]}`
	resp, err := http.Post(srv.URL+"/publish", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var pub contract.PublishResponse
	if err := json.NewDecoder(resp.Body).Decode(&pub); err != nil {
		t.Fatal(err)
	}
	if !pub.Accepted || pub.ID == "" {
		t.Fatalf("unexpected publish response: %+v", pub)
	}

	resp, err = http.Get(srv.URL + "/events?worker_id=hiw")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out contract.EventsResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Events) != 1 || out.Events[0].Type != "worker.input" {
		t.Fatalf("unexpected events: %+v", out.Events)
	}
}
