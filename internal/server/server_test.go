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
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

// ---------------------------------------------------------------------------
// Status updates: PUT /jobs/{name}/status and PUT /nodes/{name}/status.
// ---------------------------------------------------------------------------

// TestUpdateJobStatus: a valid update replies 200 with the updated job, changes
// the status, and leaves the spec alone. A later GET sees the change.
func TestUpdateJobStatus(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)

	// The scheduler's kind of update: pick a node and move the job to Scheduled.
	// (A new job cannot jump straight to Running: it must be scheduled first.)
	rec := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Scheduled","node":"node-1"}`)
	expectStatus(t, rec, 200)

	var got api.Job
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("reply is not valid JSON: %v", err)
	}
	if got.Status.Phase != "Scheduled" || got.Status.Node != "node-1" {
		t.Errorf("expected Scheduled on node-1, got %+v", got.Status)
	}
	// The spec from validJob must be exactly as it was.
	if got.Spec.Image != "pytorch" || got.Spec.GPUs != 1 || got.Spec.Priority != 10 {
		t.Errorf("the spec must not change, got %+v", got.Spec)
	}

	// The change is really saved, not just echoed back.
	var saved api.Job
	json.Unmarshal(do(t, h, "GET", "/jobs/train-demo", "").Body.Bytes(), &saved)
	if saved.Status.Phase != "Scheduled" || saved.Status.Node != "node-1" {
		t.Errorf("the saved job must show the update, got %+v", saved.Status)
	}
}

// statusBody builds a correct PUT body for a phase: Pending has no node, every
// other phase names node-1 (the rules require this).
func statusBody(phase string) string {
	if phase == "Pending" {
		return `{"phase":"Pending"}`
	}
	return `{"phase":"` + phase + `","node":"node-1"}`
}

// TestUpdateJobStatusEveryPhase: every phase is accepted, when it is reached the
// legal way. One job walks to Succeeded, another walks to Failed. (Phases are
// only accepted in order, so each step must follow the one before.)
func TestUpdateJobStatusEveryPhase(t *testing.T) {
	paths := map[string][]string{
		"to Succeeded": {"Pending", "Scheduled", "Running", "Succeeded"},
		"to Failed":    {"Pending", "Scheduled", "Running", "Failed"},
	}

	for name, steps := range paths {
		t.Run(name, func(t *testing.T) {
			h := newTestServer()
			do(t, h, "POST", "/jobs", validJob)

			for _, phase := range steps {
				rec := do(t, h, "PUT", "/jobs/train-demo/status", statusBody(phase))
				expectStatus(t, rec, 200)
			}
		})
	}
}

// TestUpdateJobStatusNotFound: updating a job that is not on the board is a 404,
// and it must not create the job.
func TestUpdateJobStatusNotFound(t *testing.T) {
	h := newTestServer()

	rec := do(t, h, "PUT", "/jobs/nope/status", `{"phase":"Running"}`)
	expectStatus(t, rec, 404)
	if !strings.Contains(rec.Body.String(), "job not found") {
		t.Errorf("expected 'job not found', got %s", rec.Body.String())
	}

	expectStatus(t, do(t, h, "GET", "/jobs/nope", ""), 404) // still not there
}

// TestUpdateJobStatusInvalid: bad requests get a 400 AND change nothing.
func TestUpdateJobStatusInvalid(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string // text the error message must contain
	}{
		{"broken JSON", `{oops`, "invalid JSON"},
		{"empty body", ``, "invalid JSON"},
		{"no phase", `{}`, "status.phase must be one of"},
		{"empty phase", `{"phase":""}`, "status.phase must be one of"},
		{"typo in phase", `{"phase":"Runing"}`, "status.phase must be one of"},
		{"wrong case", `{"phase":"running"}`, "status.phase must be one of"},
		{"a node phase", `{"phase":"Ready"}`, "status.phase must be one of"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newTestServer()
			do(t, h, "POST", "/jobs", validJob)

			rec := do(t, h, "PUT", "/jobs/train-demo/status", c.body)
			expectStatus(t, rec, 400)
			if !strings.Contains(rec.Body.String(), c.want) {
				t.Errorf("expected the error to contain %q, got %s", c.want, rec.Body.String())
			}

			// The job must still be Pending: a rejected update changes nothing.
			var job api.Job
			json.Unmarshal(do(t, h, "GET", "/jobs/train-demo", "").Body.Bytes(), &job)
			if job.Status.Phase != "Pending" {
				t.Errorf("a rejected update must change nothing, job is now %q", job.Status.Phase)
			}
		})
	}
}

// TestUpdateNodeStatus: a valid update replies 200 with the updated node, changes
// the status, and leaves the spec alone. A later GET sees the change.
func TestUpdateNodeStatus(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/nodes", validNode)

	rec := do(t, h, "PUT", "/nodes/node-1/status", `{"phase":"NotReady"}`)
	expectStatus(t, rec, 200)

	var got api.Node
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("reply is not valid JSON: %v", err)
	}
	if got.Status.Phase != "NotReady" {
		t.Errorf("expected NotReady, got %+v", got.Status)
	}
	if got.Spec.GPUs != 4 {
		t.Errorf("the spec must not change, got %+v", got.Spec)
	}

	// The change is really saved.
	var saved api.Node
	json.Unmarshal(do(t, h, "GET", "/nodes/node-1", "").Body.Bytes(), &saved)
	if saved.Status.Phase != "NotReady" {
		t.Errorf("the saved node must show the update, got %+v", saved.Status)
	}

	// And it can come back: the agent reports Ready again.
	expectStatus(t, do(t, h, "PUT", "/nodes/node-1/status", `{"phase":"Ready"}`), 200)
}

