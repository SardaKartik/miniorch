// mo-controller is the program that looks after the machines (our version of the node
// controller in Kubernetes' controller-manager). It watches the heartbeats on the board.
// A machine that has been silent for too long is marked NotReady, and the jobs it was
// holding are sent back to Pending, so the scheduler can give them to a healthy machine.
//
// Usage:
//
//	mo-controller
//	mo-controller --server http://localhost:8000 --interval 2s --node-timeout 20s
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"
)

// config holds the controller's settings, read from the command line.
type config struct {
	server      string        // the mo-server address
	interval    time.Duration // how often to look at the board
	nodeTimeout time.Duration // how long a node may stay silent before it counts as dead
}

// main is a thin wrapper, the same idea as in mo-agent and mo-scheduler: plug in the real
// arguments and the real screen, and exit with whatever number run returns.
func main() {
	// ctx is the "stop sign". It goes up when the user presses Ctrl+C.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)

	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)

	// Called by hand, not with defer, because os.Exit skips deferred calls.
	stop()
	os.Exit(code)
}

// run does the real work and returns the exit code (0 = fine, 1 = failed).
// Taking ctx/args/stdout/stderr as inputs lets a test plug in fake ones.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	cfg, err := parseFlags(args, stderr)
	if err != nil {
		// -h / --help is not a failure: the usage text was already printed.
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}

	fmt.Fprintf(stdout, "controller starting: server=%s interval=%s node-timeout=%s\n",
		cfg.server, cfg.interval, cfg.nodeTimeout)

	// Look at the board until Ctrl+C.
	fmt.Fprintf(stdout, "looking at the board every %s (press Ctrl+C to stop)\n", cfg.interval)
	controlLoop(ctx, cfg, stdout, stderr)

	fmt.Fprintln(stdout, "controller stopped")
	return 0
}

// parseFlags reads the command-line settings and checks them.
func parseFlags(args []string, stderr io.Writer) (config, error) {
	// A FlagSet is a private set of flags, so tests can parse their own arguments
	// without touching the program's real ones. ContinueOnError means "return an
	// error", rather than exiting the whole program.
	fs := flag.NewFlagSet("mo-controller", flag.ContinueOnError)
	fs.SetOutput(stderr) // where flag prints its usage and messages

	var cfg config
	fs.StringVar(&cfg.server, "server", "http://localhost:8000", "the mo-server address")
	fs.DurationVar(&cfg.interval, "interval", 2*time.Second, "how often to look at the board")
	fs.DurationVar(&cfg.nodeTimeout, "node-timeout", 20*time.Second,
		"how long a node may stay silent before it counts as dead (keep it several times the agent's --interval)")

	if err := fs.Parse(args); err != nil {
		return config{}, err
	}

	// Check the values make sense, before we use them.
	if cfg.server == "" {
		return config{}, errors.New("--server must not be empty")
	}
	if cfg.interval <= 0 {
		return config{}, errors.New("--interval must be greater than zero")
	}
	if cfg.nodeTimeout <= 0 {
		return config{}, errors.New("--node-timeout must be greater than zero")
	}
	return cfg, nil
}

// controlLoop runs a round straight away, then one every cfg.interval, until ctx is
// cancelled (the user pressed Ctrl+C).
func controlLoop(ctx context.Context, cfg config, stdout, stderr io.Writer) {
	round(cfg, stdout, stderr)

	// The alarm clock. It rings every cfg.interval. Stop it when we leave, so it does not
	// keep running in the background.
	ticker := time.NewTicker(cfg.interval)
	defer ticker.Stop()

	for {
		// Wait for whichever happens first.
		select {
		case <-ctx.Done():
			// The stop sign went up: leave the loop.
			return
		case <-ticker.C:
			// The alarm rang: look at the board again.
			round(cfg, stdout, stderr)
		}
	}
}
