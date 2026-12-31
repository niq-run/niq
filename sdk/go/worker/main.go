package worker

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

// Main is the common entry point for a remote worker's main function. It
// fills missing BusURL / WorkerID / Credential values from the
// supervisor-injected environment, constructs the worker, runs setup to
// register capabilities, and serves until the bus closes the stream, an
// error occurs, or SIGINT/SIGTERM arrives. It returns nil on a clean exit;
// callers normally write:
//
//	if err := worker.Main(opts, setup); err != nil {
//		log.Fatal(err)
//	}
//
// Connection fields already present in opts win over the environment. When
// opts.Channel is nil and any connection field is missing, the environment
// must provide all three connection variables (see [ReadBusEnv]).
func Main(opts Options, setup func(*Worker) error) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runMain(ctx, opts, setup)
}

func runMain(ctx context.Context, opts Options, setup func(*Worker) error) error {
	if opts.Channel == nil && (opts.BusURL == "" || opts.WorkerID == "" || opts.Credential == "") {
		env, err := ReadBusEnv()
		if err != nil {
			return err
		}
		if opts.BusURL == "" {
			opts.BusURL = env.BusURL
		}
		if opts.WorkerID == "" {
			opts.WorkerID = env.WorkerID
		}
		if opts.Credential == "" {
			opts.Credential = env.Credential
		}
	}
	if opts.WorkerID == "" {
		if env, err := ReadBusEnv(); err == nil {
			opts.WorkerID = env.WorkerID
		}
	}

	w, err := New(opts)
	if err != nil {
		return err
	}
	if setup != nil {
		if err := setup(w); err != nil {
			_ = w.Close()
			return fmt.Errorf("worker %s: setup: %w", w.ID(), err)
		}
	}
	runErr := w.Run(ctx)
	closeErr := w.Close()
	if runErr != nil {
		return runErr
	}
	return closeErr
}
