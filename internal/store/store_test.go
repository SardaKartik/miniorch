// This file tests the notice board (MemoryStore) directly, without HTTP.
//
// Run with:
//
//	go test ./internal/store/
package store

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/SardaKartik/miniorch/internal/api"
)

// TestListIsSortedByName: whatever order jobs are created in, List returns
// them alphabetically, so the output never reshuffles.
func TestListIsSortedByName(t *testing.T) {
	s := NewMemoryStore()
	for _, name := range []string{"c", "a", "b", "e", "d"} {
		s.Create(api.Job{Name: name})
	}

	jobs := s.List()

	want := []string{"a", "b", "c", "d", "e"}
	if len(jobs) != len(want) {
		t.Fatalf("expected %d jobs, got %d", len(want), len(jobs))
	}
	for i, name := range want {
		if jobs[i].Name != name {
			t.Errorf("position %d: expected %q, got %q", i, name, jobs[i].Name)
		}
	}
}

// TestListEmpty: an empty board returns an empty list (not nil), so it is
// written as [] in JSON and not as null.
func TestListEmpty(t *testing.T) {
	s := NewMemoryStore()

	jobs := s.List()

	if jobs == nil {
		t.Error("expected an empty slice, got nil")
	}
	if len(jobs) != 0 {
		t.Errorf("expected 0 jobs, got %d", len(jobs))
	}
}

// TestCreateGetDelete: the basic life of one job.
func TestCreateGetDelete(t *testing.T) {
	s := NewMemoryStore()
	job := api.Job{Name: "train-demo", Spec: api.JobSpec{Image: "pytorch"}}

	// Create works once...
	if err := s.Create(job); err != nil {
		t.Fatalf("first create failed: %v", err)
	}
	// ...and a second time with the same name returns our custom error.
	err := s.Create(job)
	if _, ok := err.(*JobAlreadyExistsError); !ok {
		t.Errorf("expected *JobAlreadyExistsError, got %v", err)
	}

	// Get finds it, and does not find a missing name.
	got, found := s.Get("train-demo")
	if !found || got.Spec.Image != "pytorch" {
		t.Errorf("expected to find train-demo with image pytorch, got %v, %v", got, found)
	}
	if _, found := s.Get("nope"); found {
		t.Error("expected nope to be missing")
	}

	// Delete removes it once, then reports there is nothing left.
	if !s.Delete("train-demo") {
		t.Error("expected first delete to return true")
	}
	if s.Delete("train-demo") {
		t.Error("expected second delete to return false")
	}
}

// ---------------------------------------------------------------------------
// Node tests. They follow the same pattern as the job tests above.
// ---------------------------------------------------------------------------

// TestNodeCreateGetDelete: the basic life of one node.
func TestNodeCreateGetDelete(t *testing.T) {
	s := NewMemoryStore()
	node := api.Node{
		Name:   "node-1",
		Spec:   api.NodeSpec{GPUs: 4},
		Status: api.NodeStatus{Phase: "Ready"},
	}

	// CreateNode works once...
	if err := s.CreateNode(node); err != nil {
		t.Fatalf("first CreateNode failed: %v", err)
	}
	// ...and a second time with the same name returns our custom error.
	err := s.CreateNode(node)
	if _, ok := err.(*NodeAlreadyExistsError); !ok {
		t.Errorf("expected *NodeAlreadyExistsError, got %v", err)
	}

	// GetNode finds it (with its details intact), and does not find a missing name.
	got, found := s.GetNode("node-1")
	if !found || got.Spec.GPUs != 4 || got.Status.Phase != "Ready" {
		t.Errorf("expected node-1 with 4 GPUs and phase Ready, got %v, %v", got, found)
	}
	if _, found := s.GetNode("nope"); found {
		t.Error("expected nope to be missing")
	}

	// DeleteNode removes it once, then reports there is nothing left.
	if !s.DeleteNode("node-1") {
		t.Error("expected first DeleteNode to return true")
	}
	if s.DeleteNode("node-1") {
		t.Error("expected second DeleteNode to return false")
	}
	if _, found := s.GetNode("node-1"); found {
		t.Error("expected node-1 to be gone after DeleteNode")
	}
}

// TestDuplicateNodeKeepsOriginal: a refused duplicate must leave the first node
// exactly as it was (it must not be overwritten).
func TestDuplicateNodeKeepsOriginal(t *testing.T) {
	s := NewMemoryStore()
	s.CreateNode(api.Node{Name: "node-1", Spec: api.NodeSpec{GPUs: 4}})

	// Same name, different size: this must be refused.
	err := s.CreateNode(api.Node{Name: "node-1", Spec: api.NodeSpec{GPUs: 8}})
	if err == nil {
		t.Fatal("expected an error for a duplicate node name")
	}

	got, _ := s.GetNode("node-1")
	if got.Spec.GPUs != 4 {
		t.Errorf("duplicate overwrote the original: expected 4 GPUs, got %d", got.Spec.GPUs)
	}
}

