// Package server is the "front desk" of MiniOrch. It receives HTTP requests,
// checks them, and passes them to the store.
package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/SardaKartik/miniorch/internal/api"
	"github.com/SardaKartik/miniorch/internal/store"
)

// server holds the notice board so every handler can reach it, and the clock
// the server uses to stamp times.
type server struct {
	store *store.MemoryStore

	// now tells the current time. In real use it is time.Now. A test can plug in
	// a fake clock that always says, for example, "10:03", so the test can check
	// the exact time without waiting.
	now func() time.Time
}

// New builds the routing table (the "directory") and returns it. It uses the
// real clock.
func New(s *store.MemoryStore) http.Handler {
	return NewWithClock(s, time.Now)
}

// NewWithClock is New with a clock you choose. Tests use it to freeze time.
//
// Why does the SERVER keep the clock, and not the agent? Every machine's clock
// can differ a little. If each agent stamped its own time, a machine with a slow
// clock would look dead. One clock, the server's, keeps all times comparable.
func NewWithClock(s *store.MemoryStore, now func() time.Time) http.Handler {
	srv := &server{store: s, now: now}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", srv.healthz)
	mux.HandleFunc("POST /jobs", srv.createJob)
	mux.HandleFunc("GET /jobs", srv.listJobs)
	mux.HandleFunc("GET /jobs/{name}", srv.getJob)
	mux.HandleFunc("DELETE /jobs/{name}", srv.deleteJob)
	mux.HandleFunc("POST /nodes", srv.createNode)
	mux.HandleFunc("GET /nodes", srv.listNodes)
	mux.HandleFunc("GET /nodes/{name}", srv.getNode)
	mux.HandleFunc("DELETE /nodes/{name}", srv.deleteNode)
	mux.HandleFunc("PUT /jobs/{name}/status", srv.updateJobStatus)
	mux.HandleFunc("PUT /nodes/{name}/status", srv.updateNodeStatus)
	mux.HandleFunc("POST /nodes/{name}/heartbeat", srv.heartbeat)
	return mux
}

// validJobPhases and validNodePhases are the only statuses the system accepts.
// Without this check a typo like "Runing" would be saved, and nobody looking
// for "Running" would ever find that job.
//
// A map of string to bool works as a set: a phase is allowed if it is a key.
var (
	validJobPhases = map[string]bool{
		"Pending":   true, // waiting for a node
		"Scheduled": true, // a node has been chosen
		"Running":   true, // the node is running it
		"Succeeded": true, // finished fine
		"Failed":    true, // the job itself crashed
	}
	validNodePhases = map[string]bool{
		"Ready":    true, // sending heartbeats, can take jobs
		"NotReady": true, // went silent, must not get new jobs
	}
)

// healthz answers "are you alive?". Load balancers and Kubernetes probes call
// an endpoint like this. If we reply at all, the server is up.
// w is where we write the reply, r is the request (unused here).
func (s *server) healthz(w http.ResponseWriter, r *http.Request) {
	w.Write([]byte("ok"))
}

// createJob receives a filled-in job form and pins it on the board.
func (s *server) createJob(w http.ResponseWriter, r *http.Request) {
	// 1. Read the JSON from the request body into an api.Job.
	var job api.Job
	err := json.NewDecoder(r.Body).Decode(&job)
	if err != nil {
		writeError(w, 400, "invalid JSON: "+err.Error())
		return
	}

	// 2. Validate: refuse a form that is missing required boxes.
	if job.Name == "" || job.Spec.Image == "" {
		writeError(w, 400, "name and spec.image are required")
		return
	}

	// 3. The user must not choose the status. The SYSTEM sets it.
	job.Status = api.JobStatus{Phase: "Pending"}

	// 4. Ask the store to pin it. A duplicate name is refused (409 Conflict).
	err = s.store.Create(job)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}

	// 5. Reply with the job AS SAVED, and status 201 (Created). The store adds
	//    things the form did not have (the version), so we read the saved copy
	//    back instead of echoing the form: the reply must match the board.
	if saved, found := s.store.Get(job.Name); found {
		job = saved
	}
	writeJSON(w, 201, job)
}

// listJobs replies with every job on the board.
func (s *server) listJobs(w http.ResponseWriter, r *http.Request) {
	jobs := s.store.List()
	writeJSON(w, 200, jobs)
}

// getJob replies with one job, found by the name in the URL.
// For GET /jobs/train-demo the name is "train-demo".
func (s *server) getJob(w http.ResponseWriter, r *http.Request) {
	// {name} in the route pattern is a placeholder; PathValue reads what the
	// caller actually put there.
	name := r.PathValue("name")

	// Get returns TWO values: the job, and true/false for "was it found".
	job, found := s.store.Get(name)
	if !found {
		writeError(w, 404, "job not found")
		return
	}

	writeJSON(w, 200, job)
}

