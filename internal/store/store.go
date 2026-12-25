// Package store is the "notice board" of MiniOrch (the etcd of our system).
//
// It saves jobs and nodes (the machines that run jobs) and lets other parts of
// the program find them again. For now everything is kept in memory, so the
// data is lost when the program stops. Later we will save to a database,
// without changing the other packages.
//
// The board supports these actions for each kind of note:
//
//	Create  pin a new note on the board     (Create / CreateNode)
//	Get     find one note by name           (Get / GetNode)
//	List    show every note                 (List / ListNodes)
//	Delete  take a note down                (Delete / DeleteNode)
//	Update  change a note's status only     (UpdateJobStatus / UpdateNodeStatus)
//
// Every note carries a Version. It is 1 when the note is created and goes up by
// 1 on every change (a status update, or a node's heartbeat). Only the store
// writes it. Later, a writer will say "I looked at version 3" and the store will
// refuse the change if the note has moved on, so two writers cannot silently
// overwrite each other.
package store

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/SardaKartik/miniorch/internal/api"
)

// MemoryStore keeps jobs and nodes in memory, in two Go maps.
//
// A map is like a Python dict: you look something up by its key.
// Here the key is the name and the value is the whole object.
//
//	jobs:   "train-demo" -> Job{...}      nodes:  "node-1" -> Node{...}
//	        "test-run"   -> Job{...}              "node-2" -> Node{...}
//
// Both maps share ONE lock (mu). That keeps things simple: one board, one pen.
// Later, when the scheduler needs "all pending jobs AND all nodes" together,
// it can ask this one place.
//
// The field names start with a lowercase letter, so they are private: only code
// inside this package can touch them. Everyone else must use the methods below.
type MemoryStore struct {
	mu    sync.RWMutex        // the "pen": protects jobs AND nodes
	jobs  map[string]api.Job  // key = job name
	nodes map[string]api.Node // key = node name
}

// ErrNotFound is returned when an update names a note that is not on the board.
var ErrNotFound = errors.New("not found")

// ErrConflict is returned when a writer says "I looked at version 3" but the note
// has moved on since. The writer must read the note again and decide again.
var ErrConflict = errors.New("the note was changed since it was read")

// ErrInvalidTransition is returned when a job status update breaks the rules of
// the job's life, for example a Succeeded job being set to Running. Unlike
// ErrConflict, reading the job again will not help: the move itself is not
// allowed. The error that is returned wraps this one and adds the reason, so
// err.Error() can be shown to the caller.
var ErrInvalidTransition = errors.New("invalid phase change")

// allowedJobMoves is the map of legal phase changes for a job: from a phase, to
// which phases it may go.
//
//	Pending   -> Scheduled              the scheduler picks a node
//	Scheduled -> Running                the agent starts the job
//	Scheduled -> Pending                the controller: the node died before the start
//	Running   -> Succeeded or Failed    the agent reports the end
//	Running   -> Pending                the controller: the node died while running
//	Succeeded, Failed                   the end: nothing may follow
//
// Staying in the same phase is always allowed (checkJobMove handles that). Who
// may make each move is not checked yet, because the server does not know who is
// calling.
var allowedJobMoves = map[string]map[string]bool{
	"Pending":   {"Scheduled": true},
	"Scheduled": {"Running": true, "Pending": true},
	"Running":   {"Succeeded": true, "Failed": true, "Pending": true},
}