// TestListNodesSorted: whatever order nodes are registered in, ListNodes
// returns them alphabetically.
func TestListNodesSorted(t *testing.T) {
	s := NewMemoryStore()
	for _, name := range []string{"n3", "n1", "n5", "n2", "n4"} {
		s.CreateNode(api.Node{Name: name})
	}

	nodes := s.ListNodes()

	want := []string{"n1", "n2", "n3", "n4", "n5"}
	if len(nodes) != len(want) {
		t.Fatalf("expected %d nodes, got %d", len(want), len(nodes))
	}
	for i, name := range want {
		if nodes[i].Name != name {
			t.Errorf("position %d: expected %q, got %q", i, name, nodes[i].Name)
		}
	}
}

// TestListNodesEmpty: an empty board returns an empty list (not nil), so it is
// written as [] in JSON and not as null.
func TestListNodesEmpty(t *testing.T) {
	s := NewMemoryStore()

	nodes := s.ListNodes()

	if nodes == nil {
		t.Error("expected an empty slice, got nil")
	}
	if len(nodes) != 0 {
		t.Errorf("expected 0 nodes, got %d", len(nodes))
	}
}

// TestJobsAndNodesAreSeparate: jobs and nodes live in two different maps on
// the same board. A job and a node may share a name without clashing, and
// deleting one kind must not touch the other.
func TestJobsAndNodesAreSeparate(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "same-name"})
	if err := s.CreateNode(api.Node{Name: "same-name"}); err != nil {
		t.Fatalf("a node must be allowed to share a name with a job: %v", err)
	}

	// Lists only show their own kind.
	if len(s.List()) != 1 || len(s.ListNodes()) != 1 {
		t.Errorf("expected 1 job and 1 node, got %d and %d", len(s.List()), len(s.ListNodes()))
	}

	// Deleting the node leaves the job alone.
	s.DeleteNode("same-name")
	if _, found := s.Get("same-name"); !found {
		t.Error("deleting a node must not delete the job with the same name")
	}
}

// TestConcurrentNodeCreate: many goroutines registering nodes at the same time.
// Without the lock, Go crashes with "fatal error: concurrent map writes".
// It is the node version of cmd/race.
func TestConcurrentNodeCreate(t *testing.T) {
	s := NewMemoryStore()

	var wg sync.WaitGroup // lets us wait until every goroutine has finished
	for g := range 20 {   // g = 0, 1, 2 ... 19 (one number per goroutine)
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := range 100 {
				s.CreateNode(api.Node{Name: fmt.Sprintf("node-%d-%d", g, i)})
				s.ListNodes() // a reader running alongside the writers
			}
		}(g)
	}
	wg.Wait()

	if got := len(s.ListNodes()); got != 2000 {
		t.Errorf("expected 2000 nodes, got %d", got)
	}
}

// ---------------------------------------------------------------------------
// Status updates: UpdateJobStatus and UpdateNodeStatus.
// ---------------------------------------------------------------------------

// TestUpdateJobStatus: the status changes, the spec does not, and the change is
// really saved (a later Get sees it).
func TestUpdateJobStatus(t *testing.T) {
	s := NewMemoryStore()
	spec := api.JobSpec{Image: "pytorch", GPUs: 2, Priority: 10}
	s.Create(api.Job{Name: "train", Spec: spec, Status: api.JobStatus{Phase: "Pending"}})

	// The scheduler's kind of update: give the job a node and a new phase.
	want := api.JobStatus{Phase: "Running", Node: "node-1"}
	got, found := s.UpdateJobStatus("train", want)

	if !found {
		t.Fatal("expected the job to be found")
	}
	if got.Status != want {
		t.Errorf("returned status: expected %+v, got %+v", want, got.Status)
	}
	if got.Spec != spec {
		t.Errorf("the spec must not change: expected %+v, got %+v", spec, got.Spec)
	}

	// The change must be saved, not just returned.
	saved, _ := s.Get("train")
	if saved.Status != want {
		t.Errorf("saved status: expected %+v, got %+v", want, saved.Status)
	}
	if saved.Spec != spec {
		t.Errorf("saved spec must not change: expected %+v, got %+v", spec, saved.Spec)
	}
}

// TestUpdateJobStatusMissing: updating a job that is not on the board reports
// "not found" and does NOT create it.
func TestUpdateJobStatusMissing(t *testing.T) {
	s := NewMemoryStore()

	got, found := s.UpdateJobStatus("ghost", api.JobStatus{Phase: "Running"})

	if found {
		t.Error("expected found=false for a job that does not exist")
	}
	if got.Name != "" {
		t.Errorf("expected an empty job, got %+v", got)
	}
	if _, exists := s.Get("ghost"); exists {
		t.Error("a failed update must not create the job")
	}
}

// TestUpdateJobStatusChangesOnlyThatJob: other jobs are left exactly as they were.
func TestUpdateJobStatusChangesOnlyThatJob(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "a", Status: api.JobStatus{Phase: "Pending"}})
	s.Create(api.Job{Name: "b", Status: api.JobStatus{Phase: "Pending"}})

	s.UpdateJobStatus("a", api.JobStatus{Phase: "Running", Node: "node-1"})

	b, _ := s.Get("b")
	if b.Status.Phase != "Pending" || b.Status.Node != "" {
		t.Errorf("job b must be untouched, got %+v", b.Status)
	}
}

