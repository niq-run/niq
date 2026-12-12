package picker

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/niq-run/niq/app/client/tui/term"
)

// GatewayOption is one row of the gateway manager: id is the value passed to
// the selector callback ("" = built-in local), Active marks the current one.
type GatewayOption struct {
	ID     string
	Label  string
	Active bool
}

// ClientCredential is one API token this gateway has issued to a client. The
// secret itself is not here: tokens.json stores only its digest, and the
// manager only needs the name and when it was issued.
type ClientCredential struct {
	Name      string
	CreatedAt time.Time
}

// GatewayManagerActions are the effects the screen asks the CLI for. The picker
// does not know the token store; the CLI owns it and supplies these callbacks.
type GatewayManagerActions struct {
	// Select makes a gateway the active choice ("" = built-in local).
	Select func(id string) error
	// Generate mints a new client credential and writes its config file.
	Generate func() (string, error)
	// Rotate replaces one client's token and writes a fresh config file; the
	// old token stops working immediately.
	Rotate func(name string) (string, error)
	// Revoke removes one client's token.
	Revoke func(name string) error
	// Credentials lists the tokens the local gateway has issued.
	Credentials func() ([]ClientCredential, error)
}

const (
	gatewayExportID         = "\x00export"
	gatewaySkipID           = "\x00skip"
	gatewayCredentialPrefix = "\x00cred:"
)

// RunGatewayManager is the `niq g` screen. It has two halves: this machine as
// a client choosing which gateway to connect to, and this machine as a gateway
// server listing the clients it has issued credentials to. It reuses the
// picker's in-place menu so the rows look exactly like the project list.
func RunGatewayManager(opts []GatewayOption, actions GatewayManagerActions) error {
	const firstGatewayRow = 1

	creds, credErr := actions.Credentials()
	if credErr != nil {
		creds = nil
	}
	rows, disabled, ids := gatewayManagerRows(opts, creds, firstGatewayRow)
	list := &menu{
		title: bracketed("gateways") + "\n" +
			term.Dim("↑/↓ move · enter select · q quit"),
		options:    rows,
		disabled:   disabled,
		cursor:     firstGatewayRow,
		keep:       true,
		statusLine: true,
	}
	if credErr != nil {
		list.status = term.Red(credErr.Error())
	}
	list.refresh = func(cursor int) []string {
		r, _, _ := gatewayManagerRows(opts, creds, cursor)
		return r
	}

	rebuild := func() {
		rows, disabled, ids = gatewayManagerRows(opts, creds, list.cursor)
		if list.cursor >= len(rows) {
			list.cursor = len(rows) - 1
		}
		if list.cursor < 0 {
			list.cursor = firstGatewayRow
		}
		list.options, list.disabled = rows, disabled
	}
	reloadCredentials := func() error {
		next, err := actions.Credentials()
		if err != nil {
			return err
		}
		creds = next
		rebuild()
		return nil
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
		switch {
		case id == gatewaySkipID:
			continue
		case id == gatewayExportID:
			// The export action prompts on the real terminal. Erase the menu
			// first so the prompt and the redrawn menu cannot overlap, and let
			// the next draw start from a new position instead of cursor-up
			// arithmetic measured against the old block.
			list.erase(os.Stdout)
			list.drawn = false
			path, err := actions.Generate()
			if err != nil {
				list.status = term.Red(err.Error())
				continue
			}
			if err := reloadCredentials(); err != nil {
				list.status = term.Red(err.Error())
				continue
			}
			list.status = "credential written → " + term.Bold(path)
			continue
		case strings.HasPrefix(id, gatewayCredentialPrefix):
			name := strings.TrimPrefix(id, gatewayCredentialPrefix)
			list.erase(os.Stdout)
			list.drawn = false
			choice, err := runCredentialMenu(name)
			if err != nil {
				list.status = term.Red(err.Error())
				continue
			}
			switch choice {
			case 0:
				path, err := actions.Rotate(name)
				if err != nil {
					list.status = term.Red(err.Error())
					continue
				}
				if err := reloadCredentials(); err != nil {
					list.status = term.Red(err.Error())
					continue
				}
				list.status = "credential rotated → " + term.Bold(path)
			case 1:
				if err := actions.Revoke(name); err != nil {
					list.status = term.Red(err.Error())
					continue
				}
				if err := reloadCredentials(); err != nil {
					list.status = term.Red(err.Error())
					continue
				}
				// The removed row may have left the cursor on the "none yet"
				// hint; land on the generate action instead.
				if list.cursor < 0 || list.cursor >= len(disabled) || disabled[list.cursor] {
					list.cursor = len(rows) - 1
					rebuild()
				}
				list.status = "credential revoked → " + term.Bold(name)
			}
			continue
		}
		if err := actions.Select(id); err != nil {
			list.status = term.Red(err.Error())
			continue
		}
		// The callback persists the choice; mirror it on screen.
		for i := range opts {
			opts[i].Active = opts[i].ID == id
		}
		label := id
		if label == "" {
			label = "local"
		}
		list.status = "active → " + term.Bold(label)
		rebuild()
	}
}

