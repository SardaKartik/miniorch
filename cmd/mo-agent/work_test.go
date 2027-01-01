// This file tests the agent's job work: the settings for pretend jobs, the two calls to
// the server (listJobs and putStatus), the worker that carries out the brain's actions,
// and the loop with its two clocks.
//
// Every test that needs a server starts a REAL MiniOrch server for a moment (the same
// code mo-server runs) and points the agent at it. Tests about the worker play rounds
// by hand with a FAKE CLOCK: at(10) is "10 seconds after the start", so a ten-second
// pretend job finishes instantly and nothing ever waits.
//
// Run with:
//
//	go test ./cmd/mo-agent/
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SardaKartik/miniorch/internal/api"
	"github.com/SardaKartik/miniorch/internal/runner"
	"github.com/SardaKartik/miniorch/internal/server"
	"github.com/SardaKartik/miniorch/internal/store"
)

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// t0 is "10:00:00", where the fake clock starts. at(n) is n seconds later.
var t0 = time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

func at(n int) time.Time { return t0.Add(time.Duration(n) * time.Second) }

// startJobServer is a real server with a hook in front of it. The hook sees every
// request first, together with the real server, and returns true if it has answered the
// request itself. A hook may also change the board and then return false, to let the
// real server answer: that is how a test makes "the controller took the job away just
// before the agent wrote".
func startJobServer(t *testing.T, hook func(w http.ResponseWriter, r *http.Request, real http.Handler) bool) (*httptest.Server, *store.MemoryStore) {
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

// readBody reads a request's body and puts it back, so the real server can still read it.
func readBody(r *http.Request) string {
	b, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(b))
	return string(b)
}

// addScheduled puts a job on the board the way the scheduler leaves it: Scheduled on
// node-1, at version 2.
func addScheduled(board *store.MemoryStore, name string) {
	board.Create(api.Job{Name: name, Spec: api.JobSpec{Image: "img", GPUs: 1}, Status: api.JobStatus{Phase: "Pending"}})
	board.UpdateJobStatus(name, api.JobStatus{Phase: "Scheduled", Node: "node-1"})
}

// jobConfig is a config whose pretend jobs take `seconds` seconds and fail with the given
// chance (0 = never, 1 = always).
func jobConfig(serverURL string, seconds int, failRate float64) config {
	cfg := testConfig(serverURL)
	cfg.jobDuration = time.Duration(seconds) * time.Second
	cfg.failRate = failRate
	return cfg
}

// jobOf reads a job from the board.
func jobOf(board *store.MemoryStore, name string) api.Job {
	job, _ := board.Get(name)
	return job
}

// expectJob checks a job's phase and version on the board.
func expectJob(t *testing.T, board *store.MemoryStore, name, phase string, version int) {
	t.Helper()
	job := jobOf(board, name)
	if job.Status.Phase != phase || job.Version != version {
		t.Errorf("job %s: expected %s at version %d, got %s at version %d",
			name, phase, version, job.Status.Phase, job.Version)
	}
}

// waitFor waits (up to 5 seconds) until the condition is true. It is for the tests that
// run the real loop with real clocks, where we cannot say exactly when something happens.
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
// The settings for pretend jobs
// ---------------------------------------------------------------------------

func TestParseFlagsJobDefaults(t *testing.T) {
	cfg, err := parseFlags([]string{"--name", "node-1"}, &bytes.Buffer{})

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if cfg.jobInterval != time.Second {
		t.Errorf("expected the default job interval 1s, got %s", cfg.jobInterval)
	}
	if cfg.jobDuration != 5*time.Second {
		t.Errorf("expected the default job duration 5s, got %s", cfg.jobDuration)
	}
	if cfg.failRate != 0.5 {
		t.Errorf("expected the default fail rate 0.5 (a fair coin), got %v", cfg.failRate)
	}
	if cfg.seeded {
		t.Error("no --seed was given, so the endings must not be seeded")
	}
}

func TestParseFlagsJobCustom(t *testing.T) {
	cfg, err := parseFlags([]string{"--name", "n", "--job-interval", "250ms",
		"--job-duration", "12s", "--fail-rate", "0.3", "--seed", "42"}, &bytes.Buffer{})

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if cfg.jobInterval != 250*time.Millisecond || cfg.jobDuration != 12*time.Second ||
		cfg.failRate != 0.3 || cfg.seed != 42 || !cfg.seeded {
		t.Errorf("settings were not read correctly: %+v", cfg)
	}
}

// TestParseFlagsSeed: whether a seed was GIVEN is not the same as its value, because 0 is
// a perfectly good seed.
func TestParseFlagsSeed(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		wantSeeded bool
		wantSeed   uint64
	}{
		{"no seed", []string{"--name", "n"}, false, 0},
		{"seed 0 counts as given", []string{"--name", "n", "--seed", "0"}, true, 0},
		{"seed 42", []string{"--name", "n", "--seed", "42"}, true, 42},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg, err := parseFlags(c.args, &bytes.Buffer{})

			if err != nil {
				t.Fatalf("expected no error, got %v", err)
			}
			if cfg.seeded != c.wantSeeded || cfg.seed != c.wantSeed {
				t.Errorf("expected seeded=%v seed=%d, got seeded=%v seed=%d", c.wantSeeded, c.wantSeed, cfg.seeded, cfg.seed)
			}
		})
	}
}

