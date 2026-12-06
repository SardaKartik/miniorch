// mo is the command-line tootl for MiniOrch (over version of kubectl).
//
// Usage:
//
//      mo get jobs

package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
)

// serverURL is where mo-server is listening.
const serverURL = "http://localhost:8000"

func main() {
	// os.Args is the list of words typed on the command line.
	// For `mo get jobs`:  ["mo", "get", "jobs"]
	//                       [0]   [1]    [2]
	// We need at least 3 words, so anything shorter is a usage mistake.
	if len(os.Args) < 3 {
		fmt.Println("usage: mo get jobs")
		os.Exit(1)
	}

	// Decide what to do from the words && means "and"
	if os.Args[1] == "get" && os.Args[2] == "jobs" {
		// GET /jobs
		getJobs()
		return
	}

	// Anything else is a command we do not know yet.
	fmt.Println("unknown command:", os.Args[1], os.Args[2])
	os.Exit(1)
}

// getJobs calls the server to list all jobs, and prints the raw reply.
func getJobs() {
	// Send GET /jobs. resp is the reply, err says whether sending failed
	// (for example: the server is not running).
	resp, err := http.Get(serverURL + "/jobs")
	if err != nil {
		fmt.Println("error: cannot reach server:", err)
		os.Exit(1) // stop here: resp is empty (nil), so we must not use it below
	}

	// Always close the reply body when we are done.
	defer resp.Body.Close()

	// Read the whole body (it is bytes) then print it as text
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		fmt.Println("error: cannot read reply:", err)
		os.Exit(1)
	}
	fmt.Println(string(body))
}