// TestUpdateNodeStatusNotFound: updating a node that is not on the board is a
// 404, and it must not create the node.
func TestUpdateNodeStatusNotFound(t *testing.T) {
	h := newTestServer()

	rec := do(t, h, "PUT", "/nodes/nope/status", `{"phase":"Ready"}`)
	expectStatus(t, rec, 404)
	if !strings.Contains(rec.Body.String(), "node not found") {
		t.Errorf("expected 'node not found', got %s", rec.Body.String())
	}

	expectStatus(t, do(t, h, "GET", "/nodes/nope", ""), 404) // still not there
}

// TestUpdateNodeStatusInvalid: bad requests get a 400 AND change nothing.
func TestUpdateNodeStatusInvalid(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"broken JSON", `{oops`, "invalid JSON"},
		{"empty body", ``, "invalid JSON"},
		{"no phase", `{}`, "status.phase must be one of"},
		{"empty phase", `{"phase":""}`, "status.phase must be one of"},
		{"unknown phase", `{"phase":"Dead"}`, "status.phase must be one of"},
		{"wrong case", `{"phase":"ready"}`, "status.phase must be one of"},
		{"a job phase", `{"phase":"Running"}`, "status.phase must be one of"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newTestServer()
			do(t, h, "POST", "/nodes", validNode)

			rec := do(t, h, "PUT", "/nodes/node-1/status", c.body)
			expectStatus(t, rec, 400)
			if !strings.Contains(rec.Body.String(), c.want) {
				t.Errorf("expected the error to contain %q, got %s", c.want, rec.Body.String())
			}

			// The node must still be Ready: a rejected update changes nothing.
			var node api.Node
			json.Unmarshal(do(t, h, "GET", "/nodes/node-1", "").Body.Bytes(), &node)
			if node.Status.Phase != "Ready" {
				t.Errorf("a rejected update must change nothing, node is now %q", node.Status.Phase)
			}
		})
	}
}

// TestUpdateNodeStatusLeavesJobsAlone: a node going NotReady must not change its
// jobs. Reacting to that is the controller's work, as a separate call.
func TestUpdateNodeStatusLeavesJobsAlone(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/nodes", validNode)
	do(t, h, "POST", "/jobs", validJob)
	do(t, h, "PUT", "/jobs/train-demo/status", statusBody("Scheduled"))
	do(t, h, "PUT", "/jobs/train-demo/status", statusBody("Running"))

	expectStatus(t, do(t, h, "PUT", "/nodes/node-1/status", `{"phase":"NotReady"}`), 200)

	var job api.Job
	json.Unmarshal(do(t, h, "GET", "/jobs/train-demo", "").Body.Bytes(), &job)
	if job.Status.Phase != "Running" || job.Status.Node != "node-1" {
		t.Errorf("the job must be untouched, got %+v", job.Status)
	}
}

// TestUpdateStatusRoutesAreSeparate: a job and a node with the same name are
// different things. The job route must not change the node.
func TestUpdateStatusRoutesAreSeparate(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", `{"name":"same","spec":{"image":"x"}}`)
	do(t, h, "POST", "/nodes", `{"name":"same","spec":{"gpus":1}}`)

	// The update must really happen (200), otherwise "the node is untouched" below
	// would be true for the wrong reason.
	expectStatus(t, do(t, h, "PUT", "/jobs/same/status", statusBody("Scheduled")), 200)

	var node api.Node
	json.Unmarshal(do(t, h, "GET", "/nodes/same", "").Body.Bytes(), &node)
	if node.Status.Phase != "Ready" {
		t.Errorf("updating a job must not change the node, got %q", node.Status.Phase)
	}
}

// TestUpdateStatusSpecInBodyIsIgnored: the update route changes only the status.
// A caller who sneaks a "spec" into the body must not be able to change it.
func TestUpdateStatusSpecInBodyIsIgnored(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)

	rec := do(t, h, "PUT", "/jobs/train-demo/status",
		`{"phase":"Scheduled","node":"node-1","spec":{"image":"evil","gpus":99}}`)
	expectStatus(t, rec, 200)

	var job api.Job
	json.Unmarshal(do(t, h, "GET", "/jobs/train-demo", "").Body.Bytes(), &job)
	if job.Spec.Image != "pytorch" || job.Spec.GPUs != 1 {
		t.Errorf("the spec must not change, got %+v", job.Spec)
	}
}

// TestUpdateErrorRepliesWriteStatusOnce: every error path of the update handlers
// must reply exactly once. A forgotten `return` after writeError would carry on
// and write a second status (see headerCounter above for why a normal recorder
// cannot see this).
func TestUpdateErrorRepliesWriteStatusOnce(t *testing.T) {
	cases := []struct {
		name, path, body string
		wantCode         int
	}{
		{"job missing", "/jobs/nope/status", `{"phase":"Running"}`, 404},
		{"job bad JSON", "/jobs/train-demo/status", `{oops`, 400},
		{"job bad phase", "/jobs/train-demo/status", `{"phase":"Runing"}`, 400},
		{"job illegal move", "/jobs/train-demo/status", `{"phase":"Running","node":"node-1"}`, 422},
		{"job stale version", "/jobs/train-demo/status", `{"phase":"Scheduled","node":"node-1","version":9}`, 409},
		{"node missing", "/nodes/nope/status", `{"phase":"Ready"}`, 404},
		{"node bad JSON", "/nodes/node-1/status", `{oops`, 400},
		{"node bad phase", "/nodes/node-1/status", `{"phase":"Dead"}`, 400},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newTestServer()
			do(t, h, "POST", "/jobs", validJob)
			do(t, h, "POST", "/nodes", validNode)

			rec := &headerCounter{ResponseRecorder: httptest.NewRecorder()}
			h.ServeHTTP(rec, httptest.NewRequest("PUT", c.path, strings.NewReader(c.body)))

			if rec.Code != c.wantCode {
				t.Errorf("expected %d, got %d", c.wantCode, rec.Code)
			}
			if rec.calls != 1 {
				t.Errorf("expected the status to be written once, got %d times", rec.calls)
			}
		})
	}
}

