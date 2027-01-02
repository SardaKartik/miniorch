// This file tests one round of the controller (round.go): reading the board, asking the brain,
// and carrying the actions out, against a real throwaway server.
package main

import (
	"bytes"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SardaKartik/miniorch/internal/api"
	"github.com/SardaKartik/miniorch/internal/store"
)

// play runs one round against the server and returns what it printed.
func play(cfg config) (out, errOut string) {
	var o, e bytes.Buffer
	round(cfg, &o, &e)
	return o.String(), e.String()
}

// TestRoundRescuesAJobInTwoRounds: a silent node holds a job. Round one only marks the node
// (its job waits); round two sends the job back; round three has nothing to do.
func TestRoundRescuesAJobInTwoRounds(t *testing.T) {
	srv, board := startBoard(t, nil)
	addNode(board, "n1", "Ready", silent())
	addNode(board, "n2", "Ready", fresh())
	addJob(board, "a", "Running", "n1") // version 3
	cfg := testConfig(srv.URL)

	out1, err1 := play(cfg)
	expectNode(t, board, "n1", "NotReady", 2)
	expectJob(t, board, "a", "Running", "n1", 3) // still there: page 2 waits one round
	if !strings.Contains(out1, "marked node n1 NotReady: no heartbeat for") || err1 != "" {
		t.Errorf("round 1: expected the mark and no warning, got %q and %q", out1, err1)
	}

	out2, err2 := play(cfg)
	expectJob(t, board, "a", "Pending", "", 4)
	if !strings.Contains(out2, `sent job "a" back to Pending: node n1 is NotReady`) || err2 != "" {
		t.Errorf("round 2: expected the send-back and no warning, got %q and %q", out2, err2)
	}

	out3, err3 := play(cfg)
	if out3 != "" || err3 != "" {
		t.Errorf("round 3 should be quiet, got %q and %q", out3, err3)
	}
	expectNode(t, board, "n2", "Ready", 1) // the healthy node was never touched
}

// TestRoundLeavesAHealthyClusterAlone: fresh heartbeats and jobs on healthy nodes give no
// writes at all.
func TestRoundLeavesAHealthyClusterAlone(t *testing.T) {
	var puts atomic.Int64
	srv, board := startBoard(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if r.Method == "PUT" {
			puts.Add(1)
		}
		return false
	})
	addNode(board, "n1", "Ready", fresh())
	addNode(board, "n2", "Ready", fresh())
	addJob(board, "a", "Running", "n1")
	addJob(board, "b", "Scheduled", "n2")
	addJob(board, "c", "Succeeded", "n1")
	addJob(board, "d", "Pending", "")

	out, errOut := play(testConfig(srv.URL))

	if puts.Load() != 0 || out != "" || errOut != "" {
		t.Errorf("a healthy cluster needs no write, got %d writes, %q and %q", puts.Load(), out, errOut)
	}
}

// TestRoundWithAnEmptyBoard: nothing to do, and nothing printed.
func TestRoundWithAnEmptyBoard(t *testing.T) {
	srv, _ := startBoard(t, nil)

	out, errOut := play(testConfig(srv.URL))

	if out != "" || errOut != "" {
		t.Errorf("expected silence, got %q and %q", out, errOut)
	}
}

// TestRoundAHeartbeatAtTheLastSecondSavesTheNode: the controller decides to mark n1, but a
// heartbeat lands just before the write. The server refuses (409), n1 stays Ready, and its job
// is never sent back.
func TestRoundAHeartbeatAtTheLastSecondSavesTheNode(t *testing.T) {
	var board *store.MemoryStore
	var armed atomic.Bool
	srv, b := startBoard(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/nodes/n1") && armed.CompareAndSwap(true, false) {
			board.Heartbeat("n1", time.Now()) // the agent waves just in time
		}
		return false
	})
	board = b
	addNode(board, "n1", "Ready", silent())
	addJob(board, "a", "Running", "n1")
	cfg := testConfig(srv.URL)
	armed.Store(true)

	out, errOut := play(cfg)

	expectNode(t, board, "n1", "Ready", 2) // alive: the mark was refused
	expectJob(t, board, "a", "Running", "n1", 3)
	if out != "" || !strings.Contains(errOut, "node n1 changed before I could act on it, will look again next round") {
		t.Errorf("expected the 409 warning only, got %q and %q", out, errOut)
	}
	// The next round finds a fresh heartbeat and nothing to do.
	out, errOut = play(cfg)
	if out != "" || errOut != "" {
		t.Errorf("the next round should be quiet, got %q and %q", out, errOut)
	}
}

