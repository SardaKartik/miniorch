package runner

import (
	"sort"
	"time"
)

// Fake is a pretend runner: it runs nothing for real. Starting a job only writes a
// note saying when the job's timer rings. When the timer rings, decide says whether
// the job succeeded or failed.
//
// A Fake is used by ONE caller at a time (the agent's loop), so it has no lock.
type Fake struct {
	duration time.Duration        // how long every pretend job takes
	decide   func() string        // called once when a job ends: returns Succeeded or Failed
	endsAt   map[string]time.Time // the notes: running job name -> when its timer rings
}

// This line makes the compiler check that Fake really has every action in Runner.
// It costs nothing when the program runs: if a method is missing or misspelled, the
// build fails here with a clear message.
var _ Runner = (*Fake)(nil)

// NewFake builds a fake runner with nothing running yet.
//
//   - duration is how long every pretend job takes.
//   - decide is where the ending of each job comes from. It is called once, when a
//     job's timer rings, and must return Succeeded or Failed. The agent passes a
//     random one (a fair coin by default). A test passes a fixed one, for example
//     "always Failed", so its result never changes.
func NewFake(duration time.Duration, decide func() string) *Fake {
	return &Fake{
		duration: duration,
		decide:   decide,
		endsAt:   make(map[string]time.Time),
	}
}

// Start begins a pretend job: it writes the note "this job's timer rings at
// now + duration". Starting a job that is already running does nothing, so its
// timer is NOT restarted. (The agent sees the same Scheduled job every round and
// will ask more than once.)
func (f *Fake) Start(job string, now time.Time) {
	// Is there already a note for this job? If so we are done: leave the old end
	// time as it is. Otherwise write the new one.
	if _, running := f.endsAt[job]; running {
		return
	}
	f.endsAt[job] = now.Add(f.duration)
}

// Stop abandons a job: the note is torn up and no result is ever reported for it.
// Stopping a job that is not running does nothing.
func (f *Fake) Stop(job string) {
	// delete on a name that is not in the map is safe and does nothing.
	delete(f.endsAt, job)
}

// IsRunning says whether there is a note for this job.
func (f *Fake) IsRunning(job string) bool {
	_, running := f.endsAt[job]
	return running
}

// Running lists the names of the running jobs, sorted by name. Go maps have no
// fixed order, so we sort, to give the same answer every time.
func (f *Fake) Running() []string {
	names := make([]string, 0, len(f.endsAt))
	for name := range f.endsAt {
		names = append(names, name)
	}
	// We sort by NAME, not by end time. The order does not change which jobs are
	// finished (each job is judged against its own end time, see Collect). It only
	// makes the answer predictable: the same jobs always come back in the same
	// order, which is what a test needs.
	sort.Strings(names)
	return names
}

// Collect returns the jobs whose timer has rung by the time now, sorted by name.
// For each one, decide is asked ONCE whether it succeeded or failed. A returned job
// is removed from the notes, so it is reported exactly once.
func (f *Fake) Collect(now time.Time) []Finished {
	var finished []Finished

	// Running() gives a sorted COPY of the names. That does two things: the jobs are
	// handled in a fixed order (so a test that gives a list of outcomes always gets
	// them in the same order), and it is safe to delete from the notes while we go
	// through the copy.
	for _, name := range f.Running() {
		// Has this job's own timer rung? If now is still EARLIER than its end time,
		// it is not finished yet: skip it and look at the next one.
		if now.Before(f.endsAt[name]) {
			continue
		}

		// The timer has rung. This is the only place decide is called: it is the
		// function that was handed to NewFake, and it gives the ending (Succeeded or
		// Failed). The logic of HOW it chooses (a coin, a fixed list) is not here: the
		// runner just uses the answer.
		finished = append(finished, Finished{Job: name, Outcome: f.decide()})

		// The outcome is not stored in the runner: it goes out in the returned list,
		// and the agent will tell the server. What we delete is the note, because the
		// job is no longer running. If we kept it, the next Collect would report the
		// same job again.
		delete(f.endsAt, name)
	}
	return finished
}
