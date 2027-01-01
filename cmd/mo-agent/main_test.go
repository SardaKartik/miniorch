// This file tests the node agent (mo-agent).
//
// Each test that needs a server starts a REAL MiniOrch server (the same code
// mo-server runs) inside the test, for a moment, and points the agent at it. It
// never touches your real server on port 8000.
//
// Some tests use a FAKE CLOCK so they can check exact times ("10:05") without
// waiting.
//
// Run with:
//
//	go test ./cmd/mo-agent/
package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SardaKartik/miniorch/internal/api"
	"github.com/SardaKartik/miniorch/internal/server"
	"github.com/SardaKartik/miniorch/internal/store"
)

// moment builds a fixed time (18 Dec 2026, at the given hour and minute).
func moment(hour, minute int) time.Time {
	return time.Date(2026, 12, 18, hour, minute, 0, 0, time.UTC)
}

// startServer starts a throwaway MiniOrch server with an EMPTY board and returns
// it together with the store behind it, so a test can look at the board directly.
// t.Cleanup shuts the server down when the test ends.
func startServer(t *testing.T) (*httptest.Server, *store.MemoryStore) {
	t.Helper()
	s := store.NewMemoryStore()
	srv := httptest.NewServer(server.New(s))
	t.Cleanup(srv.Close)
	return srv, s
}

// startServerWithClock is startServer, but the server uses a clock the test
// controls (time never moves unless the test moves it).
func startServerWithClock(t *testing.T, now func() time.Time) (*httptest.Server, *store.MemoryStore) {
	t.Helper()
	s := store.NewMemoryStore()
	srv := httptest.NewServer(server.NewWithClock(s, now))
	t.Cleanup(srv.Close)
	return srv, s
}

// startBrokenServer starts a server that answers every request with a 500
// error, to test how the agent reacts to a reply it did not plan for.
func startBrokenServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		w.Write([]byte("boom"))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// deadServerURL returns an address where nothing is listening: we start a server
// to get a real address, then shut it down.
func deadServerURL() string {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	return url
}

// testConfig is a normal set of agent settings, pointed at the given server.
func testConfig(serverURL string) config {
	return config{
		name:     "node-1",
		gpus:     4,
		server:   serverURL,
		interval: time.Second,

		// The job settings. The job clock is set to an hour, so in the heartbeat tests
		// it never rings and only heartbeats happen. A test about jobs sets its own
		// (short) jobInterval.
		jobInterval: time.Hour,
		jobDuration: 10 * time.Second,
		failRate:    0, // every pretend job succeeds, unless a test says otherwise
	}
}

// ---------------------------------------------------------------------------
// Settings: parseFlags and run's argument handling.
// ---------------------------------------------------------------------------

// TestParseFlagsValid: good settings are read into the config.
func TestParseFlagsValid(t *testing.T) {
	var errOut bytes.Buffer

	cfg, err := parseFlags([]string{"--name", "node-7", "--gpus", "8",
		"--server", "http://example:9000", "--interval", "30s"}, &errOut)

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if cfg.name != "node-7" || cfg.gpus != 8 || cfg.server != "http://example:9000" || cfg.interval != 30*time.Second {
		t.Errorf("settings were not read correctly: %+v", cfg)
	}
}

// TestParseFlagsDefaults: only --name is required, and the rest have defaults.
func TestParseFlagsDefaults(t *testing.T) {
	var errOut bytes.Buffer

	cfg, err := parseFlags([]string{"--name", "node-1"}, &errOut)

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if cfg.gpus != 0 {
		t.Errorf("expected default 0 GPUs, got %d", cfg.gpus)
	}
	if cfg.server != "http://localhost:8000" {
		t.Errorf("expected the default server, got %q", cfg.server)
	}
	if cfg.interval != 5*time.Second {
		t.Errorf("expected the default interval 5s, got %s", cfg.interval)
	}
}

