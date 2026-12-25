<!--
  Licensed to the Apache Software Foundation (ASF) under one or more
  contributor license agreements. See the NOTICE file distributed
  with this work for additional information regarding copyright
  ownership. The ASF licenses this file to You under the Apache
  License, Version 2.0 (the "License"); you may not use this file
  except in compliance with the License. You may obtain a copy of the
  License at

     http://www.apache.org/licenses/LICENSE-2.0

  Unless required by applicable law or agreed to in writing, software
  distributed under the License is distributed on an "AS IS" BASIS,
  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
  implied. See the License for the specific language governing
  permissions and limitations under the License.
-->

# Service architecture

This document describes the **services**, **interfaces**, and **data flows** of the Apache Cloudberry Command Center system. For a high-level overview and diagram, see [Architecture overview](architecture.md). For the gRPC API reference, see [API description](API.md).

---

## Components

| Component | Description |
|-----------|--------------|
| **Apache Cloudberry** | The database cluster: one Coordinator node and multiple Segment nodes. Queries are sent to the Coordinator and executed in parallel on Segments. |
| **gp_stats_collector** | An Apache Cloudberry extension that runs inside each Coordinator and Segment process. It uses query execution hooks to capture telemetry (metrics, plan info, timing) and sends it to the local Command Center agent. |
| **Command Center** | This project. A Go service that runs in two **roles**: **segment** (on each Segment host) and **coordinator** (on the Coordinator host). It receives telemetry, stores it, and (in coordinator role) aggregates it and exposes it to consumers. |

---

## Roles and deployment

### Command Center in segment role

- **Where:** One instance per **Segment host** (shared by all Segment processes on that host).
- **Config:** `role: segment` in `cloudberry-command-center.yaml`. Example: `cmd/server/segment.yaml`.
- **Responsibilities:**
  - Listen on a **Unix Domain Socket (UDS)** for gRPC calls from **gp_stats_collector** (same host).
  - Accept telemetry via **SetQueryInfo.SetMetricQuery** and store it in memory.
  - Listen on a **TCP port** (e.g. `listen_port: 1432`) for gRPC calls from the **coordinator** Command Center.
  - Serve **GetQueryInfo.GetMetricQueries** so the coordinator can pull query/metric data.

### Command Center in coordinator role

- **Where:** One instance on the **Coordinator host**.
- **Config:** `role: coordinator` in `cloudberry-command-center.yaml`, plus `coordinator_connection` and segment-pull settings. Example: `cmd/server/coordinator.yaml`.
- **Responsibilities:**
  - Same as segment for **local** telemetry: UDS + **SetQueryInfo.SetMetricQuery**, store in memory.
  - Connect to the Apache Cloudberry **Coordinator** via **libpq** to get cluster topology (Segment hosts and ports).
  - Periodically **pull** from each Segment host’s Command Center over TCP gRPC (**GetQueryInfo.GetMetricQueries**).
  - **Merge** segment data with local Coordinator data, build aggregates (sessions, queries, metrics).
  - Expose **GetGPInfo** and **ActionService** (sessions, queries, terminate, move to resource group) to external consumers over TCP gRPC.

---

## Interfaces

### 1. gp_stats_collector → local Command Center (UDS, gRPC)

| Aspect | Detail |
|--------|--------|
| **Transport** | Unix Domain Socket (UDS). |
| **Protocol** | gRPC. |
| **Service** | **SetQueryInfo** (segment proto: `api/proto/agent_segment/set_service.proto`). |
| **RPC** | **SetMetricQuery**: sends query status, keys, segment key, metrics (e.g. `SetQueryReq`). |
| **Direction** | Collector (inside Apache Cloudberry) → Command Center (same host). |
| **Used by** | Both segment and coordinator Command Center (for local Apache Cloudberry processes). |

Statistics are pushed as the query runs and when it finishes. If Command Center is down or slow, the hook may drop data or timeout so that user queries are not blocked.

### 2. Coordinator Command Center → Apache Cloudberry Coordinator (libpq)

| Aspect | Detail |
|--------|--------|
| **Transport** | TCP (libpq / PostgreSQL wire protocol). |
| **Purpose** | Get cluster configuration: list of Segment hosts and their ports (e.g. from `gp_segment_configuration`). |
| **Config** | `coordinator_connection` in cloudberry-command-center.yaml (addrs, user, password, sslmode, etc.). |

Used to discover where to pull segment data from.

### 3. Coordinator Command Center → Segment-host Command Center (TCP, gRPC)

