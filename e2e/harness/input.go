package harness

import (
	"net/http"
	"testing"
)

// SendTextInput posts one human text message to a project worker through the
// app's own input endpoint, the way a client does. It is the one place an e2e
// test sends a message, so suites do not each grow their own copy of the body
// shape.
//
// target is the worker the message is addressed to (the reason worker is "niq"
// in the default template).
func (g *Gateway) SendTextInput(t *testing.T, projectID, target, text string) {
	t.Helper()
	g.SendTextInputMode(t, projectID, target, text, "")
}

// SendTextInputMode is SendTextInput with an explicit input_mode ("schedule" /
// "append" / "interrupt"); "" leaves the worker's default.
func (g *Gateway) SendTextInputMode(t *testing.T, projectID, target, text, mode string) {
	t.Helper()
	body := map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"targets": []string{target},
	}
	if mode != "" {
		body["input_mode"] = mode
	}
	code, resp := g.PostJSON(t, "/p/"+projectID+"/api/input", body)
	if code != http.StatusAccepted {
		t.Fatalf("input %q to %s: %d %s", text, target, code, resp)
	}
}
