// Command niq-acp is the standalone ACP agent binary an IDE spawns. It speaks
// JSON-RPC on stdin/stdout and reaches a niq project through the gateway.
package main

import (
	"fmt"
	"os"

	"github.com/niq-run/niq/app/client/acp"
	"github.com/niq-run/niq/app/standalone/store"
)

func main() {
	if err := store.EnsureHomeLayout(); err != nil {
		fmt.Fprintln(os.Stderr, "niq-acp: migrate home layout:", err)
	}
	if err := acp.Run(os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "niq-acp:", err)
		os.Exit(1)
	}
}
