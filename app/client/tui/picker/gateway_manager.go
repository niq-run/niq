package picker

import (
	"fmt"
	"os"

	"github.com/niq-run/niq/app/client/tui/term"
)

// GatewayOption is one row of the gateway manager: id is the value passed to
// the selector callback ("" = built-in local), Active marks the current one.
type GatewayOption struct {
	ID     string
	Label  string
	Active bool
}

// RunGatewayManager is the `niq g` screen: choose which gateway is active, or
// generate a remote-ready config for the local gateway. It reuses the picker's
// in-place menu so the rows look exactly like the project list.
// gatewayManagerRows builds the manager's rows, their disabled flags and a
// parallel id slice. The two filler rows (separator + group label) carry
// skipID so the cursor can step over them while ids stay index-aligned.
func gatewayManagerRows(opts []GatewayOption, cursor int) ([]string, []bool, []string) {
	const (
		exportID = "\x00export"
		skipID   = "\x00skip"
	)
	rows := make([]string, 0, len(opts)+4)
	disabled := make([]bool, 0, len(opts)+4)
	ids := make([]string, 0, len(opts)+3)
	for i, o := range opts {
		rows = append(rows, gatewayOptionRow(o, i, cursor))
		disabled = append(disabled, false)
		ids = append(ids, o.ID)
	}
	exportIndex := len(opts) + 2
	exportDot := ""
	if cursor >= 0 {
		exportDot = cursorDot(cursor == exportIndex)
	}
	exportName := term.Bold("[生成远程配置文件]")
	if cursor == exportIndex {
		exportName = term.Selected("[生成远程配置文件]")
	}
	rows = append(rows, "", bracketed("actions"), exportDot+exportName)
	disabled = append(disabled, true, true, false)
	ids = append(ids, skipID, skipID, exportID)
	return rows, disabled, ids
}

func RunGatewayManager(opts []GatewayOption, onSelect func(string) error, onExport func() (string, error)) error {
	const exportID = "\x00export"
	rows, disabled, ids := gatewayManagerRows(opts, 0)
	list := &menu{
		title: bracketed("gateways") + "\n" +
			term.Dim("↑/↓ move · enter select active / generate config · q quit"),
		options:    rows,
		disabled:   disabled,
		cursor:     0,
		keep:       true,
		statusLine: true,
	}
	list.refresh = func(cursor int) []string {
		r, _, _ := gatewayManagerRows(opts, cursor)
		return r
	}

	for {
		chosen, err := list.run()
		if err == errNotTerminal {
			for _, row := range list.options {
				fmt.Println(row)
			}
			return nil
		}
		if err != nil {
			return err
		}
		if chosen < 0 {
			return nil
		}
		if chosen >= len(ids) {
			continue
		}
		id := ids[chosen]
		switch id {
		case "\x00skip":
			continue
		case exportID:
			// The export action prompts on the real terminal. Erase the menu
			// first so the prompt and the redrawn menu cannot overlap, and let
			// the next draw start from a new position instead of cursor-up
			// arithmetic measured against the old block.
			list.erase(os.Stdout)
			list.drawn = false
			path, err := onExport()
			if err != nil {
				list.status = term.Red(err.Error())
				continue
			}
			list.status = "配置已生成 → " + term.Bold(path)
			continue
		}
		if err := onSelect(id); err != nil {
			list.status = term.Red(err.Error())
			continue
		}
		// The callback persists the choice; mirror it on screen.
		for i := range opts {
			opts[i].Active = opts[i].ID == id
		}
		list.status = "active → " + term.Bold(id)
		list.options, list.disabled, _ = gatewayManagerRows(opts, list.cursor)
	}
}

func gatewayOptionRow(o GatewayOption, index, cursor int) string {
	selected := index == cursor
	dot := ""
	if cursor >= 0 {
		dot = cursorDot(selected)
	}
	name := term.Bold("[" + o.Label + "]")
	if selected {
		name = term.Selected("[" + o.Label + "]")
	}
	mark := ""
	if o.Active {
		mark = term.Dim("  active")
	}
	return fmt.Sprintf("%s%s  gateway  %s%s", dot, name, o.Label, mark)
}
