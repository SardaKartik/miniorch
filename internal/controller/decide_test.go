// This file tests the controller's brain (Decide) without any network.
//
// There are two kinds of test:
//
//  1. Tables of situations. Each row gives the time, the timeout, the nodes and the jobs,
//     and the exact list of actions the brain must answer.
//
//  2. Stories, played in a tiny simulated world: a board, the real scheduler's brain, and
//     a few lines that carry out the controller's actions the way the real controller
//     will (refusing a write whose version is out of date). They show a node dying and
//     its job being rescued, and the awkward cases: a heartbeat at the last second, a
//     deleted node, a node that comes back, and the same action arriving twice.
//
// Nothing here waits: the time is a plain value passed in.
//
// Run with:
//
//	go test ./internal/controller/
package controller

import (
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/SardaKartik/miniorch/internal/api"
	"github.com/SardaKartik/miniorch/internal/scheduler"
)

// ---------------------------------------------------------------------------
// Helpers to say things briefly
// ---------------------------------------------------------------------------

// t0 is "10:00:00". sec(n) is n seconds later.
var t0 = time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

func sec(n int) time.Time { return t0.Add(time.Duration(n) * time.Second) }

// timeout is the silence the tests allow before a node counts as dead.
const timeout = 20 * time.Second

// node builds a node as it is on the board.
func node(name, phase string, lastBeat time.Time, version int) api.Node {
	return api.Node{
		Name:    name,
		Spec:    api.NodeSpec{GPUs: 4},
		Status:  api.NodeStatus{Phase: phase, LastHeartbeat: lastBeat},
		Version: version,
	}
}

// job builds a job as it is on the board.
func job(name, phase, onNode string, version int) api.Job {
	return api.Job{
		Name:    name,
		Spec:    api.JobSpec{Image: "img", GPUs: 1},
		Status:  api.JobStatus{Phase: phase, Node: onNode},
		Version: version,
	}
}

func markNotReady(name string, version int) Action {
	return Action{Kind: MarkNotReady, Name: name, Version: version}
}

func sendBack(name string, version int) Action {
	return Action{Kind: SendBack, Name: name, Version: version}
}

// withoutReasons blanks the Reason of every action, so a test can compare the parts that
// matter (what, who, which version) and check the wording separately.
func withoutReasons(actions []Action) []Action {
	out := make([]Action, len(actions))
	for i, a := range actions {
		a.Reason = ""
		out[i] = a
	}
	return out
}

// expectActions compares two lists of actions, ignoring the Reason. An empty list and
// nothing at all are the same thing.
func expectActions(t *testing.T, got, want []Action) {
	t.Helper()
	got = withoutReasons(got)
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("wrong actions\n got:  %+v\n want: %+v", got, want)
	}
}

// situation is one row of a table: what the brain is given, and what it must say.
type situation struct {
	name  string
	now   time.Time
	limit time.Duration // 0 means "use the standard timeout"
	nodes []api.Node
	jobs  []api.Job
	want  []Action
}

// runSituations runs every row as its own test.
func runSituations(t *testing.T, rows []situation) {
	t.Helper()
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			limit := row.limit
			if limit == 0 {
				limit = timeout
			}
			expectActions(t, Decide(row.now, limit, row.nodes, row.jobs), row.want)
		})
	}
}

// ---------------------------------------------------------------------------
// Page 1: has anyone stopped waving?
// ---------------------------------------------------------------------------

