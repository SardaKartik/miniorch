// This file tests the mo command-line tool.
//
// Each test starts a REAL MiniOrch server (the same code mo-server runs) inside
// the test, for a moment, then runs mo commands against it and checks:
//
//   - the exit code (0 = success, 1 = failure)
//   - what mo printed on stdout (normal output)
//   - what mo printed on stderr (error messages)
//
// It never touches your real server on port 8000 or your real jobs.
//
// Run with:
//
//	go test ./cmd/mo/
package main

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SardaKartik/miniorch/internal/api"
	"github.com/SardaKartik/miniorch/internal/server"
	"github.com/SardaKartik/miniorch/internal/store"
)

// validJob is a correct job form, the same as examples/job.json.
const validJob = `{"name":"train-demo","spec":{"image":"pytorch","gpus":1,"priority":10}}`

// newServer starts a throwaway MiniOrch server with an EMPTY board.
// t.Cleanup makes Go shut it down automatically when the test ends.
func newServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(server.New(store.NewMemoryStore()))
	t.Cleanup(srv.Close)
	return srv
}

// mo runs one mo command against the server at baseURL, as if you had typed
// it, and returns the exit code plus everything it printed.
//
//	mo(srv.URL, "get", "jobs")   is like typing:   mo get jobs
func mo(baseURL string, words ...string) (code int, stdout, stderr string) {
	// Two "notepads" (buffers): one catches normal output, one catches errors.
	var out, errOut bytes.Buffer

	// os.Args always starts with the program name, so add "mo" in front.
	args := append([]string{"mo"}, words...)

	code = run(args, baseURL, &out, &errOut)
	return code, out.String(), errOut.String()
}

// writeFile saves text into a temporary file and returns its path.
// t.TempDir() is a private folder that Go deletes when the test ends.
func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "job.json")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("could not write test file: %v", err)
	}
	return path
}

// expectCode fails the test if the exit code is not what we want.
func expectCode(t *testing.T, got, want int, stderr string) {
	t.Helper()
	if got != want {
		t.Fatalf("expected exit code %d, got %d (stderr: %q)", want, got, stderr)
	}
}

// expectContains fails the test if text does not contain the wanted piece.
func expectContains(t *testing.T, what, text, want string) {
	t.Helper()
	if !strings.Contains(text, want) {
		t.Errorf("expected %s to contain %q, got %q", what, want, text)
	}
}

// TestGetJobsEmpty: a new board has no jobs, so mo says so instead of
// printing a lonely table header.
func TestGetJobsEmpty(t *testing.T) {
	srv := newServer(t)

	code, out, errOut := mo(srv.URL, "get", "jobs")

	expectCode(t, code, 0, errOut)
	if strings.TrimSpace(out) != "No jobs found." {
		t.Errorf("expected %q, got %q", "No jobs found.", out)
	}
}

// TestCreateThenGetJobs: a job we create shows up in the table.
func TestCreateThenGetJobs(t *testing.T) {
	srv := newServer(t)
	file := writeFile(t, validJob)

	code, out, errOut := mo(srv.URL, "create", "-f", file)
	expectCode(t, code, 0, errOut)
	expectContains(t, "create output", out, "job created")
	expectContains(t, "create output", out, "train-demo")

	code, out, errOut = mo(srv.URL, "get", "jobs")
	expectCode(t, code, 0, errOut)
	expectContains(t, "job table", out, "NAME") // the header row
	expectContains(t, "job table", out, "train-demo")
	expectContains(t, "job table", out, "Pending")
}