// TestParseFlagsInvalid: bad settings are refused with a clear message.
func TestParseFlagsInvalid(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string // text the error must contain
	}{
		{"no name", []string{}, "--name is required"},
		{"empty name", []string{"--name", ""}, "--name is required"},
		{"negative gpus", []string{"--name", "n", "--gpus", "-1"}, "--gpus must not be negative"},
		{"zero interval", []string{"--name", "n", "--interval", "0s"}, "--interval must be greater than zero"},
		{"negative interval", []string{"--name", "n", "--interval", "-5s"}, "--interval must be greater than zero"},
		{"interval is not a time", []string{"--name", "n", "--interval", "soon"}, "interval"},
		{"gpus is not a number", []string{"--name", "n", "--gpus", "four"}, "gpus"},
		{"unknown flag", []string{"--name", "n", "--colour", "red"}, "colour"},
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

// TestRunBadSettings: wrong settings make run fail with code 1, say why on stderr,
// and write nothing on stdout.
func TestRunBadSettings(t *testing.T) {
	var out, errOut bytes.Buffer

	code := run(stopped(), []string{"--gpus", "4"}, &out, &errOut) // no --name

	if code != 1 {
		t.Errorf("expected exit code 1, got %d", code)
	}
	if !strings.Contains(errOut.String(), "--name is required") {
		t.Errorf("expected the reason on stderr, got %q", errOut.String())
	}
	if out.String() != "" {
		t.Errorf("an error must not write to stdout, got %q", out.String())
	}
}

// TestRunHelp: --help is not a failure. It prints the usage and exits with 0.
func TestRunHelp(t *testing.T) {
	var out, errOut bytes.Buffer

	code := run(stopped(), []string{"--help"}, &out, &errOut)

	if code != 0 {
		t.Errorf("expected exit code 0, got %d", code)
	}
	if !strings.Contains(errOut.String(), "-name") {
		t.Errorf("expected the usage text, got %q", errOut.String())
	}
}

// ---------------------------------------------------------------------------
// register: telling the server "this machine exists".
// ---------------------------------------------------------------------------

// TestRegisterNewNode: the first registration puts the node on the board with
// the right GPU count, and the server marks it Ready.
func TestRegisterNewNode(t *testing.T) {
	srv, board := startServer(t)
	var out bytes.Buffer

	err := register(testConfig(srv.URL), &out)

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if !strings.Contains(out.String(), "registered node") {
		t.Errorf("expected a 'registered' message, got %q", out.String())
	}
	node, found := board.GetNode("node-1")
	if !found {
		t.Fatal("the node is not on the board")
	}
	if node.Spec.GPUs != 4 {
		t.Errorf("expected 4 GPUs on the board, got %d", node.Spec.GPUs)
	}
	if node.Status.Phase != "Ready" {
		t.Errorf("expected Ready, got %q", node.Status.Phase)
	}
}

// TestRegisterAlreadyRegistered: registering again (the agent was restarted) is
// NOT an error. It carries on, and the node on the board is left alone.
func TestRegisterAlreadyRegistered(t *testing.T) {
	srv, board := startServer(t)
	var out bytes.Buffer
	register(testConfig(srv.URL), &out) // first time

	out.Reset()
	err := register(testConfig(srv.URL), &out) // second time

	if err != nil {
		t.Fatalf("a restart must not be an error, got %v", err)
	}
	if !strings.Contains(out.String(), "already registered") {
		t.Errorf("expected an 'already registered' message, got %q", out.String())
	}
	if got := len(board.ListNodes()); got != 1 {
		t.Errorf("expected exactly 1 node on the board, got %d", got)
	}
}

// TestRegisterServerDown: no server means a clear error, not a crash or a hang.
func TestRegisterServerDown(t *testing.T) {
	var out bytes.Buffer

	err := register(testConfig(deadServerURL()), &out)

	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "cannot reach server") {
		t.Errorf("expected 'cannot reach server', got %q", err)
	}
}

// TestRegisterUnexpectedReply: a reply the agent did not plan for (a 500) is an
// error that shows the status code and the server's text.
func TestRegisterUnexpectedReply(t *testing.T) {
	srv := startBrokenServer(t)
	var out bytes.Buffer

	err := register(testConfig(srv.URL), &out)

	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "500") || !strings.Contains(err.Error(), "boom") {
		t.Errorf("expected the status and the server's text, got %q", err)
	}
}