// TestUpdateStatusRejectsOtherMethods: the status routes accept PUT only. A GET,
// POST or DELETE to the same path must not reach the handler.
func TestUpdateStatusRejectsOtherMethods(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)

	for _, method := range []string{"GET", "POST", "DELETE"} {
		t.Run(method, func(t *testing.T) {
			rec := do(t, h, method, "/jobs/train-demo/status", `{"phase":"Running"}`)
			expectStatus(t, rec, 405) // 405 Method Not Allowed, sent by the router
		})
	}
}

// ---------------------------------------------------------------------------
// Heartbeat and the last-seen time.
//
// These tests use a FAKE CLOCK that only moves when the test says so, so we can
// check exact times ("10:05") without waiting.
// ---------------------------------------------------------------------------

// moment builds a fixed time (18 Dec 2026, at the given hour and minute).
func moment(hour, minute int) time.Time {
	return time.Date(2026, 12, 18, hour, minute, 0, 0, time.UTC)
}

// fakeClock is a clock the test controls. set moves it; now is what the server
// reads.
type fakeClock struct{ current time.Time }

func (c *fakeClock) now() time.Time  { return c.current }
func (c *fakeClock) set(t time.Time) { c.current = t }
func newClockServer(c *fakeClock) http.Handler {
	return NewWithClock(store.NewMemoryStore(), c.now)
}

// getNodeBody fetches a node through the API and decodes it.
func getNodeBody(t *testing.T, h http.Handler, name string) api.Node {
	t.Helper()
	rec := do(t, h, "GET", "/nodes/"+name, "")
	expectStatus(t, rec, 200)
	var node api.Node
	if err := json.Unmarshal(rec.Body.Bytes(), &node); err != nil {
		t.Fatalf("reply is not valid JSON: %v", err)
	}
	return node
}

// TestCreateNodeStampsRegistrationTime: a new node starts with a real last-seen
// time (the moment it registered), not an empty one.
func TestCreateNodeStampsRegistrationTime(t *testing.T) {
	clock := &fakeClock{current: moment(10, 0)}
	h := newClockServer(clock)

	rec := do(t, h, "POST", "/nodes", validNode)
	expectStatus(t, rec, 201)

	var node api.Node
	json.Unmarshal(rec.Body.Bytes(), &node)
	if !node.Status.LastHeartbeat.Equal(moment(10, 0)) {
		t.Errorf("expected last-seen 10:00 (registration), got %v", node.Status.LastHeartbeat)
	}

	// And it is saved, not just echoed back.
	saved := getNodeBody(t, h, "node-1")
	if !saved.Status.LastHeartbeat.Equal(moment(10, 0)) {
		t.Errorf("saved last-seen: expected 10:00, got %v", saved.Status.LastHeartbeat)
	}
}

// TestCreateNodeIgnoresUserLastSeen: the caller must not choose the last-seen
// time either. Only the server's clock decides.
func TestCreateNodeIgnoresUserLastSeen(t *testing.T) {
	clock := &fakeClock{current: moment(10, 0)}
	h := newClockServer(clock)

	sneaky := `{"name":"a","spec":{"gpus":1},"status":{"phase":"Ready","lastHeartbeat":"2099-01-01T00:00:00Z"}}`
	rec := do(t, h, "POST", "/nodes", sneaky)
	expectStatus(t, rec, 201)

	node := getNodeBody(t, h, "a")
	if !node.Status.LastHeartbeat.Equal(moment(10, 0)) {
		t.Errorf("the server let the caller pick the time: got %v", node.Status.LastHeartbeat)
	}
}

// TestHeartbeat: a heartbeat saves the server's current time, and replies with
// the node.
func TestHeartbeat(t *testing.T) {
	clock := &fakeClock{current: moment(10, 0)}
	h := newClockServer(clock)
	do(t, h, "POST", "/nodes", validNode) // registered at 10:00

	clock.set(moment(10, 5)) // five minutes pass
	rec := do(t, h, "POST", "/nodes/node-1/heartbeat", "")
	expectStatus(t, rec, 200)

	var got api.Node
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("reply is not valid JSON: %v", err)
	}
	if !got.Status.LastHeartbeat.Equal(moment(10, 5)) {
		t.Errorf("expected last-seen 10:05, got %v", got.Status.LastHeartbeat)
	}
	if got.Status.Phase != "Ready" {
		t.Errorf("expected Ready, got %q", got.Status.Phase)
	}
	if got.Spec.GPUs != 4 {
		t.Errorf("the spec must not change, got %+v", got.Spec)
	}

	// The time is really saved.
	saved := getNodeBody(t, h, "node-1")
	if !saved.Status.LastHeartbeat.Equal(moment(10, 5)) {
		t.Errorf("saved last-seen: expected 10:05, got %v", saved.Status.LastHeartbeat)
	}
}

// TestHeartbeatKeepsMovingForward: each heartbeat replaces the last one.
func TestHeartbeatKeepsMovingForward(t *testing.T) {
	clock := &fakeClock{current: moment(10, 0)}
	h := newClockServer(clock)
	do(t, h, "POST", "/nodes", validNode)

	for _, minute := range []int{1, 2, 3} {
		clock.set(moment(10, minute))
		expectStatus(t, do(t, h, "POST", "/nodes/node-1/heartbeat", ""), 200)
	}

	saved := getNodeBody(t, h, "node-1")
	if !saved.Status.LastHeartbeat.Equal(moment(10, 3)) {
		t.Errorf("expected the latest time 10:03, got %v", saved.Status.LastHeartbeat)
	}
}

