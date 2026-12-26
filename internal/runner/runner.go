// Package runner is the part of the agent that actually runs a job.
//
// For now nothing real runs: the Fake runner only PRETENDS. It starts a timer
// when a job is started, and when the timer rings it tosses a coin to decide
// whether the job succeeded or failed. Later a real runner (a Docker container, a
// vLLM process) can replace it without any change to the agent's own logic,
// because the agent only talks to the Runner interface below.
//
// A runner never blocks and starts no goroutines. The agent asks it "has anything
// finished?" every round, so a pretend job that "runs for a minute" can never stop
// the agent from sending its heartbeats.
package runner

import "time"

// These are the two ways a job can end. They are spelled exactly like the job
// phases of the same name, so the agent can send them to the server as they are.
const (
	Succeeded = "Succeeded"
	Failed    = "Failed"
)

// Finished says that one job has ended, and how.
//
// The field names start with a capital letter so that other packages (the agent)
// can read them. A lowercase field is private to its own package.
type Finished struct {
	Job     string // the job's name
	Outcome string // Succeeded or Failed
}

// Runner is what the agent needs from whatever really runs jobs.
//
// The time (now) is always passed in, never read from the clock inside, so a test
// can say "it is 10:00:05" and check the result without waiting (the same idea as
// the server's clock).
type Runner interface {
	// Start begins running a job. Starting a job that is already running does
	// nothing (it does NOT restart its timer), so the agent can safely ask twice.
	Start(job string, now time.Time)

	// Stop abandons a job without reporting any result. Stopping a job that is not
	// running does nothing.
	Stop(job string)

	// IsRunning says whether the job is running right now.
	IsRunning(job string) bool

	// Running lists the names of every job that is running now, sorted by name.
	Running() []string

	// Collect returns the jobs that have ended by the time now, sorted by name.
	// Each job is returned exactly once: after this call it is no longer running.
	Collect(now time.Time) []Finished
}
