package controller

import (
	"fmt"
	"time"

	"github.com/SardaKartik/miniorch/internal/api"
)

// Decide works out what the controller should do, from what it knows:
//
//   - now: the time now. It is passed in (never read from a clock here), so a test can
//     say "it is 10:00:30" and never wait.
//   - timeout: how long a node may stay silent before it counts as dead.
//   - nodes: every node on the board, as just read from the server.
//   - jobs: every job on the board, as just read from the server.
//
// It returns the actions in this order:
//
//  1. a MarkNotReady for every Ready node that has been silent for longer than timeout
//     (in the order of nodes)
//  2. a SendBack for every Scheduled or Running job whose node is NotReady, or is not on
//     the board (in the order of jobs)
//
// It only looks: it changes none of its inputs and sends nothing, so the same inputs
// always give the same answer.
func Decide(now time.Time, timeout time.Duration, nodes []api.Node, jobs []api.Job) []Action {
	var actions []Action

	// Page 1: has anyone stopped waving?
	for _, node := range nodes {
		// Only a Ready node can "go silent". One that is already NotReady has been
		// dealt with, and marking it again would do nothing.
		if node.Status.Phase != "Ready" {
			continue
		}

		// How long since this node last said "I'm alive"? now.Sub(t) is the time
		// between t and now, as a duration.
		silent := now.Sub(node.Status.LastHeartbeat)

		// A node that has NEVER sent a heartbeat has the zero time as its last
		// heartbeat. That always counts as silent, whatever the timeout. It gets its own
		// message, because subtracting the zero time gives the biggest duration Go can
		// hold, which is nonsense to read.
		never := node.Status.LastHeartbeat.IsZero()

		// "Longer than" means strictly longer: a node that is exactly on the limit
		// still gets the benefit of the doubt.
		if never || silent > timeout {
			reason := fmt.Sprintf("no heartbeat for %s", silent.Round(time.Second))
			if never {
				reason = "it has never sent a heartbeat"
			}
			actions = append(actions, Action{
				Kind:    MarkNotReady,
				Name:    node.Name,
				Version: node.Version,
				Reason:  reason,
			})
		}
	}

	// Page 2: does a dead node still hold jobs?
	//
	// A node counts as dead here if the BOARD says it is NotReady, or if it is not on the
	// board at all (it was deleted). A node that page 1 has only JUST marked NotReady is
	// still Ready on the board, so its jobs wait until the next round. That is on purpose:
	// the scheduler must never see a dead node that still looks Ready, and if the mark is
	// refused (the node sent a heartbeat at the last second), its jobs stay where they are.

	// phases maps each node's name to its phase on the board, so we can look a node up
	// by name with one lookup.
	phases := make(map[string]string, len(nodes))
	for _, node := range nodes {
		phases[node.Name] = node.Status.Phase
	}

	for _, job := range jobs {
		// Only a job that has been given a node and is not finished can be stuck on one.
		if job.Status.Phase != "Scheduled" && job.Status.Phase != "Running" {
			continue
		}

		phase, onBoard := phases[job.Status.Node]
		var reason string
		switch {
		case !onBoard:
			reason = fmt.Sprintf("node %s is not on the board", job.Status.Node)
		case phase == "NotReady":
			reason = fmt.Sprintf("node %s is NotReady", job.Status.Node)
		default:
			continue // the job is on a healthy node, nothing to do
		}

		actions = append(actions, Action{
			Kind:    SendBack,
			Name:    job.Name,
			Version: job.Version,
			Reason:  reason,
		})
	}

	return actions
}
