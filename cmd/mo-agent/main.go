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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"time"

	"github.com/SardaKartik/miniorch/internal/api"
)

// client is the HTTP client the agent uses to talk to the server. Each request
// gives up after 10 seconds, so a stuck server can never freeze the agent.
var client = &http.Client{Timeout: 10 * time.Second}

// errNodeGone is returned when the server says it does not know this node. That
// happens if the node was deleted, or if the server restarted (the board is kept
// in memory, so a restart forgets everything). The fix is to register again.
var errNodeGone = errors.New("the server does not know this node")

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
	// ctx is the "stop sign". It goes up when the user presses Ctrl+C.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)

	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)

	// We call stop() ourselves, and not with `defer`, because os.Exit ends the
	// program at once and would skip any deferred call.
	stop()
	os.Exit(code)
}

// run does the real work and returns the exit code (0 = fine, 1 = failed).
// Taking ctx/args/stdout/stderr as inputs lets a test plug in fake ones: a test
// passes a stop sign it controls, so run does not have to wait for Ctrl+C.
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

	fmt.Fprintf(stdout, "agent starting: node=%s gpus=%d server=%s interval=%s\n",
		cfg.name, cfg.gpus, cfg.server, cfg.interval)

	// Tell the server this machine exists. If that fails, report why and stop
	// with exit code 1. (Later we will retry instead of giving up.)
	if err := register(cfg, stdout); err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}

	// Say "I'm alive" once. (Next we will repeat this on a timer.)
	if err := heartbeat(cfg, stdout); err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}

	// Keep saying "I'm alive" until the user presses Ctrl+C.
	fmt.Fprintf(stdout, "sending a heartbeat every %s (press Ctrl+C to stop)\n", cfg.interval)
	heartbeatLoop(ctx, cfg, stdout, stderr)

	fmt.Fprintln(stdout, "agent stopped")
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

// register tells the server "this machine exists" (POST /nodes).
//
// A node that is already registered is NOT an error: the agent may simply have
// been restarted. Anything else that goes wrong is returned as an error.
func register(cfg config, stdout io.Writer) error {
	// 1. Build the node form from our settings. We send the name and the GPU
	//    count only: the status (Ready, last seen) is written by the server.
	node := api.Node{
		Name: cfg.name,
		Spec: api.NodeSpec{GPUs: cfg.gpus},
	}

	// 2. Turn it into JSON text (bytes), the reverse of json.Unmarshal.
	body, err := json.Marshal(node)
	if err != nil {
		return fmt.Errorf("cannot encode the node: %w", err)
	}

	// 3. Send it to the server's "register a node" route. bytes.NewReader turns
	//    our bytes into a reader, which is what Post wants for the body.
	resp, err := client.Post(cfg.server+"/nodes", "application/json", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("cannot reach server: %w", err)
	}
	defer resp.Body.Close()

	// 4. React to each answer in plain words.
	switch resp.StatusCode {
	case 201:
		fmt.Fprintf(stdout, "registered node %q (%d GPUs)\n", cfg.name, cfg.gpus)
		return nil
	case 409:
		fmt.Fprintf(stdout, "node %q is already registered, carrying on\n", cfg.name)
		return nil
	default:
		reply, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("unexpected reply from server: %d %s", resp.StatusCode, reply)
	}
}

// heartbeat tells the server "I'm alive" (POST /nodes/<name>/heartbeat).
// The server writes the time, from its own clock. We send no body.
//
// It returns errNodeGone if the server does not know this node, and some other
// error if the server could not be reached or answered something unexpected.
func heartbeat(cfg config, stdout io.Writer) error {
	// 1. Build the address. url.PathEscape keeps odd characters in the name safe
	//    (the same reason mo uses it).
	endpoint := cfg.server + "/nodes/" + url.PathEscape(cfg.name) + "/heartbeat"

	// 2. Send it. nil means "no body".
	resp, err := client.Post(endpoint, "application/json", nil)
	if err != nil {
		return fmt.Errorf("cannot reach server: %w", err)
	}
	defer resp.Body.Close()

	// 3. React to each answer in plain words.
	switch resp.StatusCode {
	case 200:
		fmt.Fprintf(stdout, "heartbeat sent for node %q\n", cfg.name)
		return nil
	case 404:
		return errNodeGone
	default:
		reply, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("unexpected reply from server: %d %s", resp.StatusCode, reply)
	}
}

// heartbeatLoop sends a heartbeat every cfg.interval until ctx is cancelled
// (the user pressed Ctrl+C). It returns only when it is told to stop.
//
// A failed heartbeat does NOT stop the agent: it prints a warning and tries again
// at the next tick. A machine should keep trying, not give up because the server
// was busy for a moment.
func heartbeatLoop(ctx context.Context, cfg config, stdout, stderr io.Writer) {
	// The alarm clock. It rings every cfg.interval. Stop it when we leave, so it
	// does not keep running in the background.
	ticker := time.NewTicker(cfg.interval)
	defer ticker.Stop()

	for {
		// Wait for whichever happens first.
		select {
		case <-ctx.Done():
			// The stop sign went up: leave the loop.
			return
		case <-ticker.C:
			// The alarm rang: send a heartbeat.
			if err := heartbeat(cfg, stdout); err != nil {
				fmt.Fprintln(stderr, "warning:", err)
			}
		}
	}
}
