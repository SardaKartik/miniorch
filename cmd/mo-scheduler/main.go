// mo-scheduler is the program that gives waiting jobs a node (our version of the
// kube-scheduler). It reads the board, asks the scheduler package where each
// Pending job should go, and writes the decisions back.
//
// Usage:
//
//	mo-scheduler
//	mo-scheduler --server http://localhost:8000 --interval 2s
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
	"github.com/SardaKartik/miniorch/internal/scheduler"
)

// client is the HTTP client the scheduler uses. Each request gives up after 10
// seconds, so a stuck server can never freeze the scheduler.
var client = &http.Client{Timeout: 10 * time.Second}

// errJobGone is returned when the server does not know the job we wanted to
// schedule. The job was deleted after we read the board. That is not a real
// problem: we just skip it.
var errJobGone = errors.New("the job no longer exists")

// errJobChanged is returned when the server refuses our write with 409: someone
// changed the job after we read it, so our decision is based on old information.
// That is not a real problem either: we skip the job, and the next round reads
// the new version of the board and decides again.
var errJobChanged = errors.New("the job changed since it was read")

// statusUpdate is the body we send to PUT /jobs/<name>/status: the status we want
// to write, plus the version of the job we based our decision on. The embedded
// api.JobStatus keeps the JSON flat ("phase", "node" and "version" side by side).
type statusUpdate struct {
	api.JobStatus
	Version int `json:"version"`
}

// config holds the scheduler's settings, read from the command line.
type config struct {
	server   string        // the mo-server address
	interval time.Duration // how often to look at the board
}

// listJobs reads every job from the board (GET /jobs).
func listJobs(cfg config) ([]api.Job, error) {
	resp, err := client.Get(cfg.server + "/jobs")
	if err != nil {
		return nil, fmt.Errorf("cannot reach server: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		reply, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("unexpected reply from server: %d %s", resp.StatusCode, reply)
	}

	var jobs []api.Job
	if err := json.NewDecoder(resp.Body).Decode(&jobs); err != nil {
		return nil, fmt.Errorf("cannot read the job list: %w", err)
	}
	return jobs, nil
}

// listNodes reads every node from the board (GET /nodes).
func listNodes(cfg config) ([]api.Node, error) {
	resp, err := client.Get(cfg.server + "/nodes")
	if err != nil {
		return nil, fmt.Errorf("cannot reach server: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		reply, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("unexpected reply from server: %d %s", resp.StatusCode, reply)
	}

	var nodes []api.Node
	if err := json.NewDecoder(resp.Body).Decode(&nodes); err != nil {
		return nil, fmt.Errorf("cannot read the node list: %w", err)
	}
	return nodes, nil
}

// assign writes one decision to the board. It marks the job Scheduled and sets
// the node (PUT /jobs/<name>/status).
//
// It sends the version the decision was based on. If the job has changed since
// (the server answers 409), nothing is written and errJobChanged is returned.
func assign(cfg config, a scheduler.Assignment) error {
	// 1. The status we want to write, and the version we looked at. We send ONLY
	//    the status: the spec belongs to the user and is never touched.
	update := statusUpdate{
		JobStatus: api.JobStatus{Phase: "Scheduled", Node: a.Node},
		Version:   a.Version,
	}
	body, err := json.Marshal(update)
	if err != nil {
		return fmt.Errorf("cannot encode the status: %w", err)
	}

	// 2. A PUT needs a request we build by hand (client.Post has no PUT twin).
	endpoint := cfg.server + "/jobs/" + url.PathEscape(a.Job) + "/status"
	req, err := http.NewRequest(http.MethodPut, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("cannot build the request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	// 3. Send it.
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach server: %w", err)
	}
	defer resp.Body.Close()

	// 4. React to each answer in plain words.
	switch resp.StatusCode {
	case 200:
		return nil
	case 404:
		return errJobGone
	case 409:
		return errJobChanged
	default:
		reply, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("unexpected reply from server: %d %s", resp.StatusCode, reply)
	}
}

// scheduleOnce does one full round: read the board, decide, and write the
// decisions back. It returns how many jobs it placed.
//
// If something goes wrong it says so in the returned error, and the caller just
// tries again next round, because nothing is remembered between rounds.
func scheduleOnce(cfg config, stdout, stderr io.Writer) (int, error) {
	// 1. Take a snapshot of the board.
	jobs, err := listJobs(cfg)
	if err != nil {
		return 0, err
	}
	nodes, err := listNodes(cfg)
	if err != nil {
		return 0, err
	}

	// 2. Ask the brain where each waiting job should go.
	placed := 0
	for _, a := range scheduler.Schedule(jobs, nodes) {
		// 3. Write each decision back.
		err := assign(cfg, a)
		switch {
		case err == nil:
			fmt.Fprintf(stdout, "scheduled job %q on node %q\n", a.Job, a.Node)
			placed++
		case errors.Is(err, errJobGone):
			// Deleted since we looked at the board: nothing to do.
			fmt.Fprintf(stderr, "warning: job %q was deleted, skipping it\n", a.Job)
		case errors.Is(err, errJobChanged):
			// Changed since we looked: our decision is out of date. Skip it. The
			// next round reads the board again and decides with fresh information.
			fmt.Fprintf(stderr, "warning: job %q changed since it was read, will look again next round\n", a.Job)
		default:
			// One failed write must not stop the others.
			fmt.Fprintf(stderr, "warning: cannot schedule job %q: %v\n", a.Job, err)
		}
	}
	return placed, nil
}

// main is a thin wrapper, the same idea as in mo-agent: plug in the real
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

	fmt.Fprintf(stdout, "scheduler starting: server=%s interval=%s (press Ctrl+C to stop)\n",
		cfg.server, cfg.interval)
	scheduleLoop(ctx, cfg, stdout, stderr)

	fmt.Fprintln(stdout, "scheduler stopped")
	return 0
}

// parseFlags reads the command-line settings and checks them.
func parseFlags(args []string, stderr io.Writer) (config, error) {
	fs := flag.NewFlagSet("mo-scheduler", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var cfg config
	fs.StringVar(&cfg.server, "server", "http://localhost:8000", "the mo-server address")
	fs.DurationVar(&cfg.interval, "interval", 2*time.Second, "how often to look at the board")

	if err := fs.Parse(args); err != nil {
		return config{}, err
	}
	if cfg.interval <= 0 {
		return config{}, errors.New("--interval must be greater than zero")
	}
	return cfg, nil
}

// round runs one scheduleOnce and reports trouble as a warning. It never stops
// the scheduler: the next round simply tries again.
func round(cfg config, stdout, stderr io.Writer) {
	if _, err := scheduleOnce(cfg, stdout, stderr); err != nil {
		fmt.Fprintln(stderr, "warning:", err)
	}
}

// scheduleLoop runs a round straight away, then one every cfg.interval, until
// ctx is cancelled (the user pressed Ctrl+C).
func scheduleLoop(ctx context.Context, cfg config, stdout, stderr io.Writer) {
	round(cfg, stdout, stderr)

	ticker := time.NewTicker(cfg.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			round(cfg, stdout, stderr)
		}
	}
}