// TestRegisterRejectedByServer: the server says no (400) when the form is wrong.
// A name the server refuses must come back as an error, not be treated as done.
func TestRegisterRejectedByServer(t *testing.T) {
	srv, board := startServer(t)
	cfg := testConfig(srv.URL)
	cfg.name = "" // the server requires a name
	var out bytes.Buffer

	err := register(cfg, &out)

	if err == nil {
		t.Fatal("expected an error for a rejected form")
	}
	if !strings.Contains(err.Error(), "400") {
		t.Errorf("expected the 400 status in the error, got %q", err)
	}
	if len(board.ListNodes()) != 0 {
		t.Error("a rejected form must not create a node")
	}
}

// ---------------------------------------------------------------------------
// heartbeat: telling the server "I'm alive".
// ---------------------------------------------------------------------------

// TestHeartbeatUpdatesLastSeen: the server writes ITS clock's time on the node.
// The test moves a fake clock from 10:00 to 10:05 and checks the board.
func TestHeartbeatUpdatesLastSeen(t *testing.T) {
	now := moment(10, 0)
	srv, board := startServerWithClock(t, func() time.Time { return now })
	var out bytes.Buffer
	register(testConfig(srv.URL), &out) // registered at 10:00

	now = moment(10, 5) // five minutes pass
	err := heartbeat(testConfig(srv.URL), &out)

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if !strings.Contains(out.String(), "heartbeat sent") {
		t.Errorf("expected a 'heartbeat sent' message, got %q", out.String())
	}
	node, _ := board.GetNode("node-1")
	if !node.Status.LastHeartbeat.Equal(moment(10, 5)) {
		t.Errorf("expected last-seen 10:05, got %v", node.Status.LastHeartbeat)
	}
}

// TestHeartbeatUnknownNode: the server does not know this node (never registered,
// deleted, or the server restarted). The agent must report errNodeGone, so the
// caller can register again.
func TestHeartbeatUnknownNode(t *testing.T) {
	srv, board := startServer(t)
	var out bytes.Buffer

	err := heartbeat(testConfig(srv.URL), &out)

	if !errors.Is(err, errNodeGone) {
		t.Fatalf("expected errNodeGone, got %v", err)
	}
	if len(board.ListNodes()) != 0 {
		t.Error("a heartbeat must not create the node")
	}
}

// TestHeartbeatServerDown: no server means a clear error.
func TestHeartbeatServerDown(t *testing.T) {
	var out bytes.Buffer

	err := heartbeat(testConfig(deadServerURL()), &out)

	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "cannot reach server") {
		t.Errorf("expected 'cannot reach server', got %q", err)
	}
	// A dead server is NOT "node gone": the two need different reactions.
	if errors.Is(err, errNodeGone) {
		t.Error("an unreachable server must not look like a forgotten node")
	}
}

// TestHeartbeatUnexpectedReply: a 500 is an error that is NOT "node gone".
func TestHeartbeatUnexpectedReply(t *testing.T) {
	srv := startBrokenServer(t)
	var out bytes.Buffer

	err := heartbeat(testConfig(srv.URL), &out)

	if err == nil {
		t.Fatal("expected an error")
	}
	if errors.Is(err, errNodeGone) {
		t.Error("a 500 must not look like a forgotten node")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("expected the status in the error, got %q", err)
	}
}

// TestHeartbeatNameWithSlash: a node name containing "/" must be sent as ONE
// name. The agent escapes it, so it reaches the right node.
func TestHeartbeatNameWithSlash(t *testing.T) {
	now := moment(10, 0)
	srv, board := startServerWithClock(t, func() time.Time { return now })
	cfg := testConfig(srv.URL)
	cfg.name = "rack-1/node-1"
	var out bytes.Buffer
	register(cfg, &out)

	now = moment(10, 5)
	err := heartbeat(cfg, &out)

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	node, found := board.GetNode("rack-1/node-1")
	if !found {
		t.Fatal("the node is not on the board")
	}
	if !node.Status.LastHeartbeat.Equal(moment(10, 5)) {
		t.Errorf("expected last-seen 10:05, got %v", node.Status.LastHeartbeat)
	}
}

