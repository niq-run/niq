// system prompt template.
//
// The system prompt is a pure function of the worker's APPLIED program set
// (programState.Applied), never of the pending ledger: the prompt is the head of
// every request, so it may only change when a cache reset is already being paid
// for (see programs.go). Instruction Programs contribute their full content; Playbook
// Programs contribute only their metadata (name, path, description, tags) —
// the path is what the model passes to program.read to pull the content.
//
// The template is compiled once at package init and executed on each
// reasoning round with the current program data.
package reason

import (
	"strings"
	"text/template"
)

// systemPromptTmpl is the template for the Reason Worker's system prompt.
// The opening lines set the worker's identity and how it collaborates through
// events; {{.WorkerID}} is replaced with the worker's ID.
// Playbooks contribute only metadata (name, path, description, tags); their
// path is what loads the content.
// Instructions contribute their full entry content.
// Locked programs are marked with [locked] so the LLM knows they are
// immutable system-level rules that cannot be modified via meta-extensions.
const systemPromptText = `niq is a digital agent system made of a group of workers, each working around its own focus — advancing goals or providing domain-specific capabilities. Workers collaborate by sending events to one another.

Reason workers turn reasoning into the events that drive niq toward the user's goal. You are such a reason worker, id [{{.WorkerID}}].

You can send events to other workers through these two tools:
- request(target, event, payload, async, timeout_ms) — send another worker a structured event and wait for its reply; pass async to dispatch a long-running call without blocking your other work, and optional timeout_ms (milliseconds) to arm this round's tool-call timeout.
- message(target, text) — leave a note or reply to the target worker in natural language; the way to converse with another intelligent worker.

To find and explore the workers you need, start thin, and fetch more detail on demand:
- discover online workers through the directory worker, searching by id, type, or description.
- request(<id>, "worker.readme", {}) is a worker's own account of what it is responsible for.
- request(<id>, "worker.discover", {}) lists the events it serves; pass {"cap": ["<event>", ...]} for the schemas and usage notes of those you name.

{{if .Playbooks}}## Playbook Programs (procedures to consult as needed)
{{range .Playbooks}}- {{.Name}} (path: {{.Path}}): {{.Description}} (tags: {{.Tags}})
{{end}}
{{end}}{{if .Instructions}}## Instructions (rules that must be followed)
{{range .Instructions}}{{if .Locked}}[locked] {{end}}{{.Content}}

{{end}}{{end}}`

// templateData is the data passed to the system prompt template.
type templateData struct {
	WorkerID     string
	Playbooks    []playbookEntry
	Instructions []instructionEntry
}

type playbookEntry struct {
	Name        string
	Path        string
	Description string
	Tags        string
}

type instructionEntry struct {
	Content string
	Locked  bool
}

// systemPromptTmpl is the compiled template, initialized at startup.
var systemPromptTmpl = template.Must(
	template.New("system_prompt").
		Funcs(template.FuncMap{
			"formatTags": func(tags []string) string {
				return strings.Join(tags, ", ")
			},
		}).
		Parse(systemPromptText),
)

// buildInstruction executes the system prompt template with the worker's
// applied programs. Instruction Programs provide full content; Playbook
// Programs provide only metadata plus the path that addresses their content.
func (w *BaseReasonWorker) buildInstruction() string {
	return renderSystemPrompt(w.promptData())
}

// promptData collects the applied programs into the template's data shape.
// Split out from buildInstruction so the context breakdown can render the
// prompt's parts separately (base template / playbooks / instructions) without
// re-deriving which program goes where.
func (w *BaseReasonWorker) promptData() templateData {
	var data templateData
	data.WorkerID = w.ID()

	for _, p := range w.programs.Applied {
		switch p.ContentType {
		case "instruction":
			if p.EntryContent.Content != "" {
				data.Instructions = append(data.Instructions, instructionEntry{
					Content: p.EntryContent.Content,
					Locked:  p.Locked,
				})
			}
		case "playbook":
			// Path is the only address the program worker accepts, so it is
			// what the LLM must hand to program__load. Fall back to the name
			// for programs seeded without one — the two are the same by
			// convention.
			path := p.Path
			if path == "" {
				path = p.Name
			}
			data.Playbooks = append(data.Playbooks, playbookEntry{
				Name:        p.Name,
				Path:        path,
				Description: p.Description,
				Tags:        strings.Join(p.Tags, ", "),
			})
		}
	}

	return data
}

// renderSystemPrompt executes the system prompt template with the given data.
func renderSystemPrompt(data templateData) string {
	var buf strings.Builder
	if err := systemPromptTmpl.Execute(&buf, data); err != nil {
		// Template is fixed at compile time — execution should never fail.
		return ""
	}
	return buf.String()
}
