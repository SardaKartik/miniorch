package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SardaKartik/miniorch/internal/api"
	"github.com/SardaKartik/miniorch/internal/scheduler"
	"github.com/SardaKartik/miniorch/internal/server"
	"github.com/SardaKartik/miniorch/internal/store"
)

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// startServer starts a real mo-server on a throwaway port. The board behind it
// is returned so a test can put things on it and look at the result.
func startServer(t *testing.T) (*httptest.Server, *store.MemoryStore) {
	t.Helper()
	board := store.NewMemoryStore()
	srv := httptest.NewServer(server.New(board))
	t.Cleanup(srv.Close)
	return srv, board
}

// startWrappedServer is a real server with a hook in front of it. The hook sees
// every request first and returns true if it has answered it itself.
func startWrappedServer(t *testing.T, hook func(w http.ResponseWriter, r *http.Request) bool) (*httptest.Server, *store.MemoryStore) {
	t.Helper()
	board := store.NewMemoryStore()
	real := server.New(board)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hook(w, r) {
			return
		}
		real.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, board
}

// startBrokenServer answers 500 to everything.
func startBrokenServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// deadServerURL is an address where nothing is listening: a server that was
// started and then closed.
func deadServerURL() string {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	return url
}

func testConfig(url string) config {
	return config{server: url, interval: 20 * time.Millisecond}
}

func addNode(board *store.MemoryStore, name string, gpus int) {
	board.CreateNode(api.Node{
		Name:   name,
		Spec:   api.NodeSpec{GPUs: gpus},
		Status: api.NodeStatus{Phase: "Ready"},
	})
}

func addJob(board *store.MemoryStore, name string, gpus, priority int) {
	board.Create(api.Job{
		Name:   name,
		Spec:   api.JobSpec{Image: "img", GPUs: gpus, Priority: priority},
		Status: api.JobStatus{Phase: "Pending"},
	})
}

// stopped returns a stop sign that is already raised.
func stopped() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// ---------------------------------------------------------------------------
// Reading the board
// ---------------------------------------------------------------------------

func TestListJobs(t *testing.T) {
	srv, board := startServer(t)
	addJob(board, "a", 1, 0)
	addJob(board, "b", 2, 0)

	jobs, err := listJobs(testConfig(srv.URL))

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(jobs) != 2 || jobs[0].Name != "a" || jobs[1].Spec.GPUs != 2 {
		t.Errorf("unexpected jobs: %+v", jobs)
	}
}

func TestListJobsEmpty(t *testing.T) {
	srv, _ := startServer(t)

	jobs, err := listJobs(testConfig(srv.URL))

	if err != nil || len(jobs) != 0 {
		t.Errorf("expected no jobs and no error, got %v, %v", jobs, err)
	}
}

func TestListNodes(t *testing.T) {
	srv, board := startServer(t)
	addNode(board, "n1", 4)

	nodes, err := listNodes(testConfig(srv.URL))

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(nodes) != 1 || nodes[0].Spec.GPUs != 4 || nodes[0].Status.Phase != "Ready" {
		t.Errorf("unexpected nodes: %+v", nodes)
	}
}

func TestListServerDown(t *testing.T) {
	cfg := testConfig(deadServerURL())

	if _, err := listJobs(cfg); err == nil || !strings.Contains(err.Error(), "cannot reach server") {
		t.Errorf("listJobs: expected 'cannot reach server', got %v", err)
	}
	if _, err := listNodes(cfg); err == nil || !strings.Contains(err.Error(), "cannot reach server") {
		t.Errorf("listNodes: expected 'cannot reach server', got %v", err)
	}
}

func TestListServer500(t *testing.T) {
	cfg := testConfig(startBrokenServer(t).URL)

	if _, err := listJobs(cfg); err == nil || !strings.Contains(err.Error(), "500") {
		t.Errorf("listJobs: expected the status in the error, got %v", err)
	}
	if _, err := listNodes(cfg); err == nil || !strings.Contains(err.Error(), "500") {
		t.Errorf("listNodes: expected the status in the error, got %v", err)
	}
}

