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

# Performance tuning

This guide covers the main configuration knobs, environment variables, and diagnostic tools available for tuning Apache Cloudberry Command Center performance. Every option listed here can be set in `cloudberry-command-center.yaml` unless stated otherwise.

---

## Memory control with GOMEMLIMIT

Go 1.19+ honours the `GOMEMLIMIT` environment variable (or its runtime equivalent). Setting it caps the total amount of memory the Go runtime will try to use before triggering more aggressive garbage collection.

```bash
# Limit the Go heap to 512 MiB
export GOMEMLIMIT=512MiB
./devbin/cloudberry-command-center
```

Useful when Command Center runs on a host shared with Apache Cloudberry processes and you want to prevent the agent from consuming too much RAM. The runtime will GC more frequently rather than exceed the limit.

> **Tip:** Combine `GOMEMLIMIT` with `maximum_stored_queries` (see below) for predictable memory usage.

---

## Logging and output files

Command Center uses [zap](https://github.com/uber-go/zap) in production mode for structured JSON logging. The log destination and level are configured under the `app.logging` key:

```yaml
app:
  logging:
    level: debug    # debug, info, warn, error
    file: stdout    # default — write to stdout
```

### Log destination

| `file` value | Behaviour |
|--------------|-----------|
| `stdout` (default) | Logs go to standard output. When running under systemd or a process manager, they are captured by the journal or redirected to a file by the service unit. |
| A file path (e.g. `/var/log/cloudberry-command-center/server.log`) | Logs are written directly to the specified file. The directory must exist and be writable by the Command Center process. |

### Standard output and standard error

Besides the structured log, Go itself may write to **stderr** in certain situations (e.g. runtime panics, fatal errors from `log.Fatal`, or unrecovered goroutine crashes). These messages bypass zap and go directly to the process stderr stream.

When running Command Center as a systemd service, both stdout and stderr are typically captured by `journalctl`:

```bash
# View recent Command Center logs from the journal
journalctl -u cloudberry-command-center -n 200 --no-pager

# Follow logs in real time
journalctl -u cloudberry-command-center -f

# Filter by priority (errors only)
journalctl -u cloudberry-command-center -p err
```

When running manually, redirect both streams to a file if needed:

```bash
./devbin/cloudberry-command-center > /var/log/cloudberry-command-center/output.log 2>&1
```

### Archiver output files

The coordinator role writes historical data (sessions, queries, segment metrics) to JSON files via the archiver. These are configured under `arch_config`:

```yaml
arch_config:
  sessions_file: sessions.json       # default
  queries_file: queries.json         # default
  segments_file: segments.json       # default
  plan_detail_file: plan_details.json # default
  max_file_size: 419430400           # 400 MiB — files rotate when this size is exceeded
```

These files grow over time and are rotated when they exceed `max_file_size`. Monitor their disk usage, especially on clusters with high query throughput.

### Log level tuning for performance

Setting `level: debug` produces verbose output (every session refresh, segment pull, and procfs cycle is logged). For production, use `info` or `warn` to reduce I/O overhead:

```yaml
app:
  logging:
    level: info
```

---

## gp_stats_collector — disabling nested query forwarding

The **gp_stats_collector** extension inside Apache Cloudberry can send telemetry for nested (internal) queries. On busy clusters this can generate a large volume of messages over UDS. If you do not need nested-query visibility, turn off the `gpsc.report_nested_queries` GUC of the extension to reduce CPU and memory pressure on both the extension and Command Center.

See [`gpcontrib/gp_stats_collector`](https://github.com/apache/cloudberry/tree/main/gpcontrib/gp_stats_collector) in the Apache Cloudberry repository for all `gpsc.*` parameters.

---

## Tuning stored queries — `maximum_stored_queries`

```yaml
maximum_stored_queries: 50000   # default
```

Controls the upper bound on how many running-query records Command Center keeps in memory. Lowering this value reduces RAM usage but may cause recently started short queries to be evicted before they complete. Raising it allows tracking more concurrent queries at the cost of higher memory.

### Garbage collection and archiving

When the number of stored queries reaches `maximum_stored_queries`, a garbage collection (GC) cycle runs and frees **50 %** of the storage capacity. Queries are evicted in the following order:

1. **Running (non-completed) queries** — oldest first.
2. **Completed queries** — oldest first.

Completed queries evicted by GC are **not silently dropped**. Instead, they are forwarded to the archiver pipeline so their data is preserved in the archive files (sessions, queries, segment metrics). Only running queries that have not yet received a completion status are lost during GC.

This means that even under heavy load, completed query data is retained for historical analysis as long as the archiver is keeping up.

> **Tip:** Monitor the `gc_runs`, `gc_deleted_queries`, and `gc_archived_queries` Prometheus metrics (see below) to understand how often GC fires and how many queries are being archived vs. dropped.

---

## Short-query aggregation — `short_agg_interval`

```yaml
short_agg_interval: 10m   # default
```

Queries shorter than `minimum_query_duration_sec` are aggregated into per-user buckets. `short_agg_interval` defines the time window for these buckets. A shorter interval produces more granular aggregation but increases the number of stored aggregation records; a longer interval reduces record count but lowers time resolution.

---

## Procfs gathering — `procfs_enabled` / `procfs_refresh_interval`

```yaml
procfs_enabled: true              # default — set to false to disable
procfs_refresh_interval: 15s      # default
```

When enabled, the coordinator periodically queries each segment host for `/proc/<pid>/stat`, `/proc/<pid>/status`, `/proc/<pid>/io` data of running Apache Cloudberry processes. This provides per-session CPU, RSS, and I/O metrics with 5/15/30-minute exponential moving averages.

**Disable** procfs gathering (`procfs_enabled: false`) if:

- You do not need per-process resource metrics.
- The cluster has many segment hosts and the extra gRPC calls add noticeable load.
- You are running on a non-Linux platform where `/proc` is unavailable.

The process inventory is refreshed at the same cadence as procfs samples. The query runtime matrix polls every five seconds while the query is running, but it can only display processes discovered by these samples. Queries shorter than the configured sampling interval may not appear. Coordinator command counts are reconciled only against an active collector query on the same backend when the process title lags by one. The backend and command identity must remain unchanged from before collection through reconciliation; otherwise the original sample identity is retained. When the query is reported complete, the matrix fetches its data once more before stopping polling.

**Adjust the interval** to balance freshness vs. load. A shorter interval gives more responsive EMA values but increases gRPC traffic to segment hosts.

---

## Segment pull parallelism — `segment_pull_threads`

```yaml
segment_pull_threads: 15   # default
```

Number of goroutines that concurrently pull query metrics from segment-host Command Center instances. Increasing this value speeds up data collection on large clusters (many segment hosts) but uses more network connections and CPU on the coordinator. Decreasing it reduces coordinator load at the cost of slower data freshness.

**Rule of thumb:** Set to roughly the number of distinct segment hosts, capped at a reasonable concurrency limit (e.g. 30–50).

---

## Segment pull frequency — `segment_pull_rate_sec`

```yaml
segment_pull_rate_sec: 2   # default (seconds between pull cycles)
```

Controls how often the coordinator enqueues segment hosts for data pulling. A lower value means more frequent pulls and fresher data, but higher network and CPU usage on both coordinator and segments. A higher value reduces load but increases the staleness of segment-level metrics.

---

## Session snapshot frequency — `session_send_metric_interval`

```yaml
session_send_metric_interval: 60s   # default
```

How often session snapshots are written to the archiver channel. Lowering this produces more frequent session records in the archive files (useful for fine-grained historical analysis) but increases I/O and archive file growth. Raising it reduces archive volume.

---

## Prometheus metrics

Command Center exposes Prometheus metrics on the **instrumentation** HTTP endpoint. By default this listens on port `1433` of all interfaces, without a login. See [Prometheus, Grafana and Loki](observability.md) for access control, the `cloudberry_*` metrics of the cluster and its hosts, dashboards and alerts.

```yaml
app:
  instrumentation:
    addr: "[::1]:1433"
```

### Scrape endpoint

```
GET http://<host>:1433/metrics
```

### Available metric types

| Metric | Type | Description |
|--------|------|-------------|
| `new_sessions` | Counter | Total sessions created since startup. |
| `new_queries` | Counter | Total queries received since startup. |
| `deleted_sessions` | Counter | Total sessions removed. |
| `deleted_queries` | Counter | Total queries removed after archival. |
| `new_aggregated_queries` | Counter | Short queries aggregated. |
| `dropped_queries` | Counter | Queries dropped (e.g. storage full). |
| `failed_queries` | Counter | Queries that ended with an error status. |
| `gc_runs` | Counter | Total number of storage garbage collection cycles. |
| `gc_deleted_queries` | Counter | Total queries evicted by GC (both running and completed). |
| `gc_archived_queries` | Counter | Completed queries forwarded to the archiver during GC (subset of `gc_deleted_queries`). |
| `queries_archived_complete` | Counter | Completed queries archived after **all segments** reported (full data). |
| `queries_archived_timeout` | Counter | Completed queries archived because the **segment timeout** (`segment_get_timeout_sec`) fired — segment data may be **partial**. A rising value means some segments are slow/unreachable and archived records are incomplete. |
| `queries_archived_session_failed` | Counter | Queries archived because their session disappeared before completion (forced `ERROR` / "Session failed"). |
| `total_sessions` | Gauge | Current number of tracked sessions. |
| `total_queries` | Gauge | Current number of tracked running queries. |
| `aggregated_queries` | Gauge | Current number of aggregated query buckets. |
| `queries_in_flight` | Gauge | Queries currently being processed. |
| `time` | Histogram | Internal handler latencies, labeled by `method` (e.g. `processSegment`, `RefreshSessions`, `RefreshQueries`, `RefreshProcfs`, `SendSessionMetrics`). |
| `query` | Histogram | Query duration distribution. |
| `slice` | Histogram | Slice-level duration distribution. |
| `query_statuses` | Counter (vec) | Query completion statuses, labeled by `status`. |
| `executing_query` | Gauge (vec) | Currently executing queries bucketed by elapsed time (le labels). Recalculated on scrape. |

### Prometheus configuration example

```yaml
# prometheus.yml
scrape_configs:
  - job_name: cloudberry-command-center
    scrape_interval: 15s
    static_configs:
      - targets: ["coordinator-host:1433"]
  - job_name: cloudberry-command-center-segment
    scrape_interval: 60s
    static_configs:
      - targets: ["segment-host-1:1433", "segment-host-2:1433"]
```

### Key metrics to watch

- **`total_sessions`** and **`total_queries`** — if these grow unboundedly, check `maximum_stored_queries` and `clear_deleted_sessions`.
- **`time{method=processSegment}`** — high p99 indicates slow segment pulls; consider increasing `segment_pull_threads` or investigating network latency.
- **`time{method=RefreshProcfs}`** — if this approaches `procfs_refresh_interval`, procfs gathering is too slow; increase the interval or reduce `segment_pull_threads` for procfs.
- **`dropped_queries`** — non-zero means the running-queries storage is full; raise `maximum_stored_queries`.
- **`gc_runs`** — how often GC fires. Frequent GC means the storage is consistently near capacity.
- **`gc_archived_queries`** — completed queries saved during GC. If this is high, consider raising `maximum_stored_queries`.
- **`executing_query`** — shows the distribution of currently running query durations; useful for spotting long-running query buildup.

---

## Profiling with pprof

Command Center includes a built-in Go pprof debug server that can be activated **on demand** via a Unix signal. It listens on the loopback address only.

The same profiles are always available under `/debug/pprof/` on the instrumentation port, which listens on all interfaces unless `app.instrumentation.addr` is set. Set it to the loopback address, or limit access to the port.

### Configuration

```yaml
debug_port: 6060       # port for the pprof HTTP server (0 = disabled)
debug_minutes: 10      # how long the server stays up after activation
```

### Activating pprof

Send `SIGUSR2` to the Command Center process:

```bash
kill -USR2 $(pidof cloudberry-command-center)
```

The debug HTTP server starts on `[::1]:<debug_port>` and automatically shuts down after `debug_minutes`. Sending `SIGUSR2` again while the server is running extends the timer.

### Using pprof

Once activated, the following endpoints are available:

```bash
# Interactive web UI (requires graphviz for SVG)
go tool pprof -http=:8080 http://localhost:6060/debug/pprof/heap

# 30-second CPU profile
go tool pprof http://localhost:6060/debug/pprof/profile?seconds=30

# Goroutine dump
curl http://localhost:6060/debug/pprof/goroutine?debug=2

# Heap profile (text)
go tool pprof -text http://localhost:6060/debug/pprof/heap

# Allocs profile (total allocations, useful for GC pressure)
go tool pprof -text http://localhost:6060/debug/pprof/allocs

# Execution trace (5 seconds)
curl -o trace.out http://localhost:6060/debug/pprof/trace?seconds=5
go tool trace trace.out

# Block profile (contention)
curl http://localhost:6060/debug/pprof/block?debug=1

# Mutex profile
curl http://localhost:6060/debug/pprof/mutex?debug=1
```

### Common profiling scenarios

**High CPU usage:**

```bash
go tool pprof -http=:8080 http://localhost:6060/debug/pprof/profile?seconds=30
```

Look at the flame graph for hot functions. Common culprits: JSON serialization in archivers, lock contention in storage, or excessive segment pulls.

**High memory usage:**

```bash
go tool pprof -http=:8080 http://localhost:6060/debug/pprof/heap
```

Check `inuse_space` for current allocations and `alloc_space` for cumulative. If `total_queries` is high, consider lowering `maximum_stored_queries`.

**Goroutine leaks:**

```bash
curl http://localhost:6060/debug/pprof/goroutine?debug=2 | head -100
```

Look for goroutines stuck in channel operations or network I/O. A growing goroutine count may indicate segment hosts that are unreachable (connections timing out).

---

## Quick reference — all tuning parameters

| Parameter | YAML key | Default | Effect |
|-----------|----------|---------|--------|
| Go memory limit | `GOMEMLIMIT` env var | unlimited | Caps Go heap; triggers more aggressive GC |
| Log level | `app.logging.level` | debug | Controls log verbosity; use `info` or `warn` in production to reduce I/O |
| Log destination | `app.logging.file` | stdout | Where structured logs are written (`stdout` or a file path) |
| Archive max file size | `arch_config.max_file_size` | 400 MiB | Archiver JSON files rotate when exceeding this size |
| Stored queries cap | `maximum_stored_queries` | 50000 | Max running-query records in memory |
| Short-query aggregation window | `short_agg_interval` | 10m | Time bucket size for short-query aggregation |
| Procfs gathering | `procfs_enabled` | true | Enable/disable per-process resource stats |
| Procfs refresh rate | `procfs_refresh_interval` | 15s | How often procfs data is collected |
| Segment pull workers | `segment_pull_threads` | 15 | Concurrent goroutines pulling from segments |
| Segment pull cycle | `segment_pull_rate_sec` | 2 | Seconds between segment pull cycles |
| Session snapshot rate | `session_send_metric_interval` | 60s | How often session snapshots are archived |
| Log errors read limit | `log_errors.max_read_bytes` | 32 MiB | Server log bytes read per host every `log_errors.interval` |
| Pprof port | `debug_port` | 0 (disabled) | Port for on-demand pprof server |
| Pprof duration | `debug_minutes` | 0 | Minutes pprof stays active after SIGUSR2 |

---

## Related documentation

- [Service architecture](service-architecture.md) — Roles, interfaces, ports, data flow.
- [Per-process resource statistics](proc-stats-flow.md) — Procfs data flow and EMA calculations.
- [API description](API.md) — gRPC and CSV HTTP API reference.