// checkJobMove decides whether a job may change from the status it has now (from)
// to the status it is being given (to). It returns nil if the change is allowed,
// and an error wrapping ErrInvalidTransition (with the reason) if not.
func checkJobMove(from, to api.JobStatus) error {
	// A job that has no phase yet counts as Pending. (The server always creates
	// jobs as Pending; this only matters for jobs put on the board directly.)
	fromPhase := from.Phase
	if fromPhase == "" {
		fromPhase = "Pending"
	}

	// 1. The move itself. Staying in the same phase is allowed: it changes nothing
	//    about the job's life, and it makes a repeated write (a retry) harmless.
	if fromPhase != to.Phase && !allowedJobMoves[fromPhase][to.Phase] {
		return fmt.Errorf("%w: a %s job cannot become %s", ErrInvalidTransition, fromPhase, to.Phase)
	}

	// 2. The node. Waiting means no node yet. Every other phase belongs to a node
	//    (Succeeded and Failed keep it, so we can see where the job ran).
	if to.Phase == "Pending" {
		if to.Node != "" {
			return fmt.Errorf("%w: a Pending job has no node yet, but the status names %q", ErrInvalidTransition, to.Node)
		}
	} else if to.Node == "" {
		return fmt.Errorf("%w: a %s job must name its node", ErrInvalidTransition, to.Phase)
	}

	return nil
}

// JobAlreadyExistsError is returned when we try to create a job whose name is
// already on the board. It remembers which name caused the problem.
type JobAlreadyExistsError struct {
	Name string
}

// Error makes JobAlreadyExistsError count as a Go "error".
// In Go, anything that has an Error() string method is an error.
// fmt.Println calls this method for us when it prints the error.
func (e *JobAlreadyExistsError) Error() string {
	return fmt.Sprintf("job %q already exists", e.Name)
}

// NewMemoryStore creates an empty notice board, ready to use.
//
// Why make(...)? A map that was only declared is nil, and writing to a nil
// map crashes the program. make() creates a real, empty map. We need one for
// the jobs and one for the nodes.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		jobs:  make(map[string]api.Job),
		nodes: make(map[string]api.Node),
	}
}

// Create pins a new job on the board.
// It returns a JobAlreadyExistsError if a job with the same name is already
// there, and leaves the existing job untouched. On success it returns nil,
// which in Go means "no error".
func (s *MemoryStore) Create(job api.Job) error {
	// Take the pen (write lock). defer puts it back when the function ends,
	// no matter which return below is used.
	s.mu.Lock()
	defer s.mu.Unlock()

	// Look the name up first. exists is true if the key is in the map.
	if _, exists := s.jobs[job.Name]; exists {
		// Duplicate: refuse, and hand back an error that remembers the name.
		return &JobAlreadyExistsError{job.Name}
	}

	// New name: save the job under its name. A brand new job is always version 1,
	// whatever number the caller put in the form: only the store owns the version.
	job.Version = 1
	s.jobs[job.Name] = job
	return nil
}

// Get finds one job by name.
// The second value is false when there is no such job. In that case the first
// value is an empty Job and must be ignored. (This is Go's "comma ok" style.)
func (s *MemoryStore) Get(name string) (api.Job, bool) {
	// Read lock: many readers may look at once, but no writer can change the
	// map while we look.
	s.mu.RLock()
	defer s.mu.RUnlock()

	job, exists := s.jobs[name]
	return job, exists
}

// List returns every job on the board.
//
// Go maps have no fixed order, so we sort the jobs by name before returning
// them. That keeps the output the same every time.
func (s *MemoryStore) List() []api.Job {
	// Read lock: we only look at the map, we do not change it.
	s.mu.RLock()
	defer s.mu.RUnlock()

	// Make an empty slice (like a Python list). The 0 is its starting length and
	// len(s.jobs) is the space reserved up front, so append does not keep
	// growing it.
	jobs := make([]api.Job, 0, len(s.jobs))

	// Loop over the map. _ ignores the key (the name), job is each value.
	for _, job := range s.jobs {
		jobs = append(jobs, job)
	}

	// Go maps have no fixed order, so sort by name to keep the output stable.
	sort.Slice(jobs, func(i, j int) bool {
		return jobs[i].Name < jobs[j].Name
	})

	return jobs
}