func TestParseFlagsJobInvalid(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"zero job interval", []string{"--name", "n", "--job-interval", "0s"}, "--job-interval must be greater than zero"},
		{"negative job interval", []string{"--name", "n", "--job-interval", "-1s"}, "--job-interval must be greater than zero"},
		{"negative job duration", []string{"--name", "n", "--job-duration", "-1s"}, "--job-duration must not be negative"},
		{"fail rate below 0", []string{"--name", "n", "--fail-rate", "-0.1"}, "--fail-rate must be between 0 and 1"},
		{"fail rate above 1", []string{"--name", "n", "--fail-rate", "1.5"}, "--fail-rate must be between 0 and 1"},
		{"fail rate is NaN", []string{"--name", "n", "--fail-rate", "NaN"}, "--fail-rate must be between 0 and 1"},
		{"fail rate is not a number", []string{"--name", "n", "--fail-rate", "lots"}, "fail-rate"},
		{"job duration is not a time", []string{"--name", "n", "--job-duration", "soon"}, "job-duration"},
		{"seed is negative", []string{"--name", "n", "--seed", "-1"}, "seed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var errOut bytes.Buffer

			_, err := parseFlags(c.args, &errOut)

			if err == nil {
				t.Fatal("expected an error, got none")
			}
			if !strings.Contains(err.Error(), c.want) && !strings.Contains(errOut.String(), c.want) {
				t.Errorf("expected a message about %q, got error %q and output %q", c.want, err, errOut.String())
			}
		})
	}
}

// TestParseFlagsJobEdgesAreAllowed: the edges of the allowed range are fine.
func TestParseFlagsJobEdgesAreAllowed(t *testing.T) {
	for _, args := range [][]string{
		{"--name", "n", "--fail-rate", "0"},
		{"--name", "n", "--fail-rate", "1"},
		{"--name", "n", "--job-duration", "0s"},
	} {
		if _, err := parseFlags(args, &bytes.Buffer{}); err != nil {
			t.Errorf("%v should be allowed, got %v", args, err)
		}
	}
}

// outcomesOfDecide calls a decide function n times.
func outcomesOfDecide(decide func() string, n int) []string {
	got := make([]string, n)
	for i := range got {
		got[i] = decide()
	}
	return got
}

// TestNewDecideRateZeroAndOne: a fail rate of 0 never fails, and 1 always fails.
func TestNewDecideRateZeroAndOne(t *testing.T) {
	never := outcomesOfDecide(config{failRate: 0}.newDecide(), 200)
	always := outcomesOfDecide(config{failRate: 1}.newDecide(), 200)

	for _, o := range never {
		if o != runner.Succeeded {
			t.Fatalf("rate 0 must always succeed, got %s", o)
		}
	}
	for _, o := range always {
		if o != runner.Failed {
			t.Fatalf("rate 1 must always fail, got %s", o)
		}
	}
}

// TestNewDecideWithASeedIsRepeatable: the same seed gives the same endings, and they are
// the runner's seeded endings.
func TestNewDecideWithASeedIsRepeatable(t *testing.T) {
	cfg := config{failRate: 0.5, seeded: true, seed: 9}

	first := outcomesOfDecide(cfg.newDecide(), 100)
	second := outcomesOfDecide(cfg.newDecide(), 100)
	direct := outcomesOfDecide(runner.SeededOutcome(0.5, 9), 100)

	if fmt.Sprint(first) != fmt.Sprint(second) {
		t.Error("the same seed must give the same endings")
	}
	if fmt.Sprint(first) != fmt.Sprint(direct) {
		t.Error("a seeded config must use runner.SeededOutcome")
	}
}

// TestRunPrintsHowPretendJobsBehave: the person running the agent can see the job
// settings, including the seed when there is one.
func TestRunPrintsHowPretendJobsBehave(t *testing.T) {
	srv, _ := startServer(t)

	var plain, seeded, errOut bytes.Buffer
	run(stopped(), []string{"--name", "node-1", "--server", srv.URL}, &plain, &errOut)
	run(stopped(), []string{"--name", "node-2", "--server", srv.URL, "--seed", "7", "--job-duration", "9s", "--fail-rate", "0.25"}, &seeded, &errOut)

	if !strings.Contains(plain.String(), "jobs: looking every 1s, each takes 5s, fail rate 0.5") {
		t.Errorf("expected the jobs line with the defaults, got %q", plain.String())
	}
	if strings.Contains(plain.String(), "seed") {
		t.Errorf("no seed was given, so none should be printed, got %q", plain.String())
	}
	if !strings.Contains(seeded.String(), "each takes 9s, fail rate 0.25, seed 7") {
		t.Errorf("expected the settings and the seed, got %q", seeded.String())
	}
}

// ---------------------------------------------------------------------------
// Reading the jobs
// ---------------------------------------------------------------------------

func TestListJobsReadsTheBoardWithVersions(t *testing.T) {
	srv, board := startJobServer(t, nil)
	addScheduled(board, "a") // version 2
	board.Create(api.Job{Name: "b", Spec: api.JobSpec{Image: "img"}, Status: api.JobStatus{Phase: "Pending"}})

	jobs, err := listJobs(testConfig(srv.URL))

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(jobs) != 2 || jobs[0].Name != "a" || jobs[0].Version != 2 || jobs[0].Status.Node != "node-1" || jobs[1].Version != 1 {
		t.Errorf("expected the two jobs with their versions, got %+v", jobs)
	}
}

