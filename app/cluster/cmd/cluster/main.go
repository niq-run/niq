// Command cluster dispatches to one cluster service by subcommand.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/niq-run/niq/app/cluster/pkg/config"
	svcagent "github.com/niq-run/niq/app/cluster/service/agent"
	svcbusgateway "github.com/niq-run/niq/app/cluster/service/bus-gateway"
	svcconsole "github.com/niq-run/niq/app/cluster/service/console"
	svceventrouter "github.com/niq-run/niq/app/cluster/service/event-router"
	svceventsapi "github.com/niq-run/niq/app/cluster/service/events-api"
	svcreaper "github.com/niq-run/niq/app/cluster/service/reaper"
	svcworkercontrol "github.com/niq-run/niq/app/cluster/service/worker-control"
	svcworkerruntime "github.com/niq-run/niq/app/cluster/service/worker-runtime"
)

type runner func(context.Context, config.Config) error

var runners = map[string]runner{
	"agent":          svcagent.Run,
	"bus-gateway":    svcbusgateway.Run,
	"console":        svcconsole.Run,
	"event-router":   svceventrouter.Run,
	"events-api":     svceventsapi.Run,
	"reaper":         svcreaper.Run,
	"worker-control": svcworkercontrol.Run,
	"worker-runtime": svcworkerruntime.Run,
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
	fmt.Fprintln(os.Stderr, "usage: cluster <service>")
	fmt.Fprintln(os.Stderr, "services: agent, bus-gateway, console, event-router, events-api, reaper, worker-control, worker-runtime")
}
