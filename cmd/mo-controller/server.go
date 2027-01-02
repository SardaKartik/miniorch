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
	"time"

	"github.com/SardaKartik/miniorch/internal/api"
)

// client is the HTTP client the controller uses. Each request gives up after 10 seconds,
// so a stuck server can never freeze the controller.
var client = &http.Client{Timeout: 10 * time.Second}

// The server's answers to a status update, as names the rest of the controller can check
// for (the same idea as in the agent).
var (
	// errGone: 404. The node or job was deleted.
	errGone = errors.New("it no longer exists")

	// errChanged: 409. It changed after we read it, so our write was based on old
	// information and nothing was written.
	errChanged = errors.New("it changed since it was read")

	// errRefused: 400 or 422. The server understood the request and refused it, so it is
	// a mistake in our own request. Trying again would never help.
	errRefused = errors.New("the server refused the update")
)

// statusUpdate is the body of a status update: the phase we want, and the version of the
// node or job we based our decision on. We never send a node name: a node going NotReady
// keeps its spec, and a job going back to Pending has no node.
type statusUpdate struct {
	Phase   string `json:"phase"`
	Version int    `json:"version"`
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

// listNodes reads every node from the board (GET /nodes). It also returns the SERVER's
// time, taken from the reply.
//
// Why the server's time? The server stamps each heartbeat with its own clock. To decide
// whether a node has been silent for too long, we must compare against the same clock. Our
// own clock could disagree with the server's, and a node would look dead (or alive) for the
// wrong reason.
func listNodes(cfg config) ([]api.Node, time.Time, error) {
	resp, err := client.Get(cfg.server + "/nodes")
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("cannot reach server: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		reply, _ := io.ReadAll(resp.Body)
		return nil, time.Time{}, fmt.Errorf("unexpected reply from server: %d %s", resp.StatusCode, reply)
	}

	var nodes []api.Node
	if err := json.NewDecoder(resp.Body).Decode(&nodes); err != nil {
		return nil, time.Time{}, fmt.Errorf("cannot read the node list: %w", err)
	}

	// The time is in the REPLY, not in our request: the server writes a Date header on
	// every answer it sends, saying what time its own clock showed when it answered.
	return nodes, serverTime(resp), nil
}

// serverTime reads the time from a reply's Date header. If the header is missing or cannot
// be read, it falls back to this machine's own clock.
func serverTime(resp *http.Response) time.Time {
	if t, err := http.ParseTime(resp.Header.Get("Date")); err == nil {
		return t
	}
	return time.Now()
}

// markNodeNotReady writes a node's phase NotReady (PUT /nodes/<name>/status), carrying the
// version we read.
func markNodeNotReady(cfg config, node string, version int) error {
	return putStatus(cfg, "/nodes/"+url.PathEscape(node)+"/status", "NotReady", version)
}

// sendJobBack writes a job's phase Pending, with no node (PUT /jobs/<name>/status),
// carrying the version we read. The scheduler will then place it again.
func sendJobBack(cfg config, job string, version int) error {
	return putStatus(cfg, "/jobs/"+url.PathEscape(job)+"/status", "Pending", version)
}

// putStatus sends one status update to the given path and turns the answer into plain
// words: nil on success, one of the named answers above, or a plain error if the server
// could not be reached or said something unexpected.
func putStatus(cfg config, path, phase string, version int) error {
	// 1. The body: the phase we want, and the version we looked at.
	body, err := json.Marshal(statusUpdate{Phase: phase, Version: version})
	if err != nil {
		return fmt.Errorf("cannot encode the status: %w", err)
	}

	// 2. A PUT needs a request we build by hand (client.Post has no PUT twin).
	req, err := http.NewRequest(http.MethodPut, cfg.server+path, bytes.NewReader(body))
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
		return errGone
	case 409:
		return errChanged
	case 400, 422:
		reply, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("%w: %s", errRefused, strings.TrimSpace(string(reply)))
	default:
		reply, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("unexpected reply from server: %d %s", resp.StatusCode, reply)
	}
}