// TestHeartbeatIgnoresBody: the agent sends no time. If a caller sends one anyway,
// the server's clock still wins.
func TestHeartbeatIgnoresBody(t *testing.T) {
	clock := &fakeClock{current: moment(10, 0)}
	h := newClockServer(clock)
	do(t, h, "POST", "/nodes", validNode)

	clock.set(moment(10, 5))
	rec := do(t, h, "POST", "/nodes/node-1/heartbeat",
		`{"status":{"phase":"NotReady","lastHeartbeat":"2099-01-01T00:00:00Z"}}`)
	expectStatus(t, rec, 200)

	saved := getNodeBody(t, h, "node-1")
	if !saved.Status.LastHeartbeat.Equal(moment(10, 5)) {
		t.Errorf("the server clock must win, got %v", saved.Status.LastHeartbeat)
	}
	if saved.Status.Phase != "Ready" {
		t.Errorf("a heartbeat marks the node Ready, got %q", saved.Status.Phase)
	}
}

// TestHeartbeatHealsNotReadyNode: a node marked NotReady that starts
// heartbeating again becomes Ready on its own.
func TestHeartbeatHealsNotReadyNode(t *testing.T) {
	clock := &fakeClock{current: moment(10, 0)}
	h := newClockServer(clock)
	do(t, h, "POST", "/nodes", validNode)
	do(t, h, "PUT", "/nodes/node-1/status", `{"phase":"NotReady"}`)
	if getNodeBody(t, h, "node-1").Status.Phase != "NotReady" {
		t.Fatal("setup: the node should be NotReady")
	}

	clock.set(moment(10, 5))
	expectStatus(t, do(t, h, "POST", "/nodes/node-1/heartbeat", ""), 200)

	if got := getNodeBody(t, h, "node-1").Status.Phase; got != "Ready" {
		t.Errorf("a heartbeat must mark the node Ready, got %q", got)
	}
}

// TestHeartbeatNotFound: a heartbeat for a node that was never registered is a
// 404, and it must NOT create the node.
func TestHeartbeatNotFound(t *testing.T) {
	h := newTestServer()

	rec := do(t, h, "POST", "/nodes/ghost/heartbeat", "")
	expectStatus(t, rec, 404)
	if !strings.Contains(rec.Body.String(), "node not found") {
		t.Errorf("expected 'node not found', got %s", rec.Body.String())
	}

	expectStatus(t, do(t, h, "GET", "/nodes/ghost", ""), 404) // still not there
}

// TestStatusUpdateKeepsLastSeen: over HTTP this time. When the controller marks
// a node NotReady, the last-seen time stays. A time sneaked into the update is
// ignored.
func TestStatusUpdateKeepsLastSeen(t *testing.T) {
	clock := &fakeClock{current: moment(10, 0)}
	h := newClockServer(clock)
	do(t, h, "POST", "/nodes", validNode)
	clock.set(moment(10, 3))
	do(t, h, "POST", "/nodes/node-1/heartbeat", "")

	// The controller's update: a phase and no time.
	expectStatus(t, do(t, h, "PUT", "/nodes/node-1/status", `{"phase":"NotReady"}`), 200)
	node := getNodeBody(t, h, "node-1")
	if node.Status.Phase != "NotReady" {
		t.Errorf("expected NotReady, got %q", node.Status.Phase)
	}
	if !node.Status.LastHeartbeat.Equal(moment(10, 3)) {
		t.Errorf("the last-seen time must survive, got %v", node.Status.LastHeartbeat)
	}

	// A cheat: try to fake being seen later.
	do(t, h, "PUT", "/nodes/node-1/status", `{"phase":"Ready","lastHeartbeat":"2099-01-01T00:00:00Z"}`)
	node = getNodeBody(t, h, "node-1")
	if !node.Status.LastHeartbeat.Equal(moment(10, 3)) {
		t.Errorf("a faked time must be ignored, got %v", node.Status.LastHeartbeat)
	}
}

// TestHeartbeatRejectsOtherMethods: the heartbeat route accepts POST only.
func TestHeartbeatRejectsOtherMethods(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/nodes", validNode)

	for _, method := range []string{"GET", "PUT", "DELETE"} {
		t.Run(method, func(t *testing.T) {
			expectStatus(t, do(t, h, method, "/nodes/node-1/heartbeat", ""), 405)
		})
	}
}

// TestHeartbeatErrorWritesStatusOnce: the 404 path replies exactly once (a
// forgotten `return` would write a second status; see headerCounter above).
func TestHeartbeatErrorWritesStatusOnce(t *testing.T) {
	h := newTestServer()
	rec := &headerCounter{ResponseRecorder: httptest.NewRecorder()}

	h.ServeHTTP(rec, httptest.NewRequest("POST", "/nodes/ghost/heartbeat", nil))

	if rec.Code != 404 {
		t.Errorf("expected 404, got %d", rec.Code)
	}
	if rec.calls != 1 {
		t.Errorf("expected the status to be written once, got %d times", rec.calls)
	}
}

// ---------------------------------------------------------------------------
// Version numbers through the API.
// ---------------------------------------------------------------------------

// decodeJob reads a job out of a reply.
func decodeJob(t *testing.T, rec *httptest.ResponseRecorder) api.Job {
	t.Helper()
	var job api.Job
	if err := json.Unmarshal(rec.Body.Bytes(), &job); err != nil {
		t.Fatalf("reply is not valid JSON: %v (body: %s)", err, rec.Body.String())
	}
	return job
}

// TestCreateJobReplyShowsVersionOne: the reply to a create already carries the
// version, and it is 1.
func TestCreateJobReplyShowsVersionOne(t *testing.T) {
	h := newTestServer()

	rec := do(t, h, "POST", "/jobs", validJob)

	expectStatus(t, rec, 201)
	if job := decodeJob(t, rec); job.Version != 1 {
		t.Errorf("expected version 1, got %d", job.Version)
	}
	if !strings.Contains(rec.Body.String(), `"version":1`) {
		t.Errorf("the JSON should contain the key \"version\", got %s", rec.Body.String())
	}
}

// TestCreateJobIgnoresVersionInTheForm: a user cannot choose the version.
func TestCreateJobIgnoresVersionInTheForm(t *testing.T) {
	h := newTestServer()

	rec := do(t, h, "POST", "/jobs", `{"name":"j","version":99,"spec":{"image":"x"}}`)

	expectStatus(t, rec, 201)
	if job := decodeJob(t, rec); job.Version != 1 {
		t.Errorf("a form claiming version 99 must still start at 1, got %d", job.Version)
	}
}

