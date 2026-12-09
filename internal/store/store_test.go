// This file tests the notice board (MemoryStore) directly, without HTTP.
//
// Run with:
//
//	go test ./internal/store/
package store

import (
	"fmt"
	"sync"
	"testing"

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