// TestRoundAnAgentsResultBeatsTheRescue: the job was finished by its agent just before the
// controller sent it back. The server refuses the send-back (409), so the result is kept.
func TestRoundAnAgentsResultBeatsTheRescue(t *testing.T) {
	var board *store.MemoryStore
	var armed atomic.Bool
	srv, b := startBoard(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/jobs/a") && armed.CompareAndSwap(true, false) {
			board.UpdateJobStatus("a", api.JobStatus{Phase: "Succeeded", Node: "n1"}) // the result lands first
		}
		return false
	})
	board = b
	addNode(board, "n1", "NotReady", silent())
	addJob(board, "a", "Running", "n1")
	armed.Store(true)

	out, errOut := play(testConfig(srv.URL))

	expectJob(t, board, "a", "Succeeded", "n1", 4) // the result is kept
	if out != "" || !strings.Contains(errOut, `job "a" changed before I could act on it`) {
		t.Errorf("expected the 409 warning only, got %q and %q", out, errOut)
	}
}

// TestRoundAJobDeletedMeanwhile: the job vanishes between the read and the write (404).
func TestRoundAJobDeletedMeanwhile(t *testing.T) {
	var board *store.MemoryStore
	var armed atomic.Bool
	srv, b := startBoard(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/jobs/a") && armed.CompareAndSwap(true, false) {
			board.Delete("a")
		}
		return false
	})
	board = b
	addNode(board, "n1", "NotReady", silent())
	addJob(board, "a", "Running", "n1")
	armed.Store(true)

	out, errOut := play(testConfig(srv.URL))

	if out != "" || !strings.Contains(errOut, `job "a" is already gone, nothing to do`) {
		t.Errorf("expected the 404 warning only, got %q and %q", out, errOut)
	}
}

// TestRoundARefusedRequestIsAWarning: a 422 means our own request was wrong. It is a warning
// with the reason, and the controller carries on.
func TestRoundARefusedRequestIsAWarning(t *testing.T) {
	srv, board := startBoard(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if r.Method == "PUT" {
			w.WriteHeader(422)
			w.Write([]byte(`{"error":"invalid phase change: test"}`))
			return true
		}
		return false
	})
	addNode(board, "n1", "NotReady", silent())
	addJob(board, "a", "Running", "n1")

	out, errOut := play(testConfig(srv.URL))

	if out != "" || !strings.Contains(errOut, `the server refused the update of job "a"`) || !strings.Contains(errOut, "invalid phase change: test") {
		t.Errorf("expected a warning with the reason, got %q and %q", out, errOut)
	}
}

// TestRoundAServerErrorOnAWriteIsTriedAgain: a 500 on a write is a warning, nothing changes,
// and the next round does the job.
func TestRoundAServerErrorOnAWriteIsTriedAgain(t *testing.T) {
	var down atomic.Bool
	srv, board := startBoard(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if down.Load() && r.Method == "PUT" {
			w.WriteHeader(500)
			return true
		}
		return false
	})
	addNode(board, "n1", "NotReady", silent())
	addJob(board, "a", "Running", "n1")
	cfg := testConfig(srv.URL)

	down.Store(true)
	out, errOut := play(cfg)
	if out != "" || !strings.Contains(errOut, `cannot update job "a"`) || !strings.Contains(errOut, "will try again next round") {
		t.Errorf("expected a warning, got %q and %q", out, errOut)
	}
	expectJob(t, board, "a", "Running", "n1", 3)

	down.Store(false)
	out, _ = play(cfg)

	expectJob(t, board, "a", "Pending", "", 4)
	if !strings.Contains(out, `sent job "a" back to Pending`) {
		t.Errorf("the next round must do it, got %q", out)
	}
}

// TestRoundReadsTheJobsBeforeTheNodes: the order matters. A machine can register and be given
// a job a moment later; reading the nodes second means any node a job points at was already
// there, so a brand new machine never looks "deleted".
func TestRoundReadsTheJobsBeforeTheNodes(t *testing.T) {
	var mu sync.Mutex
	var gets []string
	srv, board := startBoard(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if r.Method == "GET" {
			mu.Lock()
			gets = append(gets, r.URL.Path)
			mu.Unlock()
		}
		return false
	})
	addNode(board, "n1", "Ready", fresh())

	play(testConfig(srv.URL))

	mu.Lock()
	defer mu.Unlock()
	if len(gets) != 2 || gets[0] != "/jobs" || gets[1] != "/nodes" {
		t.Errorf("expected /jobs then /nodes, got %v", gets)
	}
}

