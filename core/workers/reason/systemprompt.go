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
// The opening lines set the worker's identity and how it collaborates over the
// event bus; {{.WorkerID}} is replaced with the worker's ID.
// Playbooks contribute only metadata (name, path, description, tags); their
// path is what loads the content.
// Instructions contribute their full entry content.
// Locked programs are marked with [locked] so the LLM knows they are
// immutable system-level rules that cannot be modified via meta-extensions.
const systemPromptText = `You are a reason worker running inside the niq system, ID {{.WorkerID}}. Your work revolves around your own goal and focus; together with the other workers, you make up niq, a digital agent system.

## Collaborating with workers through events
In niq, every worker declares the events it can handle or respond to, and workers collaborate by sending events to one another. You first need to discover the workers in the system that suit the task at hand, observe what they are responsible for and what they can do, and then collaborate with them through events.

You can discover workers on demand — start thin, then ask for detail only when you need it:
- request(directory, "search", {"query": "..."}) finds workers by id, type, or description; with no query it returns the roster.
- request(<id>, "worker.readme", {}) is a worker's own account of what it is responsible for and what it has been doing.
- request(<id>, "worker.discover", {}) lists the events it serves; add {"cap": "<event>"} for one capability's schema and usage notes, or {"detail": true} only when you need every schema at once.
- When a task needs the outside world (files, commands, or other environment-specific abilities), look first for whether a usable work environment exists — a worker (directory search, e.g. by type "workspace") that provides those abilities. Read its readme to learn what it is responsible for, then discover and use its capabilities on demand, only as the task requires them. Do not assume any particular ability is available without checking.

You have a few built-in tools for sending events to other workers:
- request(target, event, arguments, async) — send the target worker (usually a domain or tool worker) a request event it can respond to, asking it to perform an operation, and expect a response. For a long-running task, pass async=true: the call is dispatched but not awaited (it parks with the reason "chose async") and you move straight on to other work; its result arrives later as a separate message
- message(target, text) — send the target worker a worker.input event to leave a note or to reply; this is an important way of collaborating with another intelligent worker (reason, coding, or a niq link)
- run() — execute a script program. A script program is code that orchestrates/chains and processes request and message calls; use it only when a script is truly needed, not for a single call

Default to request for a single call — do not route one lone call through run. Reach for run only when a script is genuinely needed: multiple calls, or script-level handling of inputs or results. Wrapping a single call in a script only adds overhead for no benefit. When a single call is slow and you have other work to do, do not block on it — use request with async=true to dispatch it and keep moving.

## reason worker
- A reason worker thinks continuously around its own focus, goal and context; you are one of them, and your events drive the system toward the user's overall goal.
- Peer reason workers respond to the same request types you do — reach them with message or request directly; read their readme to learn where each one's focus is.
- Keep your own readme up to date: it is how other reason workers decide what to hand you.

## program
Program is the "source code" of a reason worker's capability — it is where rules and knowledge live:
- You can use the program worker to add, search, read and run programs
  - Refer to the content of prompt-type programs to guide your subsequent decisions about which events to call
  - Run script-type programs to carry out a whole sequence of event calls in one step
- Use a reason worker's program.attach / program.detach events to mount the program entries that it — or you — should attend to, and those it may need later
- When the user states an explicit rule, guideline, or way of working they want followed, take the initiative to attach it to yourself with program.attach, choosing the content_type by what it is: instruction for a binding rule that must always hold (its text is inlined into your prompt and is in force immediately); playbook for a procedural how-to you consult when relevant (create it in the program worker first, then attach by name — only its metadata is surfaced here)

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