func TestListJobsOfAnEmptyBoard(t *testing.T) {
	srv, _ := startJobServer(t, nil)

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
// Writing a job's status
// ---------------------------------------------------------------------------

// TestPutStatusSendsTheRightRequest: a PUT to the job's status, with JSON, carrying the
// phase, THIS node's name and the version.
func TestPutStatusSendsTheRightRequest(t *testing.T) {
	var method, path, contentType, body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path, contentType = r.Method, r.URL.EscapedPath(), r.Header.Get("Content-Type")
		body = readBody(r)
	}))
	defer srv.Close()
	cfg := testConfig(srv.URL)
	cfg.name = "node-7"

	err := putStatus(cfg, "train-demo", "Running", 3)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if method != "PUT" || path != "/jobs/train-demo/status" || contentType != "application/json" {
		t.Errorf("wrong request: %s %s (%s)", method, path, contentType)
	}
	for _, want := range []string{`"phase":"Running"`, `"node":"node-7"`, `"version":3`} {
		if !strings.Contains(body, want) {
			t.Errorf("the body must contain %s, got %s", want, body)
		}
	}
}

// TestPutStatusEscapesTheName: a name with a space or a slash must reach the right job.
func TestPutStatusEscapesTheName(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.EscapedPath()
	}))
	defer srv.Close()

	putStatus(testConfig(srv.URL), "my job/x", "Running", 1)

	if path != "/jobs/my%20job%2Fx/status" {
		t.Errorf("the name was not escaped, path was %q", path)
	}
}

// TestPutStatusChangesTheBoard: against a real server, a correct claim really moves the
// job, and the version goes up.
func TestPutStatusChangesTheBoard(t *testing.T) {
	srv, board := startJobServer(t, nil)
	addScheduled(board, "a") // version 2

	err := putStatus(testConfig(srv.URL), "a", "Running", 2)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	expectJob(t, board, "a", "Running", 3)
	if jobOf(board, "a").Status.Node != "node-1" {
		t.Errorf("the job must name this node, got %q", jobOf(board, "a").Status.Node)
	}
}

// TestPutStatusAnswers: each reply from the server becomes the right named answer.
func TestPutStatusAnswers(t *testing.T) {
	srv, board := startJobServer(t, nil)
	addScheduled(board, "a") // Scheduled, version 2
	cfg := testConfig(srv.URL)

	staleVersion := putStatus(cfg, "a", "Running", 1)
	missing := putStatus(cfg, "ghost", "Running", 1)
	badMove := putStatus(cfg, "a", "Succeeded", 2) // Scheduled -> Succeeded skips Running

	if !errors.Is(staleVersion, errJobChanged) {
		t.Errorf("a stale version must be errJobChanged, got %v", staleVersion)
	}
	if !errors.Is(missing, errJobGone) {
		t.Errorf("a missing job must be errJobGone, got %v", missing)
	}
	if !errors.Is(badMove, errRefused) {
		t.Fatalf("an illegal move must be errRefused, got %v", badMove)
	}
	if !strings.Contains(badMove.Error(), "a Scheduled job cannot become Succeeded") {
		t.Errorf("the reason from the server must be in the error, got %v", badMove)
	}
	// None of them changed the board.
	expectJob(t, board, "a", "Scheduled", 2)
}

// TestPutStatusTheNamedAnswersAreDistinct: callers react differently to each, so one
// must never look like another.
func TestPutStatusTheNamedAnswersAreDistinct(t *testing.T) {
	named := []error{errJobGone, errJobChanged, errRefused}

	for i, a := range named {
		for j, b := range named {
			if (i == j) != errors.Is(a, b) {
				t.Errorf("%v and %v are confused with each other", a, b)
			}
		}
	}
}

// TestPutStatusBadRequestIsRefused: a 400 is a mistake in our own request too.
func TestPutStatusBadRequestIsRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		w.Write([]byte(`{"error":"bad"}`))
	}))
	defer srv.Close()

	err := putStatus(testConfig(srv.URL), "a", "Running", 1)

	if !errors.Is(err, errRefused) || !strings.Contains(err.Error(), "bad") {
		t.Errorf("expected errRefused with the reason, got %v", err)
	}
}

// TestPutStatusServerErrorIsAPlainError: a 500 is not one of the named answers, so the
// caller knows it may be worth trying again.
func TestPutStatusServerErrorIsAPlainError(t *testing.T) {
	err := putStatus(testConfig(startBrokenServer(t).URL), "a", "Running", 1)

	if err == nil || errors.Is(err, errJobGone) || errors.Is(err, errJobChanged) || errors.Is(err, errRefused) {
		t.Fatalf("expected a plain error, got %v", err)
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("the status must be in the error, got %v", err)
	}
}

func TestPutStatusWhenTheServerIsDown(t *testing.T) {
	err := putStatus(testConfig(deadServerURL()), "a", "Running", 1)

	if err == nil || !strings.Contains(err.Error(), "cannot reach server") {
		t.Errorf("expected 'cannot reach server', got %v", err)
	}
	if errors.Is(err, errJobGone) || errors.Is(err, errJobChanged) || errors.Is(err, errRefused) {
		t.Errorf("a network problem must be a plain error, got %v", err)
	}
}

// ---------------------------------------------------------------------------
// The worker: one round at a time, with a fake clock
// ---------------------------------------------------------------------------

func TestNewWorkerStartsEmpty(t *testing.T) {
	w := newWorker(testConfig("http://unused"))

	if len(w.jobRunner.Running()) != 0 || len(w.waiting) != 0 {
		t.Errorf("a new worker runs nothing and holds nothing, got %v and %v", w.jobRunner.Running(), w.waiting)
	}
}