func TestListBadJSON(t *testing.T) {
	srv, _ := startWrappedServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		w.Write([]byte("this is not json"))
		return true
	})
	cfg := testConfig(srv.URL)

	if _, err := listJobs(cfg); err == nil || !strings.Contains(err.Error(), "cannot read") {
		t.Errorf("listJobs: expected 'cannot read', got %v", err)
	}
	if _, err := listNodes(cfg); err == nil || !strings.Contains(err.Error(), "cannot read") {
		t.Errorf("listNodes: expected 'cannot read', got %v", err)
	}
}

// ---------------------------------------------------------------------------
// Writing one decision
// ---------------------------------------------------------------------------

func TestAssignSetsPhaseAndNode(t *testing.T) {
	srv, board := startServer(t)
	addJob(board, "train", 2, 7)

	err := assign(testConfig(srv.URL), scheduler.Assignment{Job: "train", Node: "node-1"})

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, _ := board.Get("train")
	if got.Status.Phase != "Scheduled" || got.Status.Node != "node-1" {
		t.Errorf("expected Scheduled on node-1, got %+v", got.Status)
	}
	// The spec belongs to the user and must be left alone.
	if got.Spec.GPUs != 2 || got.Spec.Priority != 7 || got.Spec.Image != "img" {
		t.Errorf("the spec was changed: %+v", got.Spec)
	}
}

func TestAssignUnknownJob(t *testing.T) {
	srv, _ := startServer(t)

	err := assign(testConfig(srv.URL), scheduler.Assignment{Job: "ghost", Node: "n1"})

	if !errors.Is(err, errJobGone) {
		t.Errorf("expected errJobGone, got %v", err)
	}
}

func TestAssignServer500(t *testing.T) {
	cfg := testConfig(startBrokenServer(t).URL)

	err := assign(cfg, scheduler.Assignment{Job: "a", Node: "n1"})

	if err == nil || errors.Is(err, errJobGone) || !strings.Contains(err.Error(), "500") {
		t.Errorf("expected a plain error with the status, got %v", err)
	}
}

func TestAssignServerDown(t *testing.T) {
	err := assign(testConfig(deadServerURL()), scheduler.Assignment{Job: "a", Node: "n1"})

	if err == nil || !strings.Contains(err.Error(), "cannot reach server") {
		t.Errorf("expected 'cannot reach server', got %v", err)
	}
}

// A name with a slash or a space must reach the right job, not another route.
func TestAssignEscapesTheName(t *testing.T) {
	var gotPath string
	srv, _ := startWrappedServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		gotPath = r.URL.EscapedPath()
		w.WriteHeader(200)
		return true
	})

	assign(testConfig(srv.URL), scheduler.Assignment{Job: "my job/x", Node: "n1"})

	if gotPath != "/jobs/my%20job%2Fx/status" {
		t.Errorf("name was not escaped, path was %q", gotPath)
	}
}

func TestAssignSendsAPutWithJSON(t *testing.T) {
	var method, contentType, body string
	srv, _ := startWrappedServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		method = r.Method
		contentType = r.Header.Get("Content-Type")
		var buf bytes.Buffer
		buf.ReadFrom(r.Body)
		body = buf.String()
		w.WriteHeader(200)
		return true
	})

	assign(testConfig(srv.URL), scheduler.Assignment{Job: "a", Node: "node-1"})

	if method != "PUT" {
		t.Errorf("expected PUT, got %s", method)
	}
	if contentType != "application/json" {
		t.Errorf("expected a JSON content type, got %q", contentType)
	}
	if !strings.Contains(body, `"phase":"Scheduled"`) || !strings.Contains(body, `"node":"node-1"`) {
		t.Errorf("unexpected body: %s", body)
	}
}

// ---------------------------------------------------------------------------
// One full round
// ---------------------------------------------------------------------------

func TestScheduleOncePlacesAPendingJob(t *testing.T) {
	srv, board := startServer(t)
	addNode(board, "node-1", 4)
	addJob(board, "train", 2, 0)
	var out, errOut bytes.Buffer

	placed, err := scheduleOnce(testConfig(srv.URL), &out, &errOut)

	if err != nil || placed != 1 {
		t.Fatalf("expected 1 placed and no error, got %d, %v", placed, err)
	}
	got, _ := board.Get("train")
	if got.Status.Phase != "Scheduled" || got.Status.Node != "node-1" {
		t.Errorf("job not scheduled: %+v", got.Status)
	}
	if !strings.Contains(out.String(), `scheduled job "train" on node "node-1"`) {
		t.Errorf("expected a log line, got %q", out.String())
	}
	if errOut.String() != "" {
		t.Errorf("expected no warnings, got %q", errOut.String())
	}
}

