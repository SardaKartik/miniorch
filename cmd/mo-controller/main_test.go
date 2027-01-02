// This file tests the controller program (mo-controller): its settings and its loop. The
// files server_test.go (the calls to the server) and round_test.go (one round) test the rest.
//
// Each test that needs a server starts a REAL MiniOrch server (the same code mo-server
// runs) for a moment, and points the controller at it. It never touches your real server
// on port 8000. The tests put a board in the state they need (a silent node, a job on it)
// directly in the store behind the server, then run the controller against it.
//
// Run with:
//
//	go test ./cmd/mo-controller/
package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SardaKartik/miniorch/internal/api"
	"github.com/SardaKartik/miniorch/internal/server"
	"github.com/SardaKartik/miniorch/internal/store"
)

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// hookFunc sees every request before the real server does, together with the real server.
// It returns true if it has answered the request itself. A hook may also change the board
// and then return false, to let the real server answer: that is how a test makes "a
// heartbeat arrived a moment before the controller wrote".
type hookFunc func(w http.ResponseWriter, r *http.Request, real http.Handler) bool

// startBoard starts a throwaway MiniOrch server with an EMPTY board, with an optional hook
// in front of it. It returns the server and the store behind it, so a test can set the
// board up and look at it afterwards.
func startBoard(t *testing.T, hook hookFunc) (*httptest.Server, *store.MemoryStore) {
	t.Helper()
	board := store.NewMemoryStore()
	real := server.New(board)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hook != nil && hook(w, r, real) {
			return
		}
		real.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, board
}

// startBrokenServer answers every request with a 500 error.
func startBrokenServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		w.Write([]byte("boom"))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// deadServerURL returns an address where nothing is listening: we start a server to get a
// real address, then shut it down.
func deadServerURL() string {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	return url
}

// testConfig is a normal set of controller settings, pointed at the given server. The
// timeout is 20 seconds, as in real use; the tests use a node silent for a whole minute
// (silent) or one that has just waved (fresh), so they are never close to the edge.
func testConfig(serverURL string) config {
	return config{server: serverURL, interval: 20 * time.Millisecond, nodeTimeout: 20 * time.Second}
}

// silent is a heartbeat time a minute ago, and fresh is a heartbeat time now.
func silent() time.Time { return time.Now().Add(-time.Minute) }
func fresh() time.Time  { return time.Now() }

// addNode puts a node on the board at version 1, last heard from at the given time.
func addNode(board *store.MemoryStore, name, phase string, lastBeat time.Time) {
	board.CreateNode(api.Node{
		Name:   name,
		Spec:   api.NodeSpec{GPUs: 4},
		Status: api.NodeStatus{Phase: phase, LastHeartbeat: lastBeat},
	})
}

// addJob puts a job on the board in the given phase, reaching it the legal way. The version
// ends up as 1 (Pending), 2 (Scheduled), 3 (Running), or 4 (Succeeded or Failed).
func addJob(board *store.MemoryStore, name, phase, onNode string) {
	board.Create(api.Job{Name: name, Spec: api.JobSpec{Image: "img", GPUs: 1}, Status: api.JobStatus{Phase: "Pending"}})
	path := map[string][]string{
		"Pending":   nil,
		"Scheduled": {"Scheduled"},
		"Running":   {"Scheduled", "Running"},
		"Succeeded": {"Scheduled", "Running", "Succeeded"},
		"Failed":    {"Scheduled", "Running", "Failed"},
	}
	for _, step := range path[phase] {
		board.UpdateJobStatus(name, api.JobStatus{Phase: step, Node: onNode})
	}
}

// expectNode checks a node's phase and version on the board.
func expectNode(t *testing.T, board *store.MemoryStore, name, phase string, version int) {
	t.Helper()
	n, _ := board.GetNode(name)
	if n.Status.Phase != phase || n.Version != version {
		t.Errorf("node %s: expected %s at version %d, got %s at version %d", name, phase, version, n.Status.Phase, n.Version)
	}
}

// expectJob checks a job's phase, node and version on the board.
func expectJob(t *testing.T, board *store.MemoryStore, name, phase, onNode string, version int) {
	t.Helper()
	j, _ := board.Get(name)
	if j.Status.Phase != phase || j.Status.Node != onNode || j.Version != version {
		t.Errorf("job %s: expected %s on %q at version %d, got %s on %q at version %d",
			name, phase, onNode, version, j.Status.Phase, j.Status.Node, j.Version)
	}
}

// stopped returns a stop sign that is ALREADY raised.
func stopped() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// waitFor waits (up to 5 seconds) until the condition is true. It is for the tests that run
// the real loop with real clocks, where we cannot say exactly when something happens.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("gave up waiting for %s", what)
}