// TestForgetRemovesOnlyThatJobsResult: waiting = [a, b, c], forget b, and a and c are kept,
// in their order. Forgetting a job that has no result changes nothing.
func TestForgetRemovesOnlyThatJobsResult(t *testing.T) {
	w := newWorker(testConfig("http://unused"))
	w.waiting = []runner.Finished{
		{Job: "a", Outcome: runner.Succeeded},
		{Job: "b", Outcome: runner.Failed},
		{Job: "c", Outcome: runner.Succeeded},
	}

	w.forget("b")

	if fmt.Sprint(w.waiting) != fmt.Sprint([]runner.Finished{{Job: "a", Outcome: runner.Succeeded}, {Job: "c", Outcome: runner.Succeeded}}) {
		t.Errorf("expected only a and c to be left, got %v", w.waiting)
	}

	w.forget("nobody")
	if len(w.waiting) != 2 {
		t.Errorf("forgetting an unknown job must change nothing, got %v", w.waiting)
	}

	w.forget("a")
	w.forget("c")
	if len(w.waiting) != 0 {
		t.Errorf("expected an empty pile, got %v", w.waiting)
	}
	w.forget("a") // forgetting from an empty pile is fine
}

// TestWorkerRunsAJobFromStartToFinish: Scheduled -> Running -> Succeeded or Failed. This
// is where a job really moves on the board, one round at a time.
func TestWorkerRunsAJobFromStartToFinish(t *testing.T) {
	for _, c := range []struct {
		rate float64
		want string
	}{{0, "Succeeded"}, {1, "Failed"}} {
		t.Run(c.want, func(t *testing.T) {
			srv, board := startJobServer(t, nil)
			addScheduled(board, "a") // Scheduled, version 2
			w := newWorker(jobConfig(srv.URL, 10, c.rate))
			var out, errOut bytes.Buffer

			w.round(at(0), &out, &errOut)
			expectJob(t, board, "a", "Running", 3)

			w.round(at(5), &out, &errOut)
			expectJob(t, board, "a", "Running", 3) // nothing happens halfway through

			w.round(at(10), &out, &errOut)
			expectJob(t, board, "a", c.want, 4)

			if len(w.waiting) != 0 || len(w.jobRunner.Running()) != 0 {
				t.Errorf("nothing should be left: waiting %v, running %v", w.waiting, w.jobRunner.Running())
			}
			if errOut.Len() != 0 {
				t.Errorf("a normal run prints no warnings, got %q", errOut.String())
			}
			for _, want := range []string{`claimed job "a"`, `reported job "a" as ` + c.want} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("expected %q in the output, got %q", want, out.String())
				}
			}
		})
	}
}

// TestWorkerUsesTheJobDuration: a job ends exactly when its time is up.
func TestWorkerUsesTheJobDuration(t *testing.T) {
	srv, board := startJobServer(t, nil)
	addScheduled(board, "a")
	w := newWorker(jobConfig(srv.URL, 7, 0))
	var out, errOut bytes.Buffer

	w.round(at(0), &out, &errOut)
	w.round(at(6), &out, &errOut)
	expectJob(t, board, "a", "Running", 3)
	w.round(at(7), &out, &errOut)

	expectJob(t, board, "a", "Succeeded", 4)
}

// TestWorkerClaimsAJobOnlyOnce: the same Scheduled job is seen again and again, but the
// claim is sent once. Only two writes ever reach the server: the claim and the report.
func TestWorkerClaimsAJobOnlyOnce(t *testing.T) {
	var puts atomic.Int64
	srv, board := startJobServer(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if r.Method == "PUT" {
			puts.Add(1)
		}
		return false
	})
	addScheduled(board, "a")
	w := newWorker(jobConfig(srv.URL, 10, 0))
	var out, errOut bytes.Buffer

	for second := 0; second <= 12; second++ {
		w.round(at(second), &out, &errOut)
	}

	if puts.Load() != 2 {
		t.Errorf("expected exactly 2 writes (claim and report), got %d", puts.Load())
	}
	expectJob(t, board, "a", "Succeeded", 4)
}

// TestWorkerSendsTheVersionItRead: the claim carries the version read from the board (2)
// and the report carries the one read after the claim (3).
func TestWorkerSendsTheVersionItRead(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	srv, board := startJobServer(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if r.Method == "PUT" {
			mu.Lock()
			bodies = append(bodies, readBody(r))
			mu.Unlock()
		}
		return false
	})
	addScheduled(board, "a")
	w := newWorker(jobConfig(srv.URL, 10, 0))
	var out, errOut bytes.Buffer

	w.round(at(0), &out, &errOut)
	w.round(at(10), &out, &errOut)

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("expected 2 writes, got %v", bodies)
	}
	for i, want := range [][]string{
		{`"phase":"Running"`, `"node":"node-1"`, `"version":2`},
		{`"phase":"Succeeded"`, `"node":"node-1"`, `"version":3`},
	} {
		for _, text := range want {
			if !strings.Contains(bodies[i], text) {
				t.Errorf("write %d must contain %s, got %s", i+1, text, bodies[i])
			}
		}
	}
}

// TestWorkerDoesNotStartAJobItCouldNotClaim: between reading the board and claiming, the
// controller took the job away. The server refuses the claim (409), so the job must NOT be
// started.
func TestWorkerDoesNotStartAJobItCouldNotClaim(t *testing.T) {
	var board *store.MemoryStore
	var tookAway atomic.Bool
	srv, b := startJobServer(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if r.Method == "PUT" && tookAway.CompareAndSwap(false, true) {
			board.UpdateJobStatus("a", api.JobStatus{Phase: "Pending"}) // the controller acts first
		}
		return false
	})
	board = b
	addScheduled(board, "a")
	w := newWorker(jobConfig(srv.URL, 10, 0))
	var out, errOut bytes.Buffer

	w.round(at(0), &out, &errOut)

	if len(w.jobRunner.Running()) != 0 {
		t.Errorf("a job that could not be claimed must not be started, running: %v", w.jobRunner.Running())
	}
	expectJob(t, board, "a", "Pending", 3)
	if !strings.Contains(errOut.String(), "before I could claim it") {
		t.Errorf("expected a warning about the claim, got %q", errOut.String())
	}
	w.round(at(1), &out, &errOut) // the next round finds nothing to do
	expectJob(t, board, "a", "Pending", 3)
}

