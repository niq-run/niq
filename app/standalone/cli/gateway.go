// `niq gateway` manages the shared gateway list in common/gateways.json —
// the connections ACP, the TUI and the desktop shell choose from. Entries can
// carry credentials, so `list` never prints them and the file is owner-only.
package cli

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/niq-run/niq/app/client/gateways"
	"github.com/niq-run/niq/app/standalone/contract"
	"github.com/niq-run/niq/app/standalone/gateway"
	"github.com/niq-run/niq/app/standalone/store"
)

func runGateway(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: niq gateway list | add <id> [--url] [--token|--auth user:pass] [--use] | use <id> | export <id> | import [file|-]")
	}
	switch args[0] {
	case "list", "ls":
		return gatewayList()
	case "add":
		return gatewayAdd(args[1:])
	case "use":
		if len(args) != 2 {
			return fmt.Errorf("usage: niq gateway use <id>")
		}
		f, err := gateways.Load()
		if err != nil {
			return err
		}
		if err := f.Use(args[1]); err != nil {
			return err
		}
		fmt.Printf("active gateway: %s\n", args[1])
		return nil
	case "export":
		return gatewayExport(args[1:])
	case "import":
		return gatewayImport(args[1:])
	default:
		return fmt.Errorf("unknown gateway command %q — want list, add, use, export or import", args[0])
	}
}

func gatewayList() error {
	f, err := gateways.Load()
	if err != nil {
		return err
	}
	if len(f.Entries) == 0 {
		fmt.Println(dim("(no gateways — the built-in local gateway is used; add one with: niq gateway add <id>)"))
		return nil
	}
	for _, e := range f.Entries {
		mark := "  "
		if e.ID == f.Active {
			mark = bold("* ")
		}
		where := e.URL
		if where == "" {
			where = "(local)"
		}
		fmt.Printf("%s%s  %s  %s\n", mark, e.ID, where, dim(e.Auth.Method()))
	}
	return nil
}

func gatewayAdd(args []string) error {
	fs := flag.NewFlagSet("niq gateway add", flag.ContinueOnError)
	id := fs.String("id", "", "Gateway id (or the first positional argument)")
	url := fs.String("url", "", "Gateway URL (empty = the built-in local gateway)")
	token := fs.String("token", "", "API token (niq token new)")
	auth := fs.String("auth", "", "Basic auth 'user:pass'")
	use := fs.Bool("use", false, "Make this the active gateway")
	fs.Usage = func() {
		fmt.Println(bold("niq gateway add <id>") + dim(" — add or replace a gateway"))
	}
	// flag.Parse stops at the first positional, so lift the leading id out
	// before parsing: `niq gateway add work --url ...` is the common form.
	positional := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		positional, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return helpOrErr(err)
	}
	name := *id
	if name == "" {
		name = positional
	} else if positional != "" {
		return fmt.Errorf("use either <id> or --id, not both")
	}
	if name == "" || fs.NArg() > 0 {
		return fmt.Errorf("usage: niq gateway add <id> [--url ...] [--token ...]")
	}
	if *token != "" && *auth != "" {
		return fmt.Errorf("use either --token or --auth, not both")
	}
	entry := gateways.Entry{ID: name, URL: strings.TrimSpace(*url)}
	if *token != "" {
		entry.Auth.Token = *token
	}
	if *auth != "" {
		u, p, ok := gateway.ParseAuthSpec(*auth)
		if !ok {
			return fmt.Errorf("invalid --auth spec %q (want user:pass)", *auth)
		}
		entry.Auth.User, entry.Auth.Pass = u, p
	}
	f, err := gateways.Load()
	if err != nil {
		return err
	}
	if err := f.Add(entry); err != nil {
		return err
	}
	if *use {
		if err := f.Use(name); err != nil {
			return err
		}
	}
	fmt.Printf("gateway %s added → %s\n", name, dim(shortPath(store.GatewaysPath())))
	return nil
}

func gatewayExport(args []string) error {
	fs := flag.NewFlagSet("niq gateway export", flag.ContinueOnError)
	out := fs.String("o", "", "Write the portable config to this file (0600) instead of stdout")
	// flag.Parse stops at the first positional: lift the id before parsing.
	id := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		id, args = args[0], args[1:]
	}
	if err := fs.Parse(args); err != nil {
		return helpOrErr(err)
	}
	if id == "" && fs.NArg() == 1 {
		id = fs.Arg(0)
	}
	if id == "" || fs.NArg() > 0 {
		return fmt.Errorf("usage: niq gateway export <id> [-o path]")
	}
	f, err := gateways.Load()
	if err != nil {
		return err
	}
	one, err := f.Export(id)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(one, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if *out != "" {
		if err := os.WriteFile(*out, b, 0o600); err != nil {
			return err
		}
		fmt.Printf("exported %s → %s (0600 — keep it private)\n", id, *out)
		return nil
	}
	fmt.Fprintln(os.Stderr, "warning: this output contains plaintext credentials — avoid pasting it into a shell history or log")
	_, err = os.Stdout.Write(b)
	return err
}