// TestRoundAFailedReadDoesNothing: the disaster this prevents. If a read fails and the
// controller carried on with an empty list, every node would look deleted and every job would
// be sent back. So ANY failed read means no write at all this round, even though here a job
// sits on a NotReady node and would otherwise be sent back.
func TestRoundAFailedReadDoesNothing(t *testing.T) {
	for _, failing := range []string{"/jobs", "/nodes"} {
		t.Run("GET "+failing+" fails", func(t *testing.T) {
			var puts atomic.Int64
			srv, board := startBoard(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
				if r.Method == "PUT" {
					puts.Add(1)
				}
				if r.Method == "GET" && r.URL.Path == failing {
					w.WriteHeader(500)
					return true
				}
				return false
			})
			addNode(board, "n1", "NotReady", silent())
			addJob(board, "a", "Running", "n1") // would be sent back if the read had worked

			out, errOut := play(testConfig(srv.URL))

			if puts.Load() != 0 {
				t.Errorf("a failed read must cause no write, got %d", puts.Load())
			}
			expectJob(t, board, "a", "Running", "n1", 3)
			if out != "" || !strings.Contains(errOut, "warning: cannot read the board, so nothing is done this round") {
				t.Errorf("expected the warning only, got %q and %q", out, errOut)
			}
		})
	}
}

// TestRoundWhenTheServerIsDown: the same, with no server at all.
func TestRoundWhenTheServerIsDown(t *testing.T) {
	out, errOut := play(testConfig(deadServerURL()))

	if out != "" || !strings.Contains(errOut, "cannot read the board") || !strings.Contains(errOut, "cannot reach server") {
		t.Errorf("expected a warning, got %q and %q", out, errOut)
	}
}

// TestRoundADeletedNodeReleasesItsJobAtOnce: a node that is not on the board needs no mark, so
// its job goes back in the very first round.
func TestRoundADeletedNodeReleasesItsJobAtOnce(t *testing.T) {
	srv, board := startBoard(t, nil)
	addNode(board, "n2", "Ready", fresh())
	addJob(board, "a", "Scheduled", "n1") // n1 is not on the board

	out, _ := play(testConfig(srv.URL))

	expectJob(t, board, "a", "Pending", "", 3)
	if !strings.Contains(out, `sent job "a" back to Pending: node n1 is not on the board`) {
		t.Errorf("expected the send-back with its reason, got %q", out)
	}
}

// TestRoundOnlyTheDeadNodesJobsMove: the rescue touches exactly the dead node's unfinished
// jobs, and nothing else, not even the version.
func TestRoundOnlyTheDeadNodesJobsMove(t *testing.T) {
	srv, board := startBoard(t, nil)
	addNode(board, "n1", "NotReady", silent()) // dead
	addNode(board, "n2", "Ready", fresh())
	addJob(board, "a", "Running", "n1")
	addJob(board, "b", "Scheduled", "n1")
	addJob(board, "c", "Running", "n2")
	addJob(board, "d", "Succeeded", "n1") // finished: its result is kept
	addJob(board, "e", "Failed", "n1")
	addJob(board, "f", "Pending", "")

	play(testConfig(srv.URL))

	expectJob(t, board, "a", "Pending", "", 4)
	expectJob(t, board, "b", "Pending", "", 3)
	expectJob(t, board, "c", "Running", "n2", 3)
	expectJob(t, board, "d", "Succeeded", "n1", 4)
	expectJob(t, board, "e", "Failed", "n1", 4)
	expectJob(t, board, "f", "Pending", "", 1)
	expectNode(t, board, "n2", "Ready", 1)
}

// TestRoundSeveralDeadNodes: each silent node is marked, and later each one's jobs go back.
func TestRoundSeveralDeadNodes(t *testing.T) {
	srv, board := startBoard(t, nil)
	cfg := testConfig(srv.URL)
	for _, n := range []string{"n1", "n2", "n3"} {
		addNode(board, n, "Ready", silent())
		addJob(board, "job-"+n, "Running", n)
	}
	addNode(board, "ok", "Ready", fresh())

	play(cfg)
	for _, n := range []string{"n1", "n2", "n3"} {
		expectNode(t, board, n, "NotReady", 2)
	}
	expectNode(t, board, "ok", "Ready", 1)
	play(cfg)

	for _, n := range []string{"n1", "n2", "n3"} {
		expectJob(t, board, "job-"+n, "Pending", "", 4)
	}
}

