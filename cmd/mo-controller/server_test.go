// This file tests the controller's calls to the server (server.go): reading the jobs and the
// nodes (and the server's time), and writing a node's or a job's status.
package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Reading the jobs
// ---------------------------------------------------------------------------

func TestListJobsReadsTheBoardWithVersions(t *testing.T) {
	srv, board := startBoard(t, nil)
	addJob(board, "a", "Running", "n1") // version 3
	addJob(board, "b", "Pending", "")   // version 1

	jobs, err := listJobs(testConfig(srv.URL))

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(jobs) != 2 || jobs[0].Name != "a" || jobs[0].Version != 3 || jobs[0].Status.Node != "n1" || jobs[1].Version != 1 {
		t.Errorf("expected the two jobs with their versions, got %+v", jobs)
	}
}

func TestListJobsOfAnEmptyBoard(t *testing.T) {
	srv, _ := startBoard(t, nil)

	jobs, err := listJobs(testConfig(srv.URL))

	if err != nil || len(jobs) != 0 {
		t.Errorf("expected no jobs and no error, got %v, %v", jobs, err)
	}
}

func TestListJobsWhenTheServerIsDown(t *testing.T) {
	_, err := listJobs(testConfig(deadServerURL()))

	if err == nil || !strings.Contains(err.Error(), "cannot reach server") {
		t.Errorf("expected 'cannot reach server', got %v", err)
	}
}

func TestListJobsWhenTheServerFails(t *testing.T) {
	_, err := listJobs(testConfig(startBrokenServer(t).URL))

	if err == nil || !strings.Contains(err.Error(), "unexpected reply from server: 500") {
		t.Errorf("expected the 500 in the error, got %v", err)
	}
}

func TestListJobsWhenTheReplyIsNotJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("this is not json"))
	}))
	defer srv.Close()

	_, err := listJobs(testConfig(srv.URL))

	if err == nil || !strings.Contains(err.Error(), "cannot read the job list") {
		t.Errorf("expected 'cannot read the job list', got %v", err)
	}
}

// ---------------------------------------------------------------------------
// Reading the nodes, and the server's time
// ---------------------------------------------------------------------------

func TestListNodesReadsTheBoardWithVersionsAndHeartbeats(t *testing.T) {
	srv, board := startBoard(t, nil)
	beat := time.Now().Add(-5 * time.Second).UTC()
	addNode(board, "n1", "Ready", beat)
	addNode(board, "n2", "NotReady", silent())

	nodes, _, err := listNodes(testConfig(srv.URL))

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(nodes) != 2 || nodes[0].Name != "n1" || nodes[0].Version != 1 || nodes[1].Status.Phase != "NotReady" {
		t.Fatalf("expected the two nodes, got %+v", nodes)
	}
	if !nodes[0].Status.LastHeartbeat.Equal(beat) {
		t.Errorf("the last heartbeat must come through, expected %v, got %v", beat, nodes[0].Status.LastHeartbeat)
	}
}

func TestListNodesOfAnEmptyBoard(t *testing.T) {
	srv, _ := startBoard(t, nil)

	nodes, _, err := listNodes(testConfig(srv.URL))

	if err != nil || len(nodes) != 0 {
		t.Errorf("expected no nodes and no error, got %v, %v", nodes, err)
	}
}

func TestListNodesWhenTheServerIsDown(t *testing.T) {
	_, _, err := listNodes(testConfig(deadServerURL()))

	if err == nil || !strings.Contains(err.Error(), "cannot reach server") {
		t.Errorf("expected 'cannot reach server', got %v", err)
	}
}

func TestListNodesWhenTheServerFails(t *testing.T) {
	_, _, err := listNodes(testConfig(startBrokenServer(t).URL))

	if err == nil || !strings.Contains(err.Error(), "unexpected reply from server: 500") {
		t.Errorf("expected the 500 in the error, got %v", err)
	}
}

func TestListNodesWhenTheReplyIsNotJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("this is not json"))
	}))
	defer srv.Close()

	_, _, err := listNodes(testConfig(srv.URL))

	if err == nil || !strings.Contains(err.Error(), "cannot read the node list") {
		t.Errorf("expected 'cannot read the node list', got %v", err)
	}
}

// TestListNodesReturnsTheServersTime: "now" comes from the server's Date header, not from
// this machine's clock. A server that says it is the year 2000 gives the year 2000.
func TestListNodesReturnsTheServersTime(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Date", "Sat, 01 Jan 2000 12:00:00 GMT")
		w.Write([]byte("[]"))
	}))
	defer srv.Close()

	_, now, err := listNodes(testConfig(srv.URL))

	want := time.Date(2000, 1, 1, 12, 0, 0, 0, time.UTC)
	if err != nil || !now.Equal(want) {
		t.Errorf("expected the server's time %v, got %v (err %v)", want, now, err)
	}
}