// gatewayManagerRows builds the manager's rows, their disabled flags and a
// parallel id slice. Section headings and the separator carry skipID so the
// cursor can step over them while ids stay index-aligned. Option rows start at
// row 1, under the client heading; the server credentials follow the server
// heading, then the generate action.
func gatewayManagerRows(opts []GatewayOption, creds []ClientCredential, cursor int) ([]string, []bool, []string) {
	rows := make([]string, 0, len(opts)+len(creds)+6)
	disabled := make([]bool, 0, len(opts)+len(creds)+6)
	ids := make([]string, 0, len(opts)+len(creds)+5)

	rows = append(rows, bracketed("client")+term.Dim("  choose the gateway this machine connects to"))
	disabled = append(disabled, true)
	ids = append(ids, gatewaySkipID)

	for i, o := range opts {
		rows = append(rows, gatewayOptionRow(o, i+1, cursor))
		disabled = append(disabled, false)
		ids = append(ids, o.ID)
	}

	rows = append(rows, "")
	disabled = append(disabled, true)
	ids = append(ids, gatewaySkipID)
	rows = append(rows, bracketed("server")+term.Dim("  give another client access to this machine's gateway"))
	disabled = append(disabled, true)
	ids = append(ids, gatewaySkipID)

	for _, credential := range creds {
		rows = append(rows, credentialRow(credential, len(rows), cursor))
		disabled = append(disabled, false)
		ids = append(ids, gatewayCredentialPrefix+credential.Name)
	}
	if len(creds) == 0 {
		rows = append(rows, term.Dim("  no client credentials yet"))
		disabled = append(disabled, true)
		ids = append(ids, gatewaySkipID)
	}

	exportIndex := len(rows)
	exportDot := ""
	if cursor >= 0 {
		exportDot = cursorDot(cursor == exportIndex)
	}
	exportName := term.Bold("[Generate a client credential]")
	if cursor == exportIndex {
		exportName = term.Selected("[Generate a client credential]")
	}
	rows = append(rows, exportDot+exportName)
	disabled = append(disabled, false)
	ids = append(ids, gatewayExportID)
	return rows, disabled, ids
}

// runCredentialMenu is the second level under one issued client: regenerate its
// token or revoke its access. It erases itself on the way out (keep=false), so
// the manager can redraw in the same place.
func runCredentialMenu(name string) (int, error) {
	labels := []string{"Regenerate credential", "Revoke access", "Back"}
	list := &menu{
		title: bracketed("client token") + " " + term.Bold(name) + "\n" +
			term.Dim("↑/↓ move · enter select · q back"),
		options: credentialMenuRows(labels, 0),
		cursor:  0,
		hint:    term.Dim("regenerate replaces the old token; revoke removes this client's access"),
		keep:    false,
	}
	list.refresh = func(cursor int) []string {
		return credentialMenuRows(labels, cursor)
	}
	return list.run()
}

func credentialMenuRows(labels []string, cursor int) []string {
	rows := make([]string, len(labels))
	for i, label := range labels {
		dot := ""
		if cursor >= 0 {
			dot = cursorDot(i == cursor)
		}
		name := term.Bold("[" + label + "]")
		if i == cursor {
			name = term.Selected("[" + label + "]")
		}
		rows[i] = dot + name
	}
	return rows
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
	kind := "remote"
	if o.ID == "" {
		kind = "built-in"
	}
	return fmt.Sprintf("%s%s  %s%s", dot, name, term.Dim(kind), mark)
}

func credentialRow(credential ClientCredential, index, cursor int) string {
	selected := index == cursor
	dot := ""
	if cursor >= 0 {
		dot = cursorDot(selected)
	}
	name := term.Bold("[" + credential.Name + "]")
	if selected {
		name = term.Selected("[" + credential.Name + "]")
	}
	detail := "client token"
	if !credential.CreatedAt.IsZero() {
		detail += " · issued " + credential.CreatedAt.Format("2006-01-02")
	}
	return fmt.Sprintf("%s%s  %s", dot, name, term.Dim(detail))
}
