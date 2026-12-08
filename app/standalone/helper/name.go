package helper

import (
	"encoding/hex"
	"strings"
)

// SafeName turns an arbitrary string into a safe path segment: the name of a
// directory or a file, on any platform. Letters, digits, '-', '_' and '.' are
// kept, a leading slash is dropped, and everything else — including '/', a
// space, a colon or a control character — becomes '_'.
//
// It is the single rule behind every id that becomes a directory name: project
// ids (store.ProjectDir), the name an imported template is filed under, and —
// through DirName, which keeps otherwise-colliding ids apart — worker state,
// long and activity directories. Those callers must agree, or the same id
// resolves to two different directories; `store.SanitizeID` and
// `worker.SanitizeID` are thin aliases for this function.
//
// For an id that is already valid — letters, digits, '-', '_', '.' — it returns
// the id unchanged, which is what makes it safe to apply to persisted names.
func SafeName(s string) string {
	s = strings.TrimPrefix(s, "/")
	out := make([]rune, 0, len(s))
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			out = append(out, r)
		case r == '-' || r == '_' || r == '.':
			out = append(out, r)
		default:
			out = append(out, '_')
		}
	}
	return string(out)
}

// dirEscapePrefix marks a directory name that carries a hex-encoded id. It is
// not produced by SafeName, so the plain and escaped layouts cannot collide.
const dirEscapePrefix = "%"

// DirName maps an id to its per-worker directory name: an id that is already
// path-safe keeps its plain form (so existing state directories keep working),
// anything else is hex-encoded behind a '%' prefix. SafeName alone would fold
// two different ids onto the same directory ("泥鳅" and "鳅泥" both become
// "__"); encoding keeps them apart and stays reversible with DirID.
func DirName(id string) string {
	if id != "" && SafeName(id) == id {
		return id
	}
	return dirEscapePrefix + hex.EncodeToString([]byte(id))
}

// DirID recovers the id encoded in a DirName directory, returning name
// unchanged for the plain layout and for anything DirName did not write.
func DirID(name string) string {
	encoded, ok := strings.CutPrefix(name, dirEscapePrefix)
	if !ok {
		return name
	}
	raw, err := hex.DecodeString(encoded)
	if err != nil {
		return name
	}
	return string(raw)
}