func TestSilentNodes(t *testing.T) {
	runSituations(t, []situation{
		{
			name: "an empty board: nothing to do",
			now:  sec(30),
			want: nil,
		},
		{
			name:  "a node that waved 2 seconds ago is fine",
			now:   sec(30),
			nodes: []api.Node{node("n1", "Ready", sec(28), 4)},
			want:  nil,
		},
		{
			name:  "silent for 25 seconds: mark it NotReady, with the version read",
			now:   sec(30),
			nodes: []api.Node{node("n1", "Ready", sec(5), 7)},
			want:  []Action{markNotReady("n1", 7)},
		},
		{
			name:  "silent for exactly the timeout: not yet (strictly longer is needed)",
			now:   sec(30),
			nodes: []api.Node{node("n1", "Ready", sec(10), 3)},
			want:  nil,
		},
		{
			name:  "one nanosecond over the timeout: mark it",
			now:   sec(30).Add(time.Nanosecond),
			nodes: []api.Node{node("n1", "Ready", sec(10), 3)},
			want:  []Action{markNotReady("n1", 3)},
		},
		{
			name:  "already NotReady: nothing more to mark",
			now:   sec(30),
			nodes: []api.Node{node("n1", "NotReady", sec(1), 2)},
			want:  nil,
		},
		{
			name:  "a node with no phase at all is not a Ready node: left alone",
			now:   sec(30),
			nodes: []api.Node{node("n1", "", sec(1), 2)},
			want:  nil,
		},
		{
			name:  "a node that never sent a heartbeat: mark it",
			now:   sec(30),
			nodes: []api.Node{node("n1", "Ready", time.Time{}, 1)},
			want:  []Action{markNotReady("n1", 1)},
		},
		{
			name:  "never heartbeated counts as silent even with an enormous timeout",
			now:   sec(30),
			limit: 1000 * time.Hour,
			nodes: []api.Node{node("n1", "Ready", time.Time{}, 1)},
			want:  []Action{markNotReady("n1", 1)},
		},
		{
			name:  "a heartbeat time in the future (clocks slightly off) is not silence",
			now:   sec(30),
			nodes: []api.Node{node("n1", "Ready", sec(40), 2)},
			want:  nil,
		},
		{
			name:  "a longer timeout forgives a longer silence",
			now:   sec(100),
			limit: 2 * time.Minute,
			nodes: []api.Node{node("n1", "Ready", sec(0), 2)},
			want:  nil,
		},
		{
			name:  "a shorter timeout is stricter",
			now:   sec(30),
			limit: time.Second,
			nodes: []api.Node{node("n1", "Ready", sec(27), 2)},
			want:  []Action{markNotReady("n1", 2)},
		},
		{
			name: "several nodes: only the silent Ready ones, in the order of the board",
			now:  sec(30),
			nodes: []api.Node{
				node("a", "Ready", sec(29), 1),     // fine
				node("b", "Ready", sec(0), 2),      // silent
				node("c", "NotReady", sec(0), 3),   // already marked
				node("d", "Ready", sec(1), 4),      // silent
				node("e", "Ready", sec(10), 5),     // exactly on the limit
				node("f", "Ready", time.Time{}, 6), // never heartbeated
			},
			want: []Action{markNotReady("b", 2), markNotReady("d", 4), markNotReady("f", 6)},
		},
	})
}

// TestTheReasonSaysWhy: the output is read by people, so the reasons must be clear.
func TestTheReasonSaysWhy(t *testing.T) {
	nodes := []api.Node{
		node("silent", "Ready", sec(5), 1),                             // 25 seconds
		node("rounded", "Ready", sec(5).Add(-400*time.Millisecond), 1), // 25.4 seconds
		node("never", "Ready", time.Time{}, 1),
	}

	got := Decide(sec(30), timeout, nodes, nil)

	want := map[string]string{
		"silent":  "no heartbeat for 25s",
		"rounded": "no heartbeat for 25s", // rounded to whole seconds
		"never":   "it has never sent a heartbeat",
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 actions, got %+v", got)
	}
	for _, a := range got {
		if a.Reason != want[a.Name] {
			t.Errorf("node %s: expected the reason %q, got %q", a.Name, want[a.Name], a.Reason)
		}
	}
}

// ---------------------------------------------------------------------------
// Page 2: does a dead node still hold jobs?
// ---------------------------------------------------------------------------