// deleteJob takes one job off the board, found by the name in the URL.
// For DELETE /jobs/train-demo the name is "train-demo".
func (s *server) deleteJob(w http.ResponseWriter, r *http.Request) {
	// 1. Read the {name} placeholder from the URL.
	name := r.PathValue("name")

	// 2. Ask the store to remove it. Delete returns true if the job existed and
	//    was removed, false if there was no such job.
	deleted := s.store.Delete(name)
	if !deleted {
		// Nothing to delete: reply 404 Not Found.
		writeError(w, 404, "job not found")
		return
	}

	// 3. Success. 204 No Content means "done, and I have nothing to send back",
	//    so we send only the status line and no JSON body.
	w.WriteHeader(204)
}

// jobStatusRequest is the body of PUT /jobs/{name}/status: a status, plus an
// optional version.
//
// The embedded api.JobStatus puts "phase" and "node" at the top level of the
// JSON, next to "version", so the body stays flat and callers that send only a
// status keep working. A missing version reads as 0, which means "do not check".
type jobStatusRequest struct {
	api.JobStatus
	Version int `json:"version"`
}

// updateJobStatus replaces the STATUS of one job (PUT /jobs/{name}/status).
// The spec is never touched: the caller sends only a status, and the store
// changes only the status. This is how the scheduler and the agent report
// progress ("Scheduled on node-1", "Running", "Succeeded").
//
// The caller may add the version it last read. If the job has changed since,
// the update is refused with 409 and nothing is changed, so a worker acting on
// old information cannot overwrite a newer change.
//
// A job's phase must also follow the rules of its life (Pending -> Scheduled ->
// Running -> Succeeded or Failed, with Scheduled and Running able to go back to
// Pending when a node dies). A change the rules do not allow is refused with 422
// and the reason, and nothing is changed. The rules live in the store.
func (s *server) updateJobStatus(w http.ResponseWriter, r *http.Request) {
	// 1. Read the {name} placeholder from the URL.
	name := r.PathValue("name")

	// 2. Read the JSON body into a jobStatusRequest (a status + optional version).
	var req jobStatusRequest
	err := json.NewDecoder(r.Body).Decode(&req)
	if err != nil {
		writeError(w, 400, "invalid JSON: "+err.Error())
		return
	}

	// 3. Validate BEFORE touching the store, so a bad request changes nothing.
	if !validJobPhases[req.Phase] {
		writeError(w, 400, "status.phase must be one of Pending, Scheduled, Running, Succeeded, Failed")
		return
	}

	if req.Version < 0 {
		writeError(w, 400, "version must not be negative")
		return
	}

	// 4. Ask the store to change it, passing the version the caller looked at
	//    (0 = no check). The store decides under its lock and gives one of four
	//    answers: done, not found, conflict (out of date), or invalid transition
	//    (the move is not allowed).
	job, err := s.store.UpdateJobStatusIfVersion(name, req.JobStatus, req.Version)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, 404, "job not found")
		return
	case errors.Is(err, store.ErrConflict):
		// Someone changed the job since the caller read it. 409 means "read it
		// again and decide again".
		writeError(w, 409, "job was changed since you read it; read it again and retry")
		return
	case errors.Is(err, store.ErrInvalidTransition):
		// The move is not allowed (for example Succeeded -> Running). Reading the
		// job again will not help, so this is NOT a 409 (a 409 makes the scheduler
		// retry). 422 means "understood, but not allowed in the job's current
		// state". The message says why.
		writeError(w, 422, err.Error())
		return
	case err != nil:
		writeError(w, 500, err.Error())
		return
	}

	// 5. Reply with the job as it is saved now, so the caller sees the result.
	writeJSON(w, 200, job)
}

// ---------------------------------------------------------------------------
// Node routes: the machines that run jobs. Same pattern as the job routes.
// ---------------------------------------------------------------------------

// heartbeat is the agent's "I'm alive" message (POST /nodes/{name}/heartbeat).
//
// The agent sends no body. The SERVER writes the time, from its own clock, and
// marks the node Ready. The reply is the node as it is saved now.
func (s *server) heartbeat(w http.ResponseWriter, r *http.Request) {
	// 1. Read the {name} placeholder from the URL.
	name := r.PathValue("name")

	// 2. Ask the store to record the heartbeat at the current time.
	node, found := s.store.Heartbeat(name, s.now())
	if !found {
		// A heartbeat for a node nobody registered: refuse, and do NOT create it.
		writeError(w, 404, "node not found")
		return
	}

	// 3. Reply with the node, so the agent can see the time that was saved.
	writeJSON(w, 200, node)
}

// nodeStatusRequest is the body of PUT /nodes/{name}/status: a status, plus an
// optional version. Same idea as jobStatusRequest.
type nodeStatusRequest struct {
	api.NodeStatus
	Version int `json:"version"`
}

