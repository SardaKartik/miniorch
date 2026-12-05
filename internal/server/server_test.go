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
