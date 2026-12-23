// Package api is the blank form of MiniOrch.
//
// It only describes what a job looks like. It has no logic: it does not run,
// listen or save anything. Every other part of the project (server, store,
// scheduler, agent) imports this package so they all agree on the same form.
//
// Example: following one job through the system
//
// Priya wants to train a model on 1 GPU. She fills in the form:
//
//		{
//		  "name": "train-demo",
//		  "spec":   { "image": "pytorch", "gpus": 1, "priority": 10 },
//		  "status": { }
//		}
//
//	 1. The server receives it and sets the status to Pending ("I got it, nobody
//	    is running it yet"):
//	    "status": { "phase": "Pending" }
//
//	 2. The scheduler finds a machine with a free GPU and writes the node name:
//	    "status": { "phase": "Pending", "node": "node-a" }
//
//	 3. The agent on node-a starts the container and reports back:
//	    "status": { "phase": "Running", "node": "node-a" }
//
// Notice that "spec" never changes. Priya's wishes stay the same from start to
// end. Only "status" changes, because that's the system reporting progress.
// Comparing the two ("wanted 1 GPU, is it running yet?") is the control loop.
package api

import "time"

// Job is one "note" on the notice board. This is the whole form
//
// A job has three boxes
// - Name : what the job is called (must be unique)
// - Spec : what the user wants (desired state)
// - Status : what the system is doing (actual state)
type Job struct {
	// `json:"name"` is a "struct tag". When a Job is turned into JSON (to send
	// over HTTP or save to disk), this field is written with the key "name"
	// in lowercase, instead of Go's default "Name".
	Name   string    `json:"name"`
	Spec   JobSpec   `json:"spec"`
	Status JobStatus `json:"status"`

	// Version counts how many times this job has been changed. It starts at 1 and
	// goes up by 1 on every change, so a writer can say "I looked at version 3"
	// and the board can refuse the write if the job has moved on since.
	// The store sets it. The user cannot choose it.
	Version int `json:"version"`
}

// JobSpec is the DESIRED state: what the user asks for.
// The user fills this in. The system never changes it.
type JobSpec struct {
	// Image is which container image to run, for example "nginx".
	Image string `json:"image"`

	// GPUs is how many GPUs the job needs. The scheduler will use this number
	// to find a machine with enough free GPUs.
	// Example: GPUs: 2 means "only put me on a machine with 2 free GPUs".
	GPUs int `json:"gpus"`

	// Priority says how urgent the job is. A higher number means more urgent.
	// The queue will use this later, when GPUs are full and jobs have to wait.
	// Example: a job with Priority 10 goes before a job with Priority 1.
	Priority int `json:"priority"`
}

// JobStatus is the ACTUAL state: what the system reports.
// The user never sets this. The server and the other components do.
type JobStatus struct {
	// Phase is where the job is in its life: "Pending", "Running", and so on.
	Phase string `json:"phase"`

	// Node is the machine running the job. It's empty until the scheduler
	// picks one. "omitempty" means: if it's empty, leave it out of the JSON,
	// so a brand new job doesn't show a meaningless "node": "".
	Node string `json:"node,omitempty"`
}

// Node is one machine that can run jobs. In Kubernetes it is also called a
// "node", and the agent program that runs on it is the "kubelet".
//
//	{"name": "node-1", "spec": {"gpus": 4}, "status": {"phase": "Ready"}}
type Node struct {
	Name   string     `json:"name"`
	Spec   NodeSpec   `json:"spec"`
	Status NodeStatus `json:"status"`

	// Version works the same way as for Job: 1 at the start, +1 per change.
	Version int `json:"version"`
}

// NodeSpec is what the machine says about itself: how big it is.
type NodeSpec struct {
	GPUs int `json:"gpus"` // how many GPUs this machine has in total
}

// NodeStatus is what is true right now. The system writes it, never the user.
type NodeStatus struct {
	Phase string `json:"phase"` // "Ready" or "NotReady"
	// LastHeartbeat is the last time the agent on this machine said "I'm alive".
	// The server writes it (using the server's own clock), never the agent.
	//
	// "omitzero" means: if no heartbeat has arrived yet (the zero time), leave
	// the field out of the JSON, so a new node does not show a meaningless
	// "0001-01-01T00:00:00Z".
	LastHeartbeat time.Time `json:"lastHeartbeat,omitzero"`
}