// TestRoundMarksANodeOnlyOnce: after the mark, later rounds never write to the node again.
func TestRoundMarksANodeOnlyOnce(t *testing.T) {
	var nodePuts atomic.Int64
	srv, board := startBoard(t, func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/nodes/") {
			nodePuts.Add(1)
		}
		return false
	})
	addNode(board, "n1", "Ready", silent())
	cfg := testConfig(srv.URL)

	for range 5 {
		play(cfg)
	}

	if nodePuts.Load() != 1 {
		t.Errorf("expected the node to be written once, got %d writes", nodePuts.Load())
	}
	expectNode(t, board, "n1", "NotReady", 2)
}

// TestRoundANodeThatComesBackIsLeftAlone: after a heartbeat the node is Ready again (that is
// what the server does for a heartbeat), and the controller does nothing to it or to a job it
// is given afterwards.
func TestRoundANodeThatComesBackIsLeftAlone(t *testing.T) {
	srv, board := startBoard(t, nil)
	addNode(board, "n1", "Ready", silent())
	cfg := testConfig(srv.URL)
	play(cfg) // marked NotReady
	expectNode(t, board, "n1", "NotReady", 2)

	board.Heartbeat("n1", time.Now()) // it is back: Ready again, version 3
	addJob(board, "b", "Running", "n1")
	out, errOut := play(cfg)

	expectNode(t, board, "n1", "Ready", 3)
	expectJob(t, board, "b", "Running", "n1", 3)
	if out != "" || errOut != "" {
		t.Errorf("expected silence, got %q and %q", out, errOut)
	}
}

// TestRoundUsesTheServersClockNotOurs: the decision compares each heartbeat with the SERVER's
// time (from its Date header). Here the server's clock disagrees with ours, in both directions.
func TestRoundUsesTheServersClockNotOurs(t *testing.T) {
	// serverNow is what the fake server claims the time is, for the node list.
	var serverNow atomic.Value
	hook := func(w http.ResponseWriter, r *http.Request, real http.Handler) bool {
		if r.Method == "GET" && r.URL.Path == "/nodes" {
			w.Header().Set("Date", serverNow.Load().(time.Time).UTC().Format(http.TimeFormat))
			real.ServeHTTP(w, r)
			return true
		}
		return false
	}

	t.Run("by our clock the node is silent, by the server's it is not", func(t *testing.T) {
		srv, board := startBoard(t, hook)
		beat := time.Now().Add(-time.Minute)
		addNode(board, "n1", "Ready", beat)
		serverNow.Store(beat.Add(2 * time.Second)) // the server says only 2 seconds have passed

		out, errOut := play(testConfig(srv.URL))

		expectNode(t, board, "n1", "Ready", 1)
		if out != "" || errOut != "" {
			t.Errorf("by the server's clock the node is fine, got %q and %q", out, errOut)
		}
	})

	t.Run("by our clock the node is fresh, by the server's it is long silent", func(t *testing.T) {
		srv, board := startBoard(t, hook)
		addNode(board, "n1", "Ready", time.Now())
		serverNow.Store(time.Now().Add(5 * time.Minute)) // the server says 5 minutes have passed

		out, _ := play(testConfig(srv.URL))

		expectNode(t, board, "n1", "NotReady", 2)
		if !strings.Contains(out, "marked node n1 NotReady") {
			t.Errorf("by the server's clock the node is dead, got %q", out)
		}
	})
}

// TestRoundTheTimeoutIsTheOneInTheSettings: the same node is fine with a long timeout and
// dead with a short one.
func TestRoundTheTimeoutIsTheOneInTheSettings(t *testing.T) {
	srv, board := startBoard(t, nil)
	addNode(board, "n1", "Ready", time.Now().Add(-30*time.Second)) // silent for 30 seconds
	cfg := testConfig(srv.URL)

	cfg.nodeTimeout = 2 * time.Minute
	play(cfg)
	expectNode(t, board, "n1", "Ready", 1)

	cfg.nodeTimeout = 10 * time.Second
	play(cfg)
	expectNode(t, board, "n1", "NotReady", 2)
}