// TestHeartbeatBringsNotReadyNodeBack: a node the controller marked NotReady is
// Ready again as soon as its agent heartbeats.
func TestHeartbeatBringsNotReadyNodeBack(t *testing.T) {
	srv, board := startServer(t)
	var out bytes.Buffer
	register(testConfig(srv.URL), &out)
	board.UpdateNodeStatus("node-1", api.NodeStatus{Phase: "NotReady"})

	err := heartbeat(testConfig(srv.URL), &out)

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	node, _ := board.GetNode("node-1")
	if node.Status.Phase != "Ready" {
		t.Errorf("expected Ready again, got %q", node.Status.Phase)
	}
}

// ---------------------------------------------------------------------------
// run: the whole agent, start to finish.
// ---------------------------------------------------------------------------

// TestRunRegistersAndSendsHeartbeat: starting the agent registers the node and
// sends a heartbeat, and exits with 0.
func TestRunRegistersAndSendsHeartbeat(t *testing.T) {
	srv, board := startServer(t)
	var out, errOut bytes.Buffer

	code := run(stopped(), []string{"--name", "node-1", "--gpus", "4", "--server", srv.URL}, &out, &errOut)

	if code != 0 {
		t.Fatalf("expected exit code 0, got %d (stderr: %q)", code, errOut.String())
	}
	for _, want := range []string{"agent starting", "registered node", "heartbeat sent"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("expected the output to contain %q, got %q", want, out.String())
		}
	}
	if _, found := board.GetNode("node-1"); !found {
		t.Error("the node is not on the board")
	}
}

// TestRunTwiceIsFine: starting the agent a second time (a restart) works, and
// there is still only one node.
func TestRunTwiceIsFine(t *testing.T) {
	srv, board := startServer(t)
	args := []string{"--name", "node-1", "--gpus", "4", "--server", srv.URL}
	var out, errOut bytes.Buffer
	run(stopped(), args, &out, &errOut)

	out.Reset()
	code := run(stopped(), args, &out, &errOut)

	if code != 0 {
		t.Fatalf("a restart must work, got exit code %d (stderr: %q)", code, errOut.String())
	}
	expectOutput := "already registered"
	if !strings.Contains(out.String(), expectOutput) {
		t.Errorf("expected %q, got %q", expectOutput, out.String())
	}
	if got := len(board.ListNodes()); got != 1 {
		t.Errorf("expected 1 node, got %d", got)
	}
}

// TestRunServerDown: with no server the agent does NOT give up and exit 1. It
// warns that it cannot reach the server and waits. Here the stop sign is already
// up, so after the first failed attempt it stops (exit 0) without registering.
func TestRunServerDown(t *testing.T) {
	var out, errOut bytes.Buffer

	code := run(stopped(), []string{"--name", "node-1", "--server", deadServerURL()}, &out, &errOut)

	if code != 0 {
		t.Errorf("expected exit code 0 (stopped by the user), got %d", code)
	}
	if !strings.Contains(errOut.String(), "cannot reach server") {
		t.Errorf("expected 'cannot reach server' on stderr, got %q", errOut.String())
	}
	if !strings.Contains(errOut.String(), "trying again") {
		t.Errorf("expected a 'trying again' message, got %q", errOut.String())
	}
	if !strings.Contains(out.String(), "agent stopped") {
		t.Errorf("expected 'agent stopped', got %q", out.String())
	}
	if strings.Contains(out.String(), "heartbeat sent") {
		t.Errorf("no heartbeat can be sent before registering, got %q", out.String())
	}
}

// ---------------------------------------------------------------------------
// The loop: sending a heartbeat every few seconds until told to stop.
//
// "Told to stop" is a context (the stop sign). In real use Ctrl+C raises it. In
// a test we raise it ourselves, by calling cancel().
// ---------------------------------------------------------------------------

// stopped returns a stop sign that is ALREADY raised. Passing it to run makes the
// agent register, send its first heartbeat, and then leave the loop at once,
// instead of running until Ctrl+C.
func stopped() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// startCountingServer is a real server that also counts how many heartbeats it
// receives. The counter is atomic because the server handles requests on its own
// goroutines while the test reads it.
func startCountingServer(t *testing.T) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var beats atomic.Int64
	real := server.New(store.NewMemoryStore())

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/heartbeat") {
			beats.Add(1)
		}
		real.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &beats
}