// UpdateJobStatusIfVersion replaces the status of one job, but only if the job is
// still at the version the caller looked at.
//
// It returns:
//   - the updated job and nil, when the change was made
//   - ErrNotFound, when there is no job with that name
//   - ErrConflict, when the job's version is not the one the caller sent
//   - ErrInvalidTransition (wrapped, with the reason), when the change breaks the
//     rules of the job's life
//
// Version 0 means "do not check", because real versions start at 1.
func (s *MemoryStore) UpdateJobStatusIfVersion(name string, status api.JobStatus, version int) (api.Job, error) {
	// Write lock for the WHOLE function. The version check and the change must
	// happen under the same lock, so nobody can slip in between them.
	s.mu.Lock()
	defer s.mu.Unlock()

	// 1. Find the job.
	job, exists := s.jobs[name]
	if !exists {
		return api.Job{}, ErrNotFound
	}

	// 2. The new step: refuse if the job moved on since the caller looked.
	if version != 0 && job.Version != version {
		return api.Job{}, ErrConflict
	}

	// 3. Refuse a change the job's life does not allow (Succeeded -> Running, a
	//    Running job with no node, ...). Checked under the same lock, against the
	//    status the job has RIGHT NOW, so nobody can slip in between.
	if err := checkJobMove(job.Status, status); err != nil {
		return api.Job{}, err
	}

	// 4. Change ONLY the status, bump the version, and save.
	job.Status = status
	job.Version++
	s.jobs[name] = job
	return job, nil
}

// UpdateJobStatus replaces the status of one job without checking its version.
// It returns the updated job and true, or an empty job and false when the update
// did not happen: there is no job with that name, or the change breaks the rules
// of the job's life (the phase rules are always checked; use
// UpdateJobStatusIfVersion to learn which of the two it was).
func (s *MemoryStore) UpdateJobStatus(name string, status api.JobStatus) (api.Job, bool) {
	job, err := s.UpdateJobStatusIfVersion(name, status, 0)
	return job, err == nil
}

// Delete removes a job from the board.
// It returns false if there was no job with that name, and true if one was
// removed.
func (s *MemoryStore) Delete(name string) bool {
	// Write lock: we change the map, so everyone else must wait.
	s.mu.Lock()
	defer s.mu.Unlock()

	// ! means "not": if the name is NOT on the board, there is nothing to do.
	if _, exists := s.jobs[name]; !exists {
		return false
	}
	delete(s.jobs, name) // built-in: removes the key from the map
	return true
}

// ---------------------------------------------------------------------------
// Nodes: the machines that run jobs.
//
// These methods mirror the job methods above (Create, Get, List, Delete and
// the status update). Same pattern, different map.
// ---------------------------------------------------------------------------

// NodeAlreadyExistsError is returned when we try to register a node whose name
// is already on the board. It remembers which name caused the problem.
type NodeAlreadyExistsError struct {
	Name string
}

// Error makes NodeAlreadyExistsError count as a Go "error" (same idea as
// JobAlreadyExistsError above).
func (e *NodeAlreadyExistsError) Error() string {
	return fmt.Sprintf("node %q already exists", e.Name)
}

// CreateNode registers a new node on the board.
// It returns a NodeAlreadyExistsError if a node with the same name is already
// registered, and leaves the existing node untouched. On success it returns nil.
func (s *MemoryStore) CreateNode(node api.Node) error {
	// Write lock: we are adding to the map, so everyone else must wait.
	s.mu.Lock()
	defer s.mu.Unlock()

	// Duplicate name: refuse, and hand back an error that remembers the name.
	if _, exists := s.nodes[node.Name]; exists {
		return &NodeAlreadyExistsError{node.Name}
	}

	// New name: save the node under its name. Like a job, a new node always starts
	// at version 1, whatever the caller sent.
	node.Version = 1
	s.nodes[node.Name] = node
	return nil
}

// GetNode finds one node by name.
// The second value is false when there is no such node. In that case the first
// value is an empty Node and must be ignored (Go's "comma ok" style).
func (s *MemoryStore) GetNode(name string) (api.Node, bool) {
	// Read lock: many readers may look at once, but no writer can change the
	// map while we look. We only look, so we do not need the write lock.
	s.mu.RLock()
	defer s.mu.RUnlock()

	node, exists := s.nodes[name]
	return node, exists
}

