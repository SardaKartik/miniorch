// mo-agent is the program that runs on each machine (our version of the
// kubelet). It registers its machine on the board as a node, then keeps saying
// "I'm alive" so the rest of the system knows the machine is healthy.
//
// Usage:
//
//	mo-agent --name node-1 --gpus 4
//	mo-agent --name node-1 --gpus 4 --server http://localhost:8000 --interval 5s
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"
)

// config holds the agent's settings, read from the command line.
type config struct {
	name     string        // the node's name
	gpus     int           // how many GPUs this machine has
	server   string        // the mo-server address
	interval time.Duration // how often to send a heartbeat
}

// main is a thin wrapper, the same idea as in mo: plug in the real arguments and
// the real screen, and exit with whatever number run returns.
func main() {
	// os.Args[0] is the program name, so we pass everything after it.
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run does the real work and returns the exit code (0 = fine, 1 = failed).
// Taking args/stdout/stderr as inputs lets a test plug in fake ones.
func run(args []string, stdout, stderr io.Writer) int {
	cfg, err := parseFlags(args, stderr)
	if err != nil {
		// -h / --help is not a failure: the usage text was already printed.
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}

	fmt.Fprintf(stdout, "agent starting: node=%s gpus=%d server=%s interval=%s\n",
		cfg.name, cfg.gpus, cfg.server, cfg.interval)
	return 0
}

// parseFlags reads the command-line settings and checks them.
func parseFlags(args []string, stderr io.Writer) (config, error) {
	// A FlagSet is a private set of flags, so tests can parse their own arguments
	// without touching the program's real ones. ContinueOnError means "return an
	// error", rather than exiting the whole program.
	fs := flag.NewFlagSet("mo-agent", flag.ContinueOnError)
	fs.SetOutput(stderr) // where flag prints its usage and messages

	var cfg config
	// Each line says: put the flag's value into this field, with this default and
	// this help text.
	fs.StringVar(&cfg.name, "name", "", "the node's name (required)")
	fs.IntVar(&cfg.gpus, "gpus", 0, "how many GPUs this machine has")
	fs.StringVar(&cfg.server, "server", "http://localhost:8000", "the mo-server address")
	fs.DurationVar(&cfg.interval, "interval", 5*time.Second, "how often to send a heartbeat")

	if err := fs.Parse(args); err != nil {
		return config{}, err
	}

	// Check the values make sense, before we use them.
	if cfg.name == "" {
		return config{}, errors.New("--name is required")
	}
	if cfg.gpus < 0 {
		return config{}, errors.New("--gpus must not be negative")
	}
	if cfg.interval <= 0 {
		return config{}, errors.New("--interval must be greater than zero")
	}
	return cfg, nil
}
