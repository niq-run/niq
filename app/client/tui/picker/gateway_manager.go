package picker

import (
	"fmt"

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
func RunGatewayManager(opts []GatewayOption, onSelect func(string) error, onExport func() (string, error)) error {
	const exportID = "\x00export"
	build := func(cursor int) ([]string, []bool) {
		rows := make([]string, 0, len(opts)+4)
		disabled := make([]bool, 0, len(opts)+4)
		for i, o := range opts {
			rows = append(rows, gatewayOptionRow(o, i, cursor))
			disabled = append(disabled, false)
		}
		rows = append(rows, "", bracketed("actions"), "  "+term.Bold("[生成远程配置文件]"))
		disabled = append(disabled, true, true, false)
		return rows, disabled
	}
	rows, disabled := build(-1)
	ids := make([]string, 0, len(opts)+1)
	for _, o := range opts {
		ids = append(ids, o.ID)
	}
	ids = append(ids, exportID)

	list := &menu{
		title: bracketed("gateways") + "\n" +
			term.Dim("↑/↓ move · enter select active / generate config · q quit"),
		options:    rows,
		disabled:   disabled,
		keep:       true,
		statusLine: true,
	}
	list.refresh = func(cursor int) []string {
		r, _ := build(cursor)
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
		id := ids[chosen]
		if id == exportID {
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
		name := id
		if name == "" {
			name = "local"
		}
		list.status = "active → " + term.Bold(name)
		list.options, list.disabled = build(list.cursor)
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
