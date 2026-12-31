// `niq gateway` manages the shared gateway list in gateway/outbound/gateways.json —
// the connections ACP, the TUI and the desktop shell choose from. Entries can
// carry credentials, so `list` never prints them and the file is owner-only.
package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strings"

	"github.com/niq-run/niq/app/client/gateways"
	"github.com/niq-run/niq/app/client/tui/picker"
	"github.com/niq-run/niq/app/client/tui/stdin"
	"github.com/niq-run/niq/app/standalone/contract"
	"github.com/niq-run/niq/app/standalone/gateway"
	"golang.org/x/term"

	"github.com/niq-run/niq/app/standalone/helper"
	"github.com/niq-run/niq/app/standalone/store"
)

func runGateway(args []string) error {
	if len(args) == 0 {
		return runGatewayManager()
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
	case "generate":
		return gatewayGenerate(args[1:])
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

// runGatewayManager is `niq g`: the interactive screen for switching the
// active gateway and generating a remote-ready config for the local one.
func runGatewayManager() error {
	f, err := gateways.Load()
	if err != nil {
		return err
	}
	opts := []picker.GatewayOption{{ID: "", Label: "local", Active: f.Active == ""}}
	for _, e := range f.Entries {
		opts = append(opts, picker.GatewayOption{
			ID: e.ID, Label: e.ID, Active: e.ID == f.Active,
		})
	}
	return picker.RunGatewayManager(opts, picker.GatewayManagerActions{
		Select: func(id string) error {
			_, err := switchGateway(id)
			return err
		},
		Generate:    generateRemoteGatewayConfig,
		Rotate:      rotateClientCredential,
		Revoke:      revokeClientCredential,
		Credentials: clientCredentials,
	})
}

// clientCredentials lists the local gateway's issued tokens for the server half
// of the manager. Only the name and issue date travel; the digest stays in the
// token store.
func clientCredentials() ([]picker.ClientCredential, error) {
	tokens, err := gateway.LoadTokenStore(store.ClientCredentialsPath())
	if err != nil {
		return nil, err
	}
	entries := tokens.List()
	out := make([]picker.ClientCredential, 0, len(entries))
	for _, entry := range entries {
		out = append(out, picker.ClientCredential{Name: entry.Name, CreatedAt: entry.CreatedAt})
	}
	return out, nil
}

// rotateClientCredential replaces one client's token and writes a fresh config
// under a client-specific name, so regenerating one machine does not overwrite
// another machine's file.
func rotateClientCredential(name string) (string, error) {
	st, ok := readShellState()
	if !ok || !isRunning(st) {
		return "", fmt.Errorf("no local gateway is running — start it first: niq w")
	}
	out := "niq-gateway-" + helper.SafeName(name) + ".json"
	return writeRemoteGatewayConfig(out, name, st.Bound)
}

// revokeClientCredential removes one client's token. The gateway re-reads the
// store out of band, so the client loses access without a restart.
func revokeClientCredential(name string) error {
	tokens, err := gateway.LoadTokenStore(store.ClientCredentialsPath())
	if err != nil {
		return err
	}
	ok, err := tokens.Revoke(name)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("no client credential named %q", name)
	}
	return nil
}

// generateRemoteGatewayConfig writes a one-entry gateways.json for another
// machine from this machine's running gateway, minting a dedicated API token
// under the name the user enters (one per remote client, revocable with
// `niq token revoke <name>`). The entry is named after this host, so the
// client's gateway list says which machine it reaches; the token name stays
// the client name.
func generateRemoteGatewayConfig() (string, error) {
	name, err := askTokenName()
	if err != nil {
		return "", err
	}
	st, ok := readShellState()
	if !ok || !isRunning(st) {
		return "", fmt.Errorf("no local gateway is running — start it first: niq w")
	}
	return writeRemoteGatewayConfig("niq-gateway.json", name, st.Bound)
}

func writeRemoteGatewayConfig(out, name, bound string) (string, error) {
	_, port, err := net.SplitHostPort(bound)
	if err != nil || port == "" {
		return "", fmt.Errorf("local gateway has no usable address (%q)", bound)
	}
	// The credential is a freshly minted API token named by the user,
	// independent of the gateway's basic-auth pair: client.json only stores
	// token digests, so no existing token can be recovered. One token per remote
	// client means handing one out never invalidates another, and `niq token
	// revoke <name>` revokes exactly that machine.
	tokens, err := gateway.LoadTokenStore(store.ClientCredentialsPath())
	if err != nil {
		return "", err
	}
	plain, err := tokens.New(name)
	if err != nil {
		return "", fmt.Errorf("mint the remote token %s: %w", name, err)
	}
	ip := localAddress()
	// The id is the gateway host, not the client token name: the file is copied
	// to the client, where this becomes the row it picks from. A fixed "remote"
	// made several generated files indistinguishable.
	id := localGatewayID()
	file := &gateways.File{
		Active: id,
		Entries: []gateways.Entry{{
			ID: id, URL: "http://" + net.JoinHostPort(ip, port),
			Auth: gateways.Auth{Token: plain},
		}},
	}
	b, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return "", err
	}
	b = append(b, '\n')
	if err := os.WriteFile(out, b, 0o600); err != nil {
		return "", err
	}
	return out, nil
}