// Running the round again must not place the same job twice.
func TestScheduleOnceTwiceDoesNothingNew(t *testing.T) {
	srv, board := startServer(t)
	addNode(board, "node-1", 4)
	addJob(board, "train", 2, 0)
	cfg := testConfig(srv.URL)
	var out, errOut bytes.Buffer

	scheduleOnce(cfg, &out, &errOut)
	placed, err := scheduleOnce(cfg, &out, &errOut)

	if err != nil || placed != 0 {
		t.Errorf("the second round should place nothing, got %d, %v", placed, err)
	}
}

// Two jobs that cannot both fit must not be given the same GPUs, even across
// rounds: the second round sees the first job's GPUs as taken.
func TestScheduleOnceRespectsGPUsAcrossRounds(t *testing.T) {
	srv, board := startServer(t)
	addNode(board, "node-1", 4)
	addJob(board, "a", 3, 0)
	cfg := testConfig(srv.URL)
	var out, errOut bytes.Buffer

	scheduleOnce(cfg, &out, &errOut)
	addJob(board, "b", 3, 0) // arrives later; only 1 GPU is left
	placed, _ := scheduleOnce(cfg, &out, &errOut)

	if placed != 0 {
		t.Errorf("only 1 GPU is free, but %d job(s) were placed", placed)
	}
	b, _ := board.Get("b")
	if b.Status.Phase != "Pending" || b.Status.Node != "" {
		t.Errorf("b must stay Pending, got %+v", b.Status)
	}
}

func TestScheduleOnceJobTooBigStaysPending(t *testing.T) {
	srv, board := startServer(t)
	addNode(board, "node-1", 2)
	addJob(board, "huge", 8, 0)
	var out, errOut bytes.Buffer

	placed, err := scheduleOnce(testConfig(srv.URL), &out, &errOut)

	if err != nil || placed != 0 {
		t.Errorf("expected nothing placed, got %d, %v", placed, err)
	}
	got, _ := board.Get("huge")
	if got.Status.Phase != "Pending" {
		t.Errorf("expected Pending, got %q", got.Status.Phase)
	}
}

func TestScheduleOnceNoNodes(t *testing.T) {
	srv, board := startServer(t)
	addJob(board, "a", 1, 0)
	var out, errOut bytes.Buffer

	placed, err := scheduleOnce(testConfig(srv.URL), &out, &errOut)

	if err != nil || placed != 0 {
		t.Errorf("expected nothing placed, got %d, %v", placed, err)
	}
}

func TestScheduleOnceNotReadyNodeIsNotUsed(t *testing.T) {
	srv, board := startServer(t)
	addNode(board, "node-1", 4)
	board.UpdateNodeStatus("node-1", api.NodeStatus{Phase: "NotReady"})
	addJob(board, "a", 1, 0)
	var out, errOut bytes.Buffer

	placed, _ := scheduleOnce(testConfig(srv.URL), &out, &errOut)

	if placed != 0 {
		t.Errorf("a NotReady node must not get jobs, but %d were placed", placed)
	}
}

func TestScheduleOncePriorityWins(t *testing.T) {
	srv, board := startServer(t)
	addNode(board, "node-1", 2)
	addJob(board, "low", 2, 1)
	addJob(board, "high", 2, 9)
	var out, errOut bytes.Buffer

	scheduleOnce(testConfig(srv.URL), &out, &errOut)

	high, _ := board.Get("high")
	low, _ := board.Get("low")
	if high.Status.Phase != "Scheduled" || low.Status.Phase != "Pending" {
		t.Errorf("high should win the GPUs: high=%q low=%q", high.Status.Phase, low.Status.Phase)
	}
}

