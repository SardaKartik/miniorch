// This file tests the notice board (MemoryStore) directly, without HTTP.
//
// Run with:
//
//	go test ./internal/store/
package store

import (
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
