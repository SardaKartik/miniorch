// Package controller is the "brain" of the controller: the decisions, and nothing else.
//
// The controller is the manager. It notices that a machine has stopped sending
// heartbeats and marks it NotReady, and it takes the jobs of a dead machine back, so
// the scheduler can give them to a healthy one.
//
// The brain takes a snapshot of the board (the nodes and the jobs) and the time, and
// returns a list of Actions. It does no HTTP and reads no clock, so it is easy to test
// with plain lists. The controller program (cmd/mo-controller) is the "hands": it reads
// the board, calls Decide, and carries each Action out. It is the same split as the
// scheduler and the agent.
package controller

// Kind says which sort of Action it is.
//
// It is a named type (not a plain string) so the compiler stops us from mixing it
// up with any other string.
type Kind string

const (
	// MarkNotReady: a node has stopped sending heartbeats. Write its phase NotReady.
	//
	// This only stops NEW jobs from being given to the node (the scheduler skips nodes
	// that are not Ready). It does not touch the jobs the node already holds: that is
	// what SendBack is for.
	MarkNotReady Kind = "MarkNotReady"

	// SendBack: a job is on a node that is gone (NotReady, or no longer on the board).
	// Put the job back to Pending, with no node, so the scheduler can place it again.
	//
	// The job did not fail: the MACHINE did. So the job goes back to the waiting pile
	// and gets another chance on a healthy node, instead of being marked Failed.
	SendBack Kind = "SendBack"
)

// Action is one thing the hands must do.
type Action struct {
	Kind Kind // what to do

	// Name is the name of the node (for MarkNotReady) or of the job (for SendBack).
	Name string

	// Version is the version of that node or job at the moment the brain looked at it.
	// The hands send it back with the write, so the server refuses (409) if it has
	// changed since. For example a heartbeat that arrives a moment before we write
	// NotReady makes the node's version move on, and the node stays Ready.
	Version int

	// Reason says why, in words, for the person reading the controller's output.
	Reason string
}
