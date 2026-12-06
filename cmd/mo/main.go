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
	"text/tabwriter"
	"time"

	"github.com/SardaKartik/miniorch/internal/api"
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

// main is a thin wrapper. It plugs in the REAL things (the words typed, the
// real server address, the real screen) and exits with whatever number run
// returns. It is the only place in the program that calls os.Exit.
//
// Everything else lives in run(), which takes these things as inputs. That is
// what lets main_test.go plug in FAKE things instead and check the results.
func main() {
	os.Exit(run(os.Args, serverURL, os.Stdout, os.Stderr))
}

// run does the real work of mo and returns the exit code:
// 0 means success, 1 means failure.
//
//	args    the words typed, for example ["mo", "get", "jobs"]
//	baseURL the server address, for example "http://localhost:8000"
//	stdout  where normal output is written (the screen, or a test's notepad)
//	stderr  where error messages are written
//
// run never calls os.Exit and never prints to the real screen directly.
func run(args []string, baseURL string, stdout, stderr io.Writer) int {
	// args[0] is the program name, so we need at least one more word: the
	// command ("get", "create", "delete").
	if len(args) < 2 {
		return fail(stderr, usage)
	}

	// switch picks the branch that matches the first word.
	switch args[1] {
	case "get":
		// `mo get jobs`  -> 3 words: [mo get jobs]
		if len(args) == 3 && args[2] == "jobs" {
			return getJobs(baseURL, stdout, stderr)
		}
		// `mo get job <name>`  -> 4 words: [mo get job <name>]
		if len(args) == 4 && args[2] == "job" {
			return getJob(baseURL, args[3], stdout, stderr) // args[3] is the job name
		}
	case "create":
		// `mo create -f <file>`  -> 4 words: [mo create -f <file>]
		if len(args) == 4 && args[2] == "-f" {
			return createJob(baseURL, args[3], stdout, stderr) // args[3] is the file name
		}
	case "delete":
		// `mo delete job <name>`  -> 4 words: [mo delete job <name>]
		if len(args) == 4 && args[2] == "job" {
			return deleteJob(baseURL, args[3], stdout, stderr) // args[3] is the job name
		}
	}

	// We only get here if no branch above did `return`.
	return fail(stderr, usage)
}

// fail writes an error message to stderr and returns the exit code 1.
// Callers use it as `return fail(...)`, so one line both reports the problem
// and ends the function with "failed".
//
// Errors go to "stderr" (the error channel) and not to "stdout" (the normal
// output channel). That way `mo get jobs > jobs.json` never writes an error
// message into jobs.json: the error still shows on screen.
func fail(stderr io.Writer, args ...any) int {
	fmt.Fprintln(stderr, args...)
	return 1
}

// jobURL builds the address of one job, for example
// "http://localhost:8000/jobs/train-demo".
//
// url.PathEscape makes the name safe to put in a URL. Without it, a name like
// "a/b" would be read as two path parts and call a different route.
func jobURL(baseURL, name string) string {
	return baseURL + "/jobs/" + url.PathEscape(name)
}

// getJobs calls the server to list all jobs, and prints them as a table.
func getJobs(baseURL string, stdout, stderr io.Writer) int {
	// Send GET /jobs. resp is the reply, err says whether sending failed
	// (for example: the server is not running).
	resp, err := client.Get(baseURL + "/jobs")
	if err != nil {
		return fail(stderr, "error: cannot reach server:", err)
	}

	// Always close the reply body when we are done.
	defer resp.Body.Close()

	// Read the whole body (it is bytes).
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fail(stderr, "error: cannot read reply:", err)
	}

	// 200 means OK. Anything else is a problem: do not print it as if it were
	// the job list, and do not report "success".
	if resp.StatusCode != 200 {
		return fail(stderr, "error: unexpected reply from server:", resp.StatusCode, string(body))
	}

	// Turn the JSON text into a list of jobs we can pick fields from.
	var jobs []api.Job
	if err := json.Unmarshal(body, &jobs); err != nil {
		return fail(stderr, "error: cannot understand the server's reply:", err)
	}

	// An empty board: say so, instead of printing a lonely header.
	if len(jobs) == 0 {
		fmt.Fprintln(stdout, "No jobs found.")
		return 0
	}

	printJobs(stdout, jobs)
	return 0
}