func TestJobsOnDeadNodes(t *testing.T) {
	dead := node("dead", "NotReady", sec(1), 5)
	healthy := node("ok", "Ready", sec(29), 3)

	runSituations(t, []situation{
		{
			name:  "a Running job on a NotReady node is sent back, with the version read",
			now:   sec(30),
			nodes: []api.Node{dead},
			jobs:  []api.Job{job("a", "Running", "dead", 4)},
			want:  []Action{sendBack("a", 4)},
		},
		{
			name:  "a Scheduled job on a NotReady node is sent back too",
			now:   sec(30),
			nodes: []api.Node{dead},
			jobs:  []api.Job{job("a", "Scheduled", "dead", 2)},
			want:  []Action{sendBack("a", 2)},
		},
		{
			name: "a job on a node that is not on the board at all (deleted) is sent back",
			now:  sec(30),
			jobs: []api.Job{job("a", "Running", "gone", 6)},
			want: []Action{sendBack("a", 6)},
		},
		{
			name:  "a job on a healthy node is left alone",
			now:   sec(30),
			nodes: []api.Node{healthy},
			jobs:  []api.Job{job("a", "Running", "ok", 4), job("b", "Scheduled", "ok", 2)},
			want:  nil,
		},
		{
			name:  "Pending jobs are never touched",
			now:   sec(30),
			nodes: []api.Node{dead},
			jobs:  []api.Job{job("a", "Pending", "", 1)},
			want:  nil,
		},
		{
			name:  "finished jobs are never touched, even on a dead or missing node",
			now:   sec(30),
			nodes: []api.Node{dead},
			jobs: []api.Job{
				job("a", "Succeeded", "dead", 5),
				job("b", "Failed", "dead", 5),
				job("c", "Succeeded", "gone", 5),
				job("d", "Failed", "gone", 5),
			},
			want: nil,
		},
		{
			name:  "only the jobs on the dead node go back",
			now:   sec(30),
			nodes: []api.Node{dead, healthy},
			jobs: []api.Job{
				job("a", "Running", "dead", 1),
				job("b", "Running", "ok", 2),
				job("c", "Scheduled", "dead", 3),
				job("d", "Running", "gone", 4),
				job("e", "Pending", "", 5),
				job("f", "Succeeded", "dead", 6),
			},
			want: []Action{sendBack("a", 1), sendBack("c", 3), sendBack("d", 4)},
		},
	})
}

func TestTheReasonForSendingAJobBack(t *testing.T) {
	nodes := []api.Node{node("dead", "NotReady", sec(1), 5)}
	jobs := []api.Job{job("a", "Running", "dead", 1), job("b", "Running", "gone", 2)}

	got := Decide(sec(30), timeout, nodes, jobs)

	if len(got) != 2 {
		t.Fatalf("expected 2 actions, got %+v", got)
	}
	if got[0].Reason != "node dead is NotReady" {
		t.Errorf("expected 'node dead is NotReady', got %q", got[0].Reason)
	}
	if got[1].Reason != "node gone is not on the board" {
		t.Errorf("expected 'node gone is not on the board', got %q", got[1].Reason)
	}
}

// ---------------------------------------------------------------------------
// The two pages together
// ---------------------------------------------------------------------------

// TestAJobWaitsOneRoundForItsNodeToBeMarked: page 2 acts only on nodes the BOARD says are
// NotReady, so a node that is silent but still Ready has its jobs left alone this round.
// They go back in the next round, once the mark has landed.
func TestAJobWaitsOneRoundForItsNodeToBeMarked(t *testing.T) {
	jobs := []api.Job{job("a", "Running", "n1", 4)}

	round1 := Decide(sec(60), timeout, []api.Node{node("n1", "Ready", sec(0), 3)}, jobs)
	round2 := Decide(sec(62), timeout, []api.Node{node("n1", "NotReady", sec(0), 4)}, jobs)

	expectActions(t, round1, []Action{markNotReady("n1", 3)}) // only the mark: the job waits
	expectActions(t, round2, []Action{sendBack("a", 4)})      // now the job goes back
}

