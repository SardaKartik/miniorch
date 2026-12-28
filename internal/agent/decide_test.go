// This file tests the agent's brain (Decide) without any network.
//
// There are two kinds of test:
//
//  1. Tables of situations. Each row gives the board, what the runner is running and
//     the results waiting, and the exact list of actions the brain must answer.
//
//  2. Stories, played in a tiny simulated world: a board, the real pretend runner, and
//     a few lines that carry out the brain's actions the way the real agent will. They
//     show a job going Scheduled -> Running -> Succeeded or Failed, and what happens
//     when things go wrong (a restart, the controller taking a job away, a lost
//     reply).
//
// Run with:
//
//	go test ./internal/agent/
package agent

import (
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/SardaKartik/miniorch/internal/api"
	"github.com/SardaKartik/miniorch/internal/runner"
)

// me is the node the agent in these tests is running on.
const me = "node-1"

// ---------------------------------------------------------------------------
// Helpers to say things briefly
// ---------------------------------------------------------------------------

// boardJob builds a job as it is on the board.
func boardJob(name, phase, node string, version int) api.Job {
	return api.Job{
		Name:    name,
		Status:  api.JobStatus{Phase: phase, Node: node},
		Version: version,
	}
}

func claim(job string, version int) Action {
	return Action{Kind: Claim, Job: job, Version: version}
}

func report(job string, version int, outcome string) Action {
	return Action{Kind: Report, Job: job, Version: version, Outcome: outcome}
}

func stop(job string) Action { return Action{Kind: Stop, Job: job} }

func drop(job string) Action { return Action{Kind: Drop, Job: job} }

// result is a finished job that has not been reported yet.
func result(job, outcome string) runner.Finished {
	return runner.Finished{Job: job, Outcome: outcome}
}

// expectActions compares two lists of actions. An empty list and nothing at all are
// the same thing.
func expectActions(t *testing.T, got, want []Action) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("wrong actions\n got:  %+v\n want: %+v", got, want)
	}
}

// situation is one row of a table: what the brain is given, and what it must say.
type situation struct {
	name     string
	jobs     []api.Job
	running  []string
	finished []runner.Finished
	want     []Action
}

// runSituations runs every row as its own test.
func runSituations(t *testing.T, rows []situation) {
	t.Helper()
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			expectActions(t, Decide(me, row.jobs, row.running, row.finished), row.want)
		})
	}
}

// ---------------------------------------------------------------------------
// Page 1: what does the board say about the jobs on my node?
// ---------------------------------------------------------------------------

func TestJobsOnMyNode(t *testing.T) {
	runSituations(t, []situation{
		{
			name: "an empty board and nothing running: nothing to do",
			want: nil,
		},
		{
			name: "scheduled to me and not running: claim it, with the version I read",
			jobs: []api.Job{boardJob("a", "Scheduled", me, 3)},
			want: []Action{claim("a", 3)},
		},
		{
			name:    "scheduled to me and already running: nothing",
			jobs:    []api.Job{boardJob("a", "Scheduled", me, 3)},
			running: []string{"a"},
			want:    nil,
		},
		{
			name: "scheduled to another node: not mine",
			jobs: []api.Job{boardJob("a", "Scheduled", "node-2", 3)},
			want: nil,
		},
		{
			name: "pending, with no node yet: not mine",
			jobs: []api.Job{boardJob("a", "Pending", "", 1)},
			want: nil,
		},
		{
			name:    "running on me and I am running it: normal, nothing to do",
			jobs:    []api.Job{boardJob("a", "Running", me, 4)},
			running: []string{"a"},
			want:    nil,
		},
		{
			name: "running on me but I know nothing about it: lost, report Failed",
			jobs: []api.Job{boardJob("a", "Running", me, 4)},
			want: []Action{report("a", 4, runner.Failed)},
		},
		{
			// The runner forgets a job the moment it finishes, but the board still says
			// Running until the report arrives. That must NOT look like a lost job.
			name:     "running on me, not in the runner, but its result is waiting: not lost",
			jobs:     []api.Job{boardJob("a", "Running", me, 4)},
			finished: []runner.Finished{result("a", runner.Succeeded)},
			want:     []Action{report("a", 4, runner.Succeeded)},
		},
		{
			name: "running on another node and not in my runner: not mine, not lost",
			jobs: []api.Job{boardJob("a", "Running", "node-2", 4)},
			want: nil,
		},
		{
			name: "already Succeeded on me: finished, nothing to do",
			jobs: []api.Job{boardJob("a", "Succeeded", me, 5)},
			want: nil,
		},
		{
			name: "already Failed on me: finished, nothing to do",
			jobs: []api.Job{boardJob("a", "Failed", me, 5)},
			want: nil,
		},
		{
			name: "several jobs: the actions come out in the order of the board",
			jobs: []api.Job{
				boardJob("a", "Scheduled", me, 1),
				boardJob("b", "Running", me, 2), // lost
				boardJob("c", "Scheduled", me, 3),
			},
			want: []Action{claim("a", 1), report("b", 2, runner.Failed), claim("c", 3)},
		},
	})
}

