// Package scheduler decides which node each waiting job should run on.
//
// It is the "brain" of the scheduler and nothing else: it takes a snapshot of the
// board (the jobs and the nodes) and returns its decisions. It does no HTTP, reads
// no clock and saves nothing, so it is easy to test with plain lists.
//
// The scheduler program (cmd/mo-scheduler) is the "hands": it fetches the
// snapshot from the server, calls Schedule, and writes the decisions back.
package scheduler

import (
	"sort"

	"github.com/SardaKartik/miniorch/internal/api"
)

// Assignment says "put this job on this node".
type Assignment struct {
	Job  string // the job's name
	Node string // the node's name

	// Version is the job's version at the moment the scheduler looked at it. The
	// program that writes the decision sends it back, so the board can refuse the
	// write if the job has changed since (the decision is then out of date).
	Version int
}

// freeGPUs works out, for every Ready node, how many GPUs nobody is using.
//
//	free = the node's GPUs, minus the GPUs of jobs Scheduled or Running on it
//
// Nodes that are not Ready are left out of the result, so they can never be
// chosen. We rebuild this from the board every time and remember nothing between
// rounds.
func freeGPUs(jobs []api.Job, nodes []api.Node) map[string]int {
	free := make(map[string]int)
	// For each machine that is Ready, write its full GPU count in the ledger.
	// NotReady machines never get a line, so they can never be picked.
	for _, n := range nodes {
		if n.Status.Phase == "Ready" {
			free[n.Name] = n.Spec.GPUs
		}
	}
	// Now subtract the GPUs that are already taken. The ledger holds NODES, not
	// jobs. Each job that is holding GPUs (Scheduled or Running) is looked at, and
	// its GPUs are taken off the line of the node it sits on. Jobs that are
	// Pending, Succeeded or Failed hold nothing, so they are skipped.
	for _, j := range jobs {
		// Only jobs that are really holding GPUs count: Scheduled or Running.
		if j.Status.Phase != "Scheduled" && j.Status.Phase != "Running" {
			continue
		}
		// only count them against nodes we track (the Ready ones).
		if _, tracked := free[j.Status.Node]; tracked {
			free[j.Status.Node] -= j.Spec.GPUs
		}
	}
	return free
}

// waitingJobs returns the jobs that need a node: Pending with no node yet. The
// most urgent come first (higher priority) and jobs with the same priority are
// ordered by name so the result is always the same.
func waitingJobs(jobs []api.Job) []api.Job {
	var waiting []api.Job
	for _, j := range jobs {
		if j.Status.Phase == "Pending" && j.Status.Node == "" {
			waiting = append(waiting, j)
		}
	}

	sort.Slice(waiting, func(a, b int) bool {
		if waiting[a].Spec.Priority != waiting[b].Spec.Priority {
			return waiting[a].Spec.Priority > waiting[b].Spec.Priority
		}
		return waiting[a].Name < waiting[b].Name
	})
	return waiting
}

// pickNode chooses the node for one job: among the nodes with enough free GPUs,
// the one that would be left with the FEWEST free GPUs ("best fit"). That packs
// jobs tightly and keeps the big empty nodes for big jobs. If two nodes tie, the
// first name wins (names is already sorted).
//
// The second value is false when no node has enough free GPUs.
func pickNode(job api.Job, names []string, free map[string]int) (string, bool) {
	best := ""
	bestLeft := 0
	found := false

	for _, name := range names {
		left := free[name] - job.Spec.GPUs // GPUs that would remain after placing the job
		if left < 0 {
			continue // does not fit on this node
		}
		// The first node that fits is taken at once (!found), so the starting value
		// of bestLeft never matters. After that, a node replaces the best only if it
		// leaves STRICTLY fewer GPUs free. '<' (not '<=') keeps the FIRST node on a tie.
		if !found || left < bestLeft {
			best, bestLeft, found = name, left, true
		}
	}
	return best, found
}

// Schedule decides where the waiting jobs should run.
//
// It returns one Assignment for every Pending job that fits on some Ready node.
// A job that fits nowhere is left out: it stays Pending and will be tried again
// next time. The inputs are not changed.
func Schedule(jobs []api.Job, nodes []api.Node) []Assignment {
	// 1. How many GPUs are free on each Ready node right now?
	free := freeGPUs(jobs, nodes)

	// 2. Node names in a fixed order, so ties are always broken the same way.
	// (Go maps have no order, so we sort the names ourselves).
	names := make([]string, 0, len(free))
	for name := range free {
		names = append(names, name)
	}
	sort.Strings(names)

	// 3. Place the waiting jobs one by one, most urgent first.
	var assignments []Assignment
	for _, job := range waitingJobs(jobs) {
		node, found := pickNode(job, names, free)
		if !found {
			continue // nothing fits: the job stays Pending
		}

		// Take the GPUs off that node NOW, so the next job in this same round
		// sees the smaller number and cannot get the same GPUs. `free` is only a
		// scratch pad for this call: the board is NOT touched here, and nothing
		// is remembered afterwards.
		free[node] -= job.Spec.GPUs
		assignments = append(assignments, Assignment{Job: job.Name, Node: node, Version: job.Version})
	}
	// The decisions are only returned. Writing them to the board is the job of
	// cmd/mo-scheduler (the "hands").
	return assignments
}
