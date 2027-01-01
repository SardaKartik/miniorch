package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/SardaKartik/miniorch/internal/api"
)

// The server's answers to a status update, as names the rest of the agent can check
// for (the same idea as errNodeGone).
var (
	// errJobGone: 404. The job was deleted.
	errJobGone = errors.New("the job no longer exists")

	// errJobChanged: 409. The job changed after we read it, so our write was based on
	// old information and nothing was written.
	errJobChanged = errors.New("the job changed since it was read")

	// errRefused: 400 or 422. The server understood the request and refused it, so it
	// is a mistake in our own request. Trying again would never help.
	errRefused = errors.New("the server refused the update")
)

// statusUpdate is the body of PUT /jobs/<name>/status: the status we want to write,
// plus the version of the job we based our decision on. The embedded api.JobStatus
// keeps the JSON flat ("phase", "node" and "version" side by side).
type statusUpdate struct {
	api.JobStatus
	Version int `json:"version"`
}

// listJobs reads every job from the board (GET /jobs).
func listJobs(cfg config) ([]api.Job, error) {
	resp, err := client.Get(cfg.server + "/jobs")
	if err != nil {
		return nil, fmt.Errorf("cannot reach server: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		reply, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("unexpected reply from server: %d %s", resp.StatusCode, reply)
	}

	var jobs []api.Job
	if err := json.NewDecoder(resp.Body).Decode(&jobs); err != nil {
		return nil, fmt.Errorf("cannot read the job list: %w", err)
	}
	return jobs, nil
}

// putStatus writes a job's status (PUT /jobs/<name>/status): the given phase, on THIS
// node, carrying the version we read. It is used both to claim a job (phase Running)
// and to report how it ended (Succeeded or Failed).
//
// The node name is always sent: a status update replaces the whole status, and the
// server insists that Running, Succeeded and Failed name their node.
//
// It returns nil on success, or one of the named answers above, or a plain error if
// the server could not be reached or said something unexpected.
func putStatus(cfg config, job, phase string, version int) error {
	// 1. The body: the status we want, and the version we looked at.
	update := statusUpdate{
		JobStatus: api.JobStatus{Phase: phase, Node: cfg.name},
		Version:   version,
	}
	body, err := json.Marshal(update)
	if err != nil {
		return fmt.Errorf("cannot encode the status: %w", err)
	}

	// 2. A PUT needs a request we build by hand (client.Post has no PUT twin).
	//    url.PathEscape keeps odd characters in the job's name safe.
	endpoint := cfg.server + "/jobs/" + url.PathEscape(job) + "/status"
	req, err := http.NewRequest(http.MethodPut, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("cannot build the request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	// 3. Send it.
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach server: %w", err)
	}
	defer resp.Body.Close()

	// 4. Turn each answer into plain words.
	switch resp.StatusCode {
	case 200:
		return nil
	case 404:
		return errJobGone
	case 409:
		return errJobChanged
	case 400, 422:
		reply, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("%w: %s", errRefused, strings.TrimSpace(string(reply)))
	default:
		reply, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("unexpected reply from server: %d %s", resp.StatusCode, reply)
	}
}