| Aspect | Detail |
|--------|--------|
| **Transport** | TCP (e.g. `listen_port` on each Segment host). |
| **Protocol** | gRPC. |
| **Service** | **GetQueryInfo** (segment proto: `api/proto/agent_segment/get_service.proto`). |
| **RPC** | **GetMetricQueries**: coordinator sends optional filters (query keys, time range); segment returns **GetQueriesInfoResponse** (e.g. `QueryData` with metrics). |
| **Direction** | Coordinator Command Center → segment Command Center (pull). |
| **Frequency** | Configured by `segment_pull_rate_sec` and `segment_pull_threads` on the coordinator. |
| **RPC** | **GetPidProcStat**: coordinator sends a `GetPidProcInfoReq` listing `(gp_segment_id, sess_id, pid)` triples discovered via `gp_dist_random('pg_stat_activity')` on the Apache Cloudberry coordinator; segment-host Command Center reads `/proc/<pid>/{stat,status,io,cmdline}` and returns `GetPidProcInfoResponse` containing `GpPidProcInfo` per live process. Stateless on the segment. |
| **RPC** | **GetLogErrors**: coordinator sends the epoch and sequence number of its last answer; the agent returns the groups of log errors that changed since then and the reading state of every local instance. Asked from all hosts every `log_errors.interval`. An agent without this call answers `Unimplemented` and is shown as unsupported. |
| **Aggregation** | Coordinator sums deltas across segments per running query (cluster-wide CPU/RSS/IO right now) and feeds 5/15/30-minute EMAs per session and a single cluster-wide rollup. See [Per-process resource statistics](./proc-stats-flow.md). |
| **RPC** | **GetNodeSamples**: only with `plan_node_progress_enabled`. While someone watches a query, the coordinator calls `gpsc.pg_query_state` in the database; every process of the query then sends its plan node samples to the UDS reader of the Command Center on its own host, and the coordinator fetches them with this call. The samples stay in memory for a short time only. |

Coordinator aggregates this with its own stored data to form a cluster-wide view.

### 4. External consumers → Coordinator Command Center (TCP, gRPC)

| Aspect | Detail |
|--------|--------|
| **Transport** | TCP (same `listen_port` as used for segment pull, or a dedicated endpoint depending on deployment). |
| **Protocol** | gRPC. |
| **Services** | **GetGPInfo** (sessions, queries, totals), **ActionService** (terminate query/session, move query to resource group). |
| **Proto** | `api/proto/agent_coordinator/get_service.proto`, `api/proto/agent_coordinator/action_service.proto`. |
| **Direction** | External clients → coordinator Command Center. |

See [API description](API.md) for full request/response and metrics.

### 5. External consumers → Coordinator Command Center (HTTP, CSV)

| Aspect | Detail |
|--------|--------|
| **Transport** | TCP (`csv_port`, default 1440), binds to `csv_listen_address` (default `[::1]`, localhost). |
| **Protocol** | HTTP/1.1. |
| **Content-Type** | `text/csv; charset=utf-8`. |
| **Endpoints** | `GET /csv/sessions`, `GET /csv/session`, `GET /csv/queries`, `GET /csv/query`, `GET /csv/total_sessions_stat`. |
| **Direction** | External clients → coordinator Command Center. |
| **Implementation** | `internal/httpcsv/handler.go` — constructs protobuf requests and delegates to the same `GetCoordinatorInfoServer` used by gRPC. No business logic duplication. |

This HTTP service mirrors the gRPC **GetGPInfo** service but returns data in CSV format. It is useful for quick data export, spreadsheet integration, and scripting with `curl` or similar tools. Available only on the **coordinator** role when `csv_port > 0`.

