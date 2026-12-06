// Package store is the "notice board" of MiniOrch (the etcd of our system).
//
// It saves jobs and lets other parts of the program find them again.
// For now everything is kept in memory, so the data is lost when the program
// stops. Later we will save to a database, without changing the other packages.
//
// The board supports four actions:
//
//	Create  pin a new job on the board
//	Get     find one job by name
//	List    show every job
//	Delete  take a job down
package store

import (
	"fmt"
	"sort"
	"sync"

	"github.com/SardaKartik/miniorch/internal/api"
)

// MemoryStore keeps jobs in memory, in a Go map.
//
// A map is like a Python dict: you look something up by its key.
// Here the key is the job's name and the value is the whole Job.
//
//	"train-demo" -> Job{...}
//	"test-run"   -> Job{...}
//
// The field name starts with a lowercase letter, so it is private: only code
// inside this package can touch it. Everyone else must use the methods below.
type MemoryStore struct {
	mu   sync.RWMutex       // the "pen": protects jobs
	jobs map[string]api.Job // key = job name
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
// map crashes the program. make() creates a real, empty map.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		jobs: make(map[string]api.Job),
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

	// New name: save the job under its name.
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
