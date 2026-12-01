# MiniOrch

A small, Kubernetes-style orchestrator for GPU jobs and LLM serving, written in Go.

> Status: planning. Nothing is built yet. This README describes what the project will do.

## What it is

You describe what you want in a YAML file. MiniOrch finds a machine with enough free
GPUs, runs it there, watches it, and fixes it if something breaks.

It has two kinds of workloads:

- **Jobs**: run to completion (training, batch, scripts).
- **Model servers**: long-running vLLM services with a router and autoscaling.

```yaml
apiVersion: miniorch.io/v1
kind: Job
metadata:
  name: train-demo
spec:
  image: my-org/trainer:latest
  resources:
    gpus: 1
  priority: 10
```

```bash
mo apply -f job.yaml
mo get jobs
mo describe job train-demo
mo suspend job train-demo
mo resume job train-demo
```

## Why

- Understand how Kubernetes, Slurm and Google AX work by building the core of them.
- Learn how GPU scheduling and LLM serving (vLLM, llm-d) fit on top.
- Have a real project to grow and a base for contributing to those open source projects.

## Architecture

```
            mo (CLI)
               |
               v
        +--------------+        +-----------+
        |  mo-server   | <----> |   store   |
        |  (API)       |        | (SQLite)  |
        +--------------+        +-----------+
          ^     ^     ^
          |     |     |  watch / events
   +------+  +--+---+ +--------+
   |         |      |          |
scheduler  controller  router  autoscaler
   |         |
   v         v
+---------+ +---------+
| mo-agent| | mo-agent|   one per node, runs containers
| node A  | | node B  |   and reports GPU usage and health
+---------+ +---------+
```

| Component | Job | Kubernetes equivalent |
|---|---|---|
| `mo` | Command-line client | kubectl |
| `mo-server` | API, validation, saves desired state | kube-apiserver |
| store | Single source of truth | etcd |
| scheduler | Picks a node with enough free GPUs | kube-scheduler |
| controller | Compares desired vs actual state and fixes it | controller-manager |
| `mo-agent` | Runs containers on a node, reports status | kubelet |
| router | Spreads model requests across replicas | Service / llm-d router |
| autoscaler | Adds or removes replicas from load | HPA / KEDA |

## Features

### Core
- [ ] Declarative API: create, get, list, delete resources from YAML
- [ ] Store with watch (components are notified of changes)
- [ ] Node agent that runs Docker containers
- [ ] Scheduler with GPU, CPU and memory tracking (GPUs can be fake for testing)
- [ ] Controller loop that keeps actual state equal to desired state
- [ ] Health checks and automatic rescheduling when a node dies
- [ ] Status and conditions on every resource (`Pending`, `Running`, `Ready`, `Failed`)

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

## Planned layout

```
cmd/
  mo/            CLI
  mo-server/     API server
  mo-agent/      node agent
internal/
  api/           resource types and validation
  store/         storage and watch
  scheduler/     node selection
  controller/    reconcile loops
  agent/         container runtime handling
  router/        model request routing
  autoscaler/    scaling logic
examples/        sample YAML files
docs/            design notes
```

## How it will be tested

- Run locally with Docker containers acting as nodes. No real GPU is needed.
- Fake GPU counts to test scheduling.
- Tiny models, or a mock server that imitates the vLLM API, for the serving parts.
- A real GPU for a final check once things work.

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

## Build and run

Not available yet. Planned:

```bash
make build
./bin/mo-server &
./bin/mo-agent --node nodeA &
./bin/mo apply -f examples/job.yaml
```

## License

TBD