// TestTheMarksComeBeforeTheSendBacks: the actions are in two groups, in this order.
func TestTheMarksComeBeforeTheSendBacks(t *testing.T) {
	nodes := []api.Node{
		node("silent", "Ready", sec(0), 1),
		node("dead", "NotReady", sec(0), 2),
	}
	jobs := []api.Job{job("x", "Running", "dead", 3)}

	got := Decide(sec(60), timeout, nodes, jobs)

	expectActions(t, got, []Action{markNotReady("silent", 1), sendBack("x", 3)})
}

// TestTheBrainNeverTouchesAHealthyCluster: fresh heartbeats and jobs on healthy nodes give no
// actions at all, whatever the phases.
func TestTheBrainNeverTouchesAHealthyCluster(t *testing.T) {
	nodes := []api.Node{node("a", "Ready", sec(29), 1), node("b", "Ready", sec(30), 1)}
	var jobs []api.Job
	for _, phase := range []string{"Pending", "Scheduled", "Running", "Succeeded", "Failed"} {
		jobs = append(jobs, job("a-"+phase, phase, "a", 2), job("b-"+phase, phase, "b", 2))
	}

	got := Decide(sec(30), timeout, nodes, jobs)

	if len(got) != 0 {
		t.Errorf("a healthy cluster needs no action, got %+v", got)
	}
}

// ---------------------------------------------------------------------------
// Properties that must always hold
// ---------------------------------------------------------------------------

// mixedBoard is a board with a bit of everything.
func mixedBoard() ([]api.Node, []api.Job) {
	nodes := []api.Node{
		node("ok", "Ready", sec(29), 1),
		node("silent", "Ready", sec(0), 2),
		node("dead", "NotReady", sec(0), 3),
		node("never", "Ready", time.Time{}, 4),
	}
	jobs := []api.Job{
		job("a", "Running", "ok", 1),
		job("b", "Running", "silent", 2),
		job("c", "Scheduled", "dead", 3),
		job("d", "Running", "gone", 4),
		job("e", "Pending", "", 5),
		job("f", "Succeeded", "dead", 6),
	}
	return nodes, jobs
}

func TestDecideDoesNotChangeItsInputs(t *testing.T) {
	nodes, jobs := mixedBoard()
	nodesBefore := append([]api.Node(nil), nodes...)
	jobsBefore := append([]api.Job(nil), jobs...)

	Decide(sec(30), timeout, nodes, jobs)

	if !reflect.DeepEqual(nodes, nodesBefore) || !reflect.DeepEqual(jobs, jobsBefore) {
		t.Error("Decide must not change the lists it was given")
	}
}

func TestDecideGivesTheSameAnswerTwice(t *testing.T) {
	nodes, jobs := mixedBoard()

	first := Decide(sec(30), timeout, nodes, jobs)
	second := Decide(sec(30), timeout, nodes, jobs)

	if !reflect.DeepEqual(first, second) {
		t.Errorf("the answer changed between two calls:\n %+v\n %+v", first, second)
	}
}

// TestEveryActionIsWellFormed: a mark names a Ready node, a send-back names a job that is
// Scheduled or Running, and every action carries a version and a reason.
func TestEveryActionIsWellFormed(t *testing.T) {
	nodes, jobs := mixedBoard()
	nodePhase := map[string]string{}
	for _, n := range nodes {
		nodePhase[n.Name] = n.Status.Phase
	}
	jobPhase := map[string]string{}
	for _, j := range jobs {
		jobPhase[j.Name] = j.Status.Phase
	}

	for _, a := range Decide(sec(30), timeout, nodes, jobs) {
		if a.Version == 0 || a.Reason == "" {
			t.Errorf("every action needs a version and a reason, got %+v", a)
		}
		switch a.Kind {
		case MarkNotReady:
			if nodePhase[a.Name] != "Ready" {
				t.Errorf("only a Ready node may be marked, got %+v", a)
			}
		case SendBack:
			if p := jobPhase[a.Name]; p != "Scheduled" && p != "Running" {
				t.Errorf("only a Scheduled or Running job may be sent back, got %+v", a)
			}
		default:
			t.Errorf("unknown kind of action: %+v", a)
		}
	}
}

// ---------------------------------------------------------------------------
// Stories: a simulated world, played round by round
// ---------------------------------------------------------------------------