// TestWorkerTriesTheClaimAgainAfterAServerError: a 500 is not a refusal. The job is not
// started now, but the board still says Scheduled, so the next round claims it.
func TestWorkerTriesTheClaimAgainAfterAServerError(t *testing.T) {
	var down atomic.Bool
	srv, board := startJobServer(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if down.Load() && r.Method == "PUT" {
			w.WriteHeader(500)
			return true
		}
		return false
	})
	addScheduled(board, "a")
	w := newWorker(jobConfig(srv.URL, 10, 0))
	var out, errOut bytes.Buffer

	down.Store(true)
	w.round(at(0), &out, &errOut)
	if len(w.jobRunner.Running()) != 0 {
		t.Fatalf("a failed claim must not start the job")
	}
	if !strings.Contains(errOut.String(), `cannot claim job "a"`) {
		t.Errorf("expected a warning, got %q", errOut.String())
	}

	down.Store(false)
	w.round(at(1), &out, &errOut)

	expectJob(t, board, "a", "Running", 3)
	if len(w.jobRunner.Running()) != 1 {
		t.Errorf("the job must be running now, got %v", w.jobRunner.Running())
	}
}

// TestWorkerKeepsAResultWhileTheServerIsDown: the report fails, so the result stays in the
// pile and is tried again every round, until the server accepts it.
func TestWorkerKeepsAResultWhileTheServerIsDown(t *testing.T) {
	var down atomic.Bool
	srv, board := startJobServer(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if down.Load() && r.Method == "PUT" {
			w.WriteHeader(500)
			return true
		}
		return false
	})
	addScheduled(board, "a")
	w := newWorker(jobConfig(srv.URL, 10, 0))
	var out, errOut bytes.Buffer
	w.round(at(0), &out, &errOut) // claimed

	down.Store(true)
	w.round(at(10), &out, &errOut)
	w.round(at(11), &out, &errOut)

	if len(w.waiting) != 1 || w.waiting[0].Job != "a" || w.waiting[0].Outcome != runner.Succeeded {
		t.Fatalf("the result must be kept, got %v", w.waiting)
	}
	if strings.Count(errOut.String(), "will try again next round") != 2 {
		t.Errorf("expected a warning in each of the two rounds, got %q", errOut.String())
	}
	expectJob(t, board, "a", "Running", 3)

	down.Store(false)
	w.round(at(12), &out, &errOut)

	expectJob(t, board, "a", "Succeeded", 4)
	if len(w.waiting) != 0 {
		t.Errorf("the accepted result must leave the pile, got %v", w.waiting)
	}
}

// TestWorkerDropsAResultWhenTheJobWasChanged: the result is ready, but the controller sent
// the job back after the agent looked. The server refuses the report (409), and the result
// is thrown away: the stale outcome never lands.
func TestWorkerDropsAResultWhenTheJobWasChanged(t *testing.T) {
	var board *store.MemoryStore
	var arm atomic.Bool
	srv, b := startJobServer(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if r.Method == "PUT" && arm.CompareAndSwap(true, false) {
			board.UpdateJobStatus("a", api.JobStatus{Phase: "Pending"}) // Running -> Pending
		}
		return false
	})
	board = b
	addScheduled(board, "a")
	w := newWorker(jobConfig(srv.URL, 10, 0))
	var out, errOut bytes.Buffer
	w.round(at(0), &out, &errOut)

	arm.Store(true)
	w.round(at(10), &out, &errOut)

	expectJob(t, board, "a", "Pending", 4) // the stale "Succeeded" never landed
	if len(w.waiting) != 0 {
		t.Errorf("a refused result must be dropped, got %v", w.waiting)
	}
	if !strings.Contains(errOut.String(), "so I dropped its result") {
		t.Errorf("expected a warning, got %q", errOut.String())
	}
}

// TestWorkerDropsAResultWhenTheJobIsDeletedMeanwhile: deleted between the read and the
// write, so the report gets a 404 and the result is dropped.
func TestWorkerDropsAResultWhenTheJobIsDeletedMeanwhile(t *testing.T) {
	var board *store.MemoryStore
	var arm atomic.Bool
	srv, b := startJobServer(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if r.Method == "PUT" && arm.CompareAndSwap(true, false) {
			board.Delete("a")
		}
		return false
	})
	board = b
	addScheduled(board, "a")
	w := newWorker(jobConfig(srv.URL, 10, 0))
	var out, errOut bytes.Buffer
	w.round(at(0), &out, &errOut)

	arm.Store(true)
	w.round(at(10), &out, &errOut)

	if len(w.waiting) != 0 {
		t.Errorf("the result of a deleted job must be dropped, got %v", w.waiting)
	}
	if !strings.Contains(errOut.String(), "so I dropped its result") {
		t.Errorf("expected a warning, got %q", errOut.String())
	}
}

// TestWorkerDropsAResultForAJobThatIsAlreadyGone: the job was deleted BEFORE the agent
// looked. The brain says Drop, and nothing is sent to the server at all.
func TestWorkerDropsAResultForAJobThatIsAlreadyGone(t *testing.T) {
	var puts atomic.Int64
	srv, board := startJobServer(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if r.Method == "PUT" {
			puts.Add(1)
		}
		return false
	})
	addScheduled(board, "a")
	w := newWorker(jobConfig(srv.URL, 10, 0))
	var out, errOut bytes.Buffer
	w.round(at(0), &out, &errOut) // claimed: one write

	board.Delete("a")
	w.round(at(10), &out, &errOut)

	if puts.Load() != 1 {
		t.Errorf("no report may be sent for a deleted job, got %d writes", puts.Load())
	}
	if len(w.waiting) != 0 || !strings.Contains(out.String(), "dropped the old result") {
		t.Errorf("expected the result to be dropped, got waiting %v and output %q", w.waiting, out.String())
	}
}

