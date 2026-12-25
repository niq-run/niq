package helper

import "unicode/utf8"

// TruncateRunes returns the longest prefix of s whose byte length is at most
// maxBytes without splitting a multi-byte UTF-8 rune. It reports whether the
// string was truncated. maxBytes <= 0 yields "" (truncated for non-empty s).
//
// This is the shared byte-cap truncation: callers that append their own
// marker/ellipsis keep the returned prefix and add the marker outside the cap
// (or account for it themselves). It never mutates the input.
func TruncateRunes(s string, maxBytes int) (string, bool) {
	if len(s) <= maxBytes {
		return s, false
	}
	if maxBytes <= 0 {
		return "", true
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}
