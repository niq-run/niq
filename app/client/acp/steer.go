package acp

import (
	"encoding/json"

	"github.com/niq-run/niq/app/standalone/contract"
)

// `_session/steering` is the de-facto ACP extension (introduced by Gemini CLI,
// also implemented by the Claude and Codex agents) for sending a user message
// while a turn is running — steer, not interrupt. ACP v1 core has no such
// method: a second session/prompt is rejected, and session/cancel is the only
// core-level action on a running turn. niq's input modes map onto the
// extension's outcomes directly:
//
//	turn running  → input_mode "append"   → outcome "injected"
//	idle          → new turn (default)    → outcome "startedNewTurn"
//	idle + client
//	wants a prompt → nothing stored       → outcome "promptRequired"
//
// The other two niq modes are reachable through session/prompt's
// _meta["niq.run"].input_mode: "interrupt" preempts the running turn with the
// new message, "schedule" parks it for when the system is idle.
func (s *server) handleSteer(m inMessage) {
	var p struct {
		SessionID string `json:"sessionId"`
		Prompt    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"prompt"`
		Meta struct {
			Steering struct {
				IdleBehavior string `json:"idleBehavior"`
			} `json:"steering"`
		} `json:"_meta"`
	}
	if err := json.Unmarshal(m.Params, &p); err != nil {
		_ = s.tr.fail(m.ID, codeInvalidParams, "invalid _session/steering params: "+err.Error())
		return
	}
	sess, ok := s.session(p.SessionID)
	if !ok {
		_ = s.tr.fail(m.ID, codeInvalidParams, "unknown session: "+p.SessionID)
		return
	}
	blocks := make([]contract.Block, 0, len(p.Prompt))
	for _, b := range p.Prompt {
		if b.Type == "text" && b.Text != "" {
			blocks = append(blocks, contract.Block{Type: "text", Text: b.Text})
		}
	}
	if len(blocks) == 0 {
		_ = s.tr.fail(m.ID, codeInvalidParams, "steering prompt has no text content")
		return
	}
	switch p.Meta.Steering.IdleBehavior {
	case "", "startNewTurn", "promptRequired":
	default:
		_ = s.tr.fail(m.ID, codeInvalidParams,
			`_meta.steering.idleBehavior must be "startNewTurn" or "promptRequired", got `+p.Meta.Steering.IdleBehavior)
		return
	}

	outcome, err := sess.Steer(s.ctx, blocks, p.Meta.Steering.IdleBehavior)
	if err != nil {
		s.log.Printf("_session/steering: %v", err)
		_ = s.tr.fail(m.ID, codeInternal, err.Error())
		return
	}
	resp := map[string]any{"outcome": outcome}
	if outcome == "promptRequired" {
		resp["reason"] = "noRunningTurn"
	}
	_ = s.tr.respond(m.ID, resp)
}