// gatewayIDForHost turns a hostname into a gateway id. Hostnames can contain
// characters the gateway list rejects, and macOS appends ".local"; both are
// normalized here. An empty or unusable name falls back to "remote".
func gatewayIDForHost(host string) string {
	host = strings.TrimSpace(host)
	if len(host) >= len(".local") && strings.EqualFold(host[len(host)-len(".local"):], ".local") {
		host = host[:len(host)-len(".local")]
	}
	id := helper.SafeName(host)
	if id == "" {
		return "remote"
	}
	return id
}

// localGatewayID is this machine's name as a gateway id, used when a generated
// config is handed to another client.
func localGatewayID() string {
	host, _ := os.Hostname()
	return gatewayIDForHost(host)
}

// localAddress picks a non-loopback IPv4 for the generated URL. If none is
// available (a machine with only loopback), the operator can still edit the
// generated file by hand.
func localAddress() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return "<host>"
	}
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok {
			if ip := ipnet.IP.To4(); ip != nil && !ip.IsLoopback() {
				return ip.String()
			}
		}
	}
	return "<host>"
}

// readTerminalLine reads one line from the shared stdin stream. The `niq g`
// picker pumps stdin into that stream for the life of the process, so opening a
// fresh bufio.Reader on os.Stdin would race the pump and swallow the typed line
// — the interactive export used to hang exactly there.
func readTerminalLine() (string, error) {
	line, err := stdin.Stream().ReadString('\n')
	if err == io.EOF {
		err = nil
	}
	return line, err
}

// askTokenName asks for the remote token's name. Reusing an existing name
// rotates that token (the old export stops working), so it asks for
// confirmation first.
func askTokenName() (string, error) {
	fmt.Print("client token name [remote]: ")
	line, err := readTerminalLine()
	if err != nil {
		return "", err
	}
	name := helper.SafeName(strings.TrimSpace(line))
	if name == "" {
		name = "remote"
	}
	tokens, err := gateway.LoadTokenStore(store.ClientCredentialsPath())
	if err != nil {
		return "", err
	}
	exists := false
	for _, t := range tokens.List() {
		if t.Name == name {
			exists = true
			break
		}
	}
	if exists {
		fmt.Printf("token %q already exists — rotate it? [y/N]: ", name)
		answer, _ := readTerminalLine()
		answer = strings.ToLower(strings.TrimSpace(answer))
		if answer != "y" && answer != "yes" {
			return "", fmt.Errorf("cancelled — choose another name or revoke %q first", name)
		}
	}
	return name, nil
}

// gatewayGenerate is the scriptable form of the manager's export action:
// `niq gateway generate [--name x] [-o path]`.
func gatewayGenerate(args []string) error {
	fs := flag.NewFlagSet("niq gateway generate", flag.ContinueOnError)
	name := fs.String("name", "", "API token name for this remote client (default: remote; prompted when omitted)")
	out := fs.String("out", "niq-gateway.json", "Output file (0600)")
	fs.StringVar(out, "o", "niq-gateway.json", "shorthand for --out")
	if err := fs.Parse(args); err != nil {
		return helpOrErr(err)
	}
	tokenName := *name
	if tokenName == "" {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			tokenName = "remote"
		} else {
			var err error
			tokenName, err = askTokenName()
			if err != nil {
				return err
			}
		}
	}
	st, ok := readShellState()
	if !ok || !isRunning(st) {
		return fmt.Errorf("no local gateway is running — start it first: niq w")
	}
	path, err := writeRemoteGatewayConfig(*out, tokenName, st.Bound)
	if err != nil {
		return err
	}
	fmt.Printf("generated %s (gateway %q, client token %q, 0600 — copy it to the client machine)\n", path, localGatewayID(), tokenName)
	return nil
}