// TestUpdateJobStatusRaisesVersion: the reply shows the new number, and a later
// GET agrees.
func TestUpdateJobStatusRaisesVersion(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)

	rec := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Scheduled","node":"node-1"}`)

	expectStatus(t, rec, 200)
	if job := decodeJob(t, rec); job.Version != 2 {
		t.Errorf("expected version 2 in the reply, got %d", job.Version)
	}
	got := do(t, h, "GET", "/jobs/train-demo", "")
	if job := decodeJob(t, got); job.Version != 2 {
		t.Errorf("expected version 2 on a later GET, got %d", job.Version)
	}
}

// TestRejectedUpdateDoesNotRaiseVersion: a bad phase is refused with 400 and
// changes nothing, including the version.
func TestRejectedUpdateDoesNotRaiseVersion(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)

	rec := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Runing"}`)

	expectStatus(t, rec, 400)
	got := do(t, h, "GET", "/jobs/train-demo", "")
	if job := decodeJob(t, got); job.Version != 1 {
		t.Errorf("a refused update must leave the version at 1, got %d", job.Version)
	}
}

// TestListJobsShowsVersions: the list a scheduler reads carries each version.
func TestListJobsShowsVersions(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)
	do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Scheduled","node":"node-1"}`)

	rec := do(t, h, "GET", "/jobs", "")

	var jobs []api.Job
	if err := json.Unmarshal(rec.Body.Bytes(), &jobs); err != nil {
		t.Fatalf("reply is not valid JSON: %v", err)
	}
	if len(jobs) != 1 || jobs[0].Version != 2 {
		t.Errorf("expected one job at version 2, got %+v", jobs)
	}
}

// TestNodeVersionStartsAtOneAndHeartbeatRaisesIt: registering gives version 1,
// and each heartbeat adds 1.
func TestNodeVersionStartsAtOneAndHeartbeatRaisesIt(t *testing.T) {
	clock := &fakeClock{current: moment(10, 0)}
	h := newClockServer(clock)
	do(t, h, "POST", "/nodes", validNode)
	if node := getNodeBody(t, h, "node-1"); node.Version != 1 {
		t.Fatalf("expected version 1 after registering, got %d", node.Version)
	}

	clock.set(moment(10, 1))
	rec := do(t, h, "POST", "/nodes/node-1/heartbeat", "")

	expectStatus(t, rec, 200)
	if node := getNodeBody(t, h, "node-1"); node.Version != 2 {
		t.Errorf("expected version 2 after one heartbeat, got %d", node.Version)
	}
}

// TestNodeStatusUpdateRaisesVersion: marking a node NotReady is a change too.
func TestNodeStatusUpdateRaisesVersion(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/nodes", validNode)

	rec := do(t, h, "PUT", "/nodes/node-1/status", `{"phase":"NotReady"}`)

	expectStatus(t, rec, 200)
	if node := getNodeBody(t, h, "node-1"); node.Version != 2 {
		t.Errorf("expected version 2, got %d", node.Version)
	}
}

// TestCreateNodeReplyShowsVersionOne: a node's create reply carries version 1,
// and ignores a version the caller tried to choose.
func TestCreateNodeReplyShowsVersionOne(t *testing.T) {
	h := newTestServer()

	rec := do(t, h, "POST", "/nodes", `{"name":"node-1","version":99,"spec":{"gpus":4}}`)

	expectStatus(t, rec, 201)
	var node api.Node
	json.Unmarshal(rec.Body.Bytes(), &node)
	if node.Version != 1 {
		t.Errorf("expected version 1, got %d", node.Version)
	}
}

// ---------------------------------------------------------------------------
// The version in a status update: accepted, or refused with 409.
// ---------------------------------------------------------------------------

// TestJobUpdateWithMatchingVersionIsAccepted: the caller saw version 1 and the
// job is still at 1, so the update works and the job becomes version 2.
func TestJobUpdateWithMatchingVersionIsAccepted(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)

	rec := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Scheduled","node":"node-1","version":1}`)

	expectStatus(t, rec, 200)
	if job := decodeJob(t, rec); job.Version != 2 || job.Status.Node != "node-1" {
		t.Errorf("expected version 2 on node-1, got %+v", job)
	}
}

// TestJobUpdateWithStaleVersionGets409: someone else changed the job first, so a
// caller still holding version 1 is refused, and the job is left exactly as the
// other writer made it.
func TestJobUpdateWithStaleVersionGets409(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)
	do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Scheduled","node":"node-a"}`) // now version 2

	rec := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Scheduled","node":"node-b","version":1}`)

	expectStatus(t, rec, 409)
	got := decodeJob(t, do(t, h, "GET", "/jobs/train-demo", ""))
	if got.Status.Node != "node-a" || got.Version != 2 {
		t.Errorf("a refused update must change nothing, got %+v", got)
	}
}

// TestConflictReplyExplainsItself: the 409 carries an error message, so a person
// or a program can tell it is a version conflict.
func TestConflictReplyExplainsItself(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)

	rec := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Running","version":7}`)

	expectStatus(t, rec, 409)
	if !strings.Contains(rec.Body.String(), "changed since you read it") {
		t.Errorf("expected a conflict message, got %s", rec.Body.String())
	}
}

// TestJobUpdateWithoutVersionStillWorks: callers that send no version behave as
// before, even though the job has moved on many times.
func TestJobUpdateWithoutVersionStillWorks(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)
	do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Scheduled","node":"node-1"}`)
	do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Running","node":"node-1"}`)

	rec := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Succeeded","node":"node-1"}`)

	expectStatus(t, rec, 200)
	if job := decodeJob(t, rec); job.Version != 4 {
		t.Errorf("expected version 4, got %d", job.Version)
	}
}