// TestGetJobsTableColumns: each job is one row, with the values in the right
// columns: NAME IMAGE GPUS PRIORITY PHASE NODE. (A new job has no node yet, so
// the last column shows "-".)
func TestGetJobsTableColumns(t *testing.T) {
	srv := newServer(t)
	mo(srv.URL, "create", "-f", writeFile(t, validJob))

	code, out, errOut := mo(srv.URL, "get", "jobs")
	expectCode(t, code, 0, errOut)

	// Split the output into lines: line 0 is the header, line 1 is our job.
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 lines (header + 1 job), got %d:\n%s", len(lines), out)
	}

	// strings.Fields splits a line on runs of spaces, so the padding that
	// tabwriter adds does not matter.
	header := strings.Fields(lines[0])
	row := strings.Fields(lines[1])
	wantHeader := []string{"NAME", "IMAGE", "GPUS", "PRIORITY", "PHASE", "NODE"}
	wantRow := []string{"train-demo", "pytorch", "1", "10", "Pending", "-"}

	// Same number of columns in the header and the row, and no extras: a loop
	// over wantHeader alone would never notice a column that is added or lost.
	if len(header) != len(wantHeader) || len(row) != len(wantRow) {
		t.Fatalf("expected %d columns, got header %v and row %v", len(wantHeader), header, row)
	}

	for i := range wantHeader {
		if header[i] != wantHeader[i] {
			t.Errorf("header column %d: expected %q, got %q", i, wantHeader[i], header[i])
		}
		if row[i] != wantRow[i] {
			t.Errorf("row column %d: expected %q, got %q", i, wantRow[i], row[i])
		}
	}
}

// TestPrintJobsShowsTheNode: a job that has been given a node shows its name in
// the NODE column, and a job that has not shows "-". printJobs is called
// directly with ready-made jobs, so no server is needed.
func TestPrintJobsShowsTheNode(t *testing.T) {
	jobs := []api.Job{
		{Name: "placed", Spec: api.JobSpec{Image: "img", GPUs: 2, Priority: 5},
			Status: api.JobStatus{Phase: "Scheduled", Node: "node-1"}},
		{Name: "waiting", Spec: api.JobSpec{Image: "img", GPUs: 8, Priority: 1},
			Status: api.JobStatus{Phase: "Pending"}},
	}
	var out bytes.Buffer

	printJobs(&out, jobs)

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected a header and 2 rows, got %d lines:\n%s", len(lines), out.String())
	}
	placed := strings.Fields(lines[1])
	waiting := strings.Fields(lines[2])
	if len(placed) != 6 || placed[4] != "Scheduled" || placed[5] != "node-1" {
		t.Errorf("placed job: expected phase Scheduled and node node-1, got %v", placed)
	}
	if len(waiting) != 6 || waiting[4] != "Pending" || waiting[5] != "-" {
		t.Errorf("waiting job: expected phase Pending and node -, got %v", waiting)
	}
}

// TestPrintJobsHeaderHasNodeColumn: the header names the new column, in capitals
// like the others.
func TestPrintJobsHeaderHasNodeColumn(t *testing.T) {
	var out bytes.Buffer

	printJobs(&out, nil)

	header := strings.Fields(out.String())
	if len(header) == 0 || header[len(header)-1] != "NODE" {
		t.Errorf("expected the last header column to be NODE, got %v", header)
	}
}

// TestGetJobsSortedByName: the table lists jobs alphabetically, whatever
// order they were created in.
func TestGetJobsSortedByName(t *testing.T) {
	srv := newServer(t)
	mo(srv.URL, "create", "-f", writeFile(t, `{"name":"zeta","spec":{"image":"x"}}`))
	mo(srv.URL, "create", "-f", writeFile(t, `{"name":"alpha","spec":{"image":"x"}}`))
	mo(srv.URL, "create", "-f", writeFile(t, `{"name":"mid","spec":{"image":"x"}}`))

	code, out, errOut := mo(srv.URL, "get", "jobs")
	expectCode(t, code, 0, errOut)

	// strings.Index returns the position of the text; a smaller number means
	// it appears earlier in the output.
	a := strings.Index(out, "alpha")
	m := strings.Index(out, "mid")
	z := strings.Index(out, "zeta")
	if !(a < m && m < z) {
		t.Errorf("expected alpha, mid, zeta in that order, got:\n%s", out)
	}
}

// TestCreateDuplicate: creating the same job twice fails the second time.
func TestCreateDuplicate(t *testing.T) {
	srv := newServer(t)
	file := writeFile(t, validJob)

	code, _, errOut := mo(srv.URL, "create", "-f", file)
	expectCode(t, code, 0, errOut)

	code, out, errOut := mo(srv.URL, "create", "-f", file)
	expectCode(t, code, 1, errOut)
	expectContains(t, "stderr", errOut, "already exists")
	if out != "" {
		t.Errorf("an error must not write to stdout, got %q", out)
	}
}

// TestCreateMissingFile: pointing -f at a file that does not exist fails.
func TestCreateMissingFile(t *testing.T) {
	srv := newServer(t)

	code, _, errOut := mo(srv.URL, "create", "-f", "this-file-does-not-exist.json")

	expectCode(t, code, 1, "")
	expectContains(t, "stderr", errOut, "cannot read file")
}