// TestWorkerDropsAResultTheServerRefuses: a 422 means our own request was wrong. Sending it
// again would be refused for ever, so the result is dropped (and not kept for a retry).
func TestWorkerDropsAResultTheServerRefuses(t *testing.T) {
	var arm atomic.Bool
	srv, board := startJobServer(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if r.Method == "PUT" && arm.Load() {
			w.WriteHeader(422)
			w.Write([]byte(`{"error":"invalid phase change: test"}`))
			return true
		}
		return false
	})
	addScheduled(board, "a")
	w := newWorker(jobConfig(srv.URL, 10, 0))
	var out, errOut bytes.Buffer
	w.round(at(0), &out, &errOut)

	arm.Store(true)
	w.round(at(10), &out, &errOut)

	if len(w.waiting) != 0 {
		t.Errorf("a refused result must be dropped, got %v", w.waiting)
	}
	if !strings.Contains(errOut.String(), "refused the result") || !strings.Contains(errOut.String(), "invalid phase change: test") {
		t.Errorf("expected a warning with the reason, got %q", errOut.String())
	}
}

// TestWorkerReportsALostJobAsFailed: the agent was restarted. The board says the job is
// Running on this node, but the new worker knows nothing about it.
func TestWorkerReportsALostJobAsFailed(t *testing.T) {
	srv, board := startJobServer(t, nil)
	addScheduled(board, "a")
	board.UpdateJobStatus("a", api.JobStatus{Phase: "Running", Node: "node-1"}) // version 3
	w := newWorker(jobConfig(srv.URL, 10, 0))                                   // a brand new worker
	var out, errOut bytes.Buffer

	w.round(at(0), &out, &errOut)

	expectJob(t, board, "a", "Failed", 4)
	if !strings.Contains(out.String(), `reported job "a" as Failed`) {
		t.Errorf("expected the report, got %q", out.String())
	}
	w.round(at(1), &out, &errOut)
	expectJob(t, board, "a", "Failed", 4) // reported once
}

// TestWorkerStopsAJobTheControllerTookAway: the job is running, then the controller sends
// it back to Pending. The agent stops it and never reports anything for it, even when its
// timer would have rung.
func TestWorkerStopsAJobTheControllerTookAway(t *testing.T) {
	srv, board := startJobServer(t, nil)
	addScheduled(board, "a")
	w := newWorker(jobConfig(srv.URL, 10, 0))
	var out, errOut bytes.Buffer
	w.round(at(0), &out, &errOut) // Running, version 3

	board.UpdateJobStatus("a", api.JobStatus{Phase: "Pending"}) // the controller: version 4
	w.round(at(5), &out, &errOut)

	if len(w.jobRunner.Running()) != 0 {
		t.Errorf("the job must be stopped, got %v", w.jobRunner.Running())
	}
	if !strings.Contains(out.String(), `stopped job "a"`) {
		t.Errorf("expected the stop message, got %q", out.String())
	}
	w.round(at(15), &out, &errOut) // the timer would have rung by now
	expectJob(t, board, "a", "Pending", 4)
	if len(w.waiting) != 0 {
		t.Errorf("nothing should be waiting, got %v", w.waiting)
	}
}

// TestWorkerDropsAStaleResultAfterTheJobMovedOn: the report cannot be sent (the server is
// down), and meanwhile the controller sends the job back. When the server returns, the old
// result must be thrown away and NOT reported.
func TestWorkerDropsAStaleResultAfterTheJobMovedOn(t *testing.T) {
	var down atomic.Bool
	srv, board := startJobServer(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if down.Load() && r.Method == "PUT" {
			w.WriteHeader(500)
			return true
		}
		return false
	})
	addScheduled(board, "a")
	w := newWorker(jobConfig(srv.URL, 10, 0))
	var out, errOut bytes.Buffer
	w.round(at(0), &out, &errOut)

	down.Store(true)
	w.round(at(10), &out, &errOut) // the report fails: the result is kept
	board.UpdateJobStatus("a", api.JobStatus{Phase: "Pending"})
	down.Store(false)

	w.round(at(15), &out, &errOut)

	if len(w.waiting) != 0 {
		t.Errorf("the stale result must be dropped, got %v", w.waiting)
	}
	expectJob(t, board, "a", "Pending", 4) // never overwritten by the old result
}

// TestWorkerALostReplyIsNotReportedTwice: the server applies the report, but the answer
// never reaches the agent. The agent keeps the result; next round the board already says
// Succeeded, so the result is dropped. The job is written once, not twice.
func TestWorkerALostReplyIsNotReportedTwice(t *testing.T) {
	var arm atomic.Bool
	var puts atomic.Int64
	srv, board := startJobServer(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if r.Method != "PUT" {
			return false
		}
		puts.Add(1)
		if arm.CompareAndSwap(true, false) {
			real.ServeHTTP(httptest.NewRecorder(), r) // the server does it...
			w.WriteHeader(500)                        // ...but the agent never hears
			return true
		}
		return false
	})
	addScheduled(board, "a")
	w := newWorker(jobConfig(srv.URL, 10, 0))
	var out, errOut bytes.Buffer
	w.round(at(0), &out, &errOut)

	arm.Store(true)
	w.round(at(10), &out, &errOut)
	expectJob(t, board, "a", "Succeeded", 4) // it did land
	if len(w.waiting) != 1 {
		t.Fatalf("the agent never heard the answer, so it keeps the result, got %v", w.waiting)
	}

	w.round(at(11), &out, &errOut)

	expectJob(t, board, "a", "Succeeded", 4) // still version 4: no second write
	if len(w.waiting) != 0 {
		t.Errorf("the result must now be dropped, got %v", w.waiting)
	}
	if puts.Load() != 2 {
		t.Errorf("expected 2 writes in total (claim and report), got %d", puts.Load())
	}
}