// ---------------------------------------------------------------------------
// Page 2: the results waiting to be reported
// ---------------------------------------------------------------------------

func TestWaitingResults(t *testing.T) {
	runSituations(t, []situation{
		{
			name:     "the job is still Running on me: report the outcome, with the version read",
			jobs:     []api.Job{boardJob("a", "Running", me, 4)},
			finished: []runner.Finished{result("a", runner.Succeeded)},
			want:     []Action{report("a", 4, runner.Succeeded)},
		},
		{
			name:     "a failed result is reported as Failed",
			jobs:     []api.Job{boardJob("a", "Running", me, 4)},
			finished: []runner.Finished{result("a", runner.Failed)},
			want:     []Action{report("a", 4, runner.Failed)},
		},
		{
			name:     "the job is not on the board any more (deleted): drop the result",
			finished: []runner.Finished{result("a", runner.Succeeded)},
			want:     []Action{drop("a")},
		},
		{
			name:     "the controller sent the job back to Pending: drop the result",
			jobs:     []api.Job{boardJob("a", "Pending", "", 5)},
			finished: []runner.Finished{result("a", runner.Succeeded)},
			want:     []Action{drop("a")},
		},
		{
			// An old result for a job with the same name, now scheduled to me again.
			// The old result is stale, and the new run must still be claimed.
			name:     "scheduled to me again: drop the old result, and claim the new run",
			jobs:     []api.Job{boardJob("a", "Scheduled", me, 5)},
			finished: []runner.Finished{result("a", runner.Succeeded)},
			want:     []Action{claim("a", 5), drop("a")},
		},
		{
			name:     "the job is now running on another node: drop the result",
			jobs:     []api.Job{boardJob("a", "Running", "node-2", 6)},
			finished: []runner.Finished{result("a", runner.Succeeded)},
			want:     []Action{drop("a")},
		},
		{
			// The server did accept my report, but its reply got lost, so I still hold
			// the result. The board is already right, so nothing more is sent.
			name:     "the board already says Succeeded (my report arrived): drop the result",
			jobs:     []api.Job{boardJob("a", "Succeeded", me, 5)},
			finished: []runner.Finished{result("a", runner.Succeeded)},
			want:     []Action{drop("a")},
		},
		{
			name:     "the board already says Failed on me: drop the result",
			jobs:     []api.Job{boardJob("a", "Failed", me, 5)},
			finished: []runner.Finished{result("a", runner.Failed)},
			want:     []Action{drop("a")},
		},
		{
			name: "several results are handled in the order they are given",
			jobs: []api.Job{
				boardJob("a", "Running", me, 2),
				boardJob("b", "Pending", "", 3),
			},
			finished: []runner.Finished{
				result("b", runner.Succeeded),
				result("a", runner.Failed),
				result("gone", runner.Succeeded),
			},
			want: []Action{drop("b"), report("a", 2, runner.Failed), drop("gone")},
		},
	})
}

