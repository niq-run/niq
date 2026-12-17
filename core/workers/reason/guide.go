package reason

import (
	"strings"

	"github.com/niq-run/niq/core/itfs/llm"
)

// WorkspaceGuideSeed is the independent static workspace seed (mechanism B):
// which workspace worker is bound. It seeds only the binding header; the
// workspace's own mounts/cwd belong to that workspace worker and are discovered
// at runtime through its mount.list / worker.readme events, not copied into
// this worker's config.
//
// Enabled by setting WorkerID; the zero value is off. A plain reason worker
// turns it on by setting the same field.
type WorkspaceGuideSeed struct {
	WorkerID string
}

// workspaceGuidePrefix marks every workspace guide message (static seed and
// dynamically attached guide), so the compactor can recognise the head block
// and carry the digest after it.
const workspaceGuidePrefix = "[bound workspace: "

// workspaceGuideMessages renders one workspace seed into transcript messages,
// or nil when the seed is off.
func workspaceGuideMessages(g WorkspaceGuideSeed) []llm.Message {
	id := strings.TrimSpace(g.WorkerID)
	if id == "" {
		return nil
	}
	var b strings.Builder
	b.WriteString(workspaceGuidePrefix)
	b.WriteString(id)
	b.WriteString("]\n")
	b.WriteString("Use this worker for every file and shell action. Its mounted directories are owned by that workspace worker; call its mount.list when you need the current paths.\n\n")
	return []llm.Message{{
		Role:    llm.RoleUser,
		Content: []llm.ContentBlock{{Type: llm.ContentText, Text: b.String()}},
	}}
}

// workspaceGuideMessagesFor renders an ordered workspace set into the head
// block: one message per workspace, in applied order.
func workspaceGuideMessagesFor(list []WorkspaceGuideSeed) []llm.Message {
	if len(list) == 0 {
		return nil
	}
	out := make([]llm.Message, 0, len(list))
	for _, g := range list {
		out = append(out, workspaceGuideMessages(g)...)
	}
	return out
}

// isWorkspaceGuideMessage reports whether m is a workspace guide message.
func isWorkspaceGuideMessage(m llm.Message) bool {
	if m.Role != llm.RoleUser {
		return false
	}
	for _, b := range m.Content {
		if b.Type == llm.ContentText {
			return strings.HasPrefix(b.Text, workspaceGuidePrefix)
		}
	}
	return false
}
