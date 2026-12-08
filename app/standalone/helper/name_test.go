package helper

import "testing"

func TestSafeName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"ok-id_1.x", "ok-id_1.x"},
		{"my proj/1", "my_proj_1"},
		{"a/b", "a_b"},
		{"a:b", "a_b"}, // a colon is a path separator on Windows
		{"/Users/pin/x", "Users_pin_x"},
		{"UPPER lower", "UPPER_lower"},
		{"tab\there", "tab_here"},
		{"", ""},
		{"../../etc/passwd", ".._.._etc_passwd"}, // no traversal survives
	}
	for _, c := range cases {
		if got := SafeName(c.in); got != c.want {
			t.Errorf("SafeName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestSafeNameIsIdempotent pins the property the callers rely on: applying the
// rule twice changes nothing, so a sanitized id can be sanitized again.
func TestSafeNameIsIdempotent(t *testing.T) {
	for _, in := range []string{"my proj/1", "a:b", "/Users/pin/x", "ok-id_1.x"} {
		once := SafeName(in)
		if twice := SafeName(once); twice != once {
			t.Errorf("SafeName(%q) = %q, then %q", in, once, twice)
		}
	}
}

// TestDirNameRoundTrip pins the worker-directory rule: a path-safe id keeps its
// plain name (existing state directories keep working), any other id gets a
// distinct, reversible name — two ids SafeName would fold together must not
// share a directory.
func TestDirNameRoundTrip(t *testing.T) {
	if got := DirName("ok-id_1.x"); got != "ok-id_1.x" {
		t.Errorf("DirName(safe id) = %q, want it unchanged", got)
	}
	seen := map[string]string{}
	for _, id := range []string{"泥鳅", "鳅泥", "a b", "a/b", "", "UPPER lower"} {
		name := DirName(id)
		if name == "" {
			t.Errorf("DirName(%q) is empty", id)
		}
		if prev, ok := seen[name]; ok {
			t.Errorf("DirName(%q) and DirName(%q) both = %q", prev, id, name)
		}
		seen[name] = id
		if got := DirID(name); got != id {
			t.Errorf("DirID(DirName(%q)) = %q", id, got)
		}
	}
	if got := DirID("plain-id"); got != "plain-id" {
		t.Errorf("DirID(plain) = %q, want it unchanged", got)
	}
}