// world is a tiny stand-in for the server and the hands. It holds a board, and it carries
// out actions the way the real server would: a write whose version is out of date is
// refused, and nothing changes.
type world struct {
	t     *testing.T
	nodes map[string]api.Node
	jobs  map[string]api.Job
}

func newWorld(t *testing.T) *world {
	return &world{t: t, nodes: map[string]api.Node{}, jobs: map[string]api.Job{}}
}

// addNode puts a Ready node on the board at version 1, last heard from at the given time.
func (w *world) addNode(name string, lastBeat time.Time) {
	w.nodes[name] = node(name, "Ready", lastBeat, 1)
}

// addJob puts a job on the board at version 1.
func (w *world) addJob(name, phase, onNode string) {
	w.jobs[name] = job(name, phase, onNode, 1)
}

// heartbeat is what the server does for an agent's heartbeat: stamp the time, make the node
// Ready, and count it as a change.
func (w *world) heartbeat(name string, at time.Time) {
	n := w.nodes[name]
	n.Status.LastHeartbeat = at
	n.Status.Phase = "Ready"
	n.Version++
	w.nodes[name] = n
}

// lists gives the board the way the server lists it: sorted by name.
func (w *world) lists() ([]api.Node, []api.Job) {
	var nodes []api.Node
	for _, n := range w.nodes {
		nodes = append(nodes, n)
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Name < nodes[j].Name })
	var jobs []api.Job
	for _, j := range w.jobs {
		jobs = append(jobs, j)
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].Name < jobs[j].Name })
	return nodes, jobs
}

// decide asks the brain, without carrying anything out yet.
func (w *world) decide(now time.Time) []Action {
	nodes, jobs := w.lists()
	return Decide(now, timeout, nodes, jobs)
}

// apply carries out one action. It returns false when the server would refuse it (the
// thing is gone, or its version has moved on).
func (w *world) apply(a Action) bool {
	switch a.Kind {
	case MarkNotReady:
		n, found := w.nodes[a.Name]
		if !found || n.Version != a.Version {
			return false
		}
		n.Status.Phase = "NotReady" // the last-seen time is kept
		n.Version++
		w.nodes[a.Name] = n
	case SendBack:
		j, found := w.jobs[a.Name]
		if !found || j.Version != a.Version {
			return false
		}
		j.Status = api.JobStatus{Phase: "Pending"} // back to waiting, with no node
		j.Version++
		w.jobs[a.Name] = j
	}
	return true
}

// controllerRound plays one round of the controller: decide, then carry everything out.
func (w *world) controllerRound(now time.Time) []Action {
	actions := w.decide(now)
	for _, a := range actions {
		w.apply(a)
	}
	return actions
}

// schedulerRound plays one round of the real scheduler's brain on this board, writing each
// decision with the version it read.
func (w *world) schedulerRound() int {
	nodes, jobs := w.lists()
	placed := 0
	for _, a := range scheduler.Schedule(jobs, nodes) {
		j, found := w.jobs[a.Job]
		if !found || j.Version != a.Version {
			continue
		}
		j.Status = api.JobStatus{Phase: "Scheduled", Node: a.Node}
		j.Version++
		w.jobs[a.Job] = j
		placed++
	}
	return placed
}

func (w *world) expectNode(name, phase string, version int) {
	w.t.Helper()
	n := w.nodes[name]
	if n.Status.Phase != phase || n.Version != version {
		w.t.Errorf("node %s: expected %s at version %d, got %s at version %d", name, phase, version, n.Status.Phase, n.Version)
	}
}

func (w *world) expectJob(name, phase, onNode string, version int) {
	w.t.Helper()
	j := w.jobs[name]
	if j.Status.Phase != phase || j.Status.Node != onNode || j.Version != version {
		w.t.Errorf("job %s: expected %s on %q at version %d, got %s on %q at version %d",
			name, phase, onNode, version, j.Status.Phase, j.Status.Node, j.Version)
	}
}

