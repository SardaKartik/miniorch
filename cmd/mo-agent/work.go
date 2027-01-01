package main

import (
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/SardaKartik/miniorch/internal/agent"
	"github.com/SardaKartik/miniorch/internal/runner"
)

// worker is the "hands" of the agent for jobs. It holds what the agent remembers from
// one round to the next, and does one round of job work at a time.
//
// The brain (agent.Decide) only decides. The worker carries the decisions out.
type worker struct {
	cfg config

	// jobRunner is the jobs this agent is running right now.
	jobRunner runner.Runner

	// waiting is the results of jobs that have ended but that the server has not
	// accepted yet. A result stays here until the server accepts it (or the job turns
	// out not to be ours any more), so it is not lost when the server is busy.
	waiting []runner.Finished
}

// newWorker builds a worker with the pretend runner, set up from the agent's settings.
func newWorker(cfg config) *worker {
	return &worker{
		cfg:       cfg,
		jobRunner: runner.NewFake(cfg.jobDuration, cfg.newDecide()),
	}
}

// forget throws away the waiting result of one job, if there is one.
//
// A Go list has no "remove this item" operation. The usual way is to build a NEW list
// that holds everything EXCEPT the item, and use that instead:
//
//	waiting = [A, B, C]      forget("B")      waiting = [A, C]
//
// So we go through the old list, copy every result whose job is not the one being
// forgotten into `kept`, and then make `kept` the new waiting list. If the job has no
// result waiting, `kept` is a copy of the whole list and nothing changes.
func (w *worker) forget(job string) {
	var kept []runner.Finished
	for _, f := range w.waiting {
		if f.Job != job {
			kept = append(kept, f)
		}
	}
	w.waiting = kept
}

// carryOut does what the brain asked for, for one action.
func (w *worker) carryOut(a agent.Action, now time.Time, stdout, stderr io.Writer) {
	switch a.Kind {
	case agent.Claim:
		// Tell the server FIRST, and start the job only if the server accepts. If the
		// job was taken away since we read it, the server refuses (409) and the job is
		// never started.
		err := putStatus(w.cfg, a.Job, "Running", a.Version)
		switch {
		case err == nil:
			w.jobRunner.Start(a.Job, now)
			fmt.Fprintf(stdout, "claimed job %q: running it\n", a.Job)
		case errors.Is(err, errJobChanged), errors.Is(err, errJobGone):
			fmt.Fprintf(stderr, "warning: job %q was changed or deleted before I could claim it, so I did not start it\n", a.Job)
		default:
			// A network problem, a server error, or a refused request. The job is not
			// started; the board still says Scheduled, so the next round tries again.
			fmt.Fprintf(stderr, "warning: cannot claim job %q: %v\n", a.Job, err)
		}

	case agent.Report:
		err := putStatus(w.cfg, a.Job, a.Outcome, a.Version)
		switch {
		case err == nil:
			w.forget(a.Job)
			fmt.Fprintf(stdout, "reported job %q as %s\n", a.Job, a.Outcome)
		case errors.Is(err, errJobChanged), errors.Is(err, errJobGone):
			// The job moved on without me: my result is out of date.
			w.forget(a.Job)
			fmt.Fprintf(stderr, "warning: job %q was changed or deleted, so I dropped its result\n", a.Job)
		case errors.Is(err, errRefused):
			// My own request was wrong (a bug). Sending it again would be refused
			// again for ever, so the result is dropped.
			w.forget(a.Job)
			fmt.Fprintf(stderr, "warning: the server refused the result for job %q, so I dropped it: %v\n", a.Job, err)
		default:
			// A network problem or a server error: keep the result in the pile. The
			// brain will ask for the same report again next round.
			fmt.Fprintf(stderr, "warning: cannot report job %q (%v), will try again next round\n", a.Job, err)
		}

	case agent.Stop:
		w.jobRunner.Stop(a.Job)
		fmt.Fprintf(stdout, "stopped job %q: it is no longer mine\n", a.Job)

	case agent.Drop:
		w.forget(a.Job)
		fmt.Fprintf(stdout, "dropped the old result for job %q: it is no longer mine\n", a.Job)
	}
}

// round does one round of job work. Problems are printed as warnings and never stop
// the agent: the next round simply tries again.
func (w *worker) round(now time.Time, stdout, stderr io.Writer) {
	// 1. Look at the board. If we cannot, there is nothing to decide on.
	jobs, err := listJobs(w.cfg)
	if err != nil {
		fmt.Fprintln(stderr, "warning:", err)
		return
	}

	// 2. Ask the runner what has ended since last time. Keep the results until the
	//    server has accepted them.
	w.waiting = append(w.waiting, w.jobRunner.Collect(now)...)

	// 3. Ask the brain what to do.
	actions := agent.Decide(w.cfg.name, jobs, w.jobRunner.Running(), w.waiting)

	// 4. Carry the actions out, one after another.
	for _, a := range actions {
		w.carryOut(a, now, stdout, stderr)
	}
}