See [API description — CSV HTTP API](API.md#csv-http-api) for endpoints, query parameters, and examples.

---

## Data flow summary

```
Apache Cloudberry (Coordinator + Segments)
    → [hooks] → gp_stats_collector
                    → [UDS gRPC SetQueryInfo] → local Command Center (segment or coordinator)

Coordinator-host Command Center
    ← [libpq] Apache Cloudberry Coordinator (topology + gp_dist_random pg_stat_activity for PIDs)
    ← [TCP gRPC GetQueryInfo.GetMetricQueries] Segment-host Command Center instances
    ← [TCP gRPC GetQueryInfo.GetPidProcStat] Segment-host Command Center instances (procfs per PID)
    → [in-memory merge, EMA 5/15/30-min, aggregate]
    → [TCP gRPC GetGPInfo / ActionService] External consumers
    → [HTTP CSV /csv/*]                    External consumers (CSV export)
```

- **Segment hosts:** Each segment-host Command Center only has **local** data (its Segments). Data is **partial** per query.
- **Coordinator host:** Coordinator Command Center has **local** data (Coordinator process) plus **pulled** data from all Segment hosts. It **aggregates** (e.g. sum metrics, join by query/session keys) and serves the **full** view to consumers via gRPC and HTTP CSV.

---

## Default listen ports and sockets

The table below lists all network listeners that Command Center opens, their default ports/paths, the config key to change them, and which roles use them. All TCP listeners bind to `[::1]` (IPv6 localhost) unless noted otherwise. Set a port to `0` to disable the corresponding listener.

| Listener | Protocol | Default | Config key | Bind address | Role(s) | Purpose |
|----------|----------|---------|------------|--------------|---------|---------|
| **gRPC (TCP)** | gRPC over TCP | `1432` | `listen_port` | `:<port>` (all interfaces) | coordinator, segment | Main gRPC API: GetGPInfo, ActionService (coordinator); GetQueryInfo, SetQueryInfo, AgentControl (both). Segment-host Command Center instances also serve GetPidProcStat here. |
| **gRPC (UDS)** | gRPC over Unix socket | `/tmp/cloudberry-command-center.sock` | `socket_file` | Unix socket path | coordinator, segment | Same gRPC services as TCP, but over a local Unix Domain Socket. Used by gp_stats_collector on the same host. |
| **UDS reader** | Custom protobuf over Unix socket | `/tmp/gpsc_agent.sock` | `uds_file` | Unix socket path | coordinator, segment | Alternative low-level UDS interface for receiving telemetry from gp_stats_collector, including the plan node samples of `gpsc.pg_query_state`. |
| **Ping (HTTP)** | HTTP/1.1 | `1435` | `ping_port` | `[::1]:<port>` | coordinator | Health-check endpoint: `GET /ping`. Returns status based on background storage health. |
| **CSV (HTTP)** | HTTP/1.1 | `1440` | `csv_port` | `[::1]:<port>`, set by `csv_listen_address` | coordinator | CSV export of GetGPInfo data: `GET /csv/sessions`, `/csv/session`, `/csv/queries`, `/csv/query`, `/csv/total_sessions_stat`. See [CSV HTTP API](API.md#csv-http-api). |
| **Web UI (HTTP)** | HTTP/1.1 | disabled | `ui_port` | `[::1]:<port>`, set by `ui_listen_address` | coordinator | Web UI and JSON API. |
| **Instrumentation (HTTP)** | HTTP/1.1 | `:1433` | `app.instrumentation.addr` | all interfaces, no login | coordinator, segment | Prometheus `/metrics` and `/debug/pprof/`. See [access to the metrics port](observability.md#access-to-the-metrics-port). |
| **Debug (HTTP)** | HTTP/1.1 (pprof) | none | `debug_port` | `[::1]:<port>` | coordinator, segment | Go pprof debug server. Activated on-demand via `SIGUSR2`; runs for `debug_minutes` then shuts down. |

### Port summary (defaults)

```
Port 1432  — gRPC (all interfaces)     [coordinator + segment]
Port 1433  — HTTP /metrics, pprof (all interfaces) [coordinator + segment]
Port 1435  — HTTP ping                  [coordinator only]
Port 1440  — HTTP CSV export            [coordinator only]
Port 1441  — HTTP JSON / Web UI         [coordinator only, disabled by default]
UDS /tmp/cloudberry-command-center.sock      — gRPC  [coordinator + segment]
UDS /tmp/gpsc_agent.sock        — UDS   [coordinator + segment]
```

---

## Storage and lifecycle

- **Segment Command Center:** Keeps received metrics in **memory** (and may support clearing after send via GetMetricQueries options). No persistent database in this project.
- **Coordinator Command Center:** Keeps aggregated sessions, queries, and metrics in **memory**. External systems (e.g. dashboards, historical store) consume via GetGPInfo (gRPC or CSV) and may persist data themselves.

### Query completion and archival

A completed query on the coordinator is not archived immediately. The coordinator waits until it is confident that **all segment hosts have had a chance to report metrics** for that query. This is determined by tracking the **last successful data-gathering time per segment host**:

1. Each time the coordinator successfully pulls data from a segment host (`processSegment`), it records the current time for that host.
2. When checking whether a completed query can be archived, the coordinator computes the **minimum refresh time** across all active segment hosts.
3. If the minimum refresh time is **after** the query's end time, every segment has been polled at least once since the query finished — so all segment-level metrics have been collected. The query is then sent to the archiver.
4. If the minimum refresh time is still before the query's end time, the coordinator waits for the next refresh cycle.
5. As a safety net, a **timeout** (`segment_get_timeout_sec`) ensures queries are eventually archived even if some segments are unreachable.

The set of tracked segment hosts is kept in sync with `gp_segment_configuration`. When the cluster topology changes (e.g. a segment host is removed or added), stale entries are pruned so they don't block archival.

### Garbage collection

When the running-queries storage reaches its capacity (`maximum_stored_queries`), a garbage collection (GC) cycle frees 50 % of the storage. Queries are evicted oldest-first, with running (non-completed) queries evicted before completed ones. Completed queries evicted by GC are forwarded to the archiver pipeline so their data is not lost. See [Performance tuning — Garbage collection and archiving](performance-tuning.md#garbage-collection-and-archiving) for details.

---

## Related documentation

- [Architecture overview](architecture.md) — High-level diagram and flow (including Mermaid).
- [API description](API.md) — GetGPInfo, ActionService RPCs, CSV HTTP API, messages, and metrics.
- [Per-process resource statistics](proc-stats-flow.md) — Procfs (`GetPidProcStat`) data flow and 5/15/30-minute top-style averages.
- [README](../README.md) — Build, configuration, and run.