// runLoopFor starts agentLoop in the background, lets it run for the given
// time, then raises the stop sign. It returns what the loop printed, and whether
// the loop actually returned (it must, once told to stop).
func runLoopFor(t *testing.T, cfg config, howLong time.Duration) (out, errOut string, returned bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var outBuf, errBuf bytes.Buffer
	done := make(chan struct{}) // closed when the loop returns

	go func() {
		agentLoop(ctx, cfg, newWorker(cfg), &outBuf, &errBuf)
		close(done)
	}()

	time.Sleep(howLong)
	cancel() // raise the stop sign

	select {
	case <-done:
		// Reading the buffers is safe now: the loop has finished writing.
		return outBuf.String(), errBuf.String(), true
	case <-time.After(2 * time.Second):
		return "", "", false
	}
}

// TestHeartbeatLoopSendsRepeatedly: with a short interval, many heartbeats are
// sent, one after another.
func TestHeartbeatLoopSendsRepeatedly(t *testing.T) {
	srv, beats := startCountingServer(t)
	cfg := testConfig(srv.URL)
	cfg.interval = 20 * time.Millisecond
	register(cfg, &bytes.Buffer{})

	out, _, returned := runLoopFor(t, cfg, 300*time.Millisecond)

	if !returned {
		t.Fatal("the loop did not stop after it was told to")
	}
	// About 15 are expected. We only demand 3, so a slow computer does not make
	// the test flaky.
	if got := beats.Load(); got < 3 {
		t.Errorf("expected at least 3 heartbeats, got %d", got)
	}
	if !strings.Contains(out, "heartbeat sent") {
		t.Errorf("expected 'heartbeat sent' messages, got %q", out)
	}
}

// TestHeartbeatLoopMovesLastSeenForward: the node's last-seen time on the board
// really does keep moving while the loop runs.
func TestHeartbeatLoopMovesLastSeenForward(t *testing.T) {
	srv, board := startServer(t)
	cfg := testConfig(srv.URL)
	cfg.interval = 20 * time.Millisecond
	register(cfg, &bytes.Buffer{})
	before, _ := board.GetNode("node-1")

	_, _, returned := runLoopFor(t, cfg, 200*time.Millisecond)

	if !returned {
		t.Fatal("the loop did not stop after it was told to")
	}
	after, _ := board.GetNode("node-1")
	if !after.Status.LastHeartbeat.After(before.Status.LastHeartbeat) {
		t.Errorf("last-seen did not move: before %v, after %v",
			before.Status.LastHeartbeat, after.Status.LastHeartbeat)
	}
}

// TestHeartbeatLoopStopsWhenToldTo: even with a LONG interval, raising the stop
// sign ends the loop straight away. (A loop that only checked the stop sign once
// per interval would take a minute to notice Ctrl+C.)
func TestHeartbeatLoopStopsWhenToldTo(t *testing.T) {
	srv, _ := startServer(t)
	cfg := testConfig(srv.URL)
	cfg.interval = time.Hour

	start := time.Now()
	_, _, returned := runLoopFor(t, cfg, 50*time.Millisecond)

	if !returned {
		t.Fatal("the loop did not stop after it was told to")
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("stopping took %s, it should be nearly instant", took)
	}
}

// TestHeartbeatLoopSurvivesServerDown: a server that is not there must not stop
// the agent. It prints a warning at each tick and keeps going.
func TestHeartbeatLoopSurvivesServerDown(t *testing.T) {
	cfg := testConfig(deadServerURL())
	cfg.interval = 20 * time.Millisecond

	_, errOut, returned := runLoopFor(t, cfg, 200*time.Millisecond)

	if !returned {
		t.Fatal("the loop did not stop after it was told to")
	}
	// Several warnings mean the loop kept trying after the first failure.
	if got := strings.Count(errOut, "warning:"); got < 3 {
		t.Errorf("expected at least 3 warnings, got %d: %q", got, errOut)
	}
	if !strings.Contains(errOut, "cannot reach server") {
		t.Errorf("expected the reason in the warning, got %q", errOut)
	}
}

