// mo is the command-line tool for MiniOrch (our version of kubectl).
//
// Usage:
//
//	mo get jobs
//	mo get job <name>
//	mo create -f <file>
//	mo delete job <name>
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"
)

// serverURL is where mo-server is listening.
const serverURL = "http://localhost:8000"

// usage is shown whenever the command is not understood.
const usage = `usage:
  mo get jobs
  mo get job <name>
  mo create -f <file>
  mo delete job <name>`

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
		// `mo get jobs`  -> 3 words: [mo get jobs]
		if len(os.Args) == 3 && os.Args[2] == "jobs" {
			getJobs()
			return
		}
		// `mo get job <name>`  -> 4 words: [mo get job <name>]
		if len(os.Args) == 4 && os.Args[2] == "job" {
			getJob(os.Args[3]) // os.Args[3] is the job name
			return
		}
	case "create":
		// `mo create -f <file>`  -> 4 words: [mo create -f <file>]
		if len(os.Args) == 4 && os.Args[2] == "-f" {
			createJob(os.Args[3]) // os.Args[3] is the file name
			return
		}
	case "delete":
		// `mo delete job <name>`  -> 4 words: [mo delete job <name>]
		if len(os.Args) == 4 && os.Args[2] == "job" {
			deleteJob(os.Args[3]) // os.Args[3] is the job name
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

// jobURL builds the address of one job, for example
// "http://localhost:8000/jobs/train-demo".
//
// url.PathEscape makes the name safe to put in a URL. Without it, a name like
// "a/b" would be read as two path parts and call a different route.
func jobURL(name string) string {
	return serverURL + "/jobs/" + url.PathEscape(name)
}

// getJob asks the server for one job by name (GET /jobs/<name>) and prints it.
func getJob(name string) {
	// 1. Send the request.
	resp, err := client.Get(jobURL(name))
	if err != nil {
		fail("error: cannot reach server:", err)
	}
	defer resp.Body.Close()

	// 2. Read the server's reply.
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		fail("error: cannot read reply:", err)
	}

	// 3. React to each outcome in plain words.
	switch resp.StatusCode {
	case 200:
		fmt.Println(string(body))
	case 404:
		// There is no job with that name. We name it ourselves, because the
		// server's message ("job not found") would only repeat what we say.
		fail(fmt.Sprintf("error: job %q not found", name))
	default:
		// Anything we did not plan for (500, ...).
		fail("error: unexpected reply from server:", resp.StatusCode, string(body))
	}
}

// deleteJob asks the server to remove one job by name (DELETE /jobs/<name>).
func deleteJob(name string) {
	// 1. Build the request by hand. The client has shortcuts for GET and POST
	//    (client.Get, client.Post) but none for DELETE, so we create the
	//    request ourselves and send it with client.Do. nil means "no body".
	req, err := http.NewRequest("DELETE", jobURL(name), nil)
	if err != nil {
		fail("error: cannot create request:", err)
	}

	// 2. Send it.
	resp, err := client.Do(req)
	if err != nil {
		fail("error: cannot reach server:", err)
	}
	defer resp.Body.Close()

	// 3. Read the server's reply. On success it is empty, but on an error
	//    it holds a message we want to show.
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		fail("error: cannot read reply:", err)
	}

	// 4. React to each outcome in plain words.
	switch resp.StatusCode {
	case 204:
		// 204 No Content is what the server sends on success: there is no
		// body to print, so we print our own message.
		fmt.Printf("job %q deleted\n", name)
	case 404:
		// There is no job with that name (same wording as getJob).
		fail(fmt.Sprintf("error: job %q not found", name))
	default:
		// Anything we did not plan for (500, ...).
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
