package helper

import (
	"testing"

	"github.com/niq-run/niq/core/itfs/event"
)

func TestEventPatternCovers(t *testing.T) {
	cases := []struct {
		name  string
		allow event.EventPattern
		want  event.EventPattern
		ok    bool
	}{
		{"any-covers-exact", event.EventPattern{Type: "*"}, event.EventPattern{Type: "worker.input"}, true},
		{"any-covers-prefix", event.EventPattern{Type: "*"}, event.EventPattern{Type: "github.*"}, true},
		{"any-covers-any", event.EventPattern{Type: "*"}, event.EventPattern{Type: "*"}, true},
		{"exact-covers-exact", event.EventPattern{Type: "a.b"}, event.EventPattern{Type: "a.b"}, true},
		{"exact-misses-prefix", event.EventPattern{Type: "a.b"}, event.EventPattern{Type: "a.*"}, false},
		{"exact-misses-other", event.EventPattern{Type: "a.b"}, event.EventPattern{Type: "a.c"}, false},
		{"prefix-covers-exact", event.EventPattern{Type: "github.*"}, event.EventPattern{Type: "github.issue"}, true},
		{"prefix-covers-bare", event.EventPattern{Type: "github.*"}, event.EventPattern{Type: "github"}, true},
		{"prefix-covers-subprefix", event.EventPattern{Type: "github.*"}, event.EventPattern{Type: "github.issue.*"}, true},
		{"prefix-misses-other", event.EventPattern{Type: "github.*"}, event.EventPattern{Type: "gitlab.issue"}, false},
		{"subprefix-misses-superprefix", event.EventPattern{Type: "github.issue.*"}, event.EventPattern{Type: "github.*"}, false},
		{"prefix-covers-self", event.EventPattern{Type: "github.*"}, event.EventPattern{Type: "github.*"}, true},
		{"exact-misses-any", event.EventPattern{Type: "a.b"}, event.EventPattern{Type: "*"}, false},
		{"any-source-covers-specific", event.EventPattern{Type: "*", SourceID: "*"}, event.EventPattern{Type: "a", SourceID: "s1"}, true},
		{"empty-source-covers-specific", event.EventPattern{Type: "*", SourceID: ""}, event.EventPattern{Type: "a", SourceID: "s1"}, true},
		{"specific-source-covers-same", event.EventPattern{Type: "*", SourceID: "s1"}, event.EventPattern{Type: "a", SourceID: "s1"}, true},
		{"specific-source-misses-other", event.EventPattern{Type: "*", SourceID: "s1"}, event.EventPattern{Type: "a", SourceID: "s2"}, false},
		{"specific-source-misses-any", event.EventPattern{Type: "*", SourceID: "s1"}, event.EventPattern{Type: "a", SourceID: "*"}, false},
		{"specific-source-misses-empty", event.EventPattern{Type: "*", SourceID: "s1"}, event.EventPattern{Type: "a"}, false},
		{"empty-want-vacuous", event.EventPattern{Type: "a"}, event.EventPattern{}, true},
		{"empty-allow-covers-nothing", event.EventPattern{}, event.EventPattern{Type: "a"}, false},
	}
	for _, c := range cases {
		if got := EventPatternCovers(c.allow, c.want); got != c.ok {
			t.Errorf("%s: EventPatternCovers(%+v, %+v) = %v, want %v", c.name, c.allow, c.want, got, c.ok)
		}
	}
}
