# TaskForge

TaskForge is a background-task demo built with Go, Redis, and React. A client submits work through an HTTP API; the API stores a task and queues its ID in Redis; Go worker goroutines process queued tasks; and a dashboard displays task state with live updates over WebSockets.

The task handlers are currently simulations. They print the selected task type and payload, then spend about ten seconds checking for cancellation. They do not send email, generate a report, or resize an image.

## How it works

```text
React dashboard ── REST ──► Gin API ──► Redis task record + priority sorted set
       ▲                                  ▲
       │ WebSocket                        │ pop and update
       │                                  │
       └── WebSocket hub ◄── Redis Pub/Sub ◄── Go worker pool
```

1. The dashboard submits a task type, JSON payload, priority, and retry limit.
2. The API assigns a UUID, sets the initial status to `pending`, and stores the task JSON in Redis under `task:<id>`.
3. The task ID is added to the Redis sorted set `queue:priority`. Its score combines the requested priority with creation time.
4. A worker pops the highest-scoring ID, loads its task record, marks it `running`, and executes the simulated handler.
5. Status changes are published to the Redis Pub/Sub channel `tasks:status`. The API subscribes to that channel and forwards messages through its WebSocket hub to connected browsers.
6. The dashboard initially loads task data over REST and then applies live WebSocket updates.

The API executable currently starts a worker pool of two goroutines as well as the HTTP server. A separate worker executable also exists and starts a two-worker pool. The API and worker can therefore be launched as separate processes, although the API also starts workers by default.

## Implemented features

- Create tasks with a type, JSON payload, priority, and maximum retry count.
- Store task records and queue entries in Redis.
- Process work concurrently using a fixed-size Go worker pool.
- View task details, status, and the task list through REST endpoints.
- Cancel pending or running tasks. Simulated handlers check task status once per second and stop when they see cancellation.
- Delete a task through the API.
- View tasks grouped by status in a React Flow dashboard, with a task table and details panel.
- Receive task and worker status messages over WebSockets, relayed across processes using Redis Pub/Sub.
- Configure allowed browser origins for HTTP CORS and WebSocket upgrades.

## Task model and statuses

A task record contains an ID, type, JSON payload, priority, status, retry count, retry limit, creation time, and optional start/completion timestamps.

Statuses represented in the application include `pending`, `running`, `completed`, `failed`, `cancelled`, and `dead`. The normal simulated execution path moves a task from `pending` to `running` to `completed`; cancellation can move it to `cancelled`.

The Redis store also contains helper methods and data structures related to retries and dead tasks. The current worker path calls a retry method that is declared on the storage interface but is not implemented by the Redis store in this checkout. Lease renewal and stale-task recovery are also called by the worker but lack Redis-store implementations here. Treat retries, dead-letter handling, and recovery as incomplete rather than reliable current capabilities.

## API

| Method | Route | Behavior |
| --- | --- | --- |
| `GET` | `/test` | Basic API health-style response |
| `POST` | `/api/task` | Create and enqueue a task |
| `GET` | `/api/task/:id` | Fetch task details |
| `GET` | `/api/task/:id/status` | Fetch task status |
| `GET` | `/api/tasks` | List stored tasks |
| `DELETE` | `/api/tasks/:id` | Delete a task |
| `DELETE` | `/api/tasks/cancel/:id` | Request task cancellation |
| `GET` | `/ws` | Upgrade to the task-status WebSocket |

Example task request:

```json
{
  "type": "generate_report",
  "payload": {
    "report_id": "weekly-summary",
    "format": "pdf"
  },
  "priority": 2,
  "max_retries": 3
}
```

The task type and payload are accepted as request data. Only the three known types have explicit branches in the executor, and those branches currently simulate work rather than invoke external services.

Example WebSocket task update:

```json
{
  "type": "taskUpdate",
  "data": {
    "taskId": "8c44f0c8-0000-4000-8000-000000000000",
    "task": {
      "id": "8c44f0c8-0000-4000-8000-000000000000",
      "type": "generate_report",
      "status": "running"
    }
  }
}
```

