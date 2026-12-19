# MiniOrch

A small, Kubernetes-style orchestrator for GPU jobs and LLM serving, written in Go.

> **Status: early, and growing.** The "board" is built and tested: the API server, the
> store, and the `mo` command for jobs and nodes. The workers that act on the board (agent,
> scheduler, controller) are next. See [Status](#status) for exactly what works today.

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
| Agent (registers a node, sends heartbeats) | next |
| Scheduler, job running, controller | planned |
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
NAME         IMAGE     GPUS   PRIORITY   PHASE
train-demo   pytorch   1      10         Pending

$ mo get nodes
NAME     GPUS   STATUS
node-1   4      Ready
```

`mo` is a snapshot of the code when you built it. After changing `cmd/mo`, build it again.

### The forms

A job (`examples/job.json`):

```json
{ "name": "train-demo", "spec": { "image": "pytorch", "gpus": 1, "priority": 10 } }
```

A node (`examples/node.json`):

```json
{ "name": "node-1", "spec": { "gpus": 4 } }
```

You write the `spec` (what you want). You never write the `status`: the system does, and
any status you send when creating something is ignored.

## HTTP API

| Method and path | What it does | Replies |
|---|---|---|
| `GET /healthz` | Is the server alive? | 200 |
| `POST /jobs` | Create a job (status becomes `Pending`) | 201, 400, 409 |
| `GET /jobs` | List jobs, sorted by name | 200 |
| `GET /jobs/{name}` | Get one job | 200, 404 |
| `DELETE /jobs/{name}` | Delete a job | 204, 404 |
| `PUT /jobs/{name}/status` | Replace a job's status (spec is untouched) | 200, 400, 404 |
| `POST /nodes` | Register a node (status becomes `Ready`, last-seen time is stamped) | 201, 400, 409 |
| `GET /nodes` | List nodes, sorted by name | 200 |
| `GET /nodes/{name}` | Get one node | 200, 404 |
| `DELETE /nodes/{name}` | Delete a node | 204, 404 |
| `PUT /nodes/{name}/status` | Replace a node's phase (spec and last-seen time are untouched) | 200, 400, 404 |
| `POST /nodes/{name}/heartbeat` | The agent's "I'm alive": the server stamps its own clock and marks the node `Ready` | 200, 404 |

Allowed job phases: `Pending`, `Scheduled`, `Running`, `Succeeded`, `Failed`.
Allowed node phases: `Ready`, `NotReady`. Anything else is rejected with 400 and changes
nothing. Errors reply as `{"error": "..."}`.

## How it works

```
   mo (CLI) ---------+
   scheduler --------+--->  mo-server (front desk)  --->  store (the board)
   agent ------------+
   controller -------+
```

Everyone talks only to the front desk. Workers never talk to each other: they read and
write the board, and what they find there tells them what to do next. This is the same idea
as Kubernetes.

Two rules the design follows:

- **Spec vs status.** The user writes the spec (what is wanted). The system writes the
  status (what is true). The control loop compares the two.
- **One owner per field.** For example, only a heartbeat may write a node's last-seen time,
  so marking a node `NotReady` never erases the evidence of when it was last seen.

| Component | Job | Kubernetes equivalent | State |
|---|---|---|---|
| `mo` | Command-line client | kubectl | done |
| `mo-server` | API, validation | kube-apiserver | done |
| store | Single source of truth | etcd | done (in memory) |
| `mo-agent` | Runs on each node: registers it, sends heartbeats, runs jobs | kubelet | next |
| scheduler | Gives each `Pending` job a node with enough free GPUs | kube-scheduler | planned |
| controller | Marks silent nodes `NotReady`, puts their jobs back to `Pending` | controller-manager | planned |
| router, autoscaler | Model serving | Service / HPA | planned |

Diagrams are in [`docs/`](docs): [`architecture.svg`](docs/architecture.svg) (who talks to
whom), [`job-lifecycle.svg`](docs/job-lifecycle.svg) (a job from `Pending` to done) and
[`ingress.svg`](docs/ingress.svg) (a Kubernetes Ingress explainer, relevant to the later
serving phase).

## Testing

```bash
make check    # gofmt check, go vet, build, and all tests: run this before every commit
make test-v   # all tests, no cache, every test name printed
make smoke    # live end-to-end checks with curl (start mo-server first; Windows/PowerShell)
```

- Unit tests cover the store (including many goroutines at once), the HTTP routes, and the
  `mo` CLI (each CLI test starts a real throwaway server).
- Tests are checked by breaking the code on purpose and confirming a test fails.
- `make smoke` sends real HTTP requests to a running server and cleans up after itself.

## Project layout

```
cmd/
  mo/            the CLI
  mo-server/     the API server
  demo/, race/   small throwaway programs used while learning
internal/
  api/           the Job and Node types
  store/         the in-memory board
  server/        the HTTP routes and validation
examples/        sample forms (job.json, node.json, bad.json is an invalid one)
docs/            diagrams
scripts/         smoke.ps1, the end-to-end check
```

Planned additions: `cmd/mo-agent`, and `internal/` packages for the scheduler, controller,
router and autoscaler.

## Roadmap

### Core
- [x] Declarative API: create, get, list, delete jobs and nodes (JSON forms)
- [x] Status updates through the API, with allowed phases
- [x] Node last-seen time, and a heartbeat route (the server's clock writes it)
- [ ] A node agent that registers and sends heartbeats
- [ ] Scheduler with GPU tracking (GPUs can be fake for testing)
- [ ] Agent runs jobs and reports `Running` / `Succeeded` / `Failed`
- [ ] Controller: silent node becomes `NotReady`, its jobs go back to `Pending`
- [ ] Persistent store (bbolt or SQLite)
- [ ] Watch (components are notified of changes instead of polling)
- [ ] Version numbers to catch two writers changing the same object

### Batch (Slurm / AX style)
- [ ] Job queue: jobs wait when GPUs are full
- [ ] Priorities and fair ordering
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