// TestUpdateNodeStatus: the status changes, the spec does not, and the change is
// really saved.
func TestUpdateNodeStatus(t *testing.T) {
	s := NewMemoryStore()
	spec := api.NodeSpec{GPUs: 4}
	s.CreateNode(api.Node{Name: "node-1", Spec: spec, Status: api.NodeStatus{Phase: "Ready"}})

	want := api.NodeStatus{Phase: "NotReady"}
	got, found := s.UpdateNodeStatus("node-1", want)

	if !found {
		t.Fatal("expected the node to be found")
	}
	if got.Status != want {
		t.Errorf("returned status: expected %+v, got %+v", want, got.Status)
	}
	if got.Spec != spec {
		t.Errorf("the spec must not change: expected %+v, got %+v", spec, got.Spec)
	}

	saved, _ := s.GetNode("node-1")
	if saved.Status != want {
		t.Errorf("saved status: expected %+v, got %+v", want, saved.Status)
	}
	if saved.Spec != spec {
		t.Errorf("saved spec must not change: expected %+v, got %+v", spec, saved.Spec)
	}
}

// TestUpdateNodeStatusMissing: updating a node that is not on the board reports
// "not found" and does NOT create it.
func TestUpdateNodeStatusMissing(t *testing.T) {
	s := NewMemoryStore()

	got, found := s.UpdateNodeStatus("ghost", api.NodeStatus{Phase: "NotReady"})

	if found {
		t.Error("expected found=false for a node that does not exist")
	}
	if got.Name != "" {
		t.Errorf("expected an empty node, got %+v", got)
	}
	if _, exists := s.GetNode("ghost"); exists {
		t.Error("a failed update must not create the node")
	}
}

// TestUpdateNodeStatusLeavesJobsAlone: a node going NotReady must NOT change any
// job. Reacting to it is the controller's work, not the store's.
func TestUpdateNodeStatusLeavesJobsAlone(t *testing.T) {
	s := NewMemoryStore()
	s.CreateNode(api.Node{Name: "node-1", Status: api.NodeStatus{Phase: "Ready"}})
	s.Create(api.Job{Name: "train", Status: api.JobStatus{Phase: "Running", Node: "node-1"}})

	s.UpdateNodeStatus("node-1", api.NodeStatus{Phase: "NotReady"})

	job, _ := s.Get("train")
	if job.Status.Phase != "Running" || job.Status.Node != "node-1" {
		t.Errorf("the job must be untouched, got %+v", job.Status)
	}
}

// TestUpdateStatusKindsAreSeparate: a job and a node with the same name are two
// different things; updating one must not change the other.
func TestUpdateStatusKindsAreSeparate(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "same-name", Status: api.JobStatus{Phase: "Pending"}})
	s.CreateNode(api.Node{Name: "same-name", Status: api.NodeStatus{Phase: "Ready"}})

	s.UpdateJobStatus("same-name", api.JobStatus{Phase: "Running"})

	node, _ := s.GetNode("same-name")
	if node.Status.Phase != "Ready" {
		t.Errorf("updating a job must not change the node, got %+v", node.Status)
	}
}

// TestConcurrentStatusUpdates: many goroutines updating and reading at the same
// time. Without the lock, Go crashes with "concurrent map writes". It also
// checks that no update is lost: every job ends with the last status written.
func TestConcurrentStatusUpdates(t *testing.T) {
	s := NewMemoryStore()
	for g := range 20 {
		s.Create(api.Job{Name: fmt.Sprintf("job-%d", g), Status: api.JobStatus{Phase: "Pending"}})
		s.CreateNode(api.Node{Name: fmt.Sprintf("node-%d", g), Status: api.NodeStatus{Phase: "Ready"}})
	}

	var wg sync.WaitGroup
	for g := range 20 {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := range 100 {
				s.UpdateJobStatus(fmt.Sprintf("job-%d", g), api.JobStatus{Phase: fmt.Sprintf("step-%d", i)})
				s.UpdateNodeStatus(fmt.Sprintf("node-%d", g), api.NodeStatus{Phase: fmt.Sprintf("step-%d", i)})
				s.List() // readers running alongside the writers
				s.ListNodes()
			}
		}(g)
	}
	wg.Wait()

	for g := range 20 {
		job, _ := s.Get(fmt.Sprintf("job-%d", g))
		if job.Status.Phase != "step-99" {
			t.Errorf("job-%d: expected the last update step-99, got %q", g, job.Status.Phase)
		}
		node, _ := s.GetNode(fmt.Sprintf("node-%d", g))
		if node.Status.Phase != "step-99" {
			t.Errorf("node-%d: expected the last update step-99, got %q", g, node.Status.Phase)
		}
	}
}

// ---------------------------------------------------------------------------
// Heartbeat: the agent's "I'm alive" message, and the last-seen time it writes.
// ---------------------------------------------------------------------------

