// Command niq-acp is the standalone ACP agent binary an IDE spawns. It speaks
// JSON-RPC on stdin/stdout and reaches a niq project through the gateway.
package main

import (
	"fmt"
	"os"

	"github.com/niq-run/niq/app/client/acp"
)

func main() {
	if err := acp.Run(os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "niq-acp:", err)
		os.Exit(1)
	}
}
