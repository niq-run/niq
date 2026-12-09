package reason

import (
	"strings"

	"github.com/niq-run/niq/core/itfs/llm"
)

// WorkspaceGuideSeed is the independent static workspace seed (mechanism B):
// which workspace worker is bound and the project directory. It seeds only
// config-known facts — the binding header and the working-directory note. It
// reads no files: project content such as AGENT.md is read through the
// workspace worker at runtime, not from this worker's own filesystem.
//
// Enabled by setting WorkerID (Cwd optional); the zero value is off. A plain
// reason worker turns it on by setting the same fields.
type WorkspaceGuideSeed struct {
	WorkerID string
	Cwd      string
}

// workspaceGuideMessages renders the static workspace seed into transcript
// messages, or nil when the seed is off.
func workspaceGuideMessages(g WorkspaceGuideSeed) []llm.Message {
	id := strings.TrimSpace(g.WorkerID)
	if id == "" {
		return nil
	}
	var b strings.Builder
	b.WriteString("[bound workspace: ")
	b.WriteString(id)
	b.WriteString("]\n")
	if cwd := strings.TrimSpace(g.Cwd); cwd != "" {
		b.WriteString("Work in ")
		b.WriteString(cwd)
		b.WriteString("; use this worker for every file and shell action.\n\n")
	} else {
		b.WriteString("Use this worker for every file and shell action.\n\n")
	}
	return []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: b.String()}},
	}}
}
