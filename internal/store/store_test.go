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