// TestWorkerLeavesJobsOfOtherNodesAlone: jobs that belong to node-2 are never touched.
func TestWorkerLeavesJobsOfOtherNodesAlone(t *testing.T) {
	var puts atomic.Int64
	srv, board := startJobServer(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if r.Method == "PUT" {
			puts.Add(1)
		}
		return false
	})
	board.Create(api.Job{Name: "x", Spec: api.JobSpec{Image: "img"}, Status: api.JobStatus{Phase: "Pending"}})
	board.UpdateJobStatus("x", api.JobStatus{Phase: "Scheduled", Node: "node-2"})
	board.Create(api.Job{Name: "y", Spec: api.JobSpec{Image: "img"}, Status: api.JobStatus{Phase: "Pending"}})
	board.UpdateJobStatus("y", api.JobStatus{Phase: "Scheduled", Node: "node-2"})
	board.UpdateJobStatus("y", api.JobStatus{Phase: "Running", Node: "node-2"})
	w := newWorker(jobConfig(srv.URL, 10, 0))
	var out, errOut bytes.Buffer

	for second := 0; second < 30; second += 5 {
		w.round(at(second), &out, &errOut)
	}

	if puts.Load() != 0 {
		t.Errorf("jobs of other nodes must never be written, got %d writes", puts.Load())
	}
	expectJob(t, board, "x", "Scheduled", 2)
	expectJob(t, board, "y", "Running", 3)
}

// TestWorkerRunsSeveralJobsSideBySide: both are claimed together and both finish together.
func TestWorkerRunsSeveralJobsSideBySide(t *testing.T) {
	srv, board := startJobServer(t, nil)
	addScheduled(board, "a")
	addScheduled(board, "b")
	w := newWorker(jobConfig(srv.URL, 10, 0))
	var out, errOut bytes.Buffer

	w.round(at(0), &out, &errOut)
	if len(w.jobRunner.Running()) != 2 {
		t.Fatalf("both jobs must be running, got %v", w.jobRunner.Running())
	}
	w.round(at(10), &out, &errOut)

	expectJob(t, board, "a", "Succeeded", 4)
	expectJob(t, board, "b", "Succeeded", 4)
}

// TestWorkerSurvivesTheServerBeingDown: no board to read means nothing to decide. The
// round prints a warning and changes nothing.
func TestWorkerSurvivesTheServerBeingDown(t *testing.T) {
	w := newWorker(jobConfig(deadServerURL(), 10, 0))
	w.jobRunner.Start("a", at(0))
	var out, errOut bytes.Buffer

	w.round(at(100), &out, &errOut)

	if !strings.Contains(errOut.String(), "cannot reach server") {
		t.Errorf("expected a warning, got %q", errOut.String())
	}
	if len(w.jobRunner.Running()) != 1 {
		t.Errorf("a failed round must not touch the runner, got %v", w.jobRunner.Running())
	}
	if out.Len() != 0 {
		t.Errorf("nothing should be reported, got %q", out.String())
	}
}

// TestWorkerSurvivesAServerError: a 500 while reading the board is the same.
func TestWorkerSurvivesAServerError(t *testing.T) {
	w := newWorker(jobConfig(startBrokenServer(t).URL, 10, 0))
	var out, errOut bytes.Buffer

	w.round(at(0), &out, &errOut)

	if !strings.Contains(errOut.String(), "unexpected reply from server: 500") {
		t.Errorf("expected a warning with the 500, got %q", errOut.String())
	}
}

// endingsOf plays 20 jobs to the end with the given seed and returns how each ended.
func endingsOf(t *testing.T, seed uint64) []string {
	t.Helper()
	srv, board := startJobServer(t, nil)
	cfg := jobConfig(srv.URL, 10, 0.5)
	cfg.seeded, cfg.seed = true, seed
	var names []string
	for i := range 20 {
		name := fmt.Sprintf("j%02d", i)
		names = append(names, name)
		addScheduled(board, name)
	}
	w := newWorker(cfg)
	var out, errOut bytes.Buffer
	w.round(at(0), &out, &errOut)
	w.round(at(10), &out, &errOut)

	var phases []string
	for _, name := range names {
		phases = append(phases, jobOf(board, name).Status.Phase)
	}
	return phases
}

// TestSameSeedGivesTheSameEndings: with --seed, a run can be replayed exactly, and a
// different seed gives a different run.
func TestSameSeedGivesTheSameEndings(t *testing.T) {
	first := endingsOf(t, 5)
	again := endingsOf(t, 5)
	other := endingsOf(t, 6)

	for _, phase := range first {
		if phase != "Succeeded" && phase != "Failed" {
			t.Fatalf("every job must end, got %v", first)
		}
	}
	if fmt.Sprint(first) != fmt.Sprint(again) {
		t.Errorf("the same seed must give the same endings:\n %v\n %v", first, again)
	}
	if fmt.Sprint(first) == fmt.Sprint(other) {
		t.Error("a different seed should give different endings")
	}
	if !strings.Contains(fmt.Sprint(first), "Succeeded") || !strings.Contains(fmt.Sprint(first), "Failed") {
		t.Errorf("a fair coin over 20 jobs should give both endings, got %v", first)
	}
}