func TestScheduleOnceServerDown(t *testing.T) {
	var out, errOut bytes.Buffer

	placed, err := scheduleOnce(testConfig(deadServerURL()), &out, &errOut)

	if err == nil || placed != 0 {
		t.Errorf("expected an error and nothing placed, got %d, %v", placed, err)
	}
}

// The job is deleted between the scheduler reading the board and writing to it.
// That is only a warning, and the other jobs are still scheduled.
func TestScheduleOnceJobDeletedMidRound(t *testing.T) {
	var board *store.MemoryStore
	srv, b := startWrappedServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "PUT" && strings.Contains(r.URL.Path, "/jobs/a/") {
			board.Delete("a") // vanishes just before the write arrives
		}
		return false
	})
	board = b
	addNode(board, "node-1", 4)
	addJob(board, "a", 1, 9)
	addJob(board, "b", 1, 1)
	var out, errOut bytes.Buffer

	placed, err := scheduleOnce(testConfig(srv.URL), &out, &errOut)

	if err != nil {
		t.Fatalf("a deleted job must not fail the round: %v", err)
	}
	if placed != 1 {
		t.Errorf("expected only b placed, got %d", placed)
	}
	if !strings.Contains(errOut.String(), "was deleted") {
		t.Errorf("expected a 'was deleted' warning, got %q", errOut.String())
	}
	got, _ := board.Get("b")
	if got.Status.Phase != "Scheduled" {
		t.Errorf("b should still be scheduled, got %q", got.Status.Phase)
	}
}

// One failed write must not stop the others.
func TestScheduleOnceOneFailedWriteDoesNotStopTheRest(t *testing.T) {
	srv, board := startWrappedServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "PUT" && strings.Contains(r.URL.Path, "/jobs/a/") {
			w.WriteHeader(500)
			return true
		}
		return false
	})
	addNode(board, "node-1", 4)
	addJob(board, "a", 1, 9)
	addJob(board, "b", 1, 1)
	var out, errOut bytes.Buffer

	placed, err := scheduleOnce(testConfig(srv.URL), &out, &errOut)

	if err != nil || placed != 1 {
		t.Fatalf("expected 1 placed and no error, got %d, %v", placed, err)
	}
	if !strings.Contains(errOut.String(), `cannot schedule job "a"`) {
		t.Errorf("expected a warning about a, got %q", errOut.String())
	}
	b, _ := board.Get("b")
	if b.Status.Phase != "Scheduled" {
		t.Errorf("b should still be scheduled, got %q", b.Status.Phase)
	}
}

// ---------------------------------------------------------------------------
// Settings
// ---------------------------------------------------------------------------

func TestParseFlagsDefaults(t *testing.T) {
	cfg, err := parseFlags(nil, &bytes.Buffer{})

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.server != "http://localhost:8000" || cfg.interval != 2*time.Second {
		t.Errorf("unexpected defaults: %+v", cfg)
	}
}

func TestParseFlagsCustom(t *testing.T) {
	cfg, err := parseFlags([]string{"--server", "http://x:1", "--interval", "500ms"}, &bytes.Buffer{})

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.server != "http://x:1" || cfg.interval != 500*time.Millisecond {
		t.Errorf("unexpected settings: %+v", cfg)
	}
}

func TestParseFlagsRejectsBadInterval(t *testing.T) {
	for _, v := range []string{"0s", "-1s"} {
		if _, err := parseFlags([]string{"--interval", v}, &bytes.Buffer{}); err == nil {
			t.Errorf("--interval %s should be rejected", v)
		}
	}
}

func TestParseFlagsRejectsUnknownFlag(t *testing.T) {
	if _, err := parseFlags([]string{"--nope"}, &bytes.Buffer{}); err == nil {
		t.Error("an unknown flag should be an error")
	}
}

// ---------------------------------------------------------------------------
// The loop and the whole program
// ---------------------------------------------------------------------------

// runLoopFor runs scheduleLoop in the background for the given time, then raises
// the stop sign. It reports whether the loop actually returned.
func runLoopFor(t *testing.T, cfg config, howLong time.Duration, during func()) (out, errOut string, returned bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var outBuf, errBuf bytes.Buffer
	done := make(chan struct{})
	go func() {
		scheduleLoop(ctx, cfg, &outBuf, &errBuf)
		close(done)
	}()

	if during != nil {
		time.Sleep(howLong / 2)
		during()
		time.Sleep(howLong / 2)
	} else {
		time.Sleep(howLong)
	}
	cancel()

	select {
	case <-done:
		return outBuf.String(), errBuf.String(), true
	case <-time.After(2 * time.Second):
		return "", "", false
	}
}

