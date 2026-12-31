// `niq token` manages the gateway's API tokens: named credentials a
// programmatic caller (CI job, TUI on another machine, niq-acp) presents as
// `Authorization: Bearer <token>`, so it does not have to hold the operator's
// basic-auth password. Entries live in gateway/inbound/auth/client.json as token digests only; the
// plaintext of a token is printed once at creation.
//
// Tokens gate the same surface basic auth does and are independent of the
// bus: a worker's signed bus token is a different credential for a different
// layer, minted by the project it joins.
package cli

import (
	"fmt"

	"github.com/niq-run/niq/app/standalone/gateway"
	"github.com/niq-run/niq/app/standalone/store"
)

func runToken(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: niq token new <name> | niq token list | niq token revoke <name>")
	}
	path := store.ClientCredentialsPath()
	tokens, err := gateway.LoadTokenStore(path)
	if err != nil {
		return err
	}

	switch args[0] {
	case "new":
		if len(args) != 2 {
			return fmt.Errorf("usage: niq token new <name>")
		}
		plain, err := tokens.New(args[1])
		if err != nil {
			return err
		}
		fmt.Println(bold("token created for " + args[1]))
		fmt.Println()
		fmt.Println("  " + plain)
		fmt.Println()
		fmt.Println(dim("shown once — store it now; only its digest is kept in " + shortPath(path)))
		fmt.Println(dim("use it as: Authorization: Bearer <token>, or \"token\" in acp.json"))
		return nil

	case "list", "ls":
		entries := tokens.List()
		if len(entries) == 0 {
			fmt.Println(dim("(no tokens — create one with: niq token new <name>)"))
			return nil
		}
		for _, e := range entries {
			fmt.Printf("%s  %s\n", e.Name, dim(e.CreatedAt.Format("2006-01-02")))
		}
		return nil

	case "revoke", "rm":
		if len(args) != 2 {
			return fmt.Errorf("usage: niq token revoke <name>")
		}
		ok, err := tokens.Revoke(args[1])
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("no token named %q (list with: niq token list)", args[1])
		}
		fmt.Println("revoked " + args[1])
		return nil

	default:
		return fmt.Errorf("unknown token command %q — want new, list or revoke", args[0])
	}
}
