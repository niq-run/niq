package helper

import (
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
)

func TestEventPatternMatches(t *testing.T) {
	cases := []struct {
		name    string
		pattern event.EventPattern
		typ     string
		source  string
		want    bool
	}{
		{"wildcard", event.EventPattern{Type: "*"}, "anything", "", true},
		{"exact", event.EventPattern{Type: "request.completed"}, "request.completed", "", true},
		{"exact-miss", event.EventPattern{Type: "request.completed"}, "request.failed", "", false},
		{"prefix", event.EventPattern{Type: "github.*"}, "github.issue.new", "", true},
		{"prefix-miss", event.EventPattern{Type: "github.*"}, "gitlab.issue", "", false},
		{"empty-miss", event.EventPattern{}, "anything", "", false},
		{"source-match", event.EventPattern{Type: "pr.ready", SourceID: "gh"}, "pr.ready", "gh", true},
		{"source-miss", event.EventPattern{Type: "pr.ready", SourceID: "gh"}, "pr.ready", "gitlab", false},
		{"source-wildcard", event.EventPattern{Type: "*", SourceID: "gh"}, "pr.ready", "gh", true},
		// An omitted source and the canonical "*" both mean "any source".
		{"any-source-empty", event.EventPattern{Type: "pr.ready", SourceID: ""}, "pr.ready", "anyone", true},
		{"any-source-star", event.EventPattern{Type: "pr.ready", SourceID: "*"}, "pr.ready", "anyone", true},
		{"any-source-star-no-source", event.EventPattern{Type: "pr.ready", SourceID: "*"}, "pr.ready", "", true},
	}
	for _, c := range cases {
		evt := event.Event{Type: event.EventType(c.typ), WorkerId: c.source}
		if got := EventPatternMatches(c.pattern, evt); got != c.want {
			t.Errorf("%s: Match() = %v, want %v", c.name, got, c.want)
		}
	}
}