// A job created while the scheduler is already running is picked up on a later
// round: this is the whole point of the loop.
func TestScheduleLoopPicksUpNewJobs(t *testing.T) {
	srv, board := startServer(t)
	addNode(board, "node-1", 4)

	_, _, returned := runLoopFor(t, testConfig(srv.URL), 400*time.Millisecond, func() {
		addJob(board, "late", 1, 0)
	})

	if !returned {
		t.Fatal("the loop did not stop when told to")
	}
	got, _ := board.Get("late")
	if got.Status.Phase != "Scheduled" || got.Status.Node != "node-1" {
		t.Errorf("the late job was not scheduled: %+v", got.Status)
	}
}

// A new node arriving later lets a job that did not fit before run.
func TestScheduleLoopUsesNodeThatArrivesLater(t *testing.T) {
	srv, board := startServer(t)
	addJob(board, "waiting", 2, 0)

	_, _, returned := runLoopFor(t, testConfig(srv.URL), 400*time.Millisecond, func() {
		addNode(board, "node-1", 4)
	})

	if !returned {
		t.Fatal("the loop did not stop when told to")
	}
	got, _ := board.Get("waiting")
	if got.Status.Phase != "Scheduled" {
		t.Errorf("the waiting job should be scheduled once a node exists, got %q", got.Status.Phase)
	}
}

func TestScheduleLoopSurvivesServerDown(t *testing.T) {
	_, errOut, returned := runLoopFor(t, testConfig(deadServerURL()), 250*time.Millisecond, nil)

	if !returned {
		t.Fatal("the loop did not stop when told to")
	}
	if got := strings.Count(errOut, "warning:"); got < 3 {
		t.Errorf("expected several warnings (it keeps trying), got %d: %q", got, errOut)
	}
}

// Even with a long interval, Ctrl+C ends the loop at once.
func TestScheduleLoopStopsPromptly(t *testing.T) {
	srv, _ := startServer(t)
	cfg := config{server: srv.URL, interval: time.Hour}
	start := time.Now()

	_, _, returned := runLoopFor(t, cfg, 50*time.Millisecond, nil)

	if !returned {
		t.Fatal("the loop did not stop when told to")
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("stopping took %s, it should be nearly instant", took)
	}
}

func TestRunStopsWhenToldTo(t *testing.T) {
	srv, board := startServer(t)
	addNode(board, "node-1", 4)
	addJob(board, "a", 1, 0)
	var out, errOut bytes.Buffer

	code := run(stopped(), []string{"--server", srv.URL}, &out, &errOut)

	if code != 0 {
		t.Fatalf("expected exit code 0, got %d (stderr: %q)", code, errOut.String())
	}
	for _, want := range []string{"scheduler starting", `scheduled job "a"`, "scheduler stopped"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("expected %q in the output, got %q", want, out.String())
		}
	}
}

func TestRunBadFlag(t *testing.T) {
	var out, errOut bytes.Buffer

	code := run(stopped(), []string{"--interval", "0s"}, &out, &errOut)

	if code != 1 {
		t.Errorf("expected exit code 1, got %d", code)
	}
	if !strings.Contains(errOut.String(), "error:") {
		t.Errorf("expected an error message, got %q", errOut.String())
	}
}

func TestRunHelpIsNotAFailure(t *testing.T) {
	var out, errOut bytes.Buffer

	code := run(stopped(), []string{"-h"}, &out, &errOut)

	if code != 0 {
		t.Errorf("expected exit code 0 for --help, got %d", code)
	}
	if !strings.Contains(errOut.String(), "interval") {
		t.Errorf("expected the usage text, got %q", errOut.String())
	}
}

