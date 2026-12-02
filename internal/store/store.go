// Package store is the notice board of MiniOrch. (the etcd of over system).
//
// It saves jobs and lets other parts find them again . For now everthing is
// kept in memory so the data is lost when the program stops. Later we will
// save to a database, without changing the other packages.
package store

import (
	"fmt"

	"github.com/SardaKartik/miniorch/internal/api"
)

// Memorystore keep jobs in memory.
type MemoryStore struct {
	jobs map[string]api.Job // key = job name
}

// JobAlreadyExistsError is returned when we try to create a job whose name is
// already on the board. It remembers which name caused the problem.
type JobAlreadyExistsError struct {
	Name string
}

// Error makes JobAlreadyExistsError count as a Go "error".
// In Go, anything that has an Error() string method is an error.
func (e *JobAlreadyExistsError) Error() string {
	return fmt.Sprintf("job %q already exists", e.Name)
}

// NewMemoryStore creates an empty notice board, ready to use
//
// why make(...)? A map that was only declared is nil, and wrting to nil
// map crashes the program. make() creates a real,empty map
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		jobs: make(map[string]api.Job),
	}
}

// Create pins a new job on the board
// It returns an error if a job with the same name already exists
func (s *MemoryStore) Create(job api.Job) error {
	// Check whether this job name already exists
	if _, exists := s.jobs[job.Name]; exists {
		// If yes, return an error
		return &JobAlreadyExistsError{job.Name}
	}

	// If no, add the job to our map
	s.jobs[job.Name] = job
	// Everything successful
	return nil
}
