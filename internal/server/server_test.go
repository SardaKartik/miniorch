// This file tests the HTTP routes in server.go.
//
// Instead of starting a real server and typing curl commands, each test builds a
// fresh server in memory, sends it a fake request, and checks the reply.
//
// Run all tests in this package with:
//
//	go test ./internal/server/
//
// Add -v to see every test name as it runs:
//
//	go test -v ./internal/server/
package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SardaKartik/miniorch/internal/api"
	"github.com/SardaKartik/miniorch/internal/store"
)

// validJob is a correct job form, the same one as examples/job.json.
// The backticks ` ` make a raw string, so we do not need to escape the quotes.
const validJob = `{"name":"train-demo","spec":{"image":"pytorch","gpus":1,"priority":10}}`

// validNode is a correct node form: a machine called node-1 with 4 GPUs.
const validNode = `{"name":"node-1","spec":{"gpus":4}}`

// newTestServer builds a brand-new server with an EMPTY notice board.
// Every test calls this, so one test can never affect another.
func newTestServer() http.Handler {
	return New(store.NewMemoryStore())
}

// do sends one fake request to the server and returns the recorded reply.
//
//	h      the server to talk to
//	method "GET", "POST", "DELETE", ...
//	path   the URL path, for example "/jobs/train-demo"
//	body   the text to send as the request body ("" for none)
//
// The returned recorder remembers the status code (rec.Code) and the body
// (rec.Body), so the test can look at them afterwards.
func do(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	// t.Helper() makes a failure point at the TEST that called do(), not at
	// this helper, which makes error messages easier to read.
	t.Helper()

	rec := httptest.NewRecorder()                                     // the fake "w": records the reply
	req := httptest.NewRequest(method, path, strings.NewReader(body)) // the fake "r": the request
	h.ServeHTTP(rec, req)                                             // run it through the router
	return rec
}

// expectStatus fails the test if the reply's status code is not what we want.
func expectStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		// Fatalf reports the failure AND stops this test right away, because
		// the checks after it would not make sense with a wrong status.
		t.Fatalf("expected status %d, got %d (body: %s)", want, rec.Code, rec.Body.String())
	}
}

// TestHealthz: GET /healthz should answer 200 "ok".
func TestHealthz(t *testing.T) {
	h := newTestServer()

	rec := do(t, h, "GET", "/healthz", "")

	expectStatus(t, rec, 200)
	if rec.Body.String() != "ok" {
		t.Errorf(`expected body "ok", got %q`, rec.Body.String())
	}
}

// TestCreateJob: a valid job is saved and comes back with status Pending.
func TestCreateJob(t *testing.T) {
	h := newTestServer()

	rec := do(t, h, "POST", "/jobs", validJob)

	expectStatus(t, rec, 201)

	// Turn the JSON reply back into an api.Job so we can check its fields.
	var job api.Job
	if err := json.NewDecoder(rec.Body).Decode(&job); err != nil {
		t.Fatalf("reply was not valid JSON: %v", err)
	}
	if job.Name != "train-demo" {
		t.Errorf("expected name train-demo, got %q", job.Name)
	}
	if job.Status.Phase != "Pending" {
		t.Errorf("expected phase Pending, got %q", job.Status.Phase)
	}
}

// TestCreateJobIgnoresUserStatus: the user must not be able to choose the
// status. Even if they send "Running", the server must set "Pending".
func TestCreateJobIgnoresUserStatus(t *testing.T) {
	h := newTestServer()
	sneaky := `{"name":"a","spec":{"image":"x"},"status":{"phase":"Running"}}`

	rec := do(t, h, "POST", "/jobs", sneaky)

	expectStatus(t, rec, 201)
	var job api.Job
	json.NewDecoder(rec.Body).Decode(&job)
	if job.Status.Phase != "Pending" {
		t.Errorf("server let the user pick the status: got %q", job.Status.Phase)
	}
}

// TestCreateJobDuplicate: creating the same name twice must fail the 2nd time.
func TestCreateJobDuplicate(t *testing.T) {
	h := newTestServer()

	expectStatus(t, do(t, h, "POST", "/jobs", validJob), 201) // first time: fine
	expectStatus(t, do(t, h, "POST", "/jobs", validJob), 409) // second time: Conflict
}

// TestCreateJobInvalid: broken or incomplete forms are refused with 400.
func TestCreateJobInvalid(t *testing.T) {
	// A table of cases: each has a name (for the error message) and a body.
	cases := []struct {
		name string
		body string
	}{
		{"broken json", `{oops`},
		{"empty object", `{}`},
		{"missing image", `{"name":"a"}`},
		{"missing name", `{"spec":{"image":"x"}}`},
	}

	for _, c := range cases {
		// t.Run makes each case its own sub-test, so a failure names the case.
		t.Run(c.name, func(t *testing.T) {
			h := newTestServer()
			rec := do(t, h, "POST", "/jobs", c.body)
			expectStatus(t, rec, 400)
		})
	}
}

