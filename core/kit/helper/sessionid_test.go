package helper

import (
	"regexp"
	"strings"
	"testing"
)

func TestSessionIDStableAndHeaderSafe(t *testing.T) {
	got := SessionID("proj", "oncall")
	if got != SessionID("proj", "oncall") {
		t.Fatal("SessionID must be deterministic")
	}
	if !regexp.MustCompile(`^[A-Za-z0-9_-]+$`).MatchString(got) {
		t.Fatalf("SessionID %q contains characters outside the safe charset", got)
	}
	if len(got) < 8 || len(got) > 256 {
		t.Fatalf("SessionID length = %d, want within [8,256]", len(got))
	}
	if !strings.HasPrefix(got, "niq-proj-oncall-") {
		t.Fatalf("SessionID = %q, want readable project/worker prefix", got)
	}
}

func TestSessionIDScopesAndDistinguishesIdentities(t *testing.T) {
	a := SessionID("p1", "oncall")
	b := SessionID("p2", "oncall")
	if a == b {
		t.Fatalf("same worker in different projects collided: %q", a)
	}
	// Both fold to the same readable prefix, but the hash keeps them apart.
	c := SessionID("p", "泥鳅")
	d := SessionID("p", "鳅泥")
	if c == d {
		t.Fatalf("non-ASCII ids collided after sanitization: %q", c)
	}
	// Empty project is supported and still distinct from a named project.
	e := SessionID("", "oncall")
	if e == a || !strings.HasPrefix(e, "niq-oncall-") {
		t.Fatalf("empty-project SessionID = %q", e)
	}
}

func TestSessionIDBoundsLength(t *testing.T) {
	got := SessionID(strings.Repeat("p", 1000), strings.Repeat("w", 1000))
	if len(got) > 128 {
		t.Fatalf("SessionID length = %d, want <= 128", len(got))
	}
}
