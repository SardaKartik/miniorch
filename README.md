# MiniOrch

A small, Kubernetes-style orchestrator for GPU jobs and LLM serving, written in Go.

> **Status: early, and growing.** The "board" is built and tested (API server, store, the
> `mo` command), and so are two workers: the node agent (registers a machine and sends
> heartbeats) and the scheduler (gives waiting jobs a node). Running jobs and the controller
> are next. See [Status](#status) for exactly what works today.

## What it is

You describe what you want (a job, a machine). MiniOrch keeps it on a shared board. Small
programs read the board and make reality match it: find a machine with enough free GPUs,
run the job there, watch it, and fix it if something breaks.

It aims to handle two kinds of workloads:

- **Jobs**: run to completion (training, batch, scripts).
- **Model servers**: long-running vLLM services with a router and autoscaling.

## Why

- Understand how Kubernetes, Slurm and Google AX work by building the core of them.
- Learn how GPU scheduling and LLM serving (vLLM, llm-d) fit on top.
- Have a real project to grow and a base for contributing to those open source projects.

## Status

| Part | State |
|---|---|
| API types (`Job`, `Node`) with spec (wanted) and status (actual) | done |
| In-memory store: create, get, list, delete, update status | done |
| HTTP API server with validation and correct status codes | done |
| `mo` CLI: get, create, delete for jobs and nodes, table output | done |
| Node last-seen time, set at registration and by each heartbeat | done |
| Heartbeat route (`POST /nodes/{name}/heartbeat`) | done |
| Agent `mo-agent`: registers a node, sends heartbeats, retries until the server is up, re-registers if the server forgets it | done |
| Scheduler `mo-scheduler`: gives each `Pending` job a node with enough free GPUs (best fit, highest priority first) | done |
| Version numbers: every job and node has a `version`; a write based on old information is refused with `409` | done (the scheduler uses it; the agent will when it runs jobs) |
| Job phase rules: a job may only move along the legal path (`Pending` -> `Scheduled` -> `Running` -> `Succeeded` / `Failed`); anything else is refused with `422` | done (who makes each move is a convention for now) |
| Agent runs the jobs given to it and reports `Running` / `Succeeded` / `Failed` | next |
| Controller (silent node becomes `NotReady`, its jobs go back to `Pending`) | planned |
| Persistent store, watch, job queue and priorities | planned |
| Model serving (vLLM router, autoscaler) | planned |

Data is kept in memory, so it is lost when `mo-server` stops. A real database comes later.

## Quick start

You need Go installed. From the repo root:

```bash
# Terminal 1: start the API server (listens on :8000)
go run ./cmd/mo-server

# Terminal 2: build the CLI and use it
go build -o mo.exe ./cmd/mo        # on Linux/macOS: go build -o mo ./cmd/mo

./mo create -f examples/job.json
./mo create node -f examples/node.json
./mo get jobs
./mo get nodes
./mo get job train-demo
./mo delete job train-demo
./mo delete node node-1
```

Example output:

```
$ mo get jobs
NAME         IMAGE     GPUS   PRIORITY   PHASE       NODE
train-demo   pytorch   1      10         Scheduled   node-1
big-job      pytorch   8      1          Pending     -

$ mo get nodes
NAME     GPUS   STATUS
node-1   4      Ready
```

`mo` is a snapshot of the code when you built it. After changing `cmd/mo`, build it again.

### Try the agent and the scheduler

Keep `mo-server` running, then start each of these in its own terminal:

```bash
go run ./cmd/mo-agent --name node-1 --gpus 4      # a machine with 4 GPUs: registers, then heartbeats
go run ./cmd/mo-scheduler                         # looks at the board every 2 seconds
```

Create some jobs and watch them get a node:

```bash
./mo create -f examples/job.json
./mo get job train-demo
# {"name":"train-demo", ... "status":{"phase":"Scheduled","node":"node-1"},"version":2}
```

The `version` went from 1 to 2 because the scheduler changed the job (see
[Version numbers](#version-numbers)).

Both programs stop cleanly with Ctrl+C. Order does not matter: the scheduler can start
before the agent, and jobs can be created before any node exists. A job that does not fit
stays `Pending` and is tried again every round. Flags: `mo-agent --name --gpus --server
--interval`, `mo-scheduler --server --interval`.

### The forms

A job (`examples/job.json`):

```json
{ "name": "train-demo", "spec": { "image": "pytorch", "gpus": 1, "priority": 10 } }
```

A node (`examples/node.json`):

```json
{ "name": "node-1", "spec": { "gpus": 4 } }
```

You write the `spec` (what you want). You never write the `status` or the `version`: the
system does, and any status or version you send when creating something is ignored (a new
job or node always starts at version 1).

## HTTP API

| Method and path | What it does | Replies |
|---|---|---|
| `GET /healthz` | Is the server alive? | 200 |
| `POST /jobs` | Create a job (status becomes `Pending`) | 201, 400, 409 |
| `GET /jobs` | List jobs, sorted by name | 200 |
| `GET /jobs/{name}` | Get one job | 200, 404 |
| `DELETE /jobs/{name}` | Delete a job | 204, 404 |
| `PUT /jobs/{name}/status` | Replace a job's status (spec is untouched). The change must follow the [job phase rules](#job-phases). Optional `version` in the body: refused if the job changed since you read it | 200, 400, 404, 409, 422 |
| `POST /nodes` | Register a node (status becomes `Ready`, last-seen time is stamped) | 201, 400, 409 |
| `GET /nodes` | List nodes, sorted by name | 200 |
| `GET /nodes/{name}` | Get one node | 200, 404 |
| `DELETE /nodes/{name}` | Delete a node | 204, 404 |
| `PUT /nodes/{name}/status` | Replace a node's phase (spec and last-seen time are untouched). Optional `version`, same rule as for jobs | 200, 400, 404, 409 |
| `POST /nodes/{name}/heartbeat` | The agent's "I'm alive": the server stamps its own clock and marks the node `Ready` | 200, 404 |

Allowed job phases: `Pending`, `Scheduled`, `Running`, `Succeeded`, `Failed`.
Allowed node phases: `Ready`, `NotReady`. Anything else is rejected with 400 and changes
nothing. Errors reply as `{"error": "..."}`. A status update with a negative or non-number
`version` is also a 400. `409` on `POST` means the name already exists; `409` on a status
update means the version is out of date (the message tells you which). `422` means the
request is well-formed but the job's life does not allow it (see below).

## Job phases

A job moves through its life in one direction. The server refuses any other move.

```
            scheduler            agent               agent
  Pending ───────────> Scheduled ───────> Running ───────> Succeeded  (end)
     ▲                    │                  │  └───────> Failed     (end)
     │   controller       │                  │
     └────────────────────┴──────────────────┘
        (the node died, so the job goes back to waiting)
```

| From | May go to | Who makes the move |
|---|---|---|
| `Pending` | `Scheduled` | the scheduler (it picks a node) |
| `Scheduled` | `Running` | the agent on that node |
| `Scheduled` | `Pending` | the controller (the node died before the start) |
| `Running` | `Succeeded` or `Failed` | the agent |
| `Running` | `Pending` | the controller (the node died while running) |
| `Succeeded`, `Failed` | nothing: they are the end | |

- **Staying in the same phase is allowed** (`Running` -> `Running`). It makes a repeated
  write, such as a retry, harmless. It still counts as a change, so the version goes up.
- **The node name:** `Scheduled`, `Running`, `Succeeded` and `Failed` must name their node;
  `Pending` must not (it has none yet). Because a status update replaces the whole status,
  sending `{"phase": "Pending"}` is enough to clear the old node.
- **Refused moves reply `422`** with the reason, for example
  `{"error": "invalid phase change: a Succeeded job cannot become Running"}`, and change
  nothing, not even the version.
- **The agent never moves a job back to `Pending`.** If it cannot run a job it reports
  `Failed`. Only the controller, which can see that a node went silent, sends a job back.
- Nodes have no such rules: `Ready` and `NotReady` can change both ways (a heartbeat brings a
  `NotReady` node back).

How the three answers differ, because callers react to them differently:

| Reply | Meaning | What a worker does |
|---|---|---|
| `400` | the request is nonsense (broken JSON, a phase word that does not exist) | fix the bug |
| `409` | out of date: the job changed since it was read | read again and decide again |
| `422` | not allowed in the job's current state | never retry the same move |

The order of the checks is: valid phase word (400), job exists (404), version still current
(409), then the move itself (422). A stale writer is told to read again before its move is
judged.

Known limits: the server does not know who is calling, so "only the scheduler may do
`Pending` -> `Scheduled`" is how the programs behave, not something enforced yet. A
`Scheduled` job could also be given a different node by a second write. A `Failed` job is
not retried: a retry limit (like a Kubernetes Job's `backoffLimit`) is a later feature, and
would add a controller-only move `Failed` -> `Pending`.

## Version numbers

Several workers write to the same board, and each one reads, thinks, then writes. While it
thinks, someone else may change the same job. A version number stops the late writer from
silently overwriting the change.

- Every job and node has a `version`. It is **1** when created and goes **up by 1 on every
  change** (a status update, or a node's heartbeat). Only the store writes it.
- A status update may carry the version the caller last read:

  ```
  PUT /jobs/train-demo/status
  {"phase": "Scheduled", "node": "node-1", "version": 1}
  ```

- If the job is still at that version, the change is made and the version goes up. If not,
  the server replies `409` and changes **nothing**. The caller reads the job again and
  decides again.
- The check and the change happen in one step under the store's lock, so nobody can slip in
  between them.
- `version` is optional. Leaving it out (or sending `0`) means "do not check", which is
  what a person with `curl` or an old caller wants. Real versions start at 1, so `0` can
  never be a real one. It adds no protection: it just lets callers that do not know about
  versions keep working.
- A version counts changes, it is not a stage of life. A job can go `Pending` -> `Scheduled`
  -> `Pending` and look the same as before, but its version has moved on, so a stale writer
  is still caught.

Who uses it: the scheduler reads each job's version from `GET /jobs`, sends it back when it
assigns the job, and on a `409` skips that job with a warning and tries again next round.
It keeps nothing between rounds. The agent will do the same when it starts running jobs.
Heartbeats do not need a version: the agent is the only writer of that field.

Known limits: the counter is per object and lives in memory, so a deleted and re-created
job starts again at 1, and a restart of `mo-server` forgets all versions. Kubernetes avoids
the first with a unique id per object, and the second by keeping versions in etcd. A
persistent store comes later.

## How it works

```
   mo (CLI) ---------+
   mo-scheduler -----+
   mo-agent ---------+--->  mo-server (front desk)  --->  store (the board)
   controller -------+      (controller: planned)
```

Everyone talks only to the front desk. Workers never talk to each other: they read and
write the board, and what they find there tells them what to do next. This is the same idea
as Kubernetes.

Three rules the design follows:

- **Spec vs status.** The user writes the spec (what is wanted). The system writes the
  status (what is true). The control loop compares the two.
- **One owner per field.** For example, only a heartbeat may write a node's last-seen time,
  so marking a node `NotReady` never erases the evidence of when it was last seen. Phase
  changes follow the same idea: each move has one natural owner (see
  [Job phases](#job-phases)).
- **Write back what you read.** A worker sends the version it read, so a write based on old
  information is refused (see [Version numbers](#version-numbers)).

| Component | Job | Kubernetes equivalent | State |
|---|---|---|---|
| `mo` | Command-line client | kubectl | done |
| `mo-server` | API, validation | kube-apiserver | done |
| store | Single source of truth | etcd | done (in memory) |
| `mo-agent` | Runs on each node: registers it and sends heartbeats (running jobs comes next) | kubelet | done, except running jobs |
| `mo-scheduler` | Gives each `Pending` job a node with enough free GPUs | kube-scheduler | done |
| controller | Marks silent nodes `NotReady`, puts their jobs back to `Pending` | controller-manager | planned |
| router, autoscaler | Model serving | Service / HPA | planned |

### How the scheduler decides

It is stateless: every round it reads the whole board and works everything out again.

1. For each `Ready` node: free GPUs = its GPUs minus the GPUs of jobs `Scheduled` or
   `Running` on it. Nodes that are not `Ready` are never used.
2. Take the `Pending` jobs that have no node, highest priority first (ties by name).
3. Give each job the node that would be left with the fewest free GPUs ("best fit"), so big
   empty nodes stay free for big jobs. A job lives on exactly one node.
4. A job that fits nowhere is skipped and stays `Pending`.

Each decision also carries the version of the job it was based on. When the scheduler writes
it, a `409` means the job changed after the scheduler read it, so that job is skipped with a
warning (not an error) and decided again next round.

The decision logic is a plain function (`internal/scheduler`) with no network code. The
`mo-scheduler` program is the thin part that reads the board and writes the answers back.

Diagrams are in [`docs/`](docs). Open them in a browser or the VS Code preview; they follow
your light or dark theme.

| Diagram | What it shows |
|---|---|
| [`architecture.svg`](docs/architecture.svg) | who talks to whom, what is built and what is still to build |
| [`scheduler-agent.svg`](docs/scheduler-agent.svg) | inside the scheduler and the agent: the brain that decides, the hands that talk to the server, the runner and the waiting results |
| [`agent-brain.svg`](docs/agent-brain.svg) | the agent's three-page checklist (`Decide`), with a worked example |
| [`job-phases.svg`](docs/job-phases.svg) | the allowed phase moves, who makes each one, and what is refused with `422` |
| [`versions.svg`](docs/versions.svg) | how a stale write is refused (`409`), and what each reply code means |
| [`job-lifecycle.svg`](docs/job-lifecycle.svg) | the life of one job as the board changes, including a node dying |
| [`ingress.svg`](docs/ingress.svg) | a Kubernetes Ingress explainer, relevant to the later serving phase |

## Testing

```bash
make check    # gofmt check, go vet, build, and all tests: run this before every commit
make test-v   # all tests, no cache, every test name printed
make smoke    # live end-to-end checks with curl (start mo-server first; Windows/PowerShell)
```

- Unit tests cover the store (including many goroutines at once, and 50 writers racing to
  change the same job with the same version: exactly one wins), the HTTP routes (including
  `409` on a stale version, `422` on a move the phase rules refuse), the `mo` CLI, the agent, the scheduler's decisions, and the
  scheduler program (including a job that changes between its read and its write). Most of
  these start a real throwaway server.
- Tests are checked by breaking the code on purpose and confirming a test fails.
- `make smoke` sends real HTTP requests to a running server and cleans up after itself. It
  also checks the job phase rules (an illegal move gets `422`), version numbers (a stale
  write gets `409`) and builds and starts the real
  `mo-scheduler` for a few seconds to see it place a job. It skips the scheduler part if
  the board already holds `Pending` jobs of your own, so it never moves them.

## Project layout

```
cmd/
  mo/            the CLI
  mo-server/     the API server
  mo-agent/      runs on each machine: registers it, sends heartbeats
  mo-scheduler/  gives waiting jobs a node
  demo/, race/   small throwaway programs used while learning
internal/
  api/           the Job and Node types (each with a version)
  store/         the in-memory board, and the version check
  server/        the HTTP routes, validation and 409 replies
  scheduler/     the scheduling decisions (pure logic, no network)
examples/        sample forms (job.json, node.json, bad.json is an invalid one)
docs/            diagrams
scripts/         smoke.ps1, the end-to-end check
```

Planned additions: a controller, and packages for the router and autoscaler.

## Roadmap

### Core
- [x] Declarative API: create, get, list, delete jobs and nodes (JSON forms)
- [x] Status updates through the API, with allowed phases
- [x] Node last-seen time, and a heartbeat route (the server's clock writes it)
- [x] A node agent that registers and sends heartbeats
- [x] Scheduler with GPU tracking (GPUs can be fake for testing)
- [ ] Agent runs jobs and reports `Running` / `Succeeded` / `Failed`
- [ ] Controller: silent node becomes `NotReady`, its jobs go back to `Pending`
- [ ] Persistent store (bbolt or SQLite)
- [ ] Watch (components are notified of changes instead of polling)
- [x] Version numbers to catch two writers changing the same object (`409` on a stale write; the scheduler uses it)
- [ ] The agent and controller send versions too (when they start changing jobs)
- [x] Rules for which phase changes are allowed (`422` on an illegal move)
- [ ] Enforce WHO may make each move (the server must first know who is calling)
- [ ] Retry a `Failed` job a limited number of times, like a Kubernetes Job's `backoffLimit`

### Batch (Slurm / AX style)
- [x] Job queue: jobs wait when GPUs are full (they stay `Pending` and are retried)
- [x] Priorities: higher priority gets GPUs first (no preemption yet; fair ordering later)
- [ ] Multi-piece (gang) jobs that need several nodes at once
- [ ] Suspend and resume a job
- [ ] Custom resource types

### Model serving (vLLM)
- [ ] `ModelServer` resource: run vLLM with N replicas
- [ ] Router that skips unhealthy replicas
- [ ] Cache-aware routing: same prompt prefix goes to the same replica
- [ ] Autoscaler driven by queue length or latency
- [ ] Metrics endpoint for Prometheus

## Compared with real projects

| Project | Relationship |
|---|---|
| Kubernetes / k3s | The model for the architecture. MiniOrch is a much smaller version. |
| google/ax | Inspiration for the declarative API, suspend/resume and the Task/Workspace idea. |
| Slurm | Inspiration for queues, priorities and GPU resources. |
| vLLM, production-stack, llm-d | What the serving part sits on and is compared with. |

## Non-goals

- Not production ready and not a Kubernetes replacement.
- No multi-tenant security or full networking layer.
- No high-availability store at first. Raft may be explored later.
- The server address is fixed at `http://localhost:8000` for now.

## License

TBD