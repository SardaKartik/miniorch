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
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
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
	return config{name: "node-1", gpus: 4, server: serverURL, interval: time.Second}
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

	code := run([]string{"--gpus", "4"}, &out, &errOut) // no --name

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

	code := run([]string{"--help"}, &out, &errOut)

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

	code := run([]string{"--name", "node-1", "--gpus", "4", "--server", srv.URL}, &out, &errOut)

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
	run(args, &out, &errOut)

	out.Reset()
	code := run(args, &out, &errOut)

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

// TestRunServerDown: with no server, run fails with code 1 and says why on stderr.
func TestRunServerDown(t *testing.T) {
	var out, errOut bytes.Buffer

	code := run([]string{"--name", "node-1", "--server", deadServerURL()}, &out, &errOut)

	if code != 1 {
		t.Errorf("expected exit code 1, got %d", code)
	}
	if !strings.Contains(errOut.String(), "cannot reach server") {
		t.Errorf("expected 'cannot reach server' on stderr, got %q", errOut.String())
	}
}
