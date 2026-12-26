# TaskForge

A priority-aware background job processing system built with **Go, Redis, and React**. TaskForge demonstrates how an HTTP API, independently scalable workers, and a live dashboard can coordinate work while handling retries, cancellation, and worker failure.

[Live demo](https://taskforge-rose.vercel.app/) · [Architecture](#architecture) · [Quick start](#quick-start) · [API](#api) · [Testing](#testing)

> **Scope:** Single-operator engineering project. The queue and workers are real; email/report/image handlers are illustrative simulations. The new checksum handler performs actual SHA-256 computation. The public demo may run a different revision. Authentication, durable external side effects, and production hardening are outside this project's current scope.

## Features

- Priority scheduling (0–10), oldest-first within the same priority, with concurrent Go workers.
- Atomic claim and transition using Redis optimistic transactions; per-attempt fencing tokens prevent stale workers from overwriting newer results.
- Leases, heartbeat renewal, stale-task recovery, bounded exponential retry backoff with jitter, and a dead-letter queue.
- Cancellation for pending and running tasks, guarded deletion, and persistent task status, timestamps, error and result.
- React Flow dashboard with live WebSocket invalidation, automatic reconnect, and REST snapshot reconciliation.
- Local SHA-256 and JSON echo handlers, plus deterministic failure simulation for demonstrating retry behavior.

## Architecture

```mermaid
flowchart LR
    U[React dashboard] -->|REST: create, list, cancel| A[Go / Gin API]
    A -->|Atomic task + queue updates| R[(Redis)]
    subgraph data_model["Redis data model"]
      direction TB
      Q[Ready priority sorted set]
      D[Delayed retry sorted set]
      P[Processing leases]
      T[Task records]
      DL[Dead-letter sorted set]
      Q --- T
      D --- T
      P --- T
      DL --- T
    end
    R --- Q
    W[Go worker pool] -->|Claim / renew / finalize| R
    W --> H[Task handlers]
    W -->|Scan expired leases| R
    R -->|Pub/Sub status events| A
    A -->|WebSocket notifications| U
```

**Execution path:** the API creates a task and ready-queue entry atomically. A worker claims the highest-priority ready task, moves it to the processing index and receives an attempt-specific lease token in the same transaction. It executes the handler, renewing the lease when needed. Only the current lease owner may complete or retry the task. On failure or expiration, the task moves to the delayed-retry queue or dead-letter queue, depending on its remaining retry budget.

On retry, the task remains `pending` with `next_attempt_at` set until eligible. The UI uses Pub/Sub notifications to refresh the authoritative REST state; reconnects and periodic snapshots compensate for missed messages.

### State machine

```mermaid
stateDiagram-v2
    [*] --> pending: create
    pending --> running: atomic claim
    running --> completed: successful attempt
    running --> pending: retry budget remains / expired lease
    running --> dead: retry budget exhausted
    pending --> cancelled: cancel
    running --> cancelled: cancel
    completed --> [*]
    cancelled --> [*]
    dead --> [*]
```

| State | Meaning |
| --- | --- |
| `pending` | Ready for a worker, or waiting until its scheduled retry |
| `running` | Claimed by a worker holding a lease |
| `completed` | Handler succeeded and result was saved |
| `cancelled` | Pending or running task was cancelled |
| `dead` | Retry budget exhausted; error and task information retained |
| `failed` | Legacy status supported by the dashboard; new failures transition directly to retry or dead |

### Redis data model

| Key | Type | Purpose |
| --- | --- | --- |
| `task:<id>` | JSON string | Authoritative task record |
| `queue:priority` | Sorted set | Ready task IDs by priority and enqueue time |
| `queue:delayed` | Sorted set | Task IDs scored by next eligibility time |
| `tasks:processing` | Sorted set | Running task IDs scored by lease expiry |
| `lease:<id>` | String | Private per-attempt ownership token |
| `queue:dead` | Sorted set | Dead-letter records indexed by final failure time |
| `tasks:<status>` | Set | Pending and terminal status indexes |
| `tasks:status` | Pub/Sub channel | Task lifecycle and worker notices |

Redis server time provides a consistent clock across workers. Transitions use `WATCH` / `MULTI` / `EXEC` to change records and indexes together. A retry is an additional attempt, so `max_retries: 0` means exactly one attempt. The default is three additional attempts.

### Delivery guarantees and trade-offs

- **At-least-once execution**, not exactly-once. An expired worker may have performed external work before another worker recovers its task. Fencing prevents outdated writes to task state; it cannot deduplicate external side effects. Checksum and echo handlers are deterministic, and real side-effecting integrations would need their own idempotency strategy.
- Leases last 30 seconds, renew every 10 seconds and are scanned for expiration every 2 seconds. Delayed retries use exponential backoff from 1 second, capped at 16 seconds, plus up to 249 ms of jitter.
- Redis Pub/Sub is best-effort, not a durable event log.
- The current storage implementation targets a single Redis instance; distributed workers can be separate processes. Redis Cluster and high availability are not claimed.
- Recovery after Redis itself restarts depends on Redis durability configuration. Local demo data should not be treated as a production data store.

## Quick start

### Prerequisites

- Go 1.25.6
- Node.js 24 and npm
- Redis 7+ (local installation or Docker)

Clone the repository:

```bash
git clone https://github.com/Niranjan0524/taskforge.git
cd taskforge
```

Start a disposable Redis instance (if Redis is already running locally, skip this command):

```bash
docker run --rm --name taskforge-redis -p 127.0.0.1:6379:6379 redis:7
```

Start the API with its embedded worker pool in another terminal:

```bash
cd Server
go mod download
go run ./cmd/api
```

Start the dashboard in a third terminal:

```bash
cd Web
npm ci
npm run dev
```

Open the URL printed by Vite (normally `http://localhost:5173`). The development proxy forwards REST and WebSocket traffic to the API on `http://localhost:8080`.

### Run independent workers

For a split deployment, start the API without its embedded workers, then start a separate worker process:

```bash
# Terminal 1, from Server/
WORKER_COUNT=0 go run ./cmd/api

# Terminal 2, from Server/ (same Redis instance)
WORKER_COUNT=4 go run ./cmd/worker
```

Multiple worker processes may use the same Redis instance. Scale the pool independently of the API.

### Configuration

| Variable | Default | Description |
| --- | --- | --- |
| `REDIS_ADDR` | `localhost:6379` | Redis address |
| `REDIS_URL` | unset | Redis URL, overrides `REDIS_ADDR` |
| `HOST` | `127.0.0.1` | API bind address |
| `PORT` | `8080` | API HTTP port |
| `WORKER_COUNT` | `2` | Workers per process (0 allowed for API only) |
| `ORIGIN_URL` | local origins | Comma-separated permitted browser origins |
| `VITE_BACKEND_URL` | development proxy | Frontend backend base URL for separate deployment |
| `VITE_WS_URL` | derived | Override WebSocket URL if necessary |

The backend loads a local `.env` if present. Never commit credentials or build-time secrets. For a trusted container or hosted development environment, set `HOST=0.0.0.0` and the exact frontend URL in `ORIGIN_URL`. Public access requires authentication and authorization outside the current demo.

## API

| Method | Route | Description |
| --- | --- | --- |
| GET | `/healthz` | Redis connectivity health check |
| POST | `/api/task` | Create a task |
| GET | `/api/task/:id` | Retrieve record and result |
| GET | `/api/task/:id/status` | Retrieve task status |
| GET | `/api/tasks` | List task records |
| DELETE | `/api/tasks/cancel/:id` | Cancel pending/running task |
| DELETE | `/api/tasks/:id` | Delete a non-running record |
| GET | `/ws` | WebSocket status notifications |

Example: submit a checksum job.

```bash
curl -X POST http://localhost:8080/api/task \
  -H 'Content-Type: application/json' \
  -d '{"type":"checksum","payload":{"text":"abc","duration_ms":0},"priority":5,"max_retries":0}'
```

The API responds with HTTP `201` and the task ID. Retrieve it:

```bash
curl http://localhost:8080/api/task/<task-id>
```

When complete, the result contains:

```json
{
  "sha256": "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
  "bytes": 3
}
```

### Demonstrate retry and dead-letter handling

```bash
curl -X POST http://localhost:8080/api/task \
  -H 'Content-Type: application/json' \
  -d '{"type":"custom","payload":{"fail":true,"duration_ms":0},"priority":5,"max_retries":1}'
```

The initial attempt fails, is retried after its backoff, then becomes `dead`. In the UI, inspect `retry_count`, `next_attempt_at`, and `last_error`.

Task payloads must be JSON objects. `duration_ms` optionally controls the demo delay (0–30,000 ms). `checksum` computes SHA-256 for a string; `custom` returns a JSON echo; `send_email`, `generate_report`, and `resize_image` are explicitly simulated. `fail: true` deliberately fails any handler for testing. Unsupported task types or invalid input return HTTP 400; missing tasks return 404; invalid lifecycle operations return 409.

## Testing

```bash
cd Server
go test ./...                                  # Unit tests and compile checks
go test -race -tags=integration ./...            # Real Redis integration tests
go build ./cmd/...                             # API and worker entry points
```

The integration tests launch separate temporary Redis processes via Unix sockets; install the `redis-server` executable (or set `TASKFORGE_REDIS_BIN` to its path). They exercise priority selection, concurrent claims, retries, dead letters, lease expiry, fencing, cancellation and deletion without connecting to an existing database.

```bash
cd Web
npm ci
npm run lint
npm run build
```

GitHub Actions is configured to run the backend integration suite, build checks, and frontend lint/build on pushes and pull requests.

## Repository layout

```text
Server/
  cmd/api/                       HTTP server, WebSocket subscriber
  cmd/worker/                    Standalone worker process
  internals/Storage/             Task and storage contracts
  internals/Storage/redisStore/  Redis lifecycle transactions and tests
  internals/worker/              Worker pool, handlers and lease heartbeats
  internals/handlers/            REST and WebSocket handlers
  internals/config/              Environment configuration
Web/
  src/api/                       HTTP client
  src/pages/                     Task creation and dashboard
  src/components/tasks/          Queue visualization and task details
.github/workflows/ci.yml         Build and test workflow
```

## Current limitations

- Single-operator demo: no JWT authentication or tenant isolation. Do not expose it to untrusted clients or submit confidential payloads.
- No production external email/report/image adapters; simulated handlers only. No exactly-once external side-effect guarantee.
- The list endpoint scans task records; pagination, retention, queue quotas and starvation prevention are future improvements.
- Worker recovery handles process failure, not a Redis data-loss event. Redis persistence, backups and operational monitoring must be configured for real deployments.
- Basic health checks and task inspection exist; aggregated worker metrics, tracing and load benchmarks are not yet provided.

## Author

Niranjan Alase · [GitHub](https://github.com/Niranjan0524) · [Portfolio](https://niranjan5.me/)
