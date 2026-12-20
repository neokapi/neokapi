---
title: Queues, workers and runtimes
description: Where the Bowrain binaries connect the queue, durable jobs, agent pool and function runner.
---

# Queues, workers and runtimes

Architecture: [Background execution](/developer/architecture/execution).

## Delivery and recovery {#jobs}

From `bowrain/`, start in `cmd/bowrain-worker/main.go`. It builds separate
queues for translation, extraction and context scans. `jobs/queue_sqs.go`
defines the queue names, including `brand-scan-jobs` for context scans.
An in-process channel queue cannot carry a job between two processes.
Use the shared broker to exercise the server and worker together.

`jobs.Queue.Dequeue` returns the job ID and acknowledgement and retry
functions. `jobs.DelayedQueue` is optional. Without it, a deferred message
can return immediately. Check the job row as well as the queue when
diagnosing a stalled run.

- `jobs/worker.go` holds the translation worker's attempt and deferral
  budgets. A heartbeat refreshes a live job. A translation chunk is the
  unit of saved progress and resumption.
- `jobs/sweeper.go` handles stale jobs. Inspect the worker's last update
  before treating a long provider call as abandoned.
- `jobs/fair_share.go` compares running AI jobs across workspaces. A held
  claim leaves attempts and deferrals unchanged. The worker sends a new
  message for later delivery. Concurrent claims make this a soft limit.
- `airate/limiter.go` paces every model call per provider key, in the
  worker and the server alike, so a person's request and a job's chunk on
  one key share its limits. The limiter alone waits out a 429: the
  providers it builds return one at once. A call refused every time ends
  after `maxThrottleRetries` sends, with at most `maxThrottleBackoff`
  between two of them. Check
  [accounting](/developer/workspace-access#accounting) separately.

## Function runner {#functions}

`proto/functionrunner/v1/runner.proto` defines invocation inputs, module
identity, limits and results. `functionrunner/client.go` defines `Invoker`.
The HTTP client can send a digest first and supply module bytes on a cache
miss. `functionrunner/lambda.go` carries the invocation through AWS Lambda.
The runner uses the framework's `core/function` runtime. Blob transfers
belong to the host in `functionrunner/blobs.go`.

Over HTTP every invoke carries the bearer token
`BOWRAIN_FUNCTIONS_RUNNER_TOKEN`. To rotate it without refused invokes, start
the runner with the new token there and the old one in
`BOWRAIN_FUNCTIONS_RUNNER_TOKEN_PREVIOUS`, move the server and worker to the
new token, then clear the previous one.

Trace the executable wiring before assuming a job ran a function. Both
`cmd/bowrain-server/main.go` and `cmd/bowrain-worker/main.go` start the
probe from `ProbeFromEnv`. A healthy probe reports availability. The
ordinary job path does not invoke a module just because the probe is on.

## Agent and tool requests {#agents}

`server/server.go` creates `service.AgentService` when an agent store is
available. The Docker setting selects a direct container pool. An empty
runtime selects mock mode. The queued agent worker in `jobs/agent_worker.go`
is separate from the translation, extraction and context scan loops.
Do not infer an active agent worker from the presence of that package.

`core/agent` defines conversation records. `service/agent_gateway.go`
streams the gateway response. For a remote MCP request, follow the
workspace and project checks in `server/mcp/server.go` and
`server/mcp/authz_project.go`. Tool policy in `server/mcp/tool_policy.go`
distinguishes allow, deny and approval. A write still passes through its
domain service.