// TestJobUpdateWithVersionZeroSkipsTheCheck: an explicit 0 means "do not check".
func TestJobUpdateWithVersionZeroSkipsTheCheck(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)
	// Without a real first update the test would pass for the wrong reason
	// (Pending -> Pending is allowed too), so it must succeed here.
	expectStatus(t, do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Scheduled","node":"node-1"}`), 200) // version 2

	rec := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Pending","version":0}`)

	expectStatus(t, rec, 200)
	if job := decodeJob(t, rec); job.Version != 3 || job.Status.Phase != "Pending" {
		t.Errorf("expected Pending at version 3, got %+v", job)
	}
}

// TestJobUpdateWithNegativeVersionIsRejected: a negative number is nonsense. It is
// refused with 400 and changes nothing.
func TestJobUpdateWithNegativeVersionIsRejected(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)

	rec := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Running","version":-1}`)

	expectStatus(t, rec, 400)
	if got := decodeJob(t, do(t, h, "GET", "/jobs/train-demo", "")); got.Version != 1 {
		t.Errorf("a refused update must leave the version at 1, got %d", got.Version)
	}
}

// TestJobUpdateWithTextVersionIsRejected: "version":"two" is not a number.
func TestJobUpdateWithTextVersionIsRejected(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)

	rec := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Running","version":"two"}`)

	expectStatus(t, rec, 400)
}

// TestUpdateOfMissingJobWithVersionIs404: no such job is 404, not 409, whatever
// version was sent.
func TestUpdateOfMissingJobWithVersionIs404(t *testing.T) {
	h := newTestServer()

	rec := do(t, h, "PUT", "/jobs/ghost/status", `{"phase":"Running","version":3}`)

	expectStatus(t, rec, 404)
}

// TestBadPhaseIsStillRefusedFirst: a bad phase is 400 even when the version is
// stale, so a bad request never reaches the store.
func TestBadPhaseIsStillRefusedFirst(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)

	rec := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Runing","version":9}`)

	expectStatus(t, rec, 400)
}

// TestTwoWritersWithTheSameVersion: both read version 1. The first wins (200),
// the second is refused (409) and does not overwrite the first.
func TestTwoWritersWithTheSameVersion(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)

	first := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Scheduled","node":"first","version":1}`)
	second := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Scheduled","node":"second","version":1}`)

	expectStatus(t, first, 200)
	expectStatus(t, second, 409)
	if got := decodeJob(t, do(t, h, "GET", "/jobs/train-demo", "")); got.Status.Node != "first" {
		t.Errorf("the first writer's change must survive, got node %q", got.Status.Node)
	}
}

// TestJobUpdateKeepsTheSpecWhenVersionIsSent: the version field is only a check.
// It must not leak into, or change, the spec.
func TestJobUpdateKeepsTheSpecWhenVersionIsSent(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", `{"name":"j","spec":{"image":"img","gpus":2,"priority":7}}`)

	rec := do(t, h, "PUT", "/jobs/j/status", `{"phase":"Scheduled","node":"n","version":1}`)

	expectStatus(t, rec, 200)
	job := decodeJob(t, rec)
	if job.Spec.Image != "img" || job.Spec.GPUs != 2 || job.Spec.Priority != 7 {
		t.Errorf("the spec changed: %+v", job.Spec)
	}
}

// TestNodeUpdateWithMatchingVersionIsAccepted: same as for jobs.
func TestNodeUpdateWithMatchingVersionIsAccepted(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/nodes", validNode)

	rec := do(t, h, "PUT", "/nodes/node-1/status", `{"phase":"NotReady","version":1}`)

	expectStatus(t, rec, 200)
	if node := getNodeBody(t, h, "node-1"); node.Version != 2 || node.Status.Phase != "NotReady" {
		t.Errorf("expected NotReady at version 2, got %+v", node)
	}
}

// TestNodeUpdateAfterHeartbeatGets409: the controller read the node at version 1,
// then a heartbeat arrived. Marking it NotReady now would be wrong, because the
// node has just proved it is alive.
func TestNodeUpdateAfterHeartbeatGets409(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/nodes", validNode)
	do(t, h, "POST", "/nodes/node-1/heartbeat", "") // now version 2

	rec := do(t, h, "PUT", "/nodes/node-1/status", `{"phase":"NotReady","version":1}`)

	expectStatus(t, rec, 409)
	node := getNodeBody(t, h, "node-1")
	if node.Status.Phase != "Ready" || node.Version != 2 {
		t.Errorf("a refused update must change nothing, got %+v", node)
	}
}

// TestNodeUpdateWithoutVersionStillWorks: no version means no check.
func TestNodeUpdateWithoutVersionStillWorks(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/nodes", validNode)
	do(t, h, "POST", "/nodes/node-1/heartbeat", "")

	rec := do(t, h, "PUT", "/nodes/node-1/status", `{"phase":"NotReady"}`)

	expectStatus(t, rec, 200)
}

// TestNodeUpdateWithNegativeVersionIsRejected: 400, and nothing changes.
func TestNodeUpdateWithNegativeVersionIsRejected(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/nodes", validNode)

	rec := do(t, h, "PUT", "/nodes/node-1/status", `{"phase":"NotReady","version":-5}`)

	expectStatus(t, rec, 400)
	if node := getNodeBody(t, h, "node-1"); node.Version != 1 {
		t.Errorf("a refused update must leave the version at 1, got %d", node.Version)
	}
}

// TestUpdateOfMissingNodeWithVersionIs404: no such node is 404, not 409.
func TestUpdateOfMissingNodeWithVersionIs404(t *testing.T) {
	h := newTestServer()

	rec := do(t, h, "PUT", "/nodes/ghost/status", `{"phase":"NotReady","version":2}`)

	expectStatus(t, rec, 404)
}