// ---------------------------------------------------------------------------
// Page 3: the jobs my runner is running
// ---------------------------------------------------------------------------

func TestJobsInMyRunner(t *testing.T) {
	runSituations(t, []situation{
		{
			name:    "still Running on me: keep it going",
			jobs:    []api.Job{boardJob("a", "Running", me, 4)},
			running: []string{"a"},
			want:    nil,
		},
		{
			name:    "still Scheduled to me: keep it going",
			jobs:    []api.Job{boardJob("a", "Scheduled", me, 2)},
			running: []string{"a"},
			want:    nil,
		},
		{
			name:    "the controller sent it back to Pending: stop it",
			jobs:    []api.Job{boardJob("a", "Pending", "", 5)},
			running: []string{"a"},
			want:    []Action{stop("a")},
		},
		{
			name:    "it was deleted: stop it",
			running: []string{"a"},
			want:    []Action{stop("a")},
		},
		{
			name:    "it is now on another node: stop it",
			jobs:    []api.Job{boardJob("a", "Running", "node-2", 6)},
			running: []string{"a"},
			want:    []Action{stop("a")},
		},
		{
			name:    "the board already says Succeeded: stop it",
			jobs:    []api.Job{boardJob("a", "Succeeded", me, 5)},
			running: []string{"a"},
			want:    []Action{stop("a")},
		},
		{
			name:    "the board already says Failed: stop it",
			jobs:    []api.Job{boardJob("a", "Failed", me, 5)},
			running: []string{"a"},
			want:    []Action{stop("a")},
		},
		{
			name:    "several to stop: they come out in the order of the runner's list",
			running: []string{"a", "b", "c"},
			want:    []Action{stop("a"), stop("b"), stop("c")},
		},
	})
}

// ---------------------------------------------------------------------------
// All three pages together
// ---------------------------------------------------------------------------

// TestAllThreePagesTogether is the worked example from the explanation, in one go.
func TestAllThreePagesTogether(t *testing.T) {
	jobs := []api.Job{
		boardJob("A", "Scheduled", me, 2),
		boardJob("B", "Running", me, 3),
		boardJob("C", "Running", me, 4),
		boardJob("D", "Running", me, 5),
		boardJob("E", "Pending", "", 1),
		boardJob("F", "Running", "node-2", 6),
	}
	running := []string{"B", "E"}
	finished := []runner.Finished{result("D", runner.Succeeded), result("G", runner.Failed)}

	got := Decide(me, jobs, running, finished)

	want := []Action{
		claim("A", 2),                    // page 1: scheduled to me, not started
		report("C", 4, runner.Failed),    // page 1: running on me, but lost
		report("D", 5, runner.Succeeded), // page 2: its result, and it is still mine
		drop("G"),                        // page 2: G is not on the board
		stop("E"),                        // page 3: E went back to Pending
	}
	expectActions(t, got, want)
}

// ---------------------------------------------------------------------------
// Properties that must always hold
// ---------------------------------------------------------------------------

// mixedBoard is a board with a bit of everything, used by the property tests.
func mixedBoard() ([]api.Job, []string, []runner.Finished) {
	jobs := []api.Job{
		boardJob("a", "Scheduled", me, 2),
		boardJob("b", "Running", me, 3),
		boardJob("c", "Running", me, 4),
		boardJob("d", "Pending", "", 1),
		boardJob("e", "Succeeded", me, 7),
	}
	running := []string{"b", "d", "x"}
	finished := []runner.Finished{result("c", runner.Succeeded), result("y", runner.Failed)}
	return jobs, running, finished
}

// TestDecideDoesNotChangeItsInputs: the brain only looks.
func TestDecideDoesNotChangeItsInputs(t *testing.T) {
	jobs, running, finished := mixedBoard()
	jobsBefore := append([]api.Job(nil), jobs...)
	runningBefore := append([]string(nil), running...)
	finishedBefore := append([]runner.Finished(nil), finished...)

	Decide(me, jobs, running, finished)

	if !reflect.DeepEqual(jobs, jobsBefore) ||
		!reflect.DeepEqual(running, runningBefore) ||
		!reflect.DeepEqual(finished, finishedBefore) {
		t.Error("Decide must not change the lists it was given")
	}
}

