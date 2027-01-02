# MiniOrch

A small, Kubernetes-style orchestrator for GPU jobs and LLM serving, written in Go.

> **Status: early, and growing.** The "board" is built and tested (API server, store, the
> `mo` command), and so are the three workers: the scheduler (gives waiting jobs a node), the
> node agent (registers a machine, sends heartbeats, and runs the jobs given to it) and the
> controller (notices a machine that went silent and takes its jobs back). A job goes from
> `Pending` to `Succeeded` or `Failed` by itself, and **if its machine dies it is rescued and
> finished on another one**. The jobs are **pretend** for now: there is no real container
> yet. See [Status](#status) for exactly what works today.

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
| Agent runs jobs: claims a `Scheduled` job, runs it (a pretend job, for now), and reports `Succeeded` or `Failed`; reports a job it lost as `Failed`; stops a job that was taken away | done |
| Scheduler `mo-scheduler`: gives each `Pending` job a node with enough free GPUs (best fit, highest priority first) | done |
| Version numbers: every job and node has a `version`; a write based on old information is refused with `409` | done (the scheduler, the agent and the controller all use it) |
| Job phase rules: a job may only move along the legal path (`Pending` -> `Scheduled` -> `Running` -> `Succeeded` / `Failed`); anything else is refused with `422` | done (who makes each move is a convention for now) |
| Controller `mo-controller`: marks a node `NotReady` once it has been silent for too long (by the server's own clock), then sends its unfinished jobs back to `Pending` so the scheduler can place them again | done |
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

### Try the agent, the scheduler and the controller

Keep `mo-server` running, then start each of these in its own terminal:

```bash
go run ./cmd/mo-agent --name node-1 --gpus 4      # a machine with 4 GPUs: registers, heartbeats, runs its jobs
go run ./cmd/mo-scheduler                         # looks at the board every 2 seconds
go run ./cmd/mo-controller                        # watches the heartbeats (see "Watch a dead machine get rescued")
```

Create a job and watch it go from start to finish by itself:

```bash
./mo create -f examples/job.json
./mo get jobs            # run it again every second or two
```

```
NAME         IMAGE     GPUS   PRIORITY   PHASE       NODE
train-demo   pytorch   1      10         Pending     -
train-demo   pytorch   1      10         Scheduled   node-1     (the scheduler chose a node)
train-demo   pytorch   1      10         Running     node-1     (the agent claimed it)
train-demo   pytorch   1      10         Succeeded   node-1     (about 5 seconds later)
```

`./mo get job train-demo` shows the version too: it is 4 at the end (created, scheduled,
running, finished). See [Version numbers](#version-numbers).

These programs stop cleanly with Ctrl+C. Order does not matter: the scheduler can start
before the agent, and jobs can be created before any node exists. A job that does not fit
stays `Pending` and is tried again every round.

**The jobs are pretend.** There is no real container to run yet, so the agent pretends: a job
takes `--job-duration` and then ends `Succeeded` or `Failed` by chance. You can steer it:

| Flag | Meaning | Default |
|---|---|---|
| `--job-duration` | how long every pretend job takes | `5s` |
| `--fail-rate` | the chance (0 to 1) that a job fails. `0.5` is a fair coin, `0` always succeeds, `1` always fails | `0.5` |
| `--seed` | make the endings repeatable: the same seed gives the same endings | not set |
| `--job-interval` | how often the agent looks at the board for jobs | `1s` |

```bash
go run ./cmd/mo-agent --name node-1 --gpus 4 --job-duration 10s --fail-rate 0.3 --seed 42
```

A job that fits nowhere simply waits. `examples/big.json` needs 8 GPUs, so while the only
machine is `node-1` (4 GPUs) it stays `Pending`. Start a bigger machine and it is scheduled
and run:

```bash
./mo create -f examples/big.json                      # stays Pending: no node has 8 GPUs
go run ./cmd/mo-agent --name node-big --gpus 8        # a bigger machine: the job is scheduled and run
```

(`examples/node-big.json` is the same 8-GPU machine as a form, for
`./mo create node -f examples/node-big.json`. The scheduler will then give it jobs, but with
no agent on it nothing runs them.)

### Watch a dead machine get rescued

This is the part that used to end with a job stuck for ever. Start the server, then in their
own terminals two machines, the scheduler and the controller:

```bash
go run ./cmd/mo-agent --name node-1 --gpus 4 --job-duration 30s
go run ./cmd/mo-agent --name node-2 --gpus 4 --job-duration 30s
go run ./cmd/mo-scheduler
go run ./cmd/mo-controller
```

Create a job, wait until it is `Running`, then press **Ctrl+C in the terminal of the agent it
is running on** (the machine "dies"). Run `./mo get jobs` and `./mo get nodes` every few
seconds:

```
NAME         IMAGE     GPUS   PRIORITY   PHASE       NODE
train-demo   pytorch   1      10         Running     node-1     the machine dies here
train-demo   pytorch   1      10         Running     node-1     ~20 seconds of silence: node-1 is marked NotReady
train-demo   pytorch   1      10         Pending     -          the controller took the job back
train-demo   pytorch   1      10         Scheduled   node-2     the scheduler chose the other machine
train-demo   pytorch   1      10         Running     node-2     and its agent runs it
train-demo   pytorch   1      10         Succeeded   node-2     rescued
```

`mo get nodes` shows `node-1` as `NotReady` the whole time. Nobody told any program that
`node-1` had died: the controller noticed that its heartbeats stopped, and each program did its
own small job. For a quicker demo use `mo-controller --node-timeout 6s` with agents started
with `--interval 1s`.

All flags: `mo-agent --name --gpus --server --interval --job-interval --job-duration
--fail-rate --seed`, `mo-scheduler --server --interval`, and `mo-controller --server
--interval --node-timeout`.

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
It keeps nothing between rounds. The agent does the same: it claims a job with the version it
read, and reports its result with the version it read, so a result based on old information
is refused. The controller does too: it marks a node with the version it read (so a heartbeat
that arrived a moment earlier is not overwritten), and it sends a job back with the version it
read (so a result the agent has just reported is not overwritten). Heartbeats do not need a
version: the agent is the only writer of that field.

Known limits: the counter is per object and lives in memory, so a deleted and re-created
job starts again at 1, and a restart of `mo-server` forgets all versions. Kubernetes avoids
the first with a unique id per object, and the second by keeping versions in etcd. A
persistent store comes later.

## How it works

```
   mo (CLI) ---------+
   mo-scheduler -----+
   mo-agent ---------+--->  mo-server (front desk)  --->  store (the board)
   mo-controller ----+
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
| `mo-agent` | Runs on each node: registers it, sends heartbeats, and runs the jobs given to it (pretend jobs for now) | kubelet | done |
| `mo-scheduler` | Gives each `Pending` job a node with enough free GPUs | kube-scheduler | done |
| `mo-controller` | Marks silent nodes `NotReady`, puts their jobs back to `Pending` | controller-manager (node controller) | done |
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

### How the agent runs jobs

The agent is split the same way: a **brain** that only decides (`internal/agent`), **hands**
that talk to the server (`cmd/mo-agent`), and a **runner** that does the running
(`internal/runner`). Every `--job-interval` the hands read the board, ask the runner what has
ended, ask the brain what to do, and carry the answers out. The brain goes through three
pages:

| Page | It looks at | Action |
|---|---|---|
| 1. jobs on my node | a job `Scheduled` to me that I am not running | **Claim** it: write `Running` with the version read, and start it only if the server accepts |
| | a job `Running` on me that I know nothing about (I was restarted) and with no result waiting | **Report** it `Failed` |
| 2. results waiting to be reported | the job is still `Running` on my node | **Report** how it ended |
| | anything else (sent back, deleted, moved, already finished) | **Drop** the stale result |
| 3. jobs in my runner | the board says the job is no longer mine | **Stop** it |

Things worth knowing:

- **Claim first, then start.** If the controller took the job away after the agent read the
  board, the server answers `409` and the job is never started.
- **Results are not lost.** A finished job's result stays in a waiting list until the server
  accepts it, and is retried every round. A `409`, `404` or `422` means the job is no longer
  ours (or our request was wrong), so that result is dropped instead of retried for ever.
- **A lost reply is not a second write.** If the server applied a report but the answer never
  arrived, the next round sees the job already `Succeeded` and drops the result.
- **The agent never moves a job back to `Pending`.** If it loses a job it reports `Failed`.
- **Heartbeats are never held up.** The runner only keeps a note of when each pretend job
  ends and never sleeps, so a job that runs for an hour does not delay a heartbeat. The loop
  has two clocks (`--interval` for heartbeats, `--job-interval` for jobs) and one worker.

The runner is a small interface (`Start`, `Stop`, `IsRunning`, `Running`, `Collect`). The
pretend one takes its endings from a function, so tests give it exact endings and the real
agent gives it a coin. A real runner (containers, vLLM) can replace it without changing the
agent's logic. See [`docs/scheduler-agent.svg`](docs/scheduler-agent.svg) and
[`docs/agent-brain.svg`](docs/agent-brain.svg).

### How the controller works

The controller is the manager. It is split like the others: a **brain** that only decides
(`internal/controller`) and **hands** that talk to the server (`cmd/mo-controller`). It keeps
nothing between rounds: every `--interval` it reads the board, asks the brain, and writes.
The brain has two pages:

| Page | It looks at | Action |
|---|---|---|
| 1. silent nodes | a `Ready` node whose last heartbeat is older than `--node-timeout` (or that never sent one) | **MarkNotReady** |
| 2. the jobs of dead nodes | a `Scheduled` or `Running` job whose node is `NotReady`, or is not on the board at all | **SendBack**: the job goes to `Pending`, with no node |

`Pending`, `Succeeded` and `Failed` jobs are never touched. `MarkNotReady` only stops the
scheduler from giving the node **new** jobs; `SendBack` takes the jobs it **already holds** away.
A job goes back to `Pending` (not `Failed`) because the machine failed, not the job.

Things worth knowing:

- **A job waits one round.** Page 2 acts only on nodes the board already says are `NotReady`,
  never on one marked in the same round. The scheduler must never see a dead node that still
  looks `Ready`, and if the mark is refused (a heartbeat arrived at the last second, so `409`),
  the node stays `Ready` and its jobs stay where they are.
- **It uses the server's clock.** The server stamps each heartbeat with its own clock, so the
  controller takes "now" from the server's `Date` header (and falls back to its own clock if
  the header is missing). A machine with a wrong clock can therefore not make a node look dead.
- **Jobs are read before nodes.** A machine can register and be given a job a moment later.
  Reading the nodes second means a node a job points at was already there, so a brand new
  machine never looks deleted.
- **If a read fails, it does nothing that round.** Carrying on with an empty list would make
  every node look deleted and send every job back.
- **Versions everywhere.** Each write carries the version it read. A `409` is a warning and
  the next round decides again; a `422` is a bug and is never retried.
- **A node that starts waving again is `Ready` again by itself**: the server does that on every
  heartbeat, so the controller has nothing to undo. The agent on it stops any job that is no
  longer its own.

Known limits: a machine that is cut off from the network but still alive looks dead, so its job
may run on two machines for a while (the versions keep the two results from clashing; this is
the same in Kubernetes). The controller takes jobs back as soon as the node is marked; Kubernetes
waits about five minutes first. `--node-timeout` should be several times the agent's
`--interval`, or healthy nodes will look dead. See [`docs/controller.svg`](docs/controller.svg).

Diagrams are in [`docs/`](docs). Open them in a browser or the VS Code preview; they follow
your light or dark theme.

| Diagram | What it shows |
|---|---|
| [`architecture.svg`](docs/architecture.svg) | who talks to whom (everything shown is built) |
| [`scheduler-agent.svg`](docs/scheduler-agent.svg) | inside the scheduler and the agent: the brain that decides, the hands that talk to the server, the runner and the waiting results |
| [`agent-brain.svg`](docs/agent-brain.svg) | the agent's three-page checklist (`Decide`), with a worked example |
| [`controller.svg`](docs/controller.svg) | inside the controller: its two pages, its two safety rules, and a rescue round by round |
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
  `409` on a stale version, `422` on a move the phase rules refuse), the `mo` CLI, the
  scheduler's decisions, and the scheduler program (including a job that changes between its
  read and its write). Most of these start a real throwaway server.
- The agent is tested in layers: the pretend runner (with a fake clock, so a 60-second job
  takes no time), the brain (a table of situations, plus stories played in a small simulated
  world), and the hands against a real throwaway server (a refused claim, a result kept while
  the server is down, a lost reply, a restart, the controller taking a job away, and the
  heartbeat still flowing while a one-hour job runs).
- The controller is tested the same way: its brain with tables of situations (the edges of the
  timeout, a node that never heartbeated, deleted nodes) and stories in a simulated world (a
  node dies and its job is rescued by the scheduler, a heartbeat at the last second, the same
  action arriving twice); and its program against a real throwaway server (each reply, a
  failed read that must do nothing, the jobs read before the nodes, and a server whose clock
  disagrees with ours).
- Tests are checked by breaking the code on purpose and confirming a test fails.
- `make smoke` sends real HTTP requests to a running server and cleans up after itself. It
  also checks the job phase rules (an illegal move gets `422`), version numbers (a stale
  write gets `409`), and builds and starts the real programs: the `mo-scheduler` must place
  a job; real `mo-agent`s must take a job to `Succeeded` or `Failed` by themselves (and report
  a job they lost as `Failed`); the scheduler and an agent together must take a job from
  `Pending` all the way to `Succeeded`; and finally **two agents, a scheduler and a
  controller**: a job starts running on one agent, that agent is killed, and the job must be
  rescued and finished by the other one. It skips those parts if the board already holds
  `Pending` jobs of your own (and the controller part also if it holds any node of yours), so it
  never moves them. It takes one to two minutes, depending on the machine.

## Project layout

```
cmd/
  mo/            the CLI
  mo-server/     the API server
  mo-agent/      runs on each machine: registers it, sends heartbeats, runs its jobs
                 (main.go: settings and the loop; jobs.go: the calls to the server;
                 work.go: carrying out the brain's actions)
  mo-scheduler/  gives waiting jobs a node
  mo-controller/ marks silent machines NotReady and sends their jobs back
                 (main.go: settings and the loop; server.go: the calls to the server;
                 round.go: one round)
  demo/, race/   small throwaway programs used while learning
internal/
  api/           the Job and Node types (each with a version)
  store/         the in-memory board, the version check and the phase rules
  server/        the HTTP routes, validation, 409 and 422 replies
  scheduler/     the scheduling decisions (pure logic, no network)
  agent/         the agent's decisions: claim, report, stop, drop (pure logic, no network)
  runner/        the pretend job runner: timers, and where the endings come from
  controller/    the controller's decisions: mark a node NotReady, send a job back (pure logic)
examples/        sample forms (job.json, node.json; big.json and node-big.json are an 8-GPU
                 job and machine for the "does not fit" demo; bad.json is an invalid one)
docs/            diagrams
scripts/         smoke.ps1, the end-to-end check
```

Planned additions: packages for the router and autoscaler.

## Roadmap

### Core
- [x] Declarative API: create, get, list, delete jobs and nodes (JSON forms)
- [x] Status updates through the API, with allowed phases
- [x] Node last-seen time, and a heartbeat route (the server's clock writes it)
- [x] A node agent that registers and sends heartbeats
- [x] Scheduler with GPU tracking (GPUs can be fake for testing)
- [x] Agent runs jobs and reports `Running` / `Succeeded` / `Failed` (pretend jobs for now)
- [ ] A real runner (containers, then vLLM) in place of the pretend one
- [x] Controller: silent node becomes `NotReady`, its jobs go back to `Pending`
- [ ] A delay before a dead node's jobs are taken back (Kubernetes waits about five minutes), so a short network glitch does not move jobs
- [ ] Persistent store (bbolt or SQLite)
- [ ] Watch (components are notified of changes instead of polling)
- [x] Version numbers to catch two writers changing the same object (`409` on a stale write; the scheduler uses it)
- [x] The agent sends versions too (its claim and its result)
- [x] The controller sends versions too (its mark and its send-back)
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