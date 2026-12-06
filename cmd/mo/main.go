// mo is the command-line tool for MiniOrch (our version of kubectl).
//
// Usage:
//
//	mo get jobs
//	mo create -f <file>
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

// serverURL is where mo-server is listening.
const serverURL = "http://localhost:8000"

// usage is shown whenever the command is not understood.
const usage = "usage: mo get jobs | mo create -f <file>"

// client is the HTTP client mo uses to talk to the server.
//
// Go's default client waits FOREVER for a reply. If the server accepted our
// connection but then got stuck, mo would hang with no message. This client
// gives up after 10 seconds and returns an error instead.
var client = &http.Client{Timeout: 10 * time.Second}

// fail prints an error message and stops the program with exit code 1.
//
// Errors go to "stderr" (the error channel) and not to "stdout" (the normal
// output channel). That way `mo get jobs > jobs.json` never writes an error
// message into jobs.json: the error still shows on screen.
//
// Exit code 1 means "failed". Scripts check it to know whether mo worked.
func fail(args ...any) {
	fmt.Fprintln(os.Stderr, args...)
	os.Exit(1)
}

func main() {
	// os.Args is the list of words typed on the command line.
	// For `mo get jobs`:  ["mo", "get", "jobs"]
	//                       [0]   [1]    [2]
	// We need at least a command word ([1]), so anything shorter is a usage mistake.
	if len(os.Args) < 2 {
		fail(usage)
	}

	// switch picks the branch that matches the first word.
	switch os.Args[1] {
	case "get":
		// `mo get jobs`
		if len(os.Args) == 3 && os.Args[2] == "jobs" {
			getJobs()
			return
		}
	case "create":
		// `mo create -f <file>`
		if len(os.Args) == 4 && os.Args[2] == "-f" {
			createJob(os.Args[3]) // os.Args[3] is the file name
			return
		}
	}

	// We only get here if no branch above did `return`.
	fail(usage)
}

// getJobs calls the server to list all jobs, and prints the raw reply.
func getJobs() {
	// Send GET /jobs. resp is the reply, err says whether sending failed
	// (for example: the server is not running).
	resp, err := client.Get(serverURL + "/jobs")
	if err != nil {
		fail("error: cannot reach server:", err) // fail stops the program, so resp is never used when empty
	}

	// Always close the reply body when we are done.
	defer resp.Body.Close()

	// Read the whole body (it is bytes).
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		fail("error: cannot read reply:", err)
	}

	// 200 means OK. Anything else is a problem: do not print it as if it were
	// the job list, and do not exit with "success".
	if resp.StatusCode != 200 {
		fail("error: unexpected reply from server:", resp.StatusCode, string(body))
	}

	// Success: print the body as text.
	fmt.Println(string(body))
}

// createJob reads a job file and sends it to the server as POST /jobs.
func createJob(path string) {
	// 1. Read the whole file into memory (as bytes).
	data, err := os.ReadFile(path)
	if err != nil {
		fail("error: cannot read file:", err)
	}

	// 2. Send it. client.Post needs the URL, the content type and a "reader"
	//    for the body. bytes.NewReader turns our bytes into a reader.
	resp, err := client.Post(serverURL+"/jobs", "application/json", bytes.NewReader(data))
	if err != nil {
		fail("error: cannot reach server:", err)
	}
	defer resp.Body.Close()

	// 3. Read the server's reply.
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		fail("error: cannot read reply:", err)
	}

	// 4. React to each outcome in plain words.
	switch resp.StatusCode {
	case 201:
		fmt.Println("job created:", string(body))
	case 409:
		// The name is already on the board. Not a crash, just "no".
		fail("error: this job already exists:", errorMessage(body))
	case 400:
		// The file was readable but the server rejected its contents.
		fail("error: the job file is invalid:", errorMessage(body))
	default:
		// Anything we did not plan for (500, 404, ...).
		fail("error: unexpected reply from server:", resp.StatusCode, string(body))
	}
}

// errorMessage extracts the text from a reply like {"error": "..."}.
// If the reply is not in that shape, it returns the raw text instead.
func errorMessage(body []byte) string {
	// An anonymous struct: a one-off type with a single field.
	// The json tag says: fill Error from the "error" key.
	var e struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &e); err != nil || e.Error == "" {
		return string(body) // not the shape we expected: show it unchanged
	}
	return e.Error
}