// createJob reads a job file and sends it to the server as POST /jobs.
func createJob(baseURL, path string, stdout, stderr io.Writer) int {
	// 1. Read the whole file into memory (as bytes).
	data, err := os.ReadFile(path)
	if err != nil {
		return fail(stderr, "error: cannot read file:", err)
	}

	// 2. Send it. client.Post needs the URL, the content type and a "reader"
	//    for the body. bytes.NewReader turns our bytes into a reader.
	resp, err := client.Post(baseURL+"/jobs", "application/json", bytes.NewReader(data))
	if err != nil {
		return fail(stderr, "error: cannot reach server:", err)
	}
	defer resp.Body.Close()

	// 3. Read the server's reply.
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fail(stderr, "error: cannot read reply:", err)
	}

	// 4. React to each outcome in plain words.
	switch resp.StatusCode {
	case 201:
		fmt.Fprintln(stdout, "job created:", string(body))
		return 0
	case 409:
		// The name is already on the board. Not a crash, just "no".
		return fail(stderr, "error: this job already exists:", errorMessage(body))
	case 400:
		// The file was readable but the server rejected its contents.
		return fail(stderr, "error: the job file is invalid:", errorMessage(body))
	default:
		// Anything we did not plan for (500, 404, ...).
		return fail(stderr, "error: unexpected reply from server:", resp.StatusCode, string(body))
	}
}

// getJob asks the server for one job by name (GET /jobs/<name>) and prints it.
func getJob(baseURL, name string, stdout, stderr io.Writer) int {
	// 1. Send the request.
	resp, err := client.Get(jobURL(baseURL, name))
	if err != nil {
		return fail(stderr, "error: cannot reach server:", err)
	}
	defer resp.Body.Close()

	// 2. Read the server's reply.
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fail(stderr, "error: cannot read reply:", err)
	}

	// 3. React to each outcome in plain words.
	switch resp.StatusCode {
	case 200:
		fmt.Fprintln(stdout, string(body))
		return 0
	case 404:
		// There is no job with that name. We name it ourselves, because the
		// server's message ("job not found") would only repeat what we say.
		return fail(stderr, fmt.Sprintf("error: job %q not found", name))
	default:
		// Anything we did not plan for (500, ...).
		return fail(stderr, "error: unexpected reply from server:", resp.StatusCode, string(body))
	}
}

// deleteJob asks the server to remove one job by name (DELETE /jobs/<name>).
func deleteJob(baseURL, name string, stdout, stderr io.Writer) int {
	// 1. Build the request by hand. The client has shortcuts for GET and POST
	//    (client.Get, client.Post) but none for DELETE, so we create the
	//    request ourselves and send it with client.Do. nil means "no body".
	req, err := http.NewRequest("DELETE", jobURL(baseURL, name), nil)
	if err != nil {
		return fail(stderr, "error: cannot create request:", err)
	}

	// 2. Send it.
	resp, err := client.Do(req)
	if err != nil {
		return fail(stderr, "error: cannot reach server:", err)
	}
	defer resp.Body.Close()

	// 3. Read the server's reply. On success it is empty, but on an error
	//    it holds a message we want to show.
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fail(stderr, "error: cannot read reply:", err)
	}

	// 4. React to each outcome in plain words.
	switch resp.StatusCode {
	case 204:
		// 204 No Content is what the server sends on success: there is no
		// body to print, so we print our own message.
		fmt.Fprintf(stdout, "job %q deleted\n", name)
		return 0
	case 404:
		// There is no job with that name (same wording as getJob).
		return fail(stderr, fmt.Sprintf("error: job %q not found", name))
	default:
		// Anything we did not plan for (500, ...).
		return fail(stderr, "error: unexpected reply from server:", resp.StatusCode, string(body))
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

// printJobs writes the jobs as an aligned table, one row per job.
func printJobs(w io.Writer, jobs []api.Job) {
	// tabwriter collects rows and, when flushed, pads each column so they
	// line up. The arguments are:
	//   w    where to write
	//   0, 0 minimum column width and tab width (we do not need either)
	//   3    padding: spaces between columns
	//   ' '  the character used for padding
	//   0    no special flags
	tw := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
	// \t separates columns, \n ends the row.
	fmt.Fprintln(tw, "NAME\tIMAGE\tGPUS\tPRIORITY\tPHASE")
	for _, j := range jobs {
		fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%s\n",
			j.Name, j.Spec.Image, j.Spec.GPUs, j.Spec.Priority, j.Status.Phase)
	}

	// Nothing is written until Flush. Forgetting it prints an empty screen.
	tw.Flush()
}