// ---------------------------------------------------------------------------
// Settings
// ---------------------------------------------------------------------------

func TestParseFlagsDefaults(t *testing.T) {
	cfg, err := parseFlags(nil, &bytes.Buffer{})

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if cfg.server != "http://localhost:8000" {
		t.Errorf("expected the default server, got %q", cfg.server)
	}
	if cfg.interval != 2*time.Second {
		t.Errorf("expected the default interval 2s, got %s", cfg.interval)
	}
	if cfg.nodeTimeout != 20*time.Second {
		t.Errorf("expected the default node timeout 20s, got %s", cfg.nodeTimeout)
	}
}

func TestParseFlagsCustom(t *testing.T) {
	cfg, err := parseFlags([]string{"--server", "http://example:9000", "--interval", "500ms", "--node-timeout", "1m"}, &bytes.Buffer{})

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if cfg.server != "http://example:9000" || cfg.interval != 500*time.Millisecond || cfg.nodeTimeout != time.Minute {
		t.Errorf("settings were not read correctly: %+v", cfg)
	}
}

func TestParseFlagsInvalid(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string // text the error must contain
	}{
		{"empty server", []string{"--server="}, "--server must not be empty"},
		{"zero interval", []string{"--interval", "0s"}, "--interval must be greater than zero"},
		{"negative interval", []string{"--interval", "-5s"}, "--interval must be greater than zero"},
		{"zero node timeout", []string{"--node-timeout", "0s"}, "--node-timeout must be greater than zero"},
		{"negative node timeout", []string{"--node-timeout", "-1m"}, "--node-timeout must be greater than zero"},
		{"interval is not a time", []string{"--interval", "soon"}, "interval"},
		{"node timeout is not a time", []string{"--node-timeout", "later"}, "node-timeout"},
		{"unknown flag", []string{"--colour", "red"}, "colour"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var errOut bytes.Buffer

			_, err := parseFlags(c.args, &errOut)

			if err == nil {
				t.Fatal("expected an error, got none")
			}
			// The reason is either in the returned error or in what flag printed.
			if !strings.Contains(err.Error(), c.want) && !strings.Contains(errOut.String(), c.want) {
				t.Errorf("expected a message about %q, got error %q and output %q", c.want, err, errOut.String())
			}
		})
	}
}

func TestRunPrintsItsSettings(t *testing.T) {
	var out, errOut bytes.Buffer

	code := run(stopped(), []string{"--server", "http://example:9000", "--interval", "500ms", "--node-timeout", "45s"}, &out, &errOut)

	if code != 0 {
		t.Fatalf("expected exit code 0, got %d (stderr: %q)", code, errOut.String())
	}
	for _, want := range []string{
		"controller starting: server=http://example:9000 interval=500ms node-timeout=45s",
		"looking at the board every 500ms",
		"controller stopped",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("expected %q in the output, got %q", want, out.String())
		}
	}
}

func TestRunWithABadFlagFails(t *testing.T) {
	var out, errOut bytes.Buffer

	code := run(stopped(), []string{"--node-timeout", "0s"}, &out, &errOut)

	if code != 1 {
		t.Errorf("expected exit code 1, got %d", code)
	}
	if !strings.Contains(errOut.String(), "error: --node-timeout must be greater than zero") {
		t.Errorf("expected the error on stderr, got %q", errOut.String())
	}
	if out.Len() != 0 {
		t.Errorf("nothing should be printed as if the controller had started, got %q", out.String())
	}
}

func TestRunWithAnUnknownFlagFails(t *testing.T) {
	var out, errOut bytes.Buffer

	if code := run(stopped(), []string{"--colour", "red"}, &out, &errOut); code != 1 {
		t.Errorf("expected exit code 1, got %d", code)
	}
}

// TestRunHelpIsNotAFailure: --help prints the flags and exits 0.
func TestRunHelpIsNotAFailure(t *testing.T) {
	var out, errOut bytes.Buffer

	code := run(stopped(), []string{"--help"}, &out, &errOut)

	if code != 0 {
		t.Errorf("--help must not be a failure, got exit code %d", code)
	}
	if !strings.Contains(errOut.String(), "-node-timeout") {
		t.Errorf("expected the list of flags, got %q", errOut.String())
	}
	if strings.Contains(out.String(), "controller starting") {
		t.Errorf("--help must not start the controller, got %q", out.String())
	}
}

// ---------------------------------------------------------------------------
// The loop
// ---------------------------------------------------------------------------

