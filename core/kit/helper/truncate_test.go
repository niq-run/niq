package helper

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateRunes(t *testing.T) {
	if got, cut := TruncateRunes("hello", 10); cut || got != "hello" {
		t.Fatalf("fit: got %q cut=%v", got, cut)
	}
	if got, cut := TruncateRunes("hello", 5); cut || got != "hello" {
		t.Fatalf("exact: got %q cut=%v", got, cut)
	}
	if got, cut := TruncateRunes("hello", 3); !cut || got != "hel" {
		t.Fatalf("ascii cut: got %q cut=%v", got, cut)
	}

	// Multi-byte: "你好世界" is 3 bytes per rune. A 4-byte cap lands inside the
	// second rune and must back off to the first rune boundaries (3 bytes).
	s := "你好世界"
	got, cut := TruncateRunes(s, 4)
	if !cut || got != "你" || !utf8.ValidString(got) || len(got) > 4 {
		t.Fatalf("multibyte cut: got %q (%d bytes) cut=%v valid=%v", got, len(got), cut, utf8.ValidString(got))
	}
	// A 4-byte emoji can only fit when the cap is at least 4.
	emoji := "ab😀cd" // 1+1+4+1+1
	got, cut = TruncateRunes(emoji, 5)
	if !cut || got != "ab" || !utf8.ValidString(got) {
		t.Fatalf("emoji cut: got %q cut=%v valid=%v", got, cut, utf8.ValidString(got))
	}
	got, cut = TruncateRunes(emoji, 6)
	if !cut || got != "ab😀" || !utf8.ValidString(got) {
		t.Fatalf("emoji fit: got %q cut=%v valid=%v", got, cut, utf8.ValidString(got))
	}

	// A cap too small for the first rune yields the empty prefix.
	if got, cut := TruncateRunes("你", 2); !cut || got != "" {
		t.Fatalf("tiny cap: got %q cut=%v", got, cut)
	}
	if got, cut := TruncateRunes("abc", 0); !cut || got != "" {
		t.Fatalf("zero cap: got %q cut=%v", got, cut)
	}
	if got, cut := TruncateRunes("", 0); cut || got != "" {
		t.Fatalf("empty: got %q cut=%v", got, cut)
	}
	if got, cut := TruncateRunes(strings.Repeat("你", 100), 10); !cut || len(got) > 10 || !utf8.ValidString(got) {
		t.Fatalf("large multibyte: len=%d cut=%v valid=%v", len(got), cut, utf8.ValidString(got))
	}
}