func TestRunServerDownStillStopsCleanly(t *testing.T) {
	var out, errOut bytes.Buffer

	code := run(stopped(), []string{"--server", deadServerURL()}, &out, &errOut)

	if code != 0 {
		t.Errorf("expected exit code 0, got %d", code)
	}
	if !strings.Contains(errOut.String(), "warning:") {
		t.Errorf("expected a warning, got %q", errOut.String())
	}
	if !strings.Contains(out.String(), "scheduler stopped") {
		t.Errorf("expected 'scheduler stopped', got %q", out.String())
	}
}

// ---------------------------------------------------------------------------
// Versions: the scheduler sends the version it read, and survives a conflict.
// ---------------------------------------------------------------------------

// TestAssignSendsTheVersion: the version in the decision goes to the server in
// the request body, next to the phase and the node.
func TestAssignSendsTheVersion(t *testing.T) {
	var body string
	srv, _ := startWrappedServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		var buf bytes.Buffer
		buf.ReadFrom(r.Body)
		body = buf.String()
		w.WriteHeader(200)
		return true
	})

	assign(testConfig(srv.URL), scheduler.Assignment{Job: "a", Node: "node-1", Version: 3})

	if !strings.Contains(body, `"version":3`) {
		t.Errorf("the body must carry the version, got %s", body)
	}
	if !strings.Contains(body, `"phase":"Scheduled"`) || !strings.Contains(body, `"node":"node-1"`) {
		t.Errorf("the phase and node must still be there, got %s", body)
	}
}

// TestAssignWithMatchingVersionWorks: the job is at version 1 and the decision
// was made from version 1.
func TestAssignWithMatchingVersionWorks(t *testing.T) {
	srv, board := startServer(t)
	addJob(board, "train", 1, 0) // version 1

	err := assign(testConfig(srv.URL), scheduler.Assignment{Job: "train", Node: "node-1", Version: 1})

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got, _ := board.Get("train")
	if got.Status.Node != "node-1" || got.Version != 2 {
		t.Errorf("expected node-1 at version 2, got %+v", got)
	}
}

// TestAssignWithStaleVersionIsAConflict: the job moved on after the scheduler read
// it. The write is refused, the error says so, and the board is not changed.
func TestAssignWithStaleVersionIsAConflict(t *testing.T) {
	srv, board := startServer(t)
	addJob(board, "train", 1, 0)                                    // version 1
	board.UpdateJobStatus("train", api.JobStatus{Phase: "Pending"}) // version 2, looks the same

	err := assign(testConfig(srv.URL), scheduler.Assignment{Job: "train", Node: "node-1", Version: 1})

	if !errors.Is(err, errJobChanged) {
		t.Fatalf("expected errJobChanged, got %v", err)
	}
	got, _ := board.Get("train")
	if got.Status.Node != "" || got.Version != 2 {
		t.Errorf("a refused write must change nothing, got %+v", got)
	}
}

// TestAssignConflictIsNotMistakenForGone: 409 and 404 are different answers.
func TestAssignConflictIsNotMistakenForGone(t *testing.T) {
	srv, board := startServer(t)
	addJob(board, "train", 1, 0)

	gone := assign(testConfig(srv.URL), scheduler.Assignment{Job: "ghost", Node: "n", Version: 1})
	board.UpdateJobStatus("train", api.JobStatus{Phase: "Pending"})
	changed := assign(testConfig(srv.URL), scheduler.Assignment{Job: "train", Node: "n", Version: 1})

	if !errors.Is(gone, errJobGone) || errors.Is(gone, errJobChanged) {
		t.Errorf("a missing job must be errJobGone only, got %v", gone)
	}
	if !errors.Is(changed, errJobChanged) || errors.Is(changed, errJobGone) {
		t.Errorf("a changed job must be errJobChanged only, got %v", changed)
	}
}

// TestRoundWithRealVersionsStillPlacesJobs: a normal round reads the real versions
// from the server and sends them back, and the server accepts them.
func TestRoundWithRealVersionsStillPlacesJobs(t *testing.T) {
	srv, board := startServer(t)
	addNode(board, "node-1", 4)
	addJob(board, "a", 1, 0)
	board.UpdateJobStatus("a", api.JobStatus{Phase: "Pending"}) // version 2, so a real number is needed
	var out, errOut bytes.Buffer

	placed, err := scheduleOnce(testConfig(srv.URL), &out, &errOut)

	if err != nil || placed != 1 {
		t.Fatalf("expected 1 placed, got %d, %v (warnings: %q)", placed, err, errOut.String())
	}
	got, _ := board.Get("a")
	if got.Status.Node != "node-1" || got.Version != 3 {
		t.Errorf("expected node-1 at version 3, got %+v", got)
	}
}

