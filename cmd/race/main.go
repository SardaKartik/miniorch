package main

import (
	"fmt"
	"sync"

	"github.com/SardaKartik/miniorch/internal/api"
	"github.com/SardaKartik/miniorch/internal/store"
)

func main() {
	s := store.NewMemoryStore()
	// let us wait untill all goroutines finish
	var wg sync.WaitGroup

	// Start 100 goroutines. Each one writes jobs at the same time.
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) { // "go " runs this function in parallel
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				s.Create(api.Job{Name: fmt.Sprintf("job-%d-%d", i, j)})
			}
		}(i)
	}
	wg.Wait()
	fmt.Println("done, jobs:", len(s.List()))
}