// TestListNodesFallsBackToTheLocalClock: with no Date header, or one that cannot be read, the
// controller uses its own clock rather than failing.
func TestListNodesFallsBackToTheLocalClock(t *testing.T) {
	cases := []struct {
		name   string
		header func(h http.Header)
	}{
		{"no Date header", func(h http.Header) { h["Date"] = nil }}, // nil switches the automatic one off
		{"an unreadable Date header", func(h http.Header) { h.Set("Date", "not a date") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				c.header(w.Header())
				w.Write([]byte("[]"))
			}))
			defer srv.Close()

			_, now, err := listNodes(testConfig(srv.URL))

			if err != nil {
				t.Fatalf("a missing Date header must not be an error, got %v", err)
			}
			if d := time.Since(now); d < -2*time.Second || d > 2*time.Second {
				t.Errorf("expected about the local time, got %v (%v off)", now, d)
			}
		})
	}
}

// TestTheRealServerSendsItsTime: the real server really does stamp a Date, and it agrees with
// the clock (so the whole idea works without any special support on the server).
func TestTheRealServerSendsItsTime(t *testing.T) {
	srv, _ := startBoard(t, nil)

	_, now, err := listNodes(testConfig(srv.URL))

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if d := time.Since(now); d < -2*time.Second || d > 2*time.Second {
		t.Errorf("expected about the real time, got %v (%v off)", now, d)
	}
}

// ---------------------------------------------------------------------------
// Writing a status
// ---------------------------------------------------------------------------

// request is what a fake server saw.
type request struct {
	method, path, contentType, body string
}

// startRecordingServer answers 200 to everything and records the last request.
func startRecordingServer(t *testing.T) (*httptest.Server, *request) {
	t.Helper()
	seen := &request{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*seen = request{r.Method, r.URL.EscapedPath(), r.Header.Get("Content-Type"), string(b)}
	}))
	t.Cleanup(srv.Close)
	return srv, seen
}

func TestMarkNodeNotReadySendsTheRightRequest(t *testing.T) {
	srv, seen := startRecordingServer(t)

	err := markNodeNotReady(testConfig(srv.URL), "node-7", 3)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if seen.method != "PUT" || seen.path != "/nodes/node-7/status" || seen.contentType != "application/json" {
		t.Errorf("wrong request: %s %s (%s)", seen.method, seen.path, seen.contentType)
	}
	for _, want := range []string{`"phase":"NotReady"`, `"version":3`} {
		if !strings.Contains(seen.body, want) {
			t.Errorf("the body must contain %s, got %s", want, seen.body)
		}
	}
}

func TestSendJobBackSendsTheRightRequest(t *testing.T) {
	srv, seen := startRecordingServer(t)

	err := sendJobBack(testConfig(srv.URL), "train-demo", 5)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if seen.method != "PUT" || seen.path != "/jobs/train-demo/status" || seen.contentType != "application/json" {
		t.Errorf("wrong request: %s %s (%s)", seen.method, seen.path, seen.contentType)
	}
	for _, want := range []string{`"phase":"Pending"`, `"version":5`} {
		if !strings.Contains(seen.body, want) {
			t.Errorf("the body must contain %s, got %s", want, seen.body)
		}
	}
	// A job going back to Pending has no node, so no node may be sent.
	if strings.Contains(seen.body, "node") {
		t.Errorf("a job sent back to Pending must not name a node, got %s", seen.body)
	}
}

// TestWritesEscapeTheName: a name with a space or a slash must reach the right thing.
func TestWritesEscapeTheName(t *testing.T) {
	srv, seen := startRecordingServer(t)

	markNodeNotReady(testConfig(srv.URL), "my node/x", 1)
	nodePath := seen.path
	sendJobBack(testConfig(srv.URL), "my job/x", 1)
	jobPath := seen.path

	if nodePath != "/nodes/my%20node%2Fx/status" {
		t.Errorf("the node name was not escaped, path was %q", nodePath)
	}
	if jobPath != "/jobs/my%20job%2Fx/status" {
		t.Errorf("the job name was not escaped, path was %q", jobPath)
	}
}

// TestMarkNodeNotReadyChangesTheBoard: against a real server, the node goes NotReady, its
// spec and its last-seen time are kept, and the version goes up.
func TestMarkNodeNotReadyChangesTheBoard(t *testing.T) {
	srv, board := startBoard(t, nil)
	beat := time.Now().Add(-time.Minute).UTC()
	addNode(board, "n1", "Ready", beat)

	err := markNodeNotReady(testConfig(srv.URL), "n1", 1)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	expectNode(t, board, "n1", "NotReady", 2)
	n, _ := board.GetNode("n1")
	if !n.Status.LastHeartbeat.Equal(beat) {
		t.Errorf("the last-seen time must be kept, expected %v, got %v", beat, n.Status.LastHeartbeat)
	}
	if n.Spec.GPUs != 4 {
		t.Errorf("the spec must not change, got %+v", n.Spec)
	}
}