// ListNodes returns every node on the board, sorted by name.
func (s *MemoryStore) ListNodes() []api.Node {
	// Read lock: we only look at the map, we do not change it.
	s.mu.RLock()
	defer s.mu.RUnlock()

	// Make an empty slice with room for len(s.nodes) items. We use make (and
	// not `var nodes []api.Node`) so that an empty board gives [] in JSON
	// and not null.
	nodes := make([]api.Node, 0, len(s.nodes))

	// Loop over the map. _ ignores the key (the name), node is each value.
	for _, node := range s.nodes {
		nodes = append(nodes, node)
	}

	// Go maps have no fixed order, so sort by name to keep the output stable.
	sort.Slice(nodes, func(i, j int) bool {
		return nodes[i].Name < nodes[j].Name
	})

	return nodes
}

// UpdateNodeStatusIfVersion replaces the status of one node, but only if the node
// is still at the version the caller looked at.
//
// It returns:
//   - the updated node and nil, when the change was made
//   - ErrNotFound, when there is no node with that name
//   - ErrConflict, when the node's version is not the one the caller sent
//
// Version 0 means "do not check". Like UpdateNodeStatus, it changes the phase but
// NEVER the last-seen time: only Heartbeat may write that.
func (s *MemoryStore) UpdateNodeStatusIfVersion(name string, status api.NodeStatus, version int) (api.Node, error) {
	// Write lock for the WHOLE function, so the check and the change are one step.
	s.mu.Lock()
	defer s.mu.Unlock()

	// 1. Find the node.
	node, exists := s.nodes[name]
	if !exists {
		return api.Node{}, ErrNotFound
	}

	// 2. Refuse if the node moved on since the caller looked.
	if version != 0 && node.Version != version {
		return api.Node{}, ErrConflict
	}

	// 3. Keep the last-seen time we already have, whatever the caller sent.
	status.LastHeartbeat = node.Status.LastHeartbeat

	// 4. Change ONLY the status, bump the version, and save.
	node.Status = status
	node.Version++
	s.nodes[name] = node
	return node, nil
}

// UpdateNodeStatus replaces the status of one node without checking its version.
// It returns the updated node and true, or an empty node and false when there is
// no node with that name.
func (s *MemoryStore) UpdateNodeStatus(name string, status api.NodeStatus) (api.Node, bool) {
	node, err := s.UpdateNodeStatusIfVersion(name, status, 0)
	return node, err == nil
}

// Heartbeat records that a node just said "I'm alive": it sets the last-seen
// time to now and marks the node Ready. It returns the updated node and true,
// or an empty node and false when there is no node with that name.
//
// now is passed in (instead of calling time.Now() inside) so a test can say
// "it is 10:00" and check the result without waiting.
func (s *MemoryStore) Heartbeat(name string, now time.Time) (api.Node, bool) {
	// Write lock for the whole find-change-save (same reason as UpdateNodeStatus).
	s.mu.Lock()
	defer s.mu.Unlock()

	// 1. Find the node. If it is not on the board, there is nothing to update.
	node, exists := s.nodes[name]
	if !exists {
		return api.Node{}, false
	}

	// 2. Write the time, and mark it Ready: a node that is heartbeating is alive,
	//    even if it had been marked NotReady before.
	node.Status.LastHeartbeat = now
	node.Status.Phase = "Ready"

	// A heartbeat IS a change (the last-seen time moved), so it makes a new
	// version too. If someone read the node a moment ago and decides to mark it
	// NotReady, their write will be refused later because the node has just
	// proved it is alive.
	node.Version++

	// 3. Put the changed copy back under the same name.
	s.nodes[name] = node
	return node, true
}

// DeleteNode removes a node from the board.
// It returns false if there was no node with that name, and true if one was
// removed.
func (s *MemoryStore) DeleteNode(name string) bool {
	// Write lock: we change the map, so everyone else must wait.
	s.mu.Lock()
	defer s.mu.Unlock()

	// ! means "not": if the name is NOT on the board, there is nothing to do.
	if _, exists := s.nodes[name]; !exists {
		return false
	}
	delete(s.nodes, name) // built-in: removes the key from the map
	return true
}
