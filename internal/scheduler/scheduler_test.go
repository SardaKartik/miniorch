package scheduler

import (
	"reflect"
	"testing"

	"github.com/SardaKartik/miniorch/internal/api"
)

// ---------------------------------------------------------------------------
// Small helpers, so each test reads like a sentence.
// ---------------------------------------------------------------------------

// node builds a node with the given name, GPU count and phase.
func node(name string, gpus int, phase string) api.Node {
	return api.Node{
		Name:   name,
		Spec:   api.NodeSpec{GPUs: gpus},
		Status: api.NodeStatus{Phase: phase},
	}
}

// job builds a job with the given name, GPUs, priority, phase and node.
// Use "" for node when the job has none yet.
func job(name string, gpus, priority int, phase, onNode string) api.Job {
	return api.Job{
		Name:   name,
		Spec:   api.JobSpec{Image: "img", GPUs: gpus, Priority: priority},
		Status: api.JobStatus{Phase: phase, Node: onNode},
	}
}

// pending builds a job that is waiting for a node.
func pending(name string, gpus, priority int) api.Job {
	return job(name, gpus, priority, "Pending", "")
}

// asMap turns the answer into job -> node, which is easy to compare.
func asMap(as []Assignment) map[string]string {
	m := make(map[string]string)
	for _, a := range as {
		m[a.Job] = a.Node
	}
	return m
}

// ---------------------------------------------------------------------------
// freeGPUs
// ---------------------------------------------------------------------------