// TestStoryANodeDiesAndItsJobIsRescued: the whole point. n1 runs a job and then goes silent.
// The controller marks it NotReady, the next round sends the job back, and the scheduler gives
// it to the healthy n2.
func TestStoryANodeDiesAndItsJobIsRescued(t *testing.T) {
	w := newWorld(t)
	w.addNode("n1", sec(0))
	w.addNode("n2", sec(0))
	w.addJob("a", "Running", "n1")

	// Rounds every 5 seconds. n2 keeps waving. n1 waves until second 5, then the power goes.
	for now := 0; now <= 25; now += 5 {
		w.heartbeat("n2", sec(now))
		if now <= 5 {
			w.heartbeat("n1", sec(now))
		}
		expectActions(t, w.controllerRound(sec(now)), nil) // up to 20 seconds of silence is fine
	}

	// Second 30: n1 has been silent for 25 seconds. It is marked NotReady, but its job waits.
	w.heartbeat("n2", sec(30))
	expectActions(t, w.controllerRound(sec(30)), []Action{markNotReady("n1", 3)})
	w.expectNode("n1", "NotReady", 4)
	w.expectJob("a", "Running", "n1", 1) // still there: page 2 waits one round

	// Second 35: n1 is NotReady on the board, so its job goes back to Pending.
	w.heartbeat("n2", sec(35))
	expectActions(t, w.controllerRound(sec(35)), []Action{sendBack("a", 1)})
	w.expectJob("a", "Pending", "", 2)

	// The scheduler sees a waiting job and skips the NotReady node.
	if placed := w.schedulerRound(); placed != 1 {
		t.Fatalf("the scheduler should place the rescued job, placed %d", placed)
	}
	w.expectJob("a", "Scheduled", "n2", 3)

	// From now on the controller has nothing to do.
	for now := 40; now <= 60; now += 5 {
		w.heartbeat("n2", sec(now))
		expectActions(t, w.controllerRound(sec(now)), nil)
		if w.schedulerRound() != 0 {
			t.Fatal("nothing is waiting, so the scheduler has nothing to place")
		}
	}
	w.expectNode("n1", "NotReady", 4)
	w.expectJob("a", "Scheduled", "n2", 3)
}

// TestStoryAHeartbeatAtTheLastSecondSavesTheNode: the controller decides to mark n1, but a
// heartbeat arrives before the write. The server refuses the mark (the node's version moved
// on), so the node stays Ready and its job is never sent back.
func TestStoryAHeartbeatAtTheLastSecondSavesTheNode(t *testing.T) {
	w := newWorld(t)
	w.addNode("n1", sec(0)) // version 1, last heard at second 0
	w.addJob("a", "Running", "n1")

	actions := w.decide(sec(30)) // the controller reads the board and decides...
	expectActions(t, actions, []Action{markNotReady("n1", 1)})
	w.heartbeat("n1", sec(30)) // ...but the node waves just before the write
	applied := w.apply(actions[0])

	if applied {
		t.Error("the server must refuse a mark based on an out-of-date version")
	}
	w.expectNode("n1", "Ready", 2)
	w.expectJob("a", "Running", "n1", 1)
	expectActions(t, w.controllerRound(sec(35)), nil) // the next round finds nothing to do
	w.expectJob("a", "Running", "n1", 1)
}

// TestStoryADeletedNodeReleasesItsJobsAtOnce: a node that is removed from the board needs no
// mark, and its job goes back in the very next round.
func TestStoryADeletedNodeReleasesItsJobsAtOnce(t *testing.T) {
	w := newWorld(t)
	w.addNode("n2", sec(0))
	w.addJob("a", "Scheduled", "n1") // n1 is not on the board

	expectActions(t, w.controllerRound(sec(5)), []Action{sendBack("a", 1)})

	w.expectJob("a", "Pending", "", 2)
	w.schedulerRound()
	w.expectJob("a", "Scheduled", "n2", 3)
}