func gatewayImport(args []string) error {
	var (
		b   []byte
		err error
	)
	switch len(args) {
	case 0:
		b, err = io.ReadAll(os.Stdin)
	case 1:
		if args[0] == "-" {
			b, err = io.ReadAll(os.Stdin)
		} else {
			b, err = os.ReadFile(args[0])
		}
	default:
		return fmt.Errorf("usage: niq gateway import [file|-]")
	}
	if err != nil {
		return err
	}
	var one gateways.File
	if err := json.Unmarshal(b, &one); err != nil {
		return fmt.Errorf("parse gateway config: %w", err)
	}
	f, err := gateways.Load()
	if err != nil {
		return err
	}
	if err := f.Import(&one); err != nil {
		return err
	}
	fmt.Printf("imported %d gateway(s) → %s\n", len(one.Entries), dim(shortPath(store.GatewaysPath())))
	return nil
}

// gatewayClientForUI resolves the active gateway entry into an authenticated
// client. The choice is remembered: bare `niq` never asks again — use `niq -g`
// to open the gateway selector explicitly. An entry with no URL is the
// built-in local gateway, which keeps the existing auto-start path unchanged.
func gatewayClientForUI() (*contract.Client, error) {
	f, err := gateways.Load()
	if err != nil {
		return nil, err
	}
	entry, active := f.ActiveEntry()
	if !active {
		entry = gateways.Entry{}
	}
	return clientForGatewayEntry(entry)
}

// ensureGatewayForUI is the seam used by `niq -p`: the remembered gateway.
func ensureGatewayForUI() (*contract.Client, error) {
	return gatewayClientForUI()
}

// clientForGatewayID builds a client for one named entry (empty id = built-in
// local). The picker and the menu paths share it.
func clientForGatewayID(id string) (*contract.Client, error) {
	if id == "" {
		return clientForGatewayEntry(gateways.Entry{})
	}
	f, err := gateways.Load()
	if err != nil {
		return nil, err
	}
	entry, err := f.Resolve(id)
	if err != nil {
		return nil, err
	}
	return clientForGatewayEntry(entry)
}

func clientForGatewayEntry(entry gateways.Entry) (*contract.Client, error) {
	if entry.URL == "" {
		st, ok := readShellState()
		if !ok || !isRunning(st) {
			addr, err := resolveStartAddr(startRequest{}, nil, authConfigured())
			if err != nil {
				return nil, err
			}
			st, err = ensureGateway(addr, "", askOnTerminal())
			if err != nil {
				return nil, err
			}
		}
		if st == nil {
			if again, ok := readShellState(); ok {
				st = again
			}
		}
		if st == nil {
			return nil, fmt.Errorf("the gateway did not report an address")
		}
		return contract.New(store.LocalhostURL(st.Bound)), nil
	}
	cl := contract.New(entry.URL)
	cl.User, cl.Pass, cl.Token = entry.Auth.User, entry.Auth.Pass, entry.Auth.Token
	return cl, nil
}

// runGatewaySelect is `niq -g`: pick a gateway, persist it, then open the
// shell on it. No prompt on ordinary starts.
func runGatewaySelect() error {
	f, err := gateways.Load()
	if err != nil {
		return err
	}
	_, _, err = promptGateway(f)
	if err != nil {
		return err
	}
	return runInteractive()
}

// promptGateway lists the configured gateways (plus the built-in local one)
// and returns the choice, saving it as active.
func promptGateway(f *gateways.File) (gateways.Entry, bool, error) {
	type option struct {
		entry  gateways.Entry
		active bool // built-in local: no entry
	}
	options := []option{}
	for _, e := range f.Entries {
		options = append(options, option{entry: e})
	}
	hasLocalEntry := false
	for _, e := range f.Entries {
		if e.URL == "" {
			hasLocalEntry = true
		}
	}
	if !hasLocalEntry {
		options = append([]option{{active: true}}, options...)
	}
	if len(options) == 1 {
		return options[0].entry, options[0].active, nil
	}
	fmt.Println(bold("who do you want to talk to?"))
	for i, o := range options {
		where := o.entry.URL
		if o.active || where == "" {
			where = "(local gateway on this machine)"
		}
		mark := ""
		if (o.active && f.Active == "") || (!o.active && o.entry.ID == f.Active) {
			mark = " *"
		}
		fmt.Printf("  [%d] %s  %s%s\n", i+1, o.entry.ID, where, dim(mark))
	}
	fmt.Print("choice [Enter=current]: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && err != io.EOF {
		return gateways.Entry{}, false, err
	}
	line = strings.TrimSpace(line)
	if line == "" {
		if e, ok := f.ActiveEntry(); ok {
			return e, true, nil
		}
		return gateways.Entry{}, false, nil
	}
	n, err := strconv.Atoi(line)
	if err != nil || n < 1 || n > len(options) {
		return gateways.Entry{}, false, fmt.Errorf("invalid gateway choice %q", line)
	}
	choice := options[n-1]
	if choice.active {
		f.Active = ""
		if err := f.Save(); err != nil {
			return gateways.Entry{}, false, err
		}
		return gateways.Entry{}, false, nil
	}
	if err := f.Use(choice.entry.ID); err != nil {
		return gateways.Entry{}, false, err
	}
	return choice.entry, true, nil
}

// switchGateway persists the choice and returns a client for it. The TUI
// picker calls this when the cursor moves into the gateway group.
func switchGateway(id string) (*contract.Client, error) {
	f, err := gateways.Load()
	if err != nil {
		return nil, err
	}
	if id == "" {
		f.Active = ""
		if err := f.Save(); err != nil {
			return nil, err
		}
	} else if err := f.Use(id); err != nil {
		return nil, err
	}
	return clientForGatewayID(id)
}