Worker messages use the `workerStatus` event type. WebSocket updates are transient notifications; clients should load the current task snapshot from REST when connecting or reconnecting.

## Technology

- **Go and Gin:** API server and HTTP handlers.
- **Goroutines and contexts:** Concurrent workers and cancellation/shutdown signaling.
- **Redis:** Task JSON records, a priority sorted set, status indexes, and Pub/Sub.
- **Gorilla WebSocket:** Persistent server-to-browser status updates.
- **React and Vite:** Task creation form and dashboard.
- **React Flow:** Visual grouping of tasks by status.

## Run locally

### Requirements

- Go version matching `Server/go.mod` (Go 1.25.6)
- Node.js and npm
- Redis

Start Redis locally, for example:

```bash
docker run --rm -p 6379:6379 redis:latest
```

Start the API from the `Server` directory:

```bash
go run ./cmd/api
```

**Build note:** In this checkout, the Redis store does not yet implement every method required by the `Storage` interface (including retry and lease/recovery methods called by the worker). As a result, the Go API and worker entry points need those implementations before these commands can build successfully. The commands and configuration below describe the intended local setup.

The API uses `localhost:6379` when no Redis setting is supplied and listens on port `8080` unless `PORT` is set. Redis can be configured with either `REDIS_ADDR` (for example `localhost:6379`) or `REDIS_URL` (for example `redis://localhost:6379`). The server loads a `.env` file if present.

Start the frontend from the `Web` directory:

```bash
npm install
npm run dev
```

The frontend defaults to the local API at port `8080`. Set `VITE_BACKEND_URL` to the backend base URL when they run on different hosts. Set `VITE_WS_URL` to override the WebSocket URL. The API's allowed origins can be configured with `ORIGIN_URL`.

To run the separate worker executable instead:

```bash
cd Server
go run ./cmd/worker
```

The API executable also starts its own two-worker pool, so running both executables results in both pools consuming from the same Redis queue.

## Current limitations

- The REST middleware named `ValidateUser` currently allows requests through without validating a user or JWT. The API is **not JWT-protected** in this checkout.
- Task implementations are simulations; no email, report, or image service is called.
- Random failure simulation is present as a helper, but its invocation is commented out.
- Retry, lease renewal, and stale-task recovery operations are incomplete in the Redis store. Exponential backoff is not implemented in the worker path.
- The Redis store does not satisfy the full storage interface in this checkout, so the Go entry points do not currently compile until the missing methods are implemented.
- The worker pops a task from the priority set before execution. Reliable recovery from a crash after a pop requires the missing lease/claim operations.
- Redis Pub/Sub does not retain messages for disconnected clients. The frontend fetches a task snapshot through REST on initial load, but does not implement a full reconnect-and-reconcile workflow.
- Task listing scans Redis keys and has no pagination or retention policy.
- The default worker count is fixed at two in both entry points.

## Project layout

```text
Server/
  cmd/api/                 HTTP API entry point
  cmd/worker/              Standalone worker entry point
  internals/handlers/      REST and WebSocket handlers
  internals/Storage/       Storage interface and Redis implementation
  internals/worker/        Worker pool and task executor
  internals/config/        Redis and allowed-origin configuration
Web/
  src/api/                 Browser API client
  src/pages/               Home, dashboard, and task creation pages
  src/components/tasks/    Task table, flow, and detail components
```

## Possible next steps

- Complete and atomically implement task claiming, lease renewal, retries, and stale-task recovery.
- Add bounded exponential backoff with jitter and a working dead-letter workflow.
- Make task handlers idempotent so a retry cannot duplicate external side effects.
- Add real authentication and per-user task ownership.
- Add pagination, task retention, metrics, structured logs, and graceful worker shutdown.
- Separate API and worker deployment so each can be scaled independently.