// TestNodeUpdateWithVersionKeepsTheHeartbeatTime: a caller cannot fake "I'm alive"
// by putting a last-seen time in the body, even with a correct version.
func TestNodeUpdateWithVersionKeepsTheHeartbeatTime(t *testing.T) {
	clock := &fakeClock{current: moment(10, 0)}
	h := newClockServer(clock)
	do(t, h, "POST", "/nodes", validNode) // registered at 10:00, version 1

	rec := do(t, h, "PUT", "/nodes/node-1/status", `{"phase":"NotReady","lastHeartbeat":"2030-01-01T00:00:00Z","version":1}`)

	expectStatus(t, rec, 200)
	if node := getNodeBody(t, h, "node-1"); !node.Status.LastHeartbeat.Equal(moment(10, 0)) {
		t.Errorf("last-seen time must stay 10:00, got %v", node.Status.LastHeartbeat)
	}
}

// ---------------------------------------------------------------------------
// Phase rules through the API: a move the job's life does not allow is refused
// with 422 and the reason, and changes nothing.
//
//	Pending   -> Scheduled              the scheduler
//	Scheduled -> Running                the agent
//	Scheduled -> Pending                the controller (the node died before the start)
//	Running   -> Succeeded or Failed    the agent
//	Running   -> Pending                the controller (the node died while running)
//	Succeeded, Failed                   the end
// ---------------------------------------------------------------------------

// moveTo walks the job "train-demo" through the given phases, one after the other.
// Every step must be accepted, so a test can say "a job that is already Running"
// in one line.
func moveTo(t *testing.T, h http.Handler, phases ...string) {
	t.Helper()
	for _, phase := range phases {
		expectStatus(t, do(t, h, "PUT", "/jobs/train-demo/status", statusBody(phase)), 200)
	}
}

// currentJob reads "train-demo" back from the board.
func currentJob(t *testing.T, h http.Handler) api.Job {
	t.Helper()
	return decodeJob(t, do(t, h, "GET", "/jobs/train-demo", ""))
}

// TestIllegalMoveGets422: a new job cannot jump from Pending straight to Running
// (the scheduler has not chosen a node). The reply is 422 with a JSON error that
// names the move, and the job is left exactly as it was.
func TestIllegalMoveGets422(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)

	rec := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Running","node":"node-1"}`)

	expectStatus(t, rec, 422)
	var reply map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatalf("the error must be JSON, got %s", rec.Body.String())
	}
	if !strings.Contains(reply["error"], "a Pending job cannot become Running") {
		t.Errorf("the message must name the move, got %q", reply["error"])
	}
	if !strings.Contains(reply["error"], "invalid phase change") {
		t.Errorf("the message must say what kind of error it is, got %q", reply["error"])
	}
	if job := currentJob(t, h); job.Status.Phase != "Pending" || job.Status.Node != "" || job.Version != 1 {
		t.Errorf("a refused move must change nothing, got %+v", job)
	}
}

// TestFinishedJobCannotRestart: Succeeded is the end. Asking for any other phase is
// refused and the job keeps its result.
func TestFinishedJobCannotRestart(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)
	moveTo(t, h, "Scheduled", "Running", "Succeeded") // version 4

	for _, phase := range []string{"Pending", "Scheduled", "Running", "Failed"} {
		rec := do(t, h, "PUT", "/jobs/train-demo/status", statusBody(phase))

		expectStatus(t, rec, 422)
		if !strings.Contains(rec.Body.String(), "a Succeeded job cannot become "+phase) {
			t.Errorf("Succeeded -> %s: expected the move in the message, got %s", phase, rec.Body.String())
		}
	}
	if job := currentJob(t, h); job.Status.Phase != "Succeeded" || job.Version != 4 {
		t.Errorf("the finished job must be untouched, got %+v", job)
	}
}

// TestFailedJobCannotRestart: Failed is the end too (a retry would be a new job).
func TestFailedJobCannotRestart(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)
	moveTo(t, h, "Scheduled", "Running", "Failed")

	rec := do(t, h, "PUT", "/jobs/train-demo/status", statusBody("Pending"))

	expectStatus(t, rec, 422)
	if job := currentJob(t, h); job.Status.Phase != "Failed" {
		t.Errorf("the failed job must stay Failed, got %+v", job)
	}
}

// TestPhaseThatNeedsANodeWithoutOneGets422: Scheduled, Running, Succeeded and Failed
// all belong to a node, so a status with no node is refused.
func TestPhaseThatNeedsANodeWithoutOneGets422(t *testing.T) {
	steps := []struct {
		name  string
		setUp []string // phases to reach first
		body  string
	}{
		{"Scheduled with no node", nil, `{"phase":"Scheduled"}`},
		{"Running with no node", []string{"Scheduled"}, `{"phase":"Running"}`},
		{"Succeeded with no node", []string{"Scheduled", "Running"}, `{"phase":"Succeeded"}`},
		{"Failed with no node", []string{"Scheduled", "Running"}, `{"phase":"Failed"}`},
	}
	for _, c := range steps {
		t.Run(c.name, func(t *testing.T) {
			h := newTestServer()
			do(t, h, "POST", "/jobs", validJob)
			moveTo(t, h, c.setUp...)
			before := currentJob(t, h)

			rec := do(t, h, "PUT", "/jobs/train-demo/status", c.body)

			expectStatus(t, rec, 422)
			if !strings.Contains(rec.Body.String(), "must name its node") {
				t.Errorf("expected 'must name its node', got %s", rec.Body.String())
			}
			if after := currentJob(t, h); after != before {
				t.Errorf("a refused update must change nothing: before %+v, after %+v", before, after)
			}
		})
	}
}

// TestPendingWithANodeGets422: a job that is waiting has no node yet.
func TestPendingWithANodeGets422(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)
	moveTo(t, h, "Scheduled")

	rec := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Pending","node":"node-1"}`)

	expectStatus(t, rec, 422)
	if !strings.Contains(rec.Body.String(), "has no node yet") {
		t.Errorf("expected 'has no node yet', got %s", rec.Body.String())
	}
}