// TestCreateInvalidFile: a file the server rejects (missing name and image).
func TestCreateInvalidFile(t *testing.T) {
	srv := newServer(t)
	file := writeFile(t, `{}`)

	code, _, errOut := mo(srv.URL, "create", "-f", file)

	expectCode(t, code, 1, "")
	expectContains(t, "stderr", errOut, "invalid")
	expectContains(t, "stderr", errOut, "name and spec.image are required")
}

// TestGetJob: an existing job is printed, a missing one is "not found".
func TestGetJob(t *testing.T) {
	srv := newServer(t)
	mo(srv.URL, "create", "-f", writeFile(t, validJob))

	// A job that exists.
	code, out, errOut := mo(srv.URL, "get", "job", "train-demo")
	expectCode(t, code, 0, errOut)
	expectContains(t, "job output", out, "train-demo")
	expectContains(t, "job output", out, "pytorch")

	// A job that does not exist.
	code, _, errOut = mo(srv.URL, "get", "job", "nope")
	expectCode(t, code, 1, "")
	expectContains(t, "stderr", errOut, `job "nope" not found`)
}

// TestDeleteJob: deleting works once, then the job is gone.
// This is the test that would have caught the "expects 200, server sends 204" bug.
func TestDeleteJob(t *testing.T) {
	srv := newServer(t)
	mo(srv.URL, "create", "-f", writeFile(t, validJob))

	// First delete: succeeds.
	code, out, errOut := mo(srv.URL, "delete", "job", "train-demo")
	expectCode(t, code, 0, errOut)
	expectContains(t, "delete output", out, `job "train-demo" deleted`)

	// The job is really gone.
	code, _, _ = mo(srv.URL, "get", "job", "train-demo")
	expectCode(t, code, 1, "")

	// Second delete: nothing left to delete.
	code, _, errOut = mo(srv.URL, "delete", "job", "train-demo")
	expectCode(t, code, 1, "")
	expectContains(t, "stderr", errOut, `job "train-demo" not found`)
}

// TestJobNameWithSlash: a name containing "/" must be sent as ONE name, not
// split into two URL parts. We expect a clean "not found" for that name.
func TestJobNameWithSlash(t *testing.T) {
	srv := newServer(t)

	code, _, errOut := mo(srv.URL, "get", "job", "a/b")

	expectCode(t, code, 1, "")
	expectContains(t, "stderr", errOut, `job "a/b" not found`)
}

// ---------------------------------------------------------------------------
// Node commands: the same checks as for jobs, with node words and columns.
// ---------------------------------------------------------------------------

// validNode is a correct node form, the same as examples/node.json.
const validNode = `{"name":"node-1","spec":{"gpus":4}}`

// TestGetNodesEmpty: a new board has no nodes, so mo says so.
func TestGetNodesEmpty(t *testing.T) {
	srv := newServer(t)

	code, out, errOut := mo(srv.URL, "get", "nodes")

	expectCode(t, code, 0, errOut)
	if strings.TrimSpace(out) != "No nodes found." {
		t.Errorf("expected %q, got %q", "No nodes found.", out)
	}
}

// TestCreateThenGetNodes: a node we create shows up in the table, and the
// server (not the file) decides its status.
func TestCreateThenGetNodes(t *testing.T) {
	srv := newServer(t)
	file := writeFile(t, validNode)

	code, out, errOut := mo(srv.URL, "create", "node", "-f", file)
	expectCode(t, code, 0, errOut)
	expectContains(t, "create output", out, "node created")
	expectContains(t, "create output", out, "node-1")

	code, out, errOut = mo(srv.URL, "get", "nodes")
	expectCode(t, code, 0, errOut)
	expectContains(t, "node table", out, "NAME") // the header row
	expectContains(t, "node table", out, "node-1")
	expectContains(t, "node table", out, "Ready")
}

