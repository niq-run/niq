package helper

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// SessionID returns a stable, HTTP-header-safe session identifier for a
// project-scoped worker identity.
//
// The value uses only ASCII letters, digits, '-' and '_' so it satisfies the
// common gateway rules (OpenRouter's session id, LiteLLM's
// x-<vendor>-session-id fallback). A short hash of the raw (project, worker)
// pair is always appended so two identities that sanitize to the same readable
// prefix -- or differ only in non-ASCII characters -- still produce distinct
// ids. Empty projectID is allowed for embedded workers that have no project.
func SessionID(projectID, workerID string) string {
	sum := sha256.Sum256([]byte(projectID + "\x00" + workerID))
	hash := hex.EncodeToString(sum[:6])
	worker := safeSessionPart(workerID, 40)
	if worker == "" {
		worker = "worker"
	}
	if strings.TrimSpace(projectID) == "" {
		return "niq-" + worker + "-" + hash
	}
	project := safeSessionPart(projectID, 24)
	if project == "" {
		project = "project"
	}
	return "niq-" + project + "-" + worker + "-" + hash
}

// safeSessionPart folds an arbitrary id into the session id charset, keeping
// readable ASCII characters and replacing anything else with '_'. The raw
// identity still contributes to SessionID's hash, so folding never merges two
// different identities.
func safeSessionPart(s string, max int) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
		if b.Len() >= max {
			break
		}
	}
	return b.String()
}