// TestUnknownPhaseWordIsStill400: a word that is not a phase at all is a malformed
// request (400). It is judged BEFORE the rules, so even on a finished job it is not
// reported as an illegal move (422).
func TestUnknownPhaseWordIsStill400(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)
	moveTo(t, h, "Scheduled", "Running", "Succeeded")

	rec := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Runing","node":"node-1"}`)

	expectStatus(t, rec, 400)
}

// TestStaleVersionIsReportedBeforeAnIllegalMove: if the caller's information is out
// of date the answer is 409 ("read again"), not 422. A 409 makes the scheduler skip
// and retry; a 422 must never be retried.
func TestStaleVersionIsReportedBeforeAnIllegalMove(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)

	rec := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Succeeded","node":"node-1","version":9}`)

	expectStatus(t, rec, 409)
}

// TestCorrectVersionDoesNotRescueAnIllegalMove: the version says "my information is
// current", not "my move is allowed". An illegal move is refused even with the right
// version.
func TestCorrectVersionDoesNotRescueAnIllegalMove(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob) // version 1

	rec := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Running","node":"node-1","version":1}`)

	expectStatus(t, rec, 422)
}

// TestIllegalMoveOnAMissingJobIs404: no such job is 404 whatever the status says.
func TestIllegalMoveOnAMissingJobIs404(t *testing.T) {
	h := newTestServer()

	rec := do(t, h, "PUT", "/jobs/ghost/status", `{"phase":"Succeeded","node":"node-1"}`)

	expectStatus(t, rec, 404)
}

// TestWholeLifeOverHTTPCarryingVersions: a careful worker's path. Each step sends the
// version it read from the previous reply, and each reply shows the next version.
func TestWholeLifeOverHTTPCarryingVersions(t *testing.T) {
	h := newTestServer()
	version := decodeJob(t, do(t, h, "POST", "/jobs", validJob)).Version // 1

	for i, phase := range []string{"Scheduled", "Running", "Succeeded"} {
		body := strings.TrimSuffix(statusBody(phase), "}") + fmt.Sprintf(`,"version":%d}`, version)

		rec := do(t, h, "PUT", "/jobs/train-demo/status", body)

		expectStatus(t, rec, 200)
		job := decodeJob(t, rec)
		if job.Status.Phase != phase || job.Version != version+1 {
			t.Fatalf("step %d: expected %s at version %d, got %+v", i, phase, version+1, job)
		}
		version = job.Version
	}
	if version != 4 {
		t.Errorf("expected to finish at version 4, got %d", version)
	}
}

// TestControllerSendsAJobBackOverHTTP: the node died while the job was Running. The
// controller PUTs just {"phase":"Pending"}: the old node disappears by itself (the
// whole status is replaced) and the job can be given to another node.
func TestControllerSendsAJobBackOverHTTP(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)
	moveTo(t, h, "Scheduled", "Running") // version 3, on node-1

	back := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Pending","version":3}`)

	expectStatus(t, back, 200)
	if strings.Contains(back.Body.String(), `"node"`) {
		t.Errorf("the old node must be gone, got %s", back.Body.String())
	}
	again := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Scheduled","node":"node-2","version":4}`)
	expectStatus(t, again, 200)
	if job := decodeJob(t, again); job.Status.Node != "node-2" || job.Version != 5 {
		t.Errorf("the job should be on node-2 at version 5, got %+v", job)
	}
}

// TestSamePhaseWriteIsAccepted: writing the phase the job already has is fine, so a
// repeated write (a retry) is harmless. It still counts as a change.
func TestSamePhaseWriteIsAccepted(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)
	moveTo(t, h, "Scheduled", "Running") // version 3

	rec := do(t, h, "PUT", "/jobs/train-demo/status", statusBody("Running"))

	expectStatus(t, rec, 200)
	if job := decodeJob(t, rec); job.Version != 4 {
		t.Errorf("a repeated write is still a change: expected version 4, got %d", job.Version)
	}
}

// TestAgentAndControllerCollideOverHTTP: a Scheduled job. The agent (-> Running) and
// the controller (-> Pending) both read version 2 and both write. Both moves are
// legal, so the version decides: the first gets 200, the second gets 409, and the
// job ends as the winner left it.
func TestAgentAndControllerCollideOverHTTP(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)
	moveTo(t, h, "Scheduled") // version 2: both writers read this

	agent := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Running","node":"node-1","version":2}`)
	controller := do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Pending","version":2}`)

	expectStatus(t, agent, 200)
	expectStatus(t, controller, 409)
	if job := currentJob(t, h); job.Status.Phase != "Running" || job.Version != 3 {
		t.Errorf("the agent won, so the job must be Running at version 3, got %+v", job)
	}
}

// TestRefusedMoveDoesNotAffectOtherJobs: one job being refused leaves every other
// job alone.
func TestRefusedMoveDoesNotAffectOtherJobs(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/jobs", validJob)
	do(t, h, "POST", "/jobs", `{"name":"other","spec":{"image":"x"}}`)

	expectStatus(t, do(t, h, "PUT", "/jobs/train-demo/status", `{"phase":"Running","node":"node-1"}`), 422)

	other := decodeJob(t, do(t, h, "GET", "/jobs/other", ""))
	if other.Status.Phase != "Pending" || other.Version != 1 {
		t.Errorf("the other job must be untouched, got %+v", other)
	}
}

// TestNodeStatusHasNoPhaseRules: only jobs follow the map. A node can go NotReady
// and back to Ready as often as it likes.
func TestNodeStatusHasNoPhaseRules(t *testing.T) {
	h := newTestServer()
	do(t, h, "POST", "/nodes", validNode)

	for _, phase := range []string{"NotReady", "Ready", "NotReady", "NotReady", "Ready"} {
		expectStatus(t, do(t, h, "PUT", "/nodes/node-1/status", `{"phase":"`+phase+`"}`), 200)
	}
}