func TestFreeGPUsCountsReadyNodes(t *testing.T) {
	nodes := []api.Node{node("n1", 4, "Ready"), node("n2", 2, "Ready")}

	got := freeGPUs(nil, nodes)

	want := map[string]int{"n1": 4, "n2": 2}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestFreeGPUsLeavesOutNotReadyNodes(t *testing.T) {
	nodes := []api.Node{node("n1", 4, "Ready"), node("n2", 8, "NotReady")}

	got := freeGPUs(nil, nodes)

	if _, there := got["n2"]; there {
		t.Errorf("a NotReady node must not appear, got %v", got)
	}
}

func TestFreeGPUsSubtractsScheduledAndRunning(t *testing.T) {
	nodes := []api.Node{node("n1", 8, "Ready")}
	jobs := []api.Job{
		job("a", 2, 0, "Scheduled", "n1"),
		job("b", 3, 0, "Running", "n1"),
	}

	got := freeGPUs(jobs, nodes)

	if got["n1"] != 3 {
		t.Errorf("8 - 2 - 3 should leave 3, got %d", got["n1"])
	}
}

func TestFreeGPUsIgnoresJobsThatHoldNothing(t *testing.T) {
	nodes := []api.Node{node("n1", 4, "Ready")}
	jobs := []api.Job{
		pending("p", 2, 0),
		job("s", 2, 0, "Succeeded", "n1"),
		job("f", 2, 0, "Failed", "n1"),
	}

	got := freeGPUs(jobs, nodes)

	if got["n1"] != 4 {
		t.Errorf("Pending/Succeeded/Failed jobs hold no GPUs, got %d free", got["n1"])
	}
}

func TestFreeGPUsJobOnNotReadyOrUnknownNodeIsIgnored(t *testing.T) {
	nodes := []api.Node{node("n1", 4, "Ready"), node("n2", 4, "NotReady")}
	jobs := []api.Job{
		job("a", 2, 0, "Running", "n2"),    // node is NotReady
		job("b", 2, 0, "Running", "ghost"), // node does not exist
		job("c", 2, 0, "Running", "n1"),    // counts
	}

	got := freeGPUs(jobs, nodes)

	want := map[string]int{"n1": 2}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// ---------------------------------------------------------------------------
// waitingJobs
// ---------------------------------------------------------------------------

func names(jobs []api.Job) []string {
	var out []string
	for _, j := range jobs {
		out = append(out, j.Name)
	}
	return out
}

func TestWaitingJobsOnlyPendingWithoutNode(t *testing.T) {
	jobs := []api.Job{
		pending("wait", 1, 0),
		job("run", 1, 0, "Running", "n1"),
		job("sched", 1, 0, "Scheduled", "n1"),
		job("done", 1, 0, "Succeeded", "n1"),
		job("bad", 1, 0, "Failed", "n1"),
		job("pendingWithNode", 1, 0, "Pending", "n1"),
	}

	got := names(waitingJobs(jobs))

	if !reflect.DeepEqual(got, []string{"wait"}) {
		t.Errorf("got %v, want [wait]", got)
	}
}

func TestWaitingJobsHigherPriorityFirstThenName(t *testing.T) {
	jobs := []api.Job{
		pending("c", 1, 1),
		pending("b", 1, 10),
		pending("a", 1, 1),
		pending("d", 1, 10),
	}

	got := names(waitingJobs(jobs))

	want := []string{"b", "d", "a", "c"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestWaitingJobsNoneWaiting(t *testing.T) {
	if got := waitingJobs(nil); len(got) != 0 {
		t.Errorf("expected nothing, got %v", got)
	}
}

// ---------------------------------------------------------------------------
// pickNode
// ---------------------------------------------------------------------------

func TestPickNodeBestFit(t *testing.T) {
	free := map[string]int{"big": 8, "small": 2, "mid": 4}
	order := []string{"big", "mid", "small"}

	got, ok := pickNode(pending("j", 2, 0), order, free)

	if !ok || got != "small" {
		t.Errorf("want small (tightest fit), got %q ok=%v", got, ok)
	}
}

func TestPickNodeSkipsNodesThatAreTooSmall(t *testing.T) {
	free := map[string]int{"a": 1, "b": 6}

	got, ok := pickNode(pending("j", 4, 0), []string{"a", "b"}, free)

	if !ok || got != "b" {
		t.Errorf("want b, got %q ok=%v", got, ok)
	}
}

func TestPickNodeExactFitAllowed(t *testing.T) {
	got, ok := pickNode(pending("j", 4, 0), []string{"a"}, map[string]int{"a": 4})

	if !ok || got != "a" {
		t.Errorf("a job that exactly fills a node must fit, got %q ok=%v", got, ok)
	}
}

func TestPickNodeNothingFits(t *testing.T) {
	_, ok := pickNode(pending("j", 5, 0), []string{"a", "b"}, map[string]int{"a": 4, "b": 2})

	if ok {
		t.Error("expected no node")
	}
}

func TestPickNodeNoNodesAtAll(t *testing.T) {
	if _, ok := pickNode(pending("j", 1, 0), nil, map[string]int{}); ok {
		t.Error("expected no node")
	}
}

func TestPickNodeTieGoesToFirstName(t *testing.T) {
	free := map[string]int{"a": 4, "b": 4}

	got, _ := pickNode(pending("j", 2, 0), []string{"a", "b"}, free)

	if got != "a" {
		t.Errorf("a tie must go to the first name, got %q", got)
	}
}

// ---------------------------------------------------------------------------
// Schedule
// ---------------------------------------------------------------------------

// TestScheduleWorkedExample is the example from the design discussion.
func TestScheduleWorkedExample(t *testing.T) {
	nodes := []api.Node{
		node("node-1", 4, "Ready"),
		node("node-2", 2, "Ready"),
		node("node-3", 8, "NotReady"),
	}
	jobs := []api.Job{
		job("a", 2, 5, "Running", "node-1"),
		pending("b", 2, 10),
		pending("c", 4, 1),
		pending("d", 1, 1),
	}

	got := asMap(Schedule(jobs, nodes))

	want := map[string]string{"b": "node-1", "d": "node-2"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v (c must wait)", got, want)
	}
}

func TestScheduleNoNodes(t *testing.T) {
	if got := Schedule([]api.Job{pending("a", 1, 0)}, nil); len(got) != 0 {
		t.Errorf("expected nothing, got %v", got)
	}
}

func TestScheduleNoJobs(t *testing.T) {
	if got := Schedule(nil, []api.Node{node("n1", 4, "Ready")}); len(got) != 0 {
		t.Errorf("expected nothing, got %v", got)
	}
}

func TestScheduleNoReadyNode(t *testing.T) {
	nodes := []api.Node{node("n1", 4, "NotReady")}

	if got := Schedule([]api.Job{pending("a", 1, 0)}, nodes); len(got) != 0 {
		t.Errorf("a job must not go to a NotReady node, got %v", got)
	}
}

func TestScheduleJobTooBigStaysOut(t *testing.T) {
	nodes := []api.Node{node("n1", 4, "Ready"), node("n2", 4, "Ready")}

	// 6 GPUs in total are free, but no single node has 6: a job lives on ONE node.
	if got := Schedule([]api.Job{pending("big", 6, 0)}, nodes); len(got) != 0 {
		t.Errorf("a job cannot be split over nodes, got %v", got)
	}
}

func TestScheduleTwoJobsNeverShareGPUs(t *testing.T) {
	nodes := []api.Node{node("n1", 4, "Ready")}
	jobs := []api.Job{pending("a", 3, 0), pending("b", 3, 0)}

	got := Schedule(jobs, nodes)

	// Only 4 GPUs exist: both 3-GPU jobs cannot fit. Exactly one is placed.
	if len(got) != 1 {
		t.Fatalf("expected exactly one assignment, got %v", got)
	}
	if got[0].Job != "a" {
		t.Errorf("a comes first by name, got %q", got[0].Job)
	}
}

func TestScheduleNeverOverfillsANode(t *testing.T) {
	nodes := []api.Node{node("n1", 4, "Ready"), node("n2", 2, "Ready")}
	var jobs []api.Job
	for _, n := range []string{"a", "b", "c", "d", "e", "f"} {
		jobs = append(jobs, pending(n, 1, 0))
	}

	got := Schedule(jobs, nodes)

	used := map[string]int{}
	for _, a := range got {
		used[a.Node]++
	}
	if used["n1"] > 4 || used["n2"] > 2 {
		t.Errorf("a node was overfilled: %v", used)
	}
	if len(got) != 6 {
		t.Errorf("all 6 one-GPU jobs fit in 6 GPUs, got %d", len(got))
	}
}

func TestSchedulePriorityDecidesWhoGetsTheLastGPUs(t *testing.T) {
	nodes := []api.Node{node("n1", 2, "Ready")}
	jobs := []api.Job{pending("low", 2, 1), pending("high", 2, 9)}

	got := asMap(Schedule(jobs, nodes))

	want := map[string]string{"high": "n1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the high priority job must win, got %v", got)
	}
}

func TestScheduleBigJobDoesNotBlockSmallOnes(t *testing.T) {
	nodes := []api.Node{node("n1", 2, "Ready")}
	jobs := []api.Job{pending("huge", 8, 100), pending("tiny", 1, 0)}

	got := asMap(Schedule(jobs, nodes))

	want := map[string]string{"tiny": "n1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("a job that does not fit is skipped, got %v", got)
	}
}

func TestScheduleCountsGPUsAlreadyInUse(t *testing.T) {
	nodes := []api.Node{node("n1", 4, "Ready")}
	jobs := []api.Job{
		job("busy", 3, 0, "Scheduled", "n1"),
		pending("new", 2, 0),
	}

	if got := Schedule(jobs, nodes); len(got) != 0 {
		t.Errorf("only 1 GPU is free, got %v", got)
	}
}

func TestScheduleFinishedJobsFreeTheirGPUs(t *testing.T) {
	nodes := []api.Node{node("n1", 4, "Ready")}
	jobs := []api.Job{
		job("old", 4, 0, "Succeeded", "n1"),
		pending("new", 4, 0),
	}

	got := asMap(Schedule(jobs, nodes))

	if got["new"] != "n1" {
		t.Errorf("a finished job holds no GPUs, got %v", got)
	}
}

func TestScheduleTieGoesToFirstNodeName(t *testing.T) {
	nodes := []api.Node{node("b", 4, "Ready"), node("a", 4, "Ready")}

	got := asMap(Schedule([]api.Job{pending("j", 2, 0)}, nodes))

	if got["j"] != "a" {
		t.Errorf("equal nodes: the first name wins, got %q", got["j"])
	}
}

func TestScheduleBestFitKeepsBigNodeFree(t *testing.T) {
	nodes := []api.Node{node("big", 8, "Ready"), node("small", 2, "Ready")}
	jobs := []api.Job{pending("a", 2, 0), pending("b", 8, 0)}

	got := asMap(Schedule(jobs, nodes))

	want := map[string]string{"a": "small", "b": "big"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestScheduleZeroGPUJobFitsAnywhereReady(t *testing.T) {
	nodes := []api.Node{node("n1", 0, "Ready")}

	got := asMap(Schedule([]api.Job{pending("cpu", 0, 0)}, nodes))

	if got["cpu"] != "n1" {
		t.Errorf("a job with no GPUs fits on a Ready node, got %v", got)
	}
}

func TestScheduleSkipsJobsThatAlreadyHaveANode(t *testing.T) {
	nodes := []api.Node{node("n1", 4, "Ready")}
	jobs := []api.Job{job("a", 1, 0, "Pending", "n1")}

	if got := Schedule(jobs, nodes); len(got) != 0 {
		t.Errorf("a job with a node must not be scheduled again, got %v", got)
	}
}

func TestScheduleDoesNotChangeItsInputs(t *testing.T) {
	nodes := []api.Node{node("n2", 4, "Ready"), node("n1", 4, "Ready")}
	jobs := []api.Job{pending("b", 1, 1), pending("a", 1, 9)}
	nodesBefore := append([]api.Node(nil), nodes...)
	jobsBefore := append([]api.Job(nil), jobs...)

	Schedule(jobs, nodes)

	if !reflect.DeepEqual(nodes, nodesBefore) || !reflect.DeepEqual(jobs, jobsBefore) {
		t.Error("Schedule changed the lists it was given (including their order)")
	}
}

func TestScheduleIsDeterministic(t *testing.T) {
	nodes := []api.Node{
		node("n1", 4, "Ready"), node("n2", 4, "Ready"), node("n3", 4, "Ready"),
	}
	var jobs []api.Job
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		jobs = append(jobs, pending(n, 2, 1))
	}

	first := Schedule(jobs, nodes)
	for i := range 50 {
		if again := Schedule(jobs, nodes); !reflect.DeepEqual(first, again) {
			t.Fatalf("run %d differed: %v vs %v", i, again, first)
		}
	}
}

func TestScheduleAssignmentsAreInPriorityOrder(t *testing.T) {
	nodes := []api.Node{node("n1", 8, "Ready")}
	jobs := []api.Job{pending("low", 1, 1), pending("high", 1, 9), pending("mid", 1, 5)}

	got := Schedule(jobs, nodes)

	var order []string
	for _, a := range got {
		order = append(order, a.Job)
	}
	if !reflect.DeepEqual(order, []string{"high", "mid", "low"}) {
		t.Errorf("got %v", order)
	}
}

// ---------------------------------------------------------------------------
// Versions: the decision remembers which version of the job it was based on.
// ---------------------------------------------------------------------------

// TestAssignmentCarriesTheJobsVersion: each decision is stamped with the version
// of the job it was made from, so the writer can send it back to the board.
func TestAssignmentCarriesTheJobsVersion(t *testing.T) {
	a := pending("a", 1, 0)
	a.Version = 3
	b := pending("b", 1, 0)
	b.Version = 8
	nodes := []api.Node{node("n1", 4, "Ready")}

	got := Schedule([]api.Job{a, b}, nodes)

	versions := make(map[string]int)
	for _, as := range got {
		versions[as.Job] = as.Version
	}
	if versions["a"] != 3 || versions["b"] != 8 {
		t.Errorf("expected a=3 and b=8, got %v", versions)
	}
}