// at builds a fixed moment (18 Dec 2026, at the given hour and minute) to use as
// "now" in the heartbeat tests, so no test has to wait for the real clock.
func at(hour, minute int) time.Time {
	return time.Date(2026, 12, 18, hour, minute, 0, 0, time.UTC)
}

// TestHeartbeat: the time is saved, the node is Ready, and the spec is unchanged.
func TestHeartbeat(t *testing.T) {
	s := NewMemoryStore()
	spec := api.NodeSpec{GPUs: 4}
	s.CreateNode(api.Node{Name: "node-1", Spec: spec, Status: api.NodeStatus{Phase: "Ready"}})

	got, found := s.Heartbeat("node-1", at(10, 3))

	if !found {
		t.Fatal("expected the node to be found")
	}
	if !got.Status.LastHeartbeat.Equal(at(10, 3)) {
		t.Errorf("returned last-seen: expected %v, got %v", at(10, 3), got.Status.LastHeartbeat)
	}
	if got.Status.Phase != "Ready" {
		t.Errorf("expected Ready, got %q", got.Status.Phase)
	}
	if got.Spec != spec {
		t.Errorf("the spec must not change: expected %+v, got %+v", spec, got.Spec)
	}

	// The change must be saved, not just returned.
	saved, _ := s.GetNode("node-1")
	if !saved.Status.LastHeartbeat.Equal(at(10, 3)) {
		t.Errorf("saved last-seen: expected %v, got %v", at(10, 3), saved.Status.LastHeartbeat)
	}
}

// TestHeartbeatMovesTimeForward: each heartbeat replaces the last one.
func TestHeartbeatMovesTimeForward(t *testing.T) {
	s := NewMemoryStore()
	s.CreateNode(api.Node{Name: "node-1", Status: api.NodeStatus{Phase: "Ready"}})

	s.Heartbeat("node-1", at(10, 0))
	s.Heartbeat("node-1", at(10, 5))

	saved, _ := s.GetNode("node-1")
	if !saved.Status.LastHeartbeat.Equal(at(10, 5)) {
		t.Errorf("expected the latest time 10:05, got %v", saved.Status.LastHeartbeat)
	}
}

// TestHeartbeatHealsNotReadyNode: a node that was marked NotReady and then starts
// heartbeating again becomes Ready on its own.
func TestHeartbeatHealsNotReadyNode(t *testing.T) {
	s := NewMemoryStore()
	s.CreateNode(api.Node{Name: "node-1", Status: api.NodeStatus{Phase: "NotReady"}})

	got, _ := s.Heartbeat("node-1", at(11, 0))

	if got.Status.Phase != "Ready" {
		t.Errorf("a heartbeat must mark the node Ready, got %q", got.Status.Phase)
	}
}

// TestHeartbeatMissing: a heartbeat for a node that is not registered reports
// "not found" and must NOT create the node.
func TestHeartbeatMissing(t *testing.T) {
	s := NewMemoryStore()

	got, found := s.Heartbeat("ghost", at(10, 0))

	if found {
		t.Error("expected found=false for a node that does not exist")
	}
	if got.Name != "" {
		t.Errorf("expected an empty node, got %+v", got)
	}
	if _, exists := s.GetNode("ghost"); exists {
		t.Error("a heartbeat must not create the node")
	}
}

// TestHeartbeatChangesOnlyThatNode: other nodes keep their own last-seen time.
func TestHeartbeatChangesOnlyThatNode(t *testing.T) {
	s := NewMemoryStore()
	s.CreateNode(api.Node{Name: "a", Status: api.NodeStatus{Phase: "Ready"}})
	s.CreateNode(api.Node{Name: "b", Status: api.NodeStatus{Phase: "Ready"}})

	s.Heartbeat("a", at(10, 0))

	b, _ := s.GetNode("b")
	if !b.Status.LastHeartbeat.IsZero() {
		t.Errorf("node b never sent a heartbeat, but has last-seen %v", b.Status.LastHeartbeat)
	}
}

// TestUpdateNodeStatusKeepsLastSeen: this is the "evidence must survive" rule.
// When the controller marks a silent node NotReady, the last-seen time stays.
func TestUpdateNodeStatusKeepsLastSeen(t *testing.T) {
	s := NewMemoryStore()
	s.CreateNode(api.Node{Name: "node-1", Status: api.NodeStatus{Phase: "Ready"}})
	s.Heartbeat("node-1", at(10, 3))

	// The controller's update carries a phase only, with no time in it.
	got, _ := s.UpdateNodeStatus("node-1", api.NodeStatus{Phase: "NotReady"})

	if got.Status.Phase != "NotReady" {
		t.Errorf("expected NotReady, got %q", got.Status.Phase)
	}
	if !got.Status.LastHeartbeat.Equal(at(10, 3)) {
		t.Errorf("the last-seen time must survive, expected %v, got %v", at(10, 3), got.Status.LastHeartbeat)
	}

	saved, _ := s.GetNode("node-1")
	if !saved.Status.LastHeartbeat.Equal(at(10, 3)) {
		t.Errorf("the saved last-seen time must survive, got %v", saved.Status.LastHeartbeat)
	}
}