// TestGetNodesTableColumns: each node is one row, with the values in the right
// columns: NAME GPUS STATUS.
func TestGetNodesTableColumns(t *testing.T) {
	srv := newServer(t)
	mo(srv.URL, "create", "node", "-f", writeFile(t, validNode))

	code, out, errOut := mo(srv.URL, "get", "nodes")
	expectCode(t, code, 0, errOut)

	// Line 0 is the header, line 1 is our node.
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 lines (header + 1 node), got %d:\n%s", len(lines), out)
	}

	header := strings.Fields(lines[0])
	row := strings.Fields(lines[1])
	wantHeader := []string{"NAME", "GPUS", "STATUS"}
	wantRow := []string{"node-1", "4", "Ready"}

	if len(header) != len(wantHeader) || len(row) != len(wantRow) {
		t.Fatalf("expected 3 columns, got header %v and row %v", header, row)
	}
	for i := range wantHeader {
		if header[i] != wantHeader[i] {
			t.Errorf("header column %d: expected %q, got %q", i, wantHeader[i], header[i])
		}
		if row[i] != wantRow[i] {
			t.Errorf("row column %d: expected %q, got %q", i, wantRow[i], row[i])
		}
	}
}

// TestGetNodesSortedByName: the table lists nodes alphabetically, whatever
// order they were created in.
func TestGetNodesSortedByName(t *testing.T) {
	srv := newServer(t)
	mo(srv.URL, "create", "node", "-f", writeFile(t, `{"name":"zeta","spec":{"gpus":1}}`))
	mo(srv.URL, "create", "node", "-f", writeFile(t, `{"name":"alpha","spec":{"gpus":1}}`))
	mo(srv.URL, "create", "node", "-f", writeFile(t, `{"name":"mid","spec":{"gpus":1}}`))

	code, out, errOut := mo(srv.URL, "get", "nodes")
	expectCode(t, code, 0, errOut)

	a := strings.Index(out, "alpha")
	m := strings.Index(out, "mid")
	z := strings.Index(out, "zeta")
	if !(a < m && m < z) {
		t.Errorf("expected alpha, mid, zeta in that order, got:\n%s", out)
	}
}

// TestCreateNodeDuplicate: registering the same node twice fails the second time.
func TestCreateNodeDuplicate(t *testing.T) {
	srv := newServer(t)
	file := writeFile(t, validNode)

	code, _, errOut := mo(srv.URL, "create", "node", "-f", file)
	expectCode(t, code, 0, errOut)

	code, out, errOut := mo(srv.URL, "create", "node", "-f", file)
	expectCode(t, code, 1, errOut)
	expectContains(t, "stderr", errOut, "node already exists")
	if out != "" {
		t.Errorf("an error must not write to stdout, got %q", out)
	}
}

// TestCreateNodeMissingFile: pointing -f at a file that does not exist fails.
func TestCreateNodeMissingFile(t *testing.T) {
	srv := newServer(t)

	code, _, errOut := mo(srv.URL, "create", "node", "-f", "this-file-does-not-exist.json")

	expectCode(t, code, 1, "")
	expectContains(t, "stderr", errOut, "cannot read file")
}

// TestCreateNodeInvalid: files the server rejects (no name, negative GPUs).
func TestCreateNodeInvalid(t *testing.T) {
	srv := newServer(t)

	cases := []struct {
		name string // describes the case in a failure message
		file string // the file contents
		want string // the server's reason that mo must show
	}{
		{"no name", `{"spec":{"gpus":1}}`, "name is required"},
		{"negative gpus", `{"name":"bad","spec":{"gpus":-1}}`, "must not be negative"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, _, errOut := mo(srv.URL, "create", "node", "-f", writeFile(t, c.file))

			expectCode(t, code, 1, "")
			expectContains(t, "stderr", errOut, "the node file is invalid")
			expectContains(t, "stderr", errOut, c.want)
		})
	}
}

// TestGetNode: an existing node is printed, a missing one is "not found".
func TestGetNode(t *testing.T) {
	srv := newServer(t)
	mo(srv.URL, "create", "node", "-f", writeFile(t, validNode))

	// A node that exists.
	code, out, errOut := mo(srv.URL, "get", "node", "node-1")
	expectCode(t, code, 0, errOut)
	expectContains(t, "node output", out, "node-1")
	expectContains(t, "node output", out, "Ready")

	// A node that does not exist.
	code, _, errOut = mo(srv.URL, "get", "node", "nope")
	expectCode(t, code, 1, "")
	expectContains(t, "stderr", errOut, `node "nope" not found`)
}