// TestGetJob: a job we created can be read back, and a missing one gives 404.
func TestGetJob(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob) // put a job on the board first

	// A job that exists.
	rec := do(t, h, "GET", "/jobs/train-demo", "")
	expectStatus(t, rec, 200)
	var job api.Job
	if err := json.NewDecoder(rec.Body).Decode(&job); err != nil {
		t.Fatalf("reply was not valid JSON: %v", err)
	}
	if job.Name != "train-demo" {
		t.Errorf("expected name train-demo, got %q", job.Name)
	}

	// A job that does not exist.
	expectStatus(t, do(t, h, "GET", "/jobs/nope", ""), 404)
}

// TestListJobs: empty board gives [], then one job shows up after creating it.
func TestListJobs(t *testing.T) {
	h := newTestServer()

	// Empty board. We compare the raw text to make sure we get [] and not null.
	rec := do(t, h, "GET", "/jobs", "")
	expectStatus(t, rec, 200)
	if got := strings.TrimSpace(rec.Body.String()); got != "[]" {
		t.Errorf("expected [] on an empty board, got %s", got)
	}

	// Add one job, then list again.
	do(t, h, "POST", "/jobs", validJob)
	rec = do(t, h, "GET", "/jobs", "")
	expectStatus(t, rec, 200)

	var jobs []api.Job
	if err := json.NewDecoder(rec.Body).Decode(&jobs); err != nil {
		t.Fatalf("reply was not valid JSON: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(jobs))
	}
	if jobs[0].Name != "train-demo" {
		t.Errorf("expected train-demo, got %q", jobs[0].Name)
	}
}

// TestDeleteJob: deleting works once, then the job is gone.
func TestDeleteJob(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)

	expectStatus(t, do(t, h, "DELETE", "/jobs/train-demo", ""), 204) // removed
	expectStatus(t, do(t, h, "GET", "/jobs/train-demo", ""), 404)    // really gone
	expectStatus(t, do(t, h, "DELETE", "/jobs/train-demo", ""), 404) // nothing left to delete
}

// ---------------------------------------------------------------------------
// Node routes. They follow the same pattern as the job tests above.
// ---------------------------------------------------------------------------

// TestCreateNode: a valid node is saved and comes back with status Ready.
func TestCreateNode(t *testing.T) {
	h := newTestServer()

	rec := do(t, h, "POST", "/nodes", validNode)

	expectStatus(t, rec, 201)

	// Turn the JSON reply back into an api.Node so we can check its fields.
	var node api.Node
	if err := json.NewDecoder(rec.Body).Decode(&node); err != nil {
		t.Fatalf("reply was not valid JSON: %v", err)
	}
	if node.Name != "node-1" {
		t.Errorf("expected name node-1, got %q", node.Name)
	}
	if node.Spec.GPUs != 4 {
		t.Errorf("expected 4 GPUs, got %d", node.Spec.GPUs)
	}
	if node.Status.Phase != "Ready" {
		t.Errorf("expected phase Ready, got %q", node.Status.Phase)
	}
}

// TestCreateNodeIgnoresUserStatus: the caller must not be able to choose the
// status. Even if they send "NotReady", the server must set "Ready".
func TestCreateNodeIgnoresUserStatus(t *testing.T) {
	h := newTestServer()
	sneaky := `{"name":"a","spec":{"gpus":1},"status":{"phase":"NotReady"}}`

	rec := do(t, h, "POST", "/nodes", sneaky)

	expectStatus(t, rec, 201)
	var node api.Node
	json.NewDecoder(rec.Body).Decode(&node)
	if node.Status.Phase != "Ready" {
		t.Errorf("server let the caller pick the status: got %q", node.Status.Phase)
	}
}

// TestCreateNodeDuplicate: registering the same name twice fails the 2nd time.
func TestCreateNodeDuplicate(t *testing.T) {
	h := newTestServer()

	expectStatus(t, do(t, h, "POST", "/nodes", validNode), 201) // first time: fine
	expectStatus(t, do(t, h, "POST", "/nodes", validNode), 409) // second time: Conflict
}

// TestCreateNodeInvalid: broken or nonsense forms are refused with 400.
func TestCreateNodeInvalid(t *testing.T) {
	// A table of cases: each has a name (for the error message) and a body.
	cases := []struct {
		name string
		body string
	}{
		{"broken json", `{oops`},
		{"empty object", `{}`},
		{"missing name", `{"spec":{"gpus":1}}`},
		{"negative gpus", `{"name":"a","spec":{"gpus":-1}}`},
	}

	for _, c := range cases {
		// t.Run makes each case its own sub-test, so a failure names the case.
		t.Run(c.name, func(t *testing.T) {
			h := newTestServer()
			rec := do(t, h, "POST", "/nodes", c.body)
			expectStatus(t, rec, 400)
		})
	}
}

// TestCreateNodeZeroGPUs: 0 GPUs is allowed. A CPU-only machine is still a
// machine. (Only a NEGATIVE number is nonsense.)
func TestCreateNodeZeroGPUs(t *testing.T) {
	h := newTestServer()

	rec := do(t, h, "POST", "/nodes", `{"name":"cpu-only","spec":{"gpus":0}}`)

	expectStatus(t, rec, 201)
}