// TestUpdateNodeStatusCannotFakeLastSeen: only Heartbeat may write the time. A
// time sneaked into a status update is thrown away.
func TestUpdateNodeStatusCannotFakeLastSeen(t *testing.T) {
	s := NewMemoryStore()
	s.CreateNode(api.Node{Name: "node-1", Status: api.NodeStatus{Phase: "Ready"}})
	s.Heartbeat("node-1", at(10, 3))

	// A cheat: claim the node was seen much later than it really was.
	fake := api.NodeStatus{Phase: "Ready", LastHeartbeat: at(23, 59)}
	got, _ := s.UpdateNodeStatus("node-1", fake)

	if !got.Status.LastHeartbeat.Equal(at(10, 3)) {
		t.Errorf("a faked time must be ignored, expected %v, got %v", at(10, 3), got.Status.LastHeartbeat)
	}
}

// TestUpdateNodeStatusOnNeverSeenNode: a node that has never heartbeated keeps a
// zero last-seen time after a status update (nothing is invented).
func TestUpdateNodeStatusOnNeverSeenNode(t *testing.T) {
	s := NewMemoryStore()
	s.CreateNode(api.Node{Name: "node-1", Status: api.NodeStatus{Phase: "Ready"}})

	got, _ := s.UpdateNodeStatus("node-1", api.NodeStatus{Phase: "NotReady", LastHeartbeat: at(9, 0)})

	if !got.Status.LastHeartbeat.IsZero() {
		t.Errorf("expected no last-seen time, got %v", got.Status.LastHeartbeat)
	}
}

// TestConcurrentHeartbeats: many goroutines sending heartbeats and status
// updates while others read. Without the lock Go crashes with "concurrent map
// writes". It also checks the evidence rule holds under pressure: updates that
// carry no time must never erase the time a heartbeat wrote.
func TestConcurrentHeartbeats(t *testing.T) {
	s := NewMemoryStore()
	for g := range 20 {
		s.CreateNode(api.Node{Name: fmt.Sprintf("node-%d", g), Status: api.NodeStatus{Phase: "Ready"}})
		s.Heartbeat(fmt.Sprintf("node-%d", g), at(10, 0)) // every node starts with a known time
	}

	var wg sync.WaitGroup
	for g := range 20 {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			name := fmt.Sprintf("node-%d", g)
			for range 100 {
				s.Heartbeat(name, at(10, 30))
				s.UpdateNodeStatus(name, api.NodeStatus{Phase: "NotReady"}) // carries no time
				s.ListNodes()                                               // a reader alongside the writers
			}
		}(g)
	}
	wg.Wait()

	for g := range 20 {
		node, _ := s.GetNode(fmt.Sprintf("node-%d", g))
		if node.Status.LastHeartbeat.IsZero() {
			t.Errorf("node-%d: a status update erased the last-seen time", g)
		}
	}
}

// ---------------------------------------------------------------------------
// Version numbers: 1 when a note is created, +1 on every change.
// ---------------------------------------------------------------------------

// TestCreateStartsAtVersionOne: a new job and a new node are both version 1.
func TestCreateStartsAtVersionOne(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "j"})
	s.CreateNode(api.Node{Name: "n"})

	job, _ := s.Get("j")
	node, _ := s.GetNode("n")

	if job.Version != 1 {
		t.Errorf("job: expected version 1, got %d", job.Version)
	}
	if node.Version != 1 {
		t.Errorf("node: expected version 1, got %d", node.Version)
	}
}

// TestCreateIgnoresTheVersionTheCallerSent: only the store owns the version, so
// a form that claims version 99 still starts at 1.
func TestCreateIgnoresTheVersionTheCallerSent(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "j", Version: 99})
	s.CreateNode(api.Node{Name: "n", Version: 99})

	job, _ := s.Get("j")
	node, _ := s.GetNode("n")

	if job.Version != 1 || node.Version != 1 {
		t.Errorf("expected both to start at 1, got job %d and node %d", job.Version, node.Version)
	}
}

// TestUpdateJobStatusBumpsVersion: each status update adds 1, so 1 -> 2 -> 3.
func TestUpdateJobStatusBumpsVersion(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "j"})

	first, _ := s.UpdateJobStatus("j", api.JobStatus{Phase: "Scheduled", Node: "n"})
	second, _ := s.UpdateJobStatus("j", api.JobStatus{Phase: "Running", Node: "n"})

	if first.Version != 2 || second.Version != 3 {
		t.Errorf("expected versions 2 then 3, got %d then %d", first.Version, second.Version)
	}
	stored, _ := s.Get("j")
	if stored.Version != 3 {
		t.Errorf("the saved job should be version 3, got %d", stored.Version)
	}
}

// TestUpdateNodeStatusBumpsVersion: same for a node's status.
func TestUpdateNodeStatusBumpsVersion(t *testing.T) {
	s := NewMemoryStore()
	s.CreateNode(api.Node{Name: "n"})

	updated, _ := s.UpdateNodeStatus("n", api.NodeStatus{Phase: "NotReady"})

	if updated.Version != 2 {
		t.Errorf("expected version 2, got %d", updated.Version)
	}
}

// TestHeartbeatBumpsVersion: a heartbeat is a change (the last-seen time moves),
// so it makes a new version too.
func TestHeartbeatBumpsVersion(t *testing.T) {
	s := NewMemoryStore()
	s.CreateNode(api.Node{Name: "n"})

	first, _ := s.Heartbeat("n", at(10, 0))
	second, _ := s.Heartbeat("n", at(10, 1))

	if first.Version != 2 || second.Version != 3 {
		t.Errorf("expected versions 2 then 3, got %d then %d", first.Version, second.Version)
	}
}

// TestUpdateOfMissingNoteMakesNoVersion: a failed update (no such note) changes
// nothing, and does not invent a note.
func TestUpdateOfMissingNoteMakesNoVersion(t *testing.T) {
	s := NewMemoryStore()

	job, found := s.UpdateJobStatus("ghost", api.JobStatus{Phase: "Running"})

	if found || job.Version != 0 {
		t.Errorf("expected not found and version 0, got found=%v version=%d", found, job.Version)
	}
	if _, exists := s.Get("ghost"); exists {
		t.Error("a failed update must not create the job")
	}
}

// TestReadingDoesNotChangeTheVersion: Get and List only look. Looking is not a
// change, so the number stays put.
func TestReadingDoesNotChangeTheVersion(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "j"})
	s.CreateNode(api.Node{Name: "n"})

	for range 5 {
		s.Get("j")
		s.List()
		s.GetNode("n")
		s.ListNodes()
	}

	job, _ := s.Get("j")
	node, _ := s.GetNode("n")
	if job.Version != 1 || node.Version != 1 {
		t.Errorf("reading must not bump versions, got job %d and node %d", job.Version, node.Version)
	}
}

// TestVersionIsPerNote: changing one note does not move any other note's number.
func TestVersionIsPerNote(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "a"})
	s.Create(api.Job{Name: "b"})

	s.UpdateJobStatus("a", api.JobStatus{Phase: "Running"})

	a, _ := s.Get("a")
	b, _ := s.Get("b")
	if a.Version != 2 || b.Version != 1 {
		t.Errorf("expected a=2 and b=1, got a=%d b=%d", a.Version, b.Version)
	}
}

// TestListShowsVersions: the version is part of what List returns, so a worker
// that reads the whole board sees each note's number.
func TestListShowsVersions(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "a"})
	s.UpdateJobStatus("a", api.JobStatus{Phase: "Scheduled"})

	jobs := s.List()

	if len(jobs) != 1 || jobs[0].Version != 2 {
		t.Errorf("expected one job at version 2, got %+v", jobs)
	}
}

// TestSpecIsKeptWhenVersionBumps: a status update raises the version but leaves
// the spec exactly as it was.
func TestSpecIsKeptWhenVersionBumps(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "j", Spec: api.JobSpec{Image: "img", GPUs: 2, Priority: 7}})

	updated, _ := s.UpdateJobStatus("j", api.JobStatus{Phase: "Running"})

	if updated.Spec.Image != "img" || updated.Spec.GPUs != 2 || updated.Spec.Priority != 7 {
		t.Errorf("the spec changed: %+v", updated.Spec)
	}
}

// TestRecreatedNoteStartsAtOneAgain: delete a note and create it again, and it
// is a brand new note with a fresh counter.
func TestRecreatedNoteStartsAtOneAgain(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "j"})
	s.UpdateJobStatus("j", api.JobStatus{Phase: "Running"})
	s.Delete("j")

	s.Create(api.Job{Name: "j"})

	job, _ := s.Get("j")
	if job.Version != 1 {
		t.Errorf("expected a fresh version 1, got %d", job.Version)
	}
}

// TestConcurrentUpdatesAreAllCounted: 50 goroutines each change the same job.
// Every change must be counted, so the version ends at 1 + 50. If the update were
// not protected by the lock, some changes would be lost and the number would be
// lower.
func TestConcurrentUpdatesAreAllCounted(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "j"})

	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.UpdateJobStatus("j", api.JobStatus{Phase: "Running"})
		}()
	}
	wg.Wait()

	job, _ := s.Get("j")
	if job.Version != 51 {
		t.Errorf("expected version 51 after 50 changes, got %d", job.Version)
	}
}

// ---------------------------------------------------------------------------
// The version check: "I looked at version N" is accepted or refused.
// ---------------------------------------------------------------------------

// TestJobUpdateWithMatchingVersionWorks: the caller saw version 1, the job is
// still at 1, so the change is made and the job becomes version 2.
func TestJobUpdateWithMatchingVersionWorks(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "j"})

	job, err := s.UpdateJobStatusIfVersion("j", api.JobStatus{Phase: "Scheduled", Node: "n"}, 1)

	if err != nil {
		t.Fatalf("expected success, got %v", err)
	}
	if job.Version != 2 || job.Status.Phase != "Scheduled" {
		t.Errorf("expected version 2 and phase Scheduled, got %+v", job)
	}
}

