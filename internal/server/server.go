// Package server is the "front desk" of MiniOrch. It receives HTTP requests,
// checks them, and passes them to the store.
package server

import (
	"encoding/json"
	"net/http"

	"github.com/SardaKartik/miniorch/internal/api"
	"github.com/SardaKartik/miniorch/internal/store"
)

// server holds the notice board so every handler can reach it.
type server struct {
	store *store.MemoryStore
}

// New builds the routing table (the "directory") and returns it.
func New(s *store.MemoryStore) http.Handler {
	srv := &server{store: s}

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
	return mux
}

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

	// 5. Reply with the created job and status 201 (Created).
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

// ---------------------------------------------------------------------------
// Node routes: the machines that run jobs. Same pattern as the job routes.
// ---------------------------------------------------------------------------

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

	// 3. The caller must not choose the status. The SYSTEM sets it.
	node.Status = api.NodeStatus{Phase: "Ready"}

	// 4. Ask the store to register it. A duplicate name is refused (409 Conflict).
	err = s.store.CreateNode(node)
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}

	// 5. Reply with the created node and status 201 (Created).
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