// TestStoryANodeThatComesBackIsTrustedAgain: n1 is marked NotReady, then its agent starts
// waving again. The server makes it Ready (that is what a heartbeat does), and the controller
// leaves it, and any job it is given afterwards, alone.
func TestStoryANodeThatComesBackIsTrustedAgain(t *testing.T) {
	w := newWorld(t)
	w.addNode("n1", sec(0))
	w.controllerRound(sec(30)) // silent: marked NotReady
	w.expectNode("n1", "NotReady", 2)

	w.heartbeat("n1", sec(40)) // it is back
	w.expectNode("n1", "Ready", 3)
	w.addJob("b", "Running", "n1") // a job given to it after it came back

	for now := 45; now <= 60; now += 5 {
		w.heartbeat("n1", sec(now))
		expectActions(t, w.controllerRound(sec(now)), nil)
	}
	w.expectJob("b", "Running", "n1", 1)
}

// TestStoryOnlyTheDeadNodesJobsMove: the rescue touches exactly the dead node's unfinished
// jobs, and nothing else, not even the version.
func TestStoryOnlyTheDeadNodesJobsMove(t *testing.T) {
	w := newWorld(t)
	w.addNode("n1", sec(0)) // will go silent
	w.addNode("n2", sec(0))
	w.addJob("a", "Running", "n1")
	w.addJob("b", "Running", "n2")
	w.addJob("c", "Succeeded", "n1")
	w.addJob("d", "Pending", "")

	for now := 5; now <= 40; now += 5 {
		w.heartbeat("n2", sec(now))
		w.controllerRound(sec(now))
	}

	w.expectJob("a", "Pending", "", 2)     // rescued
	w.expectJob("b", "Running", "n2", 1)   // on a healthy node
	w.expectJob("c", "Succeeded", "n1", 1) // finished: its result is kept
	w.expectJob("d", "Pending", "", 1)     // was already waiting
	w.expectNode("n2", "Ready", 1+8)       // only heartbeats changed n2
}

// TestStoryTheSameActionTwiceChangesTheBoardOnce: two controllers (or one retrying) send the
// same SendBack. The second one carries an out-of-date version and is refused, so the job is
// sent back once, not twice.
func TestStoryTheSameActionTwiceChangesTheBoardOnce(t *testing.T) {
	w := newWorld(t)
	w.nodes["n1"] = node("n1", "NotReady", sec(0), 2)
	w.addJob("a", "Running", "n1")
	actions := w.decide(sec(30))
	expectActions(t, actions, []Action{sendBack("a", 1)})

	first := w.apply(actions[0])
	second := w.apply(actions[0])

	if !first || second {
		t.Errorf("expected the first write to land and the second to be refused, got %v and %v", first, second)
	}
	w.expectJob("a", "Pending", "", 2) // version 1 -> 2, and no further
}

// TestStoryAJobSentBackIsNotSentBackAgain: once a job is Pending with no node it is nobody's
// business, however many rounds go by.
func TestStoryAJobSentBackIsNotSentBackAgain(t *testing.T) {
	w := newWorld(t)
	w.nodes["n1"] = node("n1", "NotReady", sec(0), 2)
	w.addJob("a", "Running", "n1")

	w.controllerRound(sec(30))
	for now := 35; now <= 60; now += 5 {
		if got := w.controllerRound(sec(now)); len(got) != 0 {
			t.Fatalf("round at %d: expected nothing, got %+v", now, got)
		}
	}

	w.expectJob("a", "Pending", "", 2)
}

// TestStoryMessagesMentionTheNode: the reasons carry the node's name, so the output explains
// itself.
func TestStoryMessagesMentionTheNode(t *testing.T) {
	w := newWorld(t)
	w.addNode("node-7", sec(0))
	w.addJob("a", "Running", "node-7")

	first := w.controllerRound(sec(30))
	second := w.controllerRound(sec(35))

	if len(first) != 1 || !strings.Contains(first[0].Reason, "no heartbeat for 30s") {
		t.Errorf("expected the silence in the reason, got %+v", first)
	}
	if len(second) != 1 || !strings.Contains(second[0].Reason, "node-7") {
		t.Errorf("expected the node's name in the reason, got %+v", second)
	}
}
