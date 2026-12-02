// This is a throwaway demo to see our store working. We will delete it later,
// once the real server and the mo command exist.
package main

import (
	"fmt"

	"github.com/SardaKartik/miniorch/internal/api"
	"github.com/SardaKartik/miniorch/internal/store"
)

// main is where the program starts, like the code under
// `if __name__ == "__main__":` in Python.
func main() {
	// 1. Build an empty notice board.
	s := store.NewMemoryStore()

	// 2. Fill in a form (a job).
	job := api.Job{
		Name:   "train-demo",
		Spec:   api.JobSpec{Image: "pytorch", GPUs: 1, Priority: 10},
		Status: api.JobStatus{Phase: "Pending"},
	}

	// 3. Pin it on the board. It's new, so there should be no error.
	err := s.Create(job)
	fmt.Println("first create: ", err)

	// 4. Try to pin the same name again. This should be rejected.
	// Println calls Error() on the error for us, so we see a sentence.
	err = s.Create(job)
	fmt.Println("second create:", err)

	// 5. Get: one job that exists, and one that does not.
	found, ok := s.Get("train-demo")
	fmt.Println("get train-demo:", found.Name, ok)

	_, ok = s.Get("nope")
	fmt.Println("get nope:      ", ok)

	// 6. List: add a second job, then show everything on the board.
	s.Create(api.Job{Name: "test-run", Spec: api.JobSpec{Image: "nginx"}})
	fmt.Println("list:")
	for _, j := range s.List() {
		fmt.Println("  -", j.Name, "image:", j.Spec.Image)
	}

	// 7. Delete: remove one job that exists, then try again.
	fmt.Println("delete test-run:", s.Delete("test-run"))
	fmt.Println("delete test-run:", s.Delete("test-run"))
	fmt.Println("jobs left:", len(s.List()))
}