// TestHeartbeatLoopRecoversWhenServerReturns: the agent keeps trying through an
// outage, and heartbeats flow again when the server is back. We simulate the
// outage with a server that answers 500 at first, then works.
func TestHeartbeatLoopRecoversWhenServerReturns(t *testing.T) {
	real := server.New(store.NewMemoryStore())
	var healthy atomic.Bool // false = "down", true = "back"
	var beats atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !healthy.Load() {
			w.WriteHeader(500)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/heartbeat") {
			beats.Add(1)
		}
		real.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	cfg := testConfig(srv.URL)
	cfg.interval = 20 * time.Millisecond
	healthy.Store(true)
	register(cfg, &bytes.Buffer{})
	healthy.Store(false) // the outage starts

	ctx, cancel := context.WithCancel(context.Background())
	var out, errOut bytes.Buffer
	done := make(chan struct{})
	go func() {
		agentLoop(ctx, cfg, newWorker(cfg), &out, &errOut)
		close(done)
	}()

	time.Sleep(100 * time.Millisecond) // the agent fails a few times
	healthy.Store(true)                // the server is back
	time.Sleep(150 * time.Millisecond)
	cancel()
	<-done

	if beats.Load() < 2 {
		t.Errorf("expected heartbeats to flow again after the outage, got %d", beats.Load())
	}
	if !strings.Contains(errOut.String(), "warning:") {
		t.Errorf("expected warnings during the outage, got %q", errOut.String())
	}
}

// TestRunStopsWhenToldTo: run registers, heartbeats once, then stops when the
// stop sign is up, says so, and exits with 0.
func TestRunStopsWhenToldTo(t *testing.T) {
	srv, _ := startServer(t)
	var out, errOut bytes.Buffer

	code := run(stopped(), []string{"--name", "node-1", "--server", srv.URL}, &out, &errOut)

	if code != 0 {
		t.Fatalf("expected exit code 0, got %d (stderr: %q)", code, errOut.String())
	}
	if !strings.Contains(out.String(), "sending a heartbeat every") {
		t.Errorf("expected the 'sending a heartbeat every' line, got %q", out.String())
	}
	if !strings.Contains(out.String(), "agent stopped") {
		t.Errorf("expected 'agent stopped', got %q", out.String())
	}
}