// TestGetNode: a node we registered can be read back, and a missing one gives 404.
func TestGetNode(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/nodes", validNode) // register a node first

	// A node that exists.
	rec := do(t, h, "GET", "/nodes/node-1", "")
	expectStatus(t, rec, 200)
	var node api.Node
	if err := json.NewDecoder(rec.Body).Decode(&node); err != nil {
		t.Fatalf("reply was not valid JSON: %v", err)
	}
	if node.Name != "node-1" || node.Spec.GPUs != 4 {
		t.Errorf("expected node-1 with 4 GPUs, got %q with %d", node.Name, node.Spec.GPUs)
	}

	// A node that does not exist.
	rec = do(t, h, "GET", "/nodes/nope", "")
	expectStatus(t, rec, 404)
	if !strings.Contains(rec.Body.String(), "node not found") {
		t.Errorf("expected the message %q, got %s", "node not found", rec.Body.String())
	}
}

// TestListNodes: empty board gives [], then one node shows up after registering it.
func TestListNodes(t *testing.T) {
	h := newTestServer()

	// Empty board. We compare the raw text to make sure we get [] and not null.
	rec := do(t, h, "GET", "/nodes", "")
	expectStatus(t, rec, 200)
	if got := strings.TrimSpace(rec.Body.String()); got != "[]" {
		t.Errorf("expected [] on an empty board, got %s", got)
	}

	// Register two nodes (b first), then list again: they must come back sorted.
	do(t, h, "POST", "/nodes", `{"name":"node-b","spec":{"gpus":2}}`)
	do(t, h, "POST", "/nodes", `{"name":"node-a","spec":{"gpus":4}}`)
	rec = do(t, h, "GET", "/nodes", "")
	expectStatus(t, rec, 200)

	var nodes []api.Node
	if err := json.NewDecoder(rec.Body).Decode(&nodes); err != nil {
		t.Fatalf("reply was not valid JSON: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(nodes))
	}
	if nodes[0].Name != "node-a" || nodes[1].Name != "node-b" {
		t.Errorf("expected node-a then node-b, got %q then %q", nodes[0].Name, nodes[1].Name)
	}
}

// TestDeleteNode: deleting works once, then the node is gone.
func TestDeleteNode(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/nodes", validNode)

	expectStatus(t, do(t, h, "DELETE", "/nodes/node-1", ""), 204) // removed
	expectStatus(t, do(t, h, "GET", "/nodes/node-1", ""), 404)    // really gone

	rec := do(t, h, "DELETE", "/nodes/node-1", "") // nothing left to delete
	expectStatus(t, rec, 404)
	if !strings.Contains(rec.Body.String(), "node not found") {
		t.Errorf("expected a JSON error body, got %q", rec.Body.String())
	}
}

// headerCounter is a ResponseRecorder that also counts how many times the
// handler wrote a status code.
//
// Why we need it: the normal recorder quietly IGNORES a second WriteHeader
// call, so a handler that forgets to `return` after an error looks fine in a
// test. The real server would print "superfluous response.WriteHeader call".
// Counting the calls lets a test see that bug.
type headerCounter struct {
	*httptest.ResponseRecorder
	calls int
}

// WriteHeader counts the call, then does what the normal recorder does.
func (h *headerCounter) WriteHeader(code int) {
	h.calls++
	h.ResponseRecorder.WriteHeader(code)
}

// TestErrorRepliesWriteStatusOnce: every error path must reply exactly once.
// If a handler forgets `return` after writeError, it carries on and writes a
// second status (for example a 204 right after a 404).
func TestErrorRepliesWriteStatusOnce(t *testing.T) {
	// Each case is a request that must end in a 404 from a handler.
	cases := []struct{ method, path string }{
		{"GET", "/jobs/nope"},
		{"DELETE", "/jobs/nope"},
		{"GET", "/nodes/nope"},
		{"DELETE", "/nodes/nope"},
	}

	for _, c := range cases {
		t.Run(c.method+"_"+c.path, func(t *testing.T) {
			h := newTestServer()
			rec := &headerCounter{ResponseRecorder: httptest.NewRecorder()}

			h.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, nil))

			if rec.Code != 404 {
				t.Errorf("expected 404, got %d", rec.Code)
			}
			if rec.calls != 1 {
				t.Errorf("expected the status to be written once, got %d times", rec.calls)
			}
		})
	}
}

// TestNodesAndJobsAreSeparate: jobs and nodes are two different lists on the
// same board. A job must not show up as a node, and the reverse.
func TestNodesAndJobsAreSeparate(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", `{"name":"x","spec":{"image":"nginx"}}`)
	do(t, h, "POST", "/nodes", `{"name":"y","spec":{"gpus":1}}`)

	expectStatus(t, do(t, h, "GET", "/nodes/x", ""), 404) // a job is not a node
	expectStatus(t, do(t, h, "GET", "/jobs/y", ""), 404)  // a node is not a job
}
