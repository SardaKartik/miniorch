package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/SardaKartik/miniorch/internal/controller"
)

// carryOut does what the brain asked for, for one action. The result is printed, and a
// problem is a warning that never stops the controller: the next round simply looks at
// the board again and works it out from scratch.
func carryOut(cfg config, a controller.Action, stdout, stderr io.Writer) {
	// What we are acting on, in words, and the call that does it.
	var thing string
	var err error
	switch a.Kind {
	case controller.MarkNotReady:
		thing = fmt.Sprintf("node %s", a.Name)
		err = markNodeNotReady(cfg, a.Name, a.Version)
	case controller.SendBack:
		thing = fmt.Sprintf("job %q", a.Name)
		err = sendJobBack(cfg, a.Name, a.Version)
	default:
		return
	}
	switch {
	case err == nil:
		if a.Kind == controller.MarkNotReady {
			fmt.Fprintf(stdout, "marked node %s NotReady: %s\n", a.Name, a.Reason)
		} else {
			fmt.Fprintf(stdout, "sent job %q back to Pending: %s\n", a.Name, a.Reason)
		}
	case errors.Is(err, errChanged):
		// Someone changed it after we read the board. For example a heartbeat arrived a
		// moment before we marked the node. Our decision is out of date, so we drop it.
		fmt.Fprintf(stderr, "warning: %s changed before I could act on it, will look again next round\n", thing)
	case errors.Is(err, errGone):
		fmt.Fprintf(stderr, "warning: %s is already gone, nothing to do\n", thing)
	case errors.Is(err, errRefused):
		// Our own request was wrong (a bug). Sending it again would be refused again.
		fmt.Fprintf(stderr, "warning: the server refused the update of %s: %v\n", thing, err)
	default:
		fmt.Fprintf(stderr, "warning: cannot update %s (%v), will try again next round\n", thing, err)
	}
}

// round does one round of the controller: read the board, ask the brain, carry the
// actions out. Problems are printed as warnings and never stop the controller.
func round(cfg config, stdout, stderr io.Writer) {
	// 1. Read the board: the JOBS first, then the NODES.
	//
	// The order matters. A machine can register and be given a job a moment later. If we
	// read the nodes first, that job could show up in our list of jobs while the machine
	// is missing from our (older) list of nodes, and we would wrongly send the job back.
	// Reading the nodes second means any node a job points at was already there.
	jobs, err := listJobs(cfg)
	if err != nil {
		fmt.Fprintln(stderr, "warning: cannot read the board, so nothing is done this round:", err)
		return
	}
	nodes, now, err := listNodes(cfg)
	if err != nil {
		// If we carried on with no nodes, every node would look deleted and every job
		// would be sent back. One failed read means we do nothing this round.
		fmt.Fprintln(stderr, "warning: cannot read the board, so nothing is done this round:", err)
		return
	}

	// 2. Ask the brain. `now` is the SERVER's time, read from its reply.
	actions := controller.Decide(now, cfg.nodeTimeout, nodes, jobs)

	// 3. Carry the actions out, one after another.
	for _, a := range actions {
		carryOut(cfg, a, stdout, stderr)
	}
}