// TestScheduleOnceSkipsAJobThatChangedMidRound: between the scheduler reading the
// board and writing to it, someone puts job "a" through a change that leaves it
// looking exactly the same (Pending, no node) but at a new version. The old phase
// check could not notice this; the version does. "a" is skipped with a warning, "b"
// is still placed, and the round is not an error.
func TestScheduleOnceSkipsAJobThatChangedMidRound(t *testing.T) {
	var board *store.MemoryStore
	changed := false
	srv, b := startWrappedServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "PUT" && strings.Contains(r.URL.Path, "/jobs/a/") && !changed {
			changed = true
			board.UpdateJobStatus("a", api.JobStatus{Phase: "Pending"}) // version 1 -> 2
		}
		return false
	})
	board = b
	addNode(board, "node-1", 4)
	addJob(board, "a", 1, 9)
	addJob(board, "b", 1, 1)
	var out, errOut bytes.Buffer

	placed, err := scheduleOnce(testConfig(srv.URL), &out, &errOut)

	if err != nil {
		t.Fatalf("a conflict must not fail the round: %v", err)
	}
	if placed != 1 {
		t.Errorf("expected only b placed, got %d", placed)
	}
	if !strings.Contains(errOut.String(), `job "a" changed since it was read`) {
		t.Errorf("expected a 'changed' warning for a, got %q", errOut.String())
	}
	if strings.Contains(errOut.String(), "cannot schedule") {
		t.Errorf("a conflict is not a failure, got %q", errOut.String())
	}
	a, _ := board.Get("a")
	if a.Status.Node != "" || a.Status.Phase != "Pending" {
		t.Errorf("a must be left alone, got %+v", a.Status)
	}
	if b2, _ := board.Get("b"); b2.Status.Phase != "Scheduled" {
		t.Errorf("b should still be scheduled, got %q", b2.Status.Phase)
	}
}

// TestSkippedJobIsPlacedOnTheNextRound: the skip is only for this round. The next
// round reads the new version and places the job.
func TestSkippedJobIsPlacedOnTheNextRound(t *testing.T) {
	var board *store.MemoryStore
	changed := false
	srv, b := startWrappedServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "PUT" && strings.Contains(r.URL.Path, "/jobs/a/") && !changed {
			changed = true
			board.UpdateJobStatus("a", api.JobStatus{Phase: "Pending"})
		}
		return false
	})
	board = b
	addNode(board, "node-1", 4)
	addJob(board, "a", 1, 0)
	var out, errOut bytes.Buffer

	first, _ := scheduleOnce(testConfig(srv.URL), &out, &errOut)
	second, err := scheduleOnce(testConfig(srv.URL), &out, &errOut)

	if first != 0 || second != 1 || err != nil {
		t.Fatalf("expected 0 then 1 placed, got %d then %d (err %v)", first, second, err)
	}
	if a, _ := board.Get("a"); a.Status.Node != "node-1" || a.Status.Phase != "Scheduled" {
		t.Errorf("a should be placed after the retry, got %+v", a.Status)
	}
}

// TestConflictDoesNotStopTheRest: a conflict on the first job must not stop the
// scheduler from writing the others in the same round.
func TestConflictDoesNotStopTheRest(t *testing.T) {
	var board *store.MemoryStore
	srv, b := startWrappedServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "PUT" && strings.Contains(r.URL.Path, "/jobs/a/") {
			board.UpdateJobStatus("a", api.JobStatus{Phase: "Pending"})
		}
		return false
	})
	board = b
	addNode(board, "node-1", 8)
	addJob(board, "a", 1, 9)
	addJob(board, "b", 1, 5)
	addJob(board, "c", 1, 1)
	var out, errOut bytes.Buffer

	placed, err := scheduleOnce(testConfig(srv.URL), &out, &errOut)

	if err != nil || placed != 2 {
		t.Errorf("expected b and c placed, got %d, %v", placed, err)
	}
}
