package main

import (
	"fmt"

	"github.com/SardaKartik/miniorch/internal/api"
	"github.com/SardaKartik/miniorch/internal/store"
)

// main is where the program starts, like the code under
// `if __name__ == "__main__":` in Python.
func main() {
	//1.Build a empty notice board
	s := store.NewMemoryStore()

	// 2. fill in a form (a job)
	job := api.Job{
		Name:   "train-demo",
		Spec:   api.JobSpec{Image: "pytorch", GPUs: 1, Priority: 10},
		Status: api.JobStatus{Phase: "Pending"},
	}

	// 3. pin it on the board It's new so there should be no error
	err := s.Create(job)
	fmt.Println("first create: ", err)

	// 4. Try to pin the same name again. This should be rejected.
	err = s.Create(job)
	fmt.Println("second create:", err)

	fmt.Println("1:", err)           // Println calls Error() for you
    fmt.Println("2:", err.Error())   // you call Error() yourself, same result
    fmt.Printf("3: %#v\n", err)      // %#v shows the raw object, no Error()
}
