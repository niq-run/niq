// `niq -p <project>` / `niq --project <project>` enters one project's terminal
// conversation. It is the CLI's direct way into the TUI, without the picker.
//
// With no id (or when the flag names no project) the only project is used, and
// an id is asked for by name when there are several.
package cli

import (
	"flag"
	"fmt"

	"github.com/niq-run/niq/app/client/tui"
	"github.com/niq-run/niq/app/standalone/contract"
)

func runProject(args []string) error {
	// A bare `-p` / `--project` still means "the only project", so no value
	// is passed to flag.Parse and the resolution below picks it.
	if len(args) == 1 && (args[0] == "-p" || args[0] == "--project") {
		args = nil
	}
	fs := flag.NewFlagSet("niq -p", flag.ContinueOnError)
	project := fs.String("p", "", "Project id to enter")
	fs.StringVar(project, "project", "", "Project id to enter")
	fs.Usage = func() {
		fmt.Println(bold("niq -p <project>") + dim(" — enter a project in the terminal"))
		fmt.Println()
		fmt.Println(dim("With no id, the only project is used; with several, name one."))
	}
	if err := fs.Parse(args); err != nil {
		return helpOrErr(err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("usage: niq -p <project>")
	}

	baseURL, err := ensureGatewayForUI()
	if err != nil {
		return err
	}

	id := *project
	if id == "" {
		views, err := contract.New(baseURL).List()
		if err != nil {
			return err
		}
		switch len(views) {
		case 0:
			return fmt.Errorf("no projects yet — create one in the web UI: niq w")
		case 1:
			id = views[0].ID
		default:
			return fmt.Errorf("choose a project: niq -p <project>  (list them with: niq status --ids)")
		}
	}
	return tui.RunChat(baseURL, id)
}