// TestDeleteNode: deleting works once, then the node is gone.
func TestDeleteNode(t *testing.T) {
	srv := newServer(t)
	mo(srv.URL, "create", "node", "-f", writeFile(t, validNode))

	// First delete: succeeds.
	code, out, errOut := mo(srv.URL, "delete", "node", "node-1")
	expectCode(t, code, 0, errOut)
	expectContains(t, "delete output", out, `node "node-1" deleted`)

	// The node is really gone.
	code, _, _ = mo(srv.URL, "get", "node", "node-1")
	expectCode(t, code, 1, "")

	// Second delete: nothing left to delete.
	code, _, errOut = mo(srv.URL, "delete", "node", "node-1")
	expectCode(t, code, 1, "")
	expectContains(t, "stderr", errOut, `node "node-1" not found`)
}

// TestNodeNameWithSlash: a name containing "/" must be sent as ONE name.
func TestNodeNameWithSlash(t *testing.T) {
	srv := newServer(t)

	code, _, errOut := mo(srv.URL, "get", "node", "a/b")

	expectCode(t, code, 1, "")
	expectContains(t, "stderr", errOut, `node "a/b" not found`)
}

// TestJobsAndNodesStaySeparate: a node never appears in the job table, and a
// job never appears in the node table.
func TestJobsAndNodesStaySeparate(t *testing.T) {
	srv := newServer(t)
	mo(srv.URL, "create", "-f", writeFile(t, validJob))
	mo(srv.URL, "create", "node", "-f", writeFile(t, validNode))

	_, jobs, _ := mo(srv.URL, "get", "jobs")
	if strings.Contains(jobs, "node-1") {
		t.Errorf("the job table must not list nodes, got:\n%s", jobs)
	}

	_, nodes, _ := mo(srv.URL, "get", "nodes")
	if strings.Contains(nodes, "train-demo") {
		t.Errorf("the node table must not list jobs, got:\n%s", nodes)
	}
}

// TestUsage: wrong or incomplete commands print the usage and fail.
func TestUsage(t *testing.T) {
	srv := newServer(t)

	// A table of cases: each is a list of words after "mo".
	cases := [][]string{
		{},                       // mo
		{"get"},                  // mo get
		{"get", "pizzas"},        // mo get pizzas
		{"get", "jobs", "extra"}, // too many words
		{"get", "job"},           // missing the name
		{"create"},               // mo create
		{"create", "-f"},         // missing the file
		{"create", "job.json"},   // missing -f
		{"delete"},               // mo delete
		{"delete", "job"},        // missing the name
		{"delete", "train-demo"}, // missing the word "job"
		{"explode"},              // unknown command

		// node commands
		{"get", "nodes", "extra"},          // too many words
		{"get", "node"},                    // missing the name
		{"create", "node"},                 // missing -f and the file
		{"create", "node", "-f"},           // missing the file
		{"create", "node", "node.json"},    // missing -f
		{"delete", "node"},                 // missing the name
		{"delete", "node-1"},               // missing the word "node"
		{"create", "node", "-f", "a", "b"}, // too many words
	}

	for _, words := range cases {
		// t.Run names each case after its words, so a failure says which one.
		t.Run(strings.Join(words, "_"), func(t *testing.T) {
			code, out, errOut := mo(srv.URL, words...)
			expectCode(t, code, 1, errOut)
			expectContains(t, "stderr", errOut, "usage:")
			if out != "" {
				t.Errorf("usage errors must not write to stdout, got %q", out)
			}
		})
	}
}

// TestServerDown: if the server is not running, every command says so.
func TestServerDown(t *testing.T) {
	// Start a server just to get a real address, then shut it down. Nothing
	// is listening there any more, so connecting fails straight away.
	srv := httptest.NewServer(server.New(store.NewMemoryStore()))
	url := srv.URL
	srv.Close()

	file := writeFile(t, validJob)
	commands := [][]string{
		{"get", "jobs"},
		{"get", "job", "train-demo"},
		{"create", "-f", file},
		{"delete", "job", "train-demo"},
		{"get", "nodes"},
		{"get", "node", "node-1"},
		{"create", "node", "-f", file},
		{"delete", "node", "node-1"},
	}

	for _, words := range commands {
		t.Run(strings.Join(words[:2], "_"), func(t *testing.T) {
			code, _, errOut := mo(url, words...)
			expectCode(t, code, 1, "")
			expectContains(t, "stderr", errOut, "cannot reach server")
		})
	}
}