// TestDecideGivesTheSameAnswerTwice: same inputs, same answer, every time.
func TestDecideGivesTheSameAnswerTwice(t *testing.T) {
	jobs, running, finished := mixedBoard()

	first := Decide(me, jobs, running, finished)
	second := Decide(me, jobs, running, finished)

	if !reflect.DeepEqual(first, second) {
		t.Errorf("the answer changed between two calls:\n %+v\n %+v", first, second)
	}
}

// TestEachKindOfActionCarriesTheRightFields: only Claim and Report write to the
// server, so only they have a version; only Report has an outcome.
func TestEachKindOfActionCarriesTheRightFields(t *testing.T) {
	jobs, running, finished := mixedBoard()

	for _, a := range Decide(me, jobs, running, finished) {
		switch a.Kind {
		case Claim:
			if a.Version == 0 || a.Outcome != "" {
				t.Errorf("a Claim needs a version and no outcome, got %+v", a)
			}
		case Report:
			if a.Version == 0 || (a.Outcome != runner.Succeeded && a.Outcome != runner.Failed) {
				t.Errorf("a Report needs a version and an outcome, got %+v", a)
			}
		case Stop, Drop:
			if a.Version != 0 || a.Outcome != "" {
				t.Errorf("%s writes nothing to the server, so it carries no version or outcome, got %+v", a.Kind, a)
			}
		default:
			t.Errorf("unknown kind of action: %+v", a)
		}
	}
}

// TestJobsOfOtherNodesAreNeverTouched: whatever phase a job on another node is in,
// the brain does nothing about it.
func TestJobsOfOtherNodesAreNeverTouched(t *testing.T) {
	for _, phase := range []string{"Pending", "Scheduled", "Running", "Succeeded", "Failed"} {
		got := Decide(me, []api.Job{boardJob("a", phase, "node-2", 4)}, nil, nil)

		if len(got) != 0 {
			t.Errorf("a %s job on another node must be left alone, got %+v", phase, got)
		}
	}
}

// ---------------------------------------------------------------------------
// Stories: a simulated world, played round by round
// ---------------------------------------------------------------------------

// t0 is "10:00:00", where the stories start. sec(n) is n seconds later.
var t0 = time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

func sec(n int) time.Time { return t0.Add(time.Duration(n) * time.Second) }

// world is a tiny stand-in for the server and the agent's hands. It holds a board, the
// real pretend runner, and the results that are waiting. round plays one round of the
// real agent: collect what has finished, ask the brain, carry out the actions.
type world struct {
	t       *testing.T
	board   map[string]api.Job
	runner  *runner.Fake
	waiting []runner.Finished

	// Things that can go wrong, set by a story:
	serverDown  bool   // requests never arrive, so nothing changes and the agent knows it failed
	loseReply   bool   // a Report arrives and is applied, but the agent never hears the answer
	beforeApply func() // runs after the brain has decided and before the actions are carried out
}

// newWorld builds a world whose pretend jobs take `seconds` seconds and end with the
// given outcomes, in order.
func newWorld(t *testing.T, seconds int, outcomes ...string) *world {
	return &world{
		t:      t,
		board:  make(map[string]api.Job),
		runner: runner.NewFake(time.Duration(seconds)*time.Second, runner.Sequence(outcomes...)),
	}
}

// add puts a job on the board at version 1.
func (w *world) add(name, phase, node string) {
	w.board[name] = boardJob(name, phase, node, 1)
}