// TestRunKeepsGoingUntilStopped: with a stop sign that goes up later, run keeps
// heartbeating in the meantime, and only then exits with 0.
func TestRunKeepsGoingUntilStopped(t *testing.T) {
	srv, beats := startCountingServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	var out, errOut bytes.Buffer
	finished := make(chan int)

	go func() {
		finished <- run(ctx, []string{"--name", "node-1", "--server", srv.URL, "--interval", "20ms"}, &out, &errOut)
	}()

	time.Sleep(250 * time.Millisecond)
	cancel()

	select {
	case code := <-finished:
		if code != 0 {
			t.Errorf("expected exit code 0, got %d (stderr: %q)", code, errOut.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("run did not return after it was told to stop")
	}
	// 1 heartbeat on startup plus several from the loop.
	if got := beats.Load(); got < 3 {
		t.Errorf("expected at least 3 heartbeats, got %d", got)
	}
}

// ---------------------------------------------------------------------------
// Coping with trouble: waiting for the server, and a server that forgets.
// ---------------------------------------------------------------------------

// startFlakyServer is a real server that can be switched "down" (every request
// gets a 500) and "up" (requests work). It lets a test play out an outage.
// The board behind it is returned so the test can look at, or wipe, it.
func startFlakyServer(t *testing.T) (srv *httptest.Server, board *store.MemoryStore, up *atomic.Bool) {
	t.Helper()
	board = store.NewMemoryStore()
	real := server.New(board)
	up = &atomic.Bool{}
	up.Store(true)

	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up.Load() {
			w.WriteHeader(500)
			return
		}
		real.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, board, up
}

// TestRegisterWithRetryWaitsForServer: the server is down at first and comes up
// later. The agent keeps trying and registers once it can.
func TestRegisterWithRetryWaitsForServer(t *testing.T) {
	srv, board, up := startFlakyServer(t)
	up.Store(false) // the server is down when the agent starts
	cfg := testConfig(srv.URL)
	cfg.interval = 20 * time.Millisecond

	var out, errOut bytes.Buffer
	result := make(chan bool)
	go func() { result <- registerWithRetry(context.Background(), cfg, &out, &errOut) }()

	time.Sleep(120 * time.Millisecond) // the agent fails a few times
	up.Store(true)                     // the server comes up

	select {
	case ok := <-result:
		if !ok {
			t.Fatal("expected registration to succeed once the server was up")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("registerWithRetry did not finish after the server came up")
	}
	if _, found := board.GetNode("node-1"); !found {
		t.Error("the node is not on the board")
	}
	if got := strings.Count(errOut.String(), "trying again"); got < 2 {
		t.Errorf("expected at least 2 'trying again' warnings while waiting, got %d", got)
	}
}

// TestRegisterWithRetryStopsOnCancel: if Ctrl+C is pressed while waiting, it
// returns false straight away, even if the interval is very long.
func TestRegisterWithRetryStopsOnCancel(t *testing.T) {
	cfg := testConfig(deadServerURL())
	cfg.interval = time.Hour // the wait between attempts is an hour...
	ctx, cancel := context.WithCancel(context.Background())
	var out, errOut bytes.Buffer
	result := make(chan bool)
	go func() { result <- registerWithRetry(ctx, cfg, &out, &errOut) }()

	time.Sleep(50 * time.Millisecond)
	cancel() // ...but Ctrl+C is pressed

	select {
	case ok := <-result:
		if ok {
			t.Fatal("registration cannot have succeeded: nothing is listening")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("it kept waiting after Ctrl+C was pressed")
	}
}

// TestRunStopsWhileWaitingForServer: the whole agent, with the server down the
// whole time. It keeps warning, and Ctrl+C ends it cleanly with exit 0.
func TestRunStopsWhileWaitingForServer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out, errOut bytes.Buffer
	finished := make(chan int)
	args := []string{"--name", "node-1", "--server", deadServerURL(), "--interval", "20ms"}
	go func() { finished <- run(ctx, args, &out, &errOut) }()

	time.Sleep(150 * time.Millisecond)
	cancel()

	select {
	case code := <-finished:
		if code != 0 {
			t.Errorf("expected exit code 0, got %d", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("run did not return after Ctrl+C")
	}
	if got := strings.Count(errOut.String(), "trying again"); got < 3 {
		t.Errorf("expected several 'trying again' warnings, got %d: %q", got, errOut.String())
	}
	if !strings.Contains(out.String(), "agent stopped") {
		t.Errorf("expected 'agent stopped', got %q", out.String())
	}
}

// TestRunStartsOnceServerComesUp: the agent starts before the server, then the
// server arrives. The agent registers and goes on to send heartbeats.
func TestRunStartsOnceServerComesUp(t *testing.T) {
	srv, board, up := startFlakyServer(t)
	up.Store(false)
	ctx, cancel := context.WithCancel(context.Background())
	var out, errOut bytes.Buffer
	finished := make(chan int)
	args := []string{"--name", "node-1", "--gpus", "4", "--server", srv.URL, "--interval", "20ms"}
	go func() { finished <- run(ctx, args, &out, &errOut) }()

	time.Sleep(100 * time.Millisecond)
	up.Store(true)
	time.Sleep(200 * time.Millisecond)
	cancel()

	if code := <-finished; code != 0 {
		t.Fatalf("expected exit code 0, got %d (stderr: %q)", code, errOut.String())
	}
	node, found := board.GetNode("node-1")
	if !found {
		t.Fatal("the node was never registered")
	}
	if node.Spec.GPUs != 4 {
		t.Errorf("expected 4 GPUs, got %d", node.Spec.GPUs)
	}
	if !strings.Contains(out.String(), "heartbeat sent") {
		t.Errorf("expected heartbeats after registering, got %q", out.String())
	}
}

// TestBeatQuietWhenAllGood: a normal heartbeat prints nothing to stderr.
func TestBeatQuietWhenAllGood(t *testing.T) {
	srv, _ := startServer(t)
	cfg := testConfig(srv.URL)
	register(cfg, &bytes.Buffer{})
	var out, errOut bytes.Buffer

	beat(cfg, &out, &errOut)

	if errOut.String() != "" {
		t.Errorf("expected no warnings, got %q", errOut.String())
	}
	if !strings.Contains(out.String(), "heartbeat sent") {
		t.Errorf("expected 'heartbeat sent', got %q", out.String())
	}
}

// TestBeatRegistersAgainWhenNodeForgotten: the server lost the node (a restart
// wipes its memory). The next heartbeat gets "node not found", and the agent
// registers again by itself.
func TestBeatRegistersAgainWhenNodeForgotten(t *testing.T) {
	srv, board := startServer(t)
	cfg := testConfig(srv.URL)
	register(cfg, &bytes.Buffer{})
	board.DeleteNode("node-1") // the "restart": the server forgets the node
	var out, errOut bytes.Buffer

	beat(cfg, &out, &errOut)

	if !strings.Contains(errOut.String(), "forgot this node") {
		t.Errorf("expected a 'forgot this node' warning, got %q", errOut.String())
	}
	if !strings.Contains(out.String(), "registered node") {
		t.Errorf("expected the agent to register again, got %q", out.String())
	}
	node, found := board.GetNode("node-1")
	if !found {
		t.Fatal("the node is still missing after the agent should have registered again")
	}
	if node.Spec.GPUs != 4 {
		t.Errorf("expected 4 GPUs, got %d", node.Spec.GPUs)
	}
}

// TestBeatWarnsOnOtherErrors: any other problem (here, a 500) is only a warning.
// The agent must NOT start re-registering, because the node is not forgotten.
func TestBeatWarnsOnOtherErrors(t *testing.T) {
	srv := startBrokenServer(t)
	var out, errOut bytes.Buffer

	beat(testConfig(srv.URL), &out, &errOut)

	if !strings.Contains(errOut.String(), "warning:") || !strings.Contains(errOut.String(), "500") {
		t.Errorf("expected a warning with the status, got %q", errOut.String())
	}
	if strings.Contains(errOut.String(), "forgot this node") {
		t.Errorf("a 500 is not a forgotten node, got %q", errOut.String())
	}
	if strings.Contains(out.String(), "registered") {
		t.Errorf("the agent must not re-register on a 500, got %q", out.String())
	}
}

// TestBeatWarnsWhenServerDown: an unreachable server is only a warning too.
func TestBeatWarnsWhenServerDown(t *testing.T) {
	var out, errOut bytes.Buffer

	beat(testConfig(deadServerURL()), &out, &errOut)

	if !strings.Contains(errOut.String(), "cannot reach server") {
		t.Errorf("expected 'cannot reach server', got %q", errOut.String())
	}
}

// TestLoopRecoversFromServerRestart: the whole story. The agent is running and
// heartbeating. The server "restarts" (its board is wiped). The agent notices on
// its next beat, registers again, and the node is back on the board.
func TestLoopRecoversFromServerRestart(t *testing.T) {
	srv, board := startServer(t)
	cfg := testConfig(srv.URL)
	cfg.interval = 20 * time.Millisecond
	register(cfg, &bytes.Buffer{})

	ctx, cancel := context.WithCancel(context.Background())
	var out, errOut bytes.Buffer
	done := make(chan struct{})
	go func() {
		agentLoop(ctx, cfg, newWorker(cfg), &out, &errOut)
		close(done)
	}()

	time.Sleep(60 * time.Millisecond)
	board.DeleteNode("node-1")         // the server restarts and forgets the node
	time.Sleep(200 * time.Millisecond) // the agent notices and registers again
	cancel()
	<-done

	if _, found := board.GetNode("node-1"); !found {
		t.Error("the agent did not register the node again after the server forgot it")
	}
	if !strings.Contains(errOut.String(), "forgot this node") {
		t.Errorf("expected the 'forgot this node' warning, got %q", errOut.String())
	}
}