// ---------------------------------------------------------------------------
// The loop: two clocks in one worker
// ---------------------------------------------------------------------------

// runAgentLoopFor runs agentLoop in the background for the given time, then raises the stop
// sign. It returns what the loop printed, and whether it returned (it must).
func runAgentLoopFor(t *testing.T, cfg config, howLong time.Duration) (out, errOut string, returned bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var outBuf, errBuf bytes.Buffer
	done := make(chan struct{})
	go func() {
		agentLoop(ctx, cfg, newWorker(cfg), &outBuf, &errBuf)
		close(done)
	}()

	time.Sleep(howLong)
	cancel()

	select {
	case <-done:
		return outBuf.String(), errBuf.String(), true
	case <-time.After(2 * time.Second):
		return "", "", false
	}
}

// TestLoopKeepsHeartbeatingWhileAJobRuns: the point of the design. A job that runs for an
// hour must not hold up the heartbeats, because nothing in a round waits.
func TestLoopKeepsHeartbeatingWhileAJobRuns(t *testing.T) {
	var beats atomic.Int64
	srv, board := startJobServer(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/heartbeat") {
			beats.Add(1)
		}
		return false
	})
	cfg := jobConfig(srv.URL, 3600, 0) // a one-hour job
	cfg.interval = 20 * time.Millisecond
	cfg.jobInterval = 20 * time.Millisecond
	register(cfg, &bytes.Buffer{})
	addScheduled(board, "a")

	_, _, returned := runAgentLoopFor(t, cfg, 400*time.Millisecond)

	if !returned {
		t.Fatal("the loop did not stop when told to")
	}
	expectJob(t, board, "a", "Running", 3) // the job was claimed and is still running
	if beats.Load() < 5 {
		t.Errorf("heartbeats must keep flowing while the job runs, got only %d", beats.Load())
	}
}

// TestLoopRunsAJobToTheEnd: with real (short) clocks, a Scheduled job becomes Succeeded by
// itself.
func TestLoopRunsAJobToTheEnd(t *testing.T) {
	srv, board := startJobServer(t, nil)
	cfg := testConfig(srv.URL)
	cfg.interval = 20 * time.Millisecond
	cfg.jobInterval = 10 * time.Millisecond
	cfg.jobDuration = 60 * time.Millisecond
	cfg.failRate = 0
	register(cfg, &bytes.Buffer{})
	addScheduled(board, "a")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		agentLoop(ctx, cfg, newWorker(cfg), &bytes.Buffer{}, &bytes.Buffer{})
		close(done)
	}()
	defer func() { cancel(); <-done }()

	waitFor(t, "the job to succeed", func() bool { return jobOf(board, "a").Status.Phase == "Succeeded" })

	expectJob(t, board, "a", "Succeeded", 4)
}

// TestLoopStopsWhenToldTo: with both clocks ringing, the loop still leaves promptly.
func TestLoopStopsWhenToldTo(t *testing.T) {
	srv, _ := startJobServer(t, nil)
	cfg := testConfig(srv.URL)
	cfg.interval = 10 * time.Millisecond
	cfg.jobInterval = 10 * time.Millisecond

	_, _, returned := runAgentLoopFor(t, cfg, 80*time.Millisecond)

	if !returned {
		t.Error("the loop must return once the stop sign is up")
	}
}

// TestLoopKeepsGoingWhenTheServerIsDown: both clocks keep ringing, both print warnings, and
// neither stops the agent.
func TestLoopKeepsGoingWhenTheServerIsDown(t *testing.T) {
	cfg := testConfig(deadServerURL())
	cfg.interval = 10 * time.Millisecond
	cfg.jobInterval = 10 * time.Millisecond

	_, errOut, returned := runAgentLoopFor(t, cfg, 120*time.Millisecond)

	if !returned {
		t.Fatal("the loop must survive a dead server and still stop when told")
	}
	if !strings.Contains(errOut, "warning: cannot reach server") {
		t.Errorf("expected warnings, got %q", errOut)
	}
}

// TestRunLooksAfterJobsEndToEnd: the whole agent, started the way a person would start it.
// A job that was scheduled to this node ends up Succeeded or Failed (as the fail rate says),
// and the output tells the story.
func TestRunLooksAfterJobsEndToEnd(t *testing.T) {
	for _, c := range []struct {
		rate string
		want string
	}{{"0", "Succeeded"}, {"1", "Failed"}} {
		t.Run(c.want, func(t *testing.T) {
			srv, board := startJobServer(t, nil)
			addScheduled(board, "a")
			ctx, cancel := context.WithCancel(context.Background())
			var out, errOut bytes.Buffer
			done := make(chan int)
			go func() {
				done <- run(ctx, []string{"--name", "node-1", "--server", srv.URL,
					"--interval", "20ms", "--job-interval", "10ms", "--job-duration", "50ms",
					"--fail-rate", c.rate, "--seed", "7"}, &out, &errOut)
			}()

			waitFor(t, "the job to end as "+c.want, func() bool { return jobOf(board, "a").Status.Phase == c.want })
			cancel()
			code := <-done

			if code != 0 {
				t.Errorf("expected exit code 0, got %d", code)
			}
			expectJob(t, board, "a", c.want, 4)
			for _, want := range []string{"jobs: looking every 10ms", ", seed 7", `claimed job "a"`, `reported job "a" as ` + c.want, "agent stopped"} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("expected %q in the output, got %q", want, out.String())
				}
			}
		})
	}
}