// runLoopFor runs controlLoop in the background for the given time, then raises the stop
// sign. It returns what the loop printed, and whether the loop returned (it must).
func runLoopFor(t *testing.T, cfg config, howLong time.Duration) (out, errOut string, returned bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var outBuf, errBuf bytes.Buffer
	done := make(chan struct{})
	go func() {
		controlLoop(ctx, cfg, &outBuf, &errBuf)
		close(done)
	}()

	time.Sleep(howLong)
	cancel()

	select {
	case <-done:
		// Reading the buffers is safe now: the loop has finished writing.
		return outBuf.String(), errBuf.String(), true
	case <-time.After(2 * time.Second):
		return "", "", false
	}
}

// TestLoopDoesARoundStraightAway: even with an interval of an hour, the first round happens
// at once, so the controller does not sit idle for a whole interval after it starts.
func TestLoopDoesARoundStraightAway(t *testing.T) {
	srv, board := startBoard(t, nil)
	addNode(board, "n1", "Ready", silent())
	cfg := testConfig(srv.URL)
	cfg.interval = time.Hour

	_, _, returned := runLoopFor(t, cfg, 300*time.Millisecond)

	if !returned {
		t.Fatal("the loop did not stop when told to")
	}
	expectNode(t, board, "n1", "NotReady", 2) // marked by the very first round
}

// TestLoopKeepsLooking: round after round. A silent node is marked by one round, and its job
// is sent back by a later one.
func TestLoopKeepsLooking(t *testing.T) {
	srv, board := startBoard(t, nil)
	addNode(board, "n1", "Ready", silent())
	addJob(board, "a", "Running", "n1")
	cfg := testConfig(srv.URL)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		controlLoop(ctx, cfg, &bytes.Buffer{}, &bytes.Buffer{})
		close(done)
	}()
	defer func() { cancel(); <-done }()

	waitFor(t, "the job to be sent back", func() bool {
		j, _ := board.Get("a")
		return j.Status.Phase == "Pending"
	})

	expectNode(t, board, "n1", "NotReady", 2)
	expectJob(t, board, "a", "Pending", "", 4)
}

func TestLoopStopsWhenToldTo(t *testing.T) {
	srv, _ := startBoard(t, nil)

	_, _, returned := runLoopFor(t, testConfig(srv.URL), 100*time.Millisecond)

	if !returned {
		t.Error("the loop must return once the stop sign is up")
	}
}

// TestLoopStopsPromptlyEvenWithALongInterval: it does not have to wait for the next ring.
func TestLoopStopsPromptlyEvenWithALongInterval(t *testing.T) {
	srv, _ := startBoard(t, nil)
	cfg := testConfig(srv.URL)
	cfg.interval = time.Hour

	start := time.Now()
	_, _, returned := runLoopFor(t, cfg, 50*time.Millisecond)

	if !returned || time.Since(start) > time.Second {
		t.Errorf("the loop must stop at once, returned=%v after %v", returned, time.Since(start))
	}
}

// TestLoopSurvivesADeadServer: every round fails to read the board and prints a warning, and
// the controller neither crashes nor stops.
func TestLoopSurvivesADeadServer(t *testing.T) {
	cfg := testConfig(deadServerURL())
	cfg.interval = 10 * time.Millisecond

	_, errOut, returned := runLoopFor(t, cfg, 120*time.Millisecond)

	if !returned {
		t.Fatal("the loop must survive a dead server and still stop when told")
	}
	if strings.Count(errOut, "warning: cannot read the board") < 2 {
		t.Errorf("expected a warning in several rounds, got %q", errOut)
	}
}

// TestRunRescuesAJobEndToEnd: the whole program, started the way a person would start it. A
// node is silent and holds a job; the controller marks it and sends the job back.
func TestRunRescuesAJobEndToEnd(t *testing.T) {
	srv, board := startBoard(t, nil)
	addNode(board, "n1", "Ready", silent())
	addNode(board, "n2", "Ready", fresh())
	addJob(board, "a", "Running", "n1")
	ctx, cancel := context.WithCancel(context.Background())
	var out, errOut bytes.Buffer
	done := make(chan int)
	go func() {
		done <- run(ctx, []string{"--server", srv.URL, "--interval", "20ms", "--node-timeout", "20s"}, &out, &errOut)
	}()

	waitFor(t, "the job to be sent back", func() bool {
		j, _ := board.Get("a")
		return j.Status.Phase == "Pending"
	})
	cancel()
	code := <-done

	if code != 0 {
		t.Errorf("expected exit code 0, got %d", code)
	}
	expectNode(t, board, "n1", "NotReady", 2)
	expectNode(t, board, "n2", "Ready", 1) // the healthy node is never touched
	for _, want := range []string{"marked node n1 NotReady: no heartbeat for", `sent job "a" back to Pending: node n1 is NotReady`, "controller stopped"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("expected %q in the output, got %q", want, out.String())
		}
	}
}
