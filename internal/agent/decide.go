package agent

import (
	"github.com/SardaKartik/miniorch/internal/api"
	"github.com/SardaKartik/miniorch/internal/runner"
)

// Decide works out what the agent should do, from four things it knows:
//
//   - node: the name of this machine
//   - jobs: every job on the board, as just read from the server
//   - running: the names of the jobs the runner is running right now
//   - finished: results that have been collected but not reported yet
//
// It returns the actions in three groups, in this order:
//
//  1. for the jobs on the board that are on this node (in the order of the jobs):
//     Claim a job that was just scheduled to me, or Report a lost job as Failed
//  2. for the waiting results (in the order of finished):
//     Report the result if the job is still mine, otherwise Drop it
//  3. for the jobs the runner is running (in the order of running):
//     Stop any job that is no longer mine
//
// It only looks: it changes none of its inputs and sends nothing, so the same
// inputs always give the same answer.
func Decide(node string, jobs []api.Job, running []string, finished []runner.Finished) []Action {
	// Turn the two lists into "sets" (a map of name -> true) so we can ask "is this
	// job in the list?" with one lookup, instead of searching the list each time.
	//
	// isRunning holds the names of the jobs the RUNNER has going (what this agent is
	// really doing). It is not the job's phase on the board: the board's phase is
	// job.Status.Phase, and comparing the two is how we spot a lost job.
	//
	// hasResult holds only the NAMES of jobs that have a result waiting. The result
	// itself (Succeeded or Failed) stays in the finished list.
	isRunning := make(map[string]bool)
	for _, name := range running {
		isRunning[name] = true
	}
	hasResult := make(map[string]bool)
	for _, f := range finished {
		hasResult[f.Job] = true
	}

	// byName lets us find a job on the board by its name with one lookup. We need it
	// for the waiting results below: each result only knows its job's name, and we
	// must see what the board says about that job now.
	byName := make(map[string]api.Job)
	for _, job := range jobs {
		byName[job.Name] = job
	}

	var actions []Action

	for _, job := range jobs {
		// A job on another node (or on no node yet) is none of my business.
		if job.Status.Node != node {
			continue
		}

		switch job.Status.Phase {
		case "Scheduled":
			// The scheduler gave me this job and I have not started it: claim it.
			//
			// The version is the one we just read from the board. The hands send it
			// back with the claim, so the server refuses the claim (409) if the job
			// has changed since, for example if the controller took it away. In that
			// case the job is not started.
			if !isRunning[job.Name] {
				actions = append(actions, Action{Kind: Claim, Job: job.Name, Version: job.Version})
			}

		case "Running":
			// The board says I am running it, but the runner knows nothing about it
			// and no result is waiting: I have lost it (for example I was restarted).
			// An agent that loses its own job reports Failed. It never sets Pending:
			// only the controller sends a job back.
			//
			// We cannot know how the job really ended, because it is gone, so Failed
			// is our decision. Reporting at all matters: otherwise the board would
			// show the job as Running for ever.
			//
			// "No result waiting" matters: a job whose result has been collected but
			// not reported yet also looks like this, and it did NOT fail.
			if !isRunning[job.Name] && !hasResult[job.Name] {
				actions = append(actions, Action{
					Kind:    Report,
					Job:     job.Name,
					Version: job.Version,
					Outcome: runner.Failed,
				})
			}
		}
	}

	// Results that are waiting to be reported. For each one, look at what the board
	// says about that job RIGHT NOW. Only if it is still Running on this node am I
	// still its owner, so only then do I report. Otherwise the job has moved on
	// without me (the controller sent it back, it was deleted, it was re-scheduled,
	// or my earlier report did arrive and it is already finished): my result is stale
	// and reporting it could overwrite the new owner's work, so I throw it away.
	for _, f := range finished {
		job, onBoard := byName[f.Job]
		if onBoard && job.Status.Node == node && job.Status.Phase == "Running" {
			actions = append(actions, Action{
				Kind:    Report,
				Job:     f.Job,
				Version: job.Version,
				Outcome: f.Outcome,
			})
		} else {
			actions = append(actions, Action{Kind: Drop, Job: f.Job})
		}
	}

	// Jobs my runner is running. If the board says a job is no longer mine, stop
	// running it: someone else owns it now (the controller sent it back to Pending,
	// it was deleted, it was given to another node, or it has already finished).
	// A job still Scheduled or Running on my node is still mine, so leave it going.
	for _, name := range running {
		job, onBoard := byName[name]
		mine := onBoard && job.Status.Node == node &&
			(job.Status.Phase == "Scheduled" || job.Status.Phase == "Running")
		if !mine {
			actions = append(actions, Action{Kind: Stop, Job: name})
		}
	}

	return actions
}