// TestSendJobBackChangesTheBoard: against a real server, a Running job goes back to Pending
// with no node, the spec is kept, and the version goes up.
func TestSendJobBackChangesTheBoard(t *testing.T) {
	srv, board := startBoard(t, nil)
	addJob(board, "a", "Running", "n1") // version 3

	err := sendJobBack(testConfig(srv.URL), "a", 3)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	expectJob(t, board, "a", "Pending", "", 4)
	j, _ := board.Get("a")
	if j.Spec.Image != "img" || j.Spec.GPUs != 1 {
		t.Errorf("the spec must not change, got %+v", j.Spec)
	}
}

// TestWritesAnswers: each reply from the server becomes the right named answer.
func TestWritesAnswers(t *testing.T) {
	srv, board := startBoard(t, nil)
	cfg := testConfig(srv.URL)
	addNode(board, "n1", "Ready", silent()) // version 1
	addJob(board, "a", "Running", "n1")     // version 3

	staleNode := markNodeNotReady(cfg, "n1", 99)
	missingNode := markNodeNotReady(cfg, "ghost", 1)
	staleJob := sendJobBack(cfg, "a", 99)
	missingJob := sendJobBack(cfg, "ghost", 1)

	for name, c := range map[string]struct{ got, want error }{
		"a stale node version": {staleNode, errChanged},
		"a missing node":       {missingNode, errGone},
		"a stale job version":  {staleJob, errChanged},
		"a missing job":        {missingJob, errGone},
	} {
		if !errors.Is(c.got, c.want) {
			t.Errorf("%s: expected %v, got %v", name, c.want, c.got)
		}
	}
	// None of them changed the board.
	expectNode(t, board, "n1", "Ready", 1)
	expectJob(t, board, "a", "Running", "n1", 3)
}

// TestSendingAFinishedJobBackIsRefused: Succeeded and Failed are the end. If the controller
// ever tried to send a finished job back, the server would say no (422), and the update is a
// named refusal with the reason, not a silent success.
func TestSendingAFinishedJobBackIsRefused(t *testing.T) {
	srv, board := startBoard(t, nil)
	addJob(board, "a", "Succeeded", "n1") // version 4

	err := sendJobBack(testConfig(srv.URL), "a", 4)

	if !errors.Is(err, errRefused) {
		t.Fatalf("expected errRefused, got %v", err)
	}
	if !strings.Contains(err.Error(), "a Succeeded job cannot become Pending") {
		t.Errorf("the reason from the server must be in the error, got %v", err)
	}
	expectJob(t, board, "a", "Succeeded", "n1", 4)
}

// TestABadRequestIsRefused: a 400 is a mistake in our own request too.
func TestABadRequestIsRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		w.Write([]byte(`{"error":"bad"}`))
	}))
	defer srv.Close()

	err := markNodeNotReady(testConfig(srv.URL), "n1", 1)

	if !errors.Is(err, errRefused) || !strings.Contains(err.Error(), "bad") {
		t.Errorf("expected errRefused with the reason, got %v", err)
	}
}

// TestAServerErrorIsAPlainError: a 500 is not one of the named answers, so the caller knows
// it may be worth trying again next round.
func TestAServerErrorIsAPlainError(t *testing.T) {
	err := sendJobBack(testConfig(startBrokenServer(t).URL), "a", 1)

	if err == nil || errors.Is(err, errGone) || errors.Is(err, errChanged) || errors.Is(err, errRefused) {
		t.Fatalf("expected a plain error, got %v", err)
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("the status must be in the error, got %v", err)
	}
}

func TestWritingWhenTheServerIsDown(t *testing.T) {
	cfg := testConfig(deadServerURL())

	for name, err := range map[string]error{
		"markNodeNotReady": markNodeNotReady(cfg, "n1", 1),
		"sendJobBack":      sendJobBack(cfg, "a", 1),
	} {
		if err == nil || !strings.Contains(err.Error(), "cannot reach server") {
			t.Errorf("%s: expected 'cannot reach server', got %v", name, err)
		}
		if errors.Is(err, errGone) || errors.Is(err, errChanged) || errors.Is(err, errRefused) {
			t.Errorf("%s: a network problem must be a plain error, got %v", name, err)
		}
	}
}

// TestTheNamedAnswersAreDistinct: callers react differently to each, so one must never look
// like another.
func TestTheNamedAnswersAreDistinct(t *testing.T) {
	named := []error{errGone, errChanged, errRefused}

	for i, a := range named {
		for j, b := range named {
			if (i == j) != errors.Is(a, b) {
				t.Errorf("%v and %v are confused with each other", a, b)
			}
		}
	}
}

// TestTheStatusBodyHasOnlyAPhaseAndAVersion: nothing else is ever sent.
func TestTheStatusBodyHasOnlyAPhaseAndAVersion(t *testing.T) {
	srv, seen := startRecordingServer(t)

	markNodeNotReady(testConfig(srv.URL), "n1", 2)

	if seen.body != `{"phase":"NotReady","version":2}` {
		t.Errorf("unexpected body: %s", seen.body)
	}
}
