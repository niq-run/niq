// Command distributed dispatches to one distributed service by subcommand.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/niq-run/niq/app/distributed/pkg/config"
	svcagent "github.com/niq-run/niq/app/distributed/service/agent"
	svcbusgateway "github.com/niq-run/niq/app/distributed/service/bus-gateway"
	svcbusidentity "github.com/niq-run/niq/app/distributed/service/bus-identity"
	svcconsole "github.com/niq-run/niq/app/distributed/service/console"
	svceventrouter "github.com/niq-run/niq/app/distributed/service/event-router"
	svceventsapi "github.com/niq-run/niq/app/distributed/service/events-api"
	svcmanifest "github.com/niq-run/niq/app/distributed/service/manifest"
	svcreaper "github.com/niq-run/niq/app/distributed/service/reaper"
	svcworkerdirectory "github.com/niq-run/niq/app/distributed/service/worker-directory"
	svcworkerruntime "github.com/niq-run/niq/app/distributed/service/worker-runtime"
)

type runner func(context.Context, config.Config) error

var runners = map[string]runner{
	"agent":            svcagent.Run,
	"bus-gateway":      svcbusgateway.Run,
	"bus-identity":     svcbusidentity.Run,
	"console":          svcconsole.Run,
	"event-router":     svceventrouter.Run,
	"events-api":       svceventsapi.Run,
	"manifest":         svcmanifest.Run,
	"reaper":           svcreaper.Run,
	"worker-directory": svcworkerdirectory.Run,
	"worker-runtime":   svcworkerruntime.Run,
}

func main() {
	if len(os.Args) != 2 {
		usage()
		os.Exit(2)
	}
	run, ok := runners[os.Args[1]]
	if !ok {
		fmt.Fprintf(os.Stderr, "unknown service %q\n", os.Args[1])
		usage()
		os.Exit(2)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	if err := run(ctx, config.Load()); err != nil {
		log.Fatal(err)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: distributed <service>")
	fmt.Fprintln(os.Stderr, "services: agent, bus-gateway, bus-identity, console, event-router, events-api, manifest, reaper, worker-directory, worker-runtime")
}