// TestJobUpdateWithStaleVersionIsRefused: the caller saw version 1, but someone
// else already moved the job to version 2. The change must be refused AND must
// change nothing: not the status, not the version.
func TestJobUpdateWithStaleVersionIsRefused(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "j"})
	s.UpdateJobStatus("j", api.JobStatus{Phase: "Scheduled", Node: "a"}) // now version 2

	_, err := s.UpdateJobStatusIfVersion("j", api.JobStatus{Phase: "Scheduled", Node: "b"}, 1)

	if !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	job, _ := s.Get("j")
	if job.Status.Node != "a" || job.Version != 2 {
		t.Errorf("a refused update must change nothing, got %+v", job)
	}
}

// TestJobUpdateWithFutureVersionIsRefused: a version that is too HIGH is wrong
// too. The check is "exactly equal", not "at least".
func TestJobUpdateWithFutureVersionIsRefused(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "j"})

	_, err := s.UpdateJobStatusIfVersion("j", api.JobStatus{Phase: "Running"}, 5)

	if !errors.Is(err, ErrConflict) {
		t.Errorf("expected ErrConflict, got %v", err)
	}
}

// TestJobUpdateWithVersionZeroSkipsTheCheck: 0 means "do not check", so it works
// even when the job is at version 7.
func TestJobUpdateWithVersionZeroSkipsTheCheck(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "j"})
	for range 6 {
		s.UpdateJobStatus("j", api.JobStatus{Phase: "Running"}) // now version 7
	}

	job, err := s.UpdateJobStatusIfVersion("j", api.JobStatus{Phase: "Pending"}, 0)

	if err != nil || job.Version != 8 {
		t.Errorf("expected success at version 8, got version %d, err %v", job.Version, err)
	}
}

// TestJobUpdateOfMissingJobIsNotFound: no such job gives ErrNotFound, whether or
// not a version was sent. It is NOT a conflict.
func TestJobUpdateOfMissingJobIsNotFound(t *testing.T) {
	s := NewMemoryStore()

	_, err1 := s.UpdateJobStatusIfVersion("ghost", api.JobStatus{Phase: "Running"}, 0)
	_, err2 := s.UpdateJobStatusIfVersion("ghost", api.JobStatus{Phase: "Running"}, 3)

	if !errors.Is(err1, ErrNotFound) || !errors.Is(err2, ErrNotFound) {
		t.Errorf("expected ErrNotFound both times, got %v and %v", err1, err2)
	}
	if _, exists := s.Get("ghost"); exists {
		t.Error("a failed update must not create the job")
	}
}

// TestSecondWriterWithTheSameVersionLoses: the heart of it. Two writers both read
// version 1. The first write wins and makes version 2. The second still says
// "version 1", so it is refused instead of silently overwriting the first.
func TestSecondWriterWithTheSameVersionLoses(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "j"})

	_, errFirst := s.UpdateJobStatusIfVersion("j", api.JobStatus{Phase: "Scheduled", Node: "first"}, 1)
	_, errSecond := s.UpdateJobStatusIfVersion("j", api.JobStatus{Phase: "Scheduled", Node: "second"}, 1)

	if errFirst != nil {
		t.Fatalf("the first writer should win, got %v", errFirst)
	}
	if !errors.Is(errSecond, ErrConflict) {
		t.Errorf("the second writer should get ErrConflict, got %v", errSecond)
	}
	job, _ := s.Get("j")
	if job.Status.Node != "first" {
		t.Errorf("the first writer's change must survive, got node %q", job.Status.Node)
	}
}

// TestLoopedPhaseIsStillCaughtByVersion: the reason versions exist. The job goes
// Pending -> Scheduled -> Pending, so the phase LOOKS the same as when the writer
// read it, but the version moved from 1 to 3, so the stale write is refused.
func TestLoopedPhaseIsStillCaughtByVersion(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "j", Status: api.JobStatus{Phase: "Pending"}}) // version 1
	s.UpdateJobStatus("j", api.JobStatus{Phase: "Scheduled", Node: "n"})  // version 2
	s.UpdateJobStatus("j", api.JobStatus{Phase: "Pending"})               // version 3

	_, err := s.UpdateJobStatusIfVersion("j", api.JobStatus{Phase: "Scheduled", Node: "n"}, 1)

	if !errors.Is(err, ErrConflict) {
		t.Errorf("a writer holding version 1 must be refused, got %v", err)
	}
}

// TestOldJobUpdateStillIgnoresVersions: the old method keeps working for callers
// that never heard of versions.
func TestOldJobUpdateStillIgnoresVersions(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "j"})

	_, ok1 := s.UpdateJobStatus("j", api.JobStatus{Phase: "Running"})
	_, ok2 := s.UpdateJobStatus("j", api.JobStatus{Phase: "Pending"})
	_, ok3 := s.UpdateJobStatus("ghost", api.JobStatus{Phase: "Pending"})

	if !ok1 || !ok2 || ok3 {
		t.Errorf("expected true, true, false, got %v, %v, %v", ok1, ok2, ok3)
	}
}