// jobs lists the board the way the server does: sorted by name.
func (w *world) jobs() []api.Job {
	list := make([]api.Job, 0, len(w.board))
	for _, job := range w.board {
		list = append(list, job)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list
}

// forget throws away the waiting result of a job.
func (w *world) forget(name string) {
	kept := w.waiting[:0:0]
	for _, f := range w.waiting {
		if f.Job != name {
			kept = append(kept, f)
		}
	}
	w.waiting = kept
}

// round plays one round at the given time and returns what the brain decided.
func (w *world) round(now time.Time) []Action {
	// 1. Ask the runner what has finished, and keep it until it has been reported.
	w.waiting = append(w.waiting, w.runner.Collect(now)...)

	// 2. Ask the brain.
	actions := Decide(me, w.jobs(), w.runner.Running(), w.waiting)

	if w.beforeApply != nil {
		w.beforeApply()
	}

	// 3. Carry the actions out, like the real hands will.
	for _, a := range actions {
		w.carryOut(a, now)
	}
	return actions
}

// carryOut does what the real agent will do for one action.
func (w *world) carryOut(a Action, now time.Time) {
	switch a.Kind {
	case Claim:
		if w.serverDown {
			return
		}
		job, found := w.board[a.Job]
		if !found || job.Version != a.Version {
			return // 404 or 409: the claim is refused, so the job is NOT started
		}
		job.Status = api.JobStatus{Phase: "Running", Node: me}
		job.Version++
		w.board[a.Job] = job
		w.runner.Start(a.Job, now)

	case Report:
		if w.serverDown {
			return // never arrived: keep the result and try again next round
		}
		job, found := w.board[a.Job]
		if !found || job.Version != a.Version {
			w.forget(a.Job) // 404 or 409: the job is no longer mine, drop the result
			return
		}
		job.Status = api.JobStatus{Phase: a.Outcome, Node: me}
		job.Version++
		w.board[a.Job] = job
		if w.loseReply {
			return // the server did it, but the agent never heard: keep the result
		}
		w.forget(a.Job)

	case Stop:
		w.runner.Stop(a.Job)

	case Drop:
		w.forget(a.Job)
	}
}

// expectBoard checks a job's phase and version on the board.
func (w *world) expectBoard(name, phase string, version int) {
	w.t.Helper()
	job := w.board[name]
	if job.Status.Phase != phase || job.Version != version {
		w.t.Errorf("job %s: expected %s at version %d, got %s at version %d",
			name, phase, version, job.Status.Phase, job.Version)
	}
}

// expectNothingRunning checks the runner has no job.
func (w *world) expectNothingRunning() {
	w.t.Helper()
	if len(w.runner.Running()) != 0 {
		w.t.Errorf("expected nothing running, got %v", w.runner.Running())
	}
}

// TestStoryHappyPath: Scheduled -> Running -> Succeeded, one step at a time. This is
// where Running turns into Succeeded: the runner's result is reported by the brain's
// Report action.
func TestStoryHappyPath(t *testing.T) {
	w := newWorld(t, 10, runner.Succeeded)
	w.add("a", "Scheduled", me)

	// 10:00:00 - the job has just been scheduled to me: claim it.
	expectActions(t, w.round(sec(0)), []Action{claim("a", 1)})
	w.expectBoard("a", "Running", 2)

	// 10:00:05 - running normally.
	expectActions(t, w.round(sec(5)), nil)
	w.expectBoard("a", "Running", 2)

	// 10:00:10 - the timer rings: the result is reported.
	expectActions(t, w.round(sec(10)), []Action{report("a", 2, runner.Succeeded)})
	w.expectBoard("a", "Succeeded", 3)
	w.expectNothingRunning()
	if len(w.waiting) != 0 {
		t.Errorf("the result was reported, so nothing should be waiting, got %v", w.waiting)
	}

	// 10:00:15 - finished: nothing more to do, ever.
	expectActions(t, w.round(sec(15)), nil)
	w.expectBoard("a", "Succeeded", 3)
}

// TestStoryFailedJob: the same path, but the pretend job fails.
func TestStoryFailedJob(t *testing.T) {
	w := newWorld(t, 10, runner.Failed)
	w.add("a", "Scheduled", me)

	w.round(sec(0))
	expectActions(t, w.round(sec(10)), []Action{report("a", 2, runner.Failed)})

	w.expectBoard("a", "Failed", 3)
}

// TestStoryTwoJobsSideBySide: both are claimed together and both finish together, each
// with its own ending (the endings are given in the order of the names).
func TestStoryTwoJobsSideBySide(t *testing.T) {
	w := newWorld(t, 10, runner.Succeeded, runner.Failed)
	w.add("a", "Scheduled", me)
	w.add("b", "Scheduled", me)

	expectActions(t, w.round(sec(0)), []Action{claim("a", 1), claim("b", 1)})
	expectActions(t, w.round(sec(10)), []Action{
		report("a", 2, runner.Succeeded),
		report("b", 2, runner.Failed),
	})

	w.expectBoard("a", "Succeeded", 3)
	w.expectBoard("b", "Failed", 3)
}

// TestStoryAJobIsClaimedOnlyOnce: the agent sees the same Scheduled job in every round
// until it has claimed it. After that it must never claim it again.
func TestStoryAJobIsClaimedOnlyOnce(t *testing.T) {
	w := newWorld(t, 10, runner.Succeeded)
	w.add("a", "Scheduled", me)

	w.round(sec(0))
	for second := 1; second < 10; second++ {
		expectActions(t, w.round(sec(second)), nil)
	}

	w.expectBoard("a", "Running", 2) // claimed once: version 1 -> 2, and no more
}

// TestStoryRestartedAgentReportsItsJobAsFailed: the agent was restarted. The board still
// says the job is Running on this node, but the new runner knows nothing about it.
func TestStoryRestartedAgentReportsItsJobAsFailed(t *testing.T) {
	w := newWorld(t, 10, runner.Succeeded)
	w.board["a"] = boardJob("a", "Running", me, 5)

	expectActions(t, w.round(sec(0)), []Action{report("a", 5, runner.Failed)})

	w.expectBoard("a", "Failed", 6)
	expectActions(t, w.round(sec(1)), nil)
}

// TestStoryControllerSendsTheJobBack: the job is running, then the controller sends it
// back to Pending. The agent must stop it, and never report anything for it, even when
// its timer would have rung.
func TestStoryControllerSendsTheJobBack(t *testing.T) {
	w := newWorld(t, 10, runner.Succeeded)
	w.add("a", "Scheduled", me)
	w.round(sec(0)) // claimed, running

	w.board["a"] = boardJob("a", "Pending", "", 3) // the controller sent it back

	expectActions(t, w.round(sec(5)), []Action{stop("a")})
	w.expectNothingRunning()

	expectActions(t, w.round(sec(15)), nil) // the timer would have rung by now
	w.expectBoard("a", "Pending", 3)        // and nothing stale was reported
}

// TestStoryAWaitingResultIsDroppedWhenTheJobMovedOn: the job finishes, but the report
// cannot be sent (the server is down). Meanwhile the controller sends the job back. When
// the server returns, the old result must be thrown away, not reported.
func TestStoryAWaitingResultIsDroppedWhenTheJobMovedOn(t *testing.T) {
	w := newWorld(t, 10, runner.Succeeded)
	w.add("a", "Scheduled", me)
	w.round(sec(0))

	w.serverDown = true
	expectActions(t, w.round(sec(10)), []Action{report("a", 2, runner.Succeeded)}) // fails to arrive
	if len(w.waiting) != 1 {
		t.Fatalf("the result must be kept, got %v", w.waiting)
	}

	w.board["a"] = boardJob("a", "Pending", "", 3) // the controller sent it back
	w.serverDown = false

	expectActions(t, w.round(sec(15)), []Action{drop("a")})
	if len(w.waiting) != 0 {
		t.Errorf("the stale result must be thrown away, got %v", w.waiting)
	}
	w.expectBoard("a", "Pending", 3)
}

// TestStoryTheReportIsRetriedWhileTheServerIsDown: a result is kept, and the same Report
// is asked for again every round, until the server answers.
func TestStoryTheReportIsRetriedWhileTheServerIsDown(t *testing.T) {
	w := newWorld(t, 10, runner.Succeeded)
	w.add("a", "Scheduled", me)
	w.round(sec(0))

	w.serverDown = true
	expectActions(t, w.round(sec(10)), []Action{report("a", 2, runner.Succeeded)})
	expectActions(t, w.round(sec(11)), []Action{report("a", 2, runner.Succeeded)})
	w.expectBoard("a", "Running", 2) // nothing has reached the server

	w.serverDown = false
	expectActions(t, w.round(sec(12)), []Action{report("a", 2, runner.Succeeded)})

	w.expectBoard("a", "Succeeded", 3)
	expectActions(t, w.round(sec(13)), nil)
}

// TestStoryALostReplyIsNotReportedTwice: the server applies the report, but the agent never
// hears. Next round it sees the board already says Succeeded, and drops its result. The
// job is written once, not twice.
func TestStoryALostReplyIsNotReportedTwice(t *testing.T) {
	w := newWorld(t, 10, runner.Succeeded)
	w.add("a", "Scheduled", me)
	w.round(sec(0))

	w.loseReply = true
	expectActions(t, w.round(sec(10)), []Action{report("a", 2, runner.Succeeded)})
	w.expectBoard("a", "Succeeded", 3)
	if len(w.waiting) != 1 {
		t.Fatalf("the agent never heard the answer, so it keeps the result, got %v", w.waiting)
	}

	w.loseReply = false
	expectActions(t, w.round(sec(11)), []Action{drop("a")})

	w.expectBoard("a", "Succeeded", 3) // still version 3: no second write
	expectActions(t, w.round(sec(12)), nil)
}

// TestStoryAClaimThatIsRefusedDoesNotStartTheJob: between the agent reading the board and
// claiming the job, the controller took it away. The server refuses the claim (409), so
// the job must not be started.
func TestStoryAClaimThatIsRefusedDoesNotStartTheJob(t *testing.T) {
	w := newWorld(t, 10, runner.Succeeded)
	w.add("a", "Scheduled", me)
	w.beforeApply = func() { w.board["a"] = boardJob("a", "Pending", "", 2) }

	expectActions(t, w.round(sec(0)), []Action{claim("a", 1)})

	w.expectNothingRunning()
	w.expectBoard("a", "Pending", 2)

	w.beforeApply = nil
	expectActions(t, w.round(sec(1)), nil) // nothing is left to do
}

// TestStoryAReportThatIsRefusedIsDropped: the result is ready, but the controller sent the
// job back after the agent had looked. The server refuses the report (409), and the agent
// throws the result away, so the stale outcome never lands.
func TestStoryAReportThatIsRefusedIsDropped(t *testing.T) {
	w := newWorld(t, 10, runner.Succeeded)
	w.add("a", "Scheduled", me)
	w.round(sec(0))
	w.beforeApply = func() { w.board["a"] = boardJob("a", "Pending", "", 3) }

	expectActions(t, w.round(sec(10)), []Action{report("a", 2, runner.Succeeded)})

	w.expectBoard("a", "Pending", 3)
	if len(w.waiting) != 0 {
		t.Errorf("a refused result must be dropped, got %v", w.waiting)
	}

	w.beforeApply = nil
	expectActions(t, w.round(sec(11)), nil)
}

// TestStoryJobsOfOtherNodesAreLeftAlone: a job on another node never changes, however many
// rounds go by.
func TestStoryJobsOfOtherNodesAreLeftAlone(t *testing.T) {
	w := newWorld(t, 10, runner.Succeeded)
	w.add("a", "Running", "node-2")
	w.add("b", "Scheduled", "node-2")

	for second := 0; second < 30; second += 5 {
		expectActions(t, w.round(sec(second)), nil)
	}

	w.expectBoard("a", "Running", 1)
	w.expectBoard("b", "Scheduled", 1)
	w.expectNothingRunning()
}
