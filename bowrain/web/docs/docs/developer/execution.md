---
title: Queues, workers and runtimes
description: Where the Bowrain binaries connect the queue, durable jobs and function runner.
---

# Queues, workers and runtimes

Architecture: [Background execution](/developer/architecture/execution).

## Delivery and recovery {#jobs}

From `bowrain/`, start in `cmd/bowrain-worker/main.go`. It builds separate
queues for translation, extraction and context scans. `jobs/queue_sqs.go`
defines the queue names, including `brand-scan-jobs` for context scans.
An in-process channel queue cannot pass a job between two processes. Use
the shared broker to exercise the server and worker together.

`jobs.Queue.Dequeue` returns the job ID and acknowledgement and retry
functions. `jobs.DelayedQueue` is optional. Without it, a deferred message
can return immediately. Check the job row as well as the queue when
diagnosing a stalled run.

- `jobs/worker.go` defines the translation worker's attempt and deferral
  budgets. A heartbeat refreshes a live job. A translation chunk is the
  unit of saved progress and resumption.
- `jobs/surroundings.go` gives the drafting step the blocks of the file, so that a
  request shows the blocks beside those it translates. The job reads the file in its
  order, and leaves out a block whose source waits for review. A translation is
  shown when it belongs to the present source and nobody rejected it. For one block,
  as with a new draft or an AI rewrite, two reads fetch the blocks before and after it.
  Before each chunk, the job reads the sources again (`currentChunk`). A block that a
  push changed or removed is not sent, to translate or beside another.
- `jobs/sweeper.go` handles stale jobs. Inspect the worker's last update
  before treating a long provider call as abandoned.
- `jobs/fair_share.go` compares running AI jobs across workspaces. A claim
  that has to wait leaves attempts and deferrals unchanged. The worker
  sends a new message for later delivery. Concurrent claims make this a
  soft limit.
- `jobs/ai_ratelimit.go` controls the pace per key. Check
  [accounting](/developer/workspace-access#accounting) separately.

## Function runner {#functions}

`proto/functionrunner/v1/runner.proto` defines invocation inputs, module
identity, limits and results. `functionrunner/client.go` defines `Invoker`.
The HTTP client can send a digest first and supply module bytes on a cache
miss. `functionrunner/lambda.go` sends the invocation through AWS Lambda.
The runner uses the framework's `core/function` runtime. Blob transfers
belong to the host in `functionrunner/blobs.go`.

Over HTTP every invoke includes the bearer token
`BOWRAIN_FUNCTIONS_RUNNER_TOKEN`. To rotate it without rejected invokes, start
the runner with the new token there and the old one in
`BOWRAIN_FUNCTIONS_RUNNER_TOKEN_PREVIOUS`, move the server and worker to the
new token, then clear the previous one.

Trace the executable wiring before assuming a job ran a function. Both
`cmd/bowrain-server/main.go` and `cmd/bowrain-worker/main.go` start the
probe from `ProbeFromEnv`. A healthy probe reports availability. The
ordinary job path does not invoke a module just because the probe is on.

## Requests from remote tools {#mcp}

A remote tool connects to the MCP endpoint in `server/mcp`. For one of its
requests, follow the workspace and project checks in `server/mcp/server.go`
and `server/mcp/authz_project.go`. A write passes through its domain
service, as a request from the web app does.