// updateNodeStatus replaces the STATUS of one node (PUT /nodes/{name}/status).
// The spec (the GPU count) is never touched. This is how an agent reports
// "I am Ready", and how the controller marks a silent node "NotReady".
//
// The caller may add the version it last read. If the node has changed since
// (for example a heartbeat just arrived), the update is refused with 409, so a
// controller cannot mark a node NotReady using out-of-date information.
//
// It changes ONLY the node. Moving that node's jobs elsewhere is the
// controller's job, as a separate call.
func (s *server) updateNodeStatus(w http.ResponseWriter, r *http.Request) {
	// 1. Read the {name} placeholder from the URL.
	name := r.PathValue("name")

	// 2. Read the JSON body into a nodeStatusRequest (a status + optional version).
	var req nodeStatusRequest
	err := json.NewDecoder(r.Body).Decode(&req)
	if err != nil {
		writeError(w, 400, "invalid JSON: "+err.Error())
		return
	}

	// 3. Validate BEFORE touching the store.
	if !validNodePhases[req.Phase] {
		writeError(w, 400, "status.phase must be one of Ready, NotReady")
		return
	}
	if req.Version < 0 {
		writeError(w, 400, "version must not be negative")
		return
	}

	// 4. Ask the store to change it, passing the version the caller looked at
	//    (0 = no check).
	node, err := s.store.UpdateNodeStatusIfVersion(name, req.NodeStatus, req.Version)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, 404, "node not found")
		return
	case errors.Is(err, store.ErrConflict):
		writeError(w, 409, "node was changed since you read it; read it again and retry")
		return
	case err != nil:
		writeError(w, 500, err.Error())
		return
	}

	// 5. Reply with the node as it is saved now.
	writeJSON(w, 200, node)
}

// createNode registers a machine on the board.
func (s *server) createNode(w http.ResponseWriter, r *http.Request) {
	// 1. Read the JSON from the request body into an api.Node.
	var node api.Node
	err := json.NewDecoder(r.Body).Decode(&node)
	if err != nil {
		writeError(w, 400, "invalid JSON: "+err.Error())
		return
	}

	// 2. Validate: refuse a form with a missing or nonsense value.
	//    A node needs a name. A negative number of GPUs makes no sense, but 0 is
	//    fine: a CPU-only machine is still a machine.
	if node.Name == "" {
		writeError(w, 400, "name is required")
		return
	}
	if node.Spec.GPUs < 0 {
		writeError(w, 400, "spec.gpus must not be negative")
		return
	}

	// 3. The caller must not choose the status. The SYSTEM sets it, and that
	//    includes the last-seen time. We stamp the moment of registration, so a
	//    new node starts with a real time. Otherwise a node that has just
	//    registered would look the same as one that was never seen at all, and
	//    the controller could not tell them apart.
	node.Status = api.NodeStatus{Phase: "Ready", LastHeartbeat: s.now()}

	// 4. Ask the store to register it. A duplicate name is refused (409 Conflict).
	err = s.store.CreateNode(node)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}

	// 5. Reply with the node AS SAVED, and status 201 (Created). Same reason as
	//    createJob: the store sets the version, so read the saved copy back.
	if saved, found := s.store.GetNode(node.Name); found {
		node = saved
	}
	writeJSON(w, 201, node)
}

// listNodes replies with every node on the board.
func (s *server) listNodes(w http.ResponseWriter, r *http.Request) {
	nodes := s.store.ListNodes()
	writeJSON(w, 200, nodes)
}

// getNode replies with one node, found by the name in the URL.
// For GET /nodes/node-1 the name is "node-1".
func (s *server) getNode(w http.ResponseWriter, r *http.Request) {
	// {name} in the route pattern is a placeholder; PathValue reads what the
	// caller actually put there.
	name := r.PathValue("name")

	// GetNode returns TWO values: the node, and true/false for "was it found".
	node, found := s.store.GetNode(name)
	if !found {
		writeError(w, 404, "node not found")
		return
	}

	writeJSON(w, 200, node)
}

// deleteNode takes one node off the board, found by the name in the URL.
func (s *server) deleteNode(w http.ResponseWriter, r *http.Request) {
	// 1. Read the {name} placeholder from the URL.
	name := r.PathValue("name")

	// 2. Ask the store to remove it. DeleteNode returns true if the node existed
	//    and was removed, false if there was no such node.
	deleted := s.store.DeleteNode(name)
	if !deleted {
		// Nothing to delete: reply 404 Not Found, and STOP here.
		writeError(w, 404, "node not found")
		return
	}

	// 3. Success. 204 No Content means "done, and I have nothing to send back".
	w.WriteHeader(204)
}

// writeJSON sends any value back as JSON with the given status code.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json") // tell the caller it is JSON
	w.WriteHeader(status)                              // the status code (201, 404, ...)
	json.NewEncoder(w).Encode(v)                       // turn v into JSON and write it
}

// writeError sends {"error": "..."} with the given status code.
func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
