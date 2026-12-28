// Package agent is the "brain" of the agent: the decisions, and nothing else.
//
// It takes a snapshot of the board (the jobs), what the runner is running, and the
// results that are waiting to be reported, and it returns a list of Actions. It does
// no HTTP, starts no job and reads no clock, so it is easy to test with plain lists.
//
// The agent program (cmd/mo-agent) is the "hands": it reads the board, calls Decide,
// and carries each Action out. It is the same split as the scheduler.
package agent

// Kind says which sort of Action it is.
//
// It is a named type (not a plain string) so the compiler stops us from mixing it
// up with any other string.
type Kind string

const (
	// Claim: a job was scheduled on this node. Tell the server it is Running, and
	// only if the server accepts, start the job.
	Claim Kind = "Claim"

	// Report: a job has ended. Tell the server how (Succeeded or Failed).
	Report Kind = "Report"

	// Stop: this node is running a job that is no longer its own (the controller
	// sent it back, or it was deleted). Stop running it. Nothing is sent to the
	// server.
	//
	// Stop acts on a job that is STILL RUNNING: it lives in the runner, as a timer.
	//
	// Example: job A is running on node-1 and its timer ends at 10:00:30. At 10:00:10
	// the controller sends A back to Pending. The agent sees "A is not mine" and
	// stops A's timer, so the runner does not pretend to keep running a job that
	// belongs to someone else.
	Stop Kind = "Stop"

	// Drop: a result is waiting to be reported for a job that is no longer this
	// node's. Throw the result away. Nothing is sent to the server.
	//
	// Drop acts on a job that has ALREADY FINISHED: its result lives in the agent's
	// own list of results that are waiting to be reported.
	//
	// Example: job B finished at 10:00:20, so its result ("Succeeded") is in the
	// agent's list. The report to the server failed (a network hiccup), so the agent
	// keeps the result and plans to try again. Meanwhile the controller sends B back
	// to Pending and the scheduler puts B on node-2. If the agent now retried, it
	// would tell the server "B Succeeded", and the server could be fooled into
	// accepting an old result for a job that node-2 is about to run. So the agent
	// throws the result away.
	//
	// Stop and Drop are separate because they clean up two different places (the
	// runner and the agent's list), and one job can need both: a timer that is still
	// running AND an older result that is still waiting.
	Drop Kind = "Drop"
)

// Action is one thing the hands must do.
type Action struct {
	Kind Kind   // what to do
	Job  string // the job's name

	// Version is the version of the job at the moment the brain looked at it. The
	// hands send it back with the write, so the server refuses (409) if the job has
	// changed since. Used by Claim and Report. Stop and Drop write nothing to the
	// server, so they leave it 0.
	Version int

	// Outcome is how the job ended: Succeeded or Failed. Used by Report only.
	Outcome string
}