// TestNodeUpdateWithMatchingVersionWorks: same as for jobs.
func TestNodeUpdateWithMatchingVersionWorks(t *testing.T) {
	s := NewMemoryStore()
	s.CreateNode(api.Node{Name: "n"})

	node, err := s.UpdateNodeStatusIfVersion("n", api.NodeStatus{Phase: "NotReady"}, 1)

	if err != nil || node.Version != 2 || node.Status.Phase != "NotReady" {
		t.Errorf("expected NotReady at version 2, got %+v, err %v", node, err)
	}
}

// TestNodeUpdateWithStaleVersionIsRefused: the controller read the node at version
// 1, then a heartbeat arrived (version 2). Marking it NotReady now would be wrong,
// because the node has just proved it is alive.
func TestNodeUpdateWithStaleVersionIsRefused(t *testing.T) {
	s := NewMemoryStore()
	s.CreateNode(api.Node{Name: "n"})
	s.Heartbeat("n", at(10, 0)) // version 2, node is Ready

	_, err := s.UpdateNodeStatusIfVersion("n", api.NodeStatus{Phase: "NotReady"}, 1)

	if !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
	node, _ := s.GetNode("n")
	if node.Status.Phase != "Ready" || node.Version != 2 {
		t.Errorf("a refused update must change nothing, got %+v", node)
	}
}

// TestNodeUpdateWithVersionZeroSkipsTheCheck: 0 means "do not check".
func TestNodeUpdateWithVersionZeroSkipsTheCheck(t *testing.T) {
	s := NewMemoryStore()
	s.CreateNode(api.Node{Name: "n"})
	s.Heartbeat("n", at(10, 0))
	s.Heartbeat("n", at(10, 1)) // version 3

	node, err := s.UpdateNodeStatusIfVersion("n", api.NodeStatus{Phase: "NotReady"}, 0)

	if err != nil || node.Version != 4 {
		t.Errorf("expected success at version 4, got version %d, err %v", node.Version, err)
	}
}

// TestNodeUpdateOfMissingNodeIsNotFound: no such node gives ErrNotFound.
func TestNodeUpdateOfMissingNodeIsNotFound(t *testing.T) {
	s := NewMemoryStore()

	_, err := s.UpdateNodeStatusIfVersion("ghost", api.NodeStatus{Phase: "NotReady"}, 2)

	if !errors.Is(err, ErrNotFound) {
		t.Errorf("expected ErrNotFound, got %v", err)
	}
}

// TestNodeUpdateWithVersionKeepsTheHeartbeatTime: the checked update must still
// never write the last-seen time, same as the unchecked one.
func TestNodeUpdateWithVersionKeepsTheHeartbeatTime(t *testing.T) {
	s := NewMemoryStore()
	s.CreateNode(api.Node{Name: "n"})
	s.Heartbeat("n", at(10, 0)) // version 2

	node, err := s.UpdateNodeStatusIfVersion("n", api.NodeStatus{Phase: "NotReady", LastHeartbeat: at(23, 59)}, 2)

	if err != nil {
		t.Fatalf("expected success, got %v", err)
	}
	if !node.Status.LastHeartbeat.Equal(at(10, 0)) {
		t.Errorf("last-seen time must stay 10:00, got %v", node.Status.LastHeartbeat)
	}
}

// TestOldNodeUpdateStillIgnoresVersions: the old method keeps working.
func TestOldNodeUpdateStillIgnoresVersions(t *testing.T) {
	s := NewMemoryStore()
	s.CreateNode(api.Node{Name: "n"})

	_, ok1 := s.UpdateNodeStatus("n", api.NodeStatus{Phase: "NotReady"})
	_, ok2 := s.UpdateNodeStatus("ghost", api.NodeStatus{Phase: "NotReady"})

	if !ok1 || ok2 {
		t.Errorf("expected true then false, got %v and %v", ok1, ok2)
	}
}

// TestRacingWritersOnlyOneWins: 50 writers all read version 1 and all try to
// write at once. Exactly ONE may succeed; the other 49 get ErrConflict. If the
// check and the change were not under the same lock, several could slip through.
func TestRacingWritersOnlyOneWins(t *testing.T) {
	s := NewMemoryStore()
	s.Create(api.Job{Name: "j"})

	var wg sync.WaitGroup
	var mu sync.Mutex
	wins, conflicts := 0, 0
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.UpdateJobStatusIfVersion("j", api.JobStatus{Phase: "Scheduled"}, 1)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				wins++
			} else if errors.Is(err, ErrConflict) {
				conflicts++
			}
		}()
	}
	wg.Wait()

	if wins != 1 || conflicts != 49 {
		t.Errorf("expected 1 win and 49 conflicts, got %d and %d", wins, conflicts)
	}
	job, _ := s.Get("j")
	if job.Version != 2 {
		t.Errorf("exactly one change should be counted, version is %d", job.Version)
	}
}
