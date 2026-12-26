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

# Apache Cloudberry Command Center API Description

This document describes the gRPC API exposed by the Command Center agent coordinator, based on the definitions in `api/proto/agent_coordinator/*.proto` and the common types in `api/proto/common/`.

For detailed metric descriptions, see the [Metrics reference](#metrics-reference) and `api/proto/common/metrics.proto`.

---

## Overview

The agent coordinator exposes two gRPC services:

| Service        | Proto file                  | Purpose                          |
|----------------|-----------------------------|----------------------------------|
| **GetGPInfo**  | `get_service.proto`  | Read sessions, queries, and stats |
| **ActionService** | `action_service.proto` | Terminate sessions/queries, move query to resource group |

All definitions use package `apache.cloudberry.commandcenter.v1` and depend on `api/proto/common/metrics.proto` and `api/proto/common/session.proto`.

---

## GetGPInfo service

Service for querying Apache Cloudberry sessions, queries, and aggregate statistics.

### RPCs

| RPC | Request | Response | Description |
|-----|---------|----------|-------------|
| **GetGPSessions** | `GetGPSessionsReq` | `GetGPSessionsResponse` | List sessions with optional filters, fields, and pagination. Can show top or last query per session. |
| **GetGPQueries** | `GetGPQueriesReq` | `GetGPSessionsResponse` | List sessions filtered and ordered like GetGPSessions, used for query-centric listing. |
| **GetGPQuery** | `GetGPQueryReq` | `GetGPQueryResponse` | Get full query data (query stat + per-segment metrics) by query key. |
| **GetGPSession** | `GetGPSessionReq` | `GetGPSessionResponse` | Get a single session by session key. |
| **GetTotalSessionsStat** | `GetTotalSessionsReq` | `GetTotalSessionsResponse` | Get aggregate session count by state. |
| **GetResourceManager** | `GetResourceManagerReq` | `GetResourceManagerResponse` | Get active `gp_resource_manager` (`queue`, `group`, or `group-v2`). |
| **GetGPExtensions** | `GetGPExtensionsReq` | `GetGPExtensionsResponse` | Get installed extensions for all databases. |
| **ListDatabases** | `ListDatabasesReq` | `ListDatabasesResponse` | List available databases. |
| **GetGPQueryRunningMatrics** | `GetGPQueryRunningMatricsReq` | `GetGPQueryRunningMatricsResponse` | Get procfs runtime metrics matrix (slice × segment) for a running query. |
| **GetGPHostsRunningQueries** | `GetGPHostsRunningQueriesReq` | `GetGPHostsRunningQueriesResponse` | Get aggregated host-level statistics for all hosts with running queries. |
| **GetGPHostRunningQueries** | `GetGPHostRunningQueriesReq` | `GetGPHostRunningQueriesResponse` | Get per-query details for a single host. |
| **GetGpPidProcInfo** | `GetGpPidProcInfoReq` | `GpPidProcInfoResponse` | Get paginated procfs process rows for a query/session filtered by host or segment, optionally by slice. |

### Request/response types

#### GetGPSessionsReq

| Field | Type | Description |
|-------|------|-------------|
| `field` | `repeated SessionFieldWrapper` | Fields to return and sort order. |
| `filter` | `repeated SessionFilter` | Filters (host, user, database, state, etc.). |
| `page_size` | `int64` | Page size for pagination. |
| `page_token` | `string` | Token for next page (from previous response). |
| `show_query_type` | `RunningQueryType` | `RQT_TOP` = top query, `RQT_LAST` = last executed query. |
| `owner` | `string` | Exact user name. Only that user's data is returned, a user filter is ignored and the blocking session is hidden. Empty means everyone. The client chooses the value, so this is not access control. |

#### GetGPSessionsResponse

| Field | Type | Description |
|-------|------|-------------|
| `sessions_state` | `repeated SessionState` | Session records. |
| `next_page_token` | `string` | Token for next page; empty if no more. |

#### GetGPQueriesReq

| Field | Type | Description |
|-------|------|-------------|
| `field` | `repeated SessionFieldWrapper` | Fields and sort order. |
| `filter` | `repeated SessionFilter` | Filters. |
| `page_size` | `int64` | Page size. |
| `page_token` | `string` | Pagination token. |
| `running_only` | `bool` | Keep only queries that are submitted, started or cancelling. |
| `running_filter` | `RunningQueryFilter` | Extra conditions, applied before pagination: `activity` (running, queued or blocked), `min_duration_seconds`, `min_spill_bytes`. |
| `owner` | `string` | As in `GetGPSessionsReq`. |

#### GetGPQueryReq / GetGPQueryResponse

- **GetGPQueryReq**: `query_key` (`QueryKey`) — identifies the query; `owner` — optional, a query of another user then gives an empty response.
- **GetGPQueryResponse**: `queries_data` (`TotalQueryData`) — `QueryStat` plus `repeated SegmentMetrics`.

#### GetGPSessionReq / GetGPSessionResponse

- **GetGPSessionReq**: `session_key` (`SessionKey`); `owner` — optional, a session of another user then gives an empty response.
- **GetGPSessionResponse**: `sessions_state` (`SessionState`).

#### GetTotalSessionsReq / GetTotalSessionsResponse

- **GetTotalSessionsReq**: `owner` — optional, count only sessions of this user.
- **GetTotalSessionsResponse**: `sessions_stat` — `repeated SessionStat` (each has `state` string and `count` double).

#### GetResourceManagerReq / GetResourceManagerResponse

The request is empty. The response's `resource_manager` string contains the active
coordinator setting. The lookup has a five-second timeout; database failures return
`Unavailable`, while cancellation and deadlines retain their gRPC status codes.
The HTTP `/api/resource-manager` endpoint delegates to this service and keeps its
existing `resourceManager` JSON field.

The lookup result is cached for one minute. `ActionService.MoveQueryToResourceGroup`
uses it to reject requests with `FailedPrecondition` (HTTP 409 for
`/api/action/move-query-rsg`) when the cluster does not use resource groups.

#### GetGPExtensionsReq / GetGPExtensionsResponse

- **GetGPExtensionsReq**: optional `database_name` (empty = all databases).
- **GetGPExtensionsResponse**: `databases` — `repeated DatabaseExtensionsInfo`.

#### ListDatabasesReq / ListDatabasesResponse

- **ListDatabasesReq**: empty.
- **ListDatabasesResponse**: `databases` — `repeated DatabaseInfo` (each has `name` string).

#### GetGPQueryRunningMatricsReq / GetGPQueryRunningMatricsResponse

- **GetGPQueryRunningMatricsReq**: `query_key` (`QueryKey`).
- **GetGPQueryRunningMatricsResponse**:
  - `slice_id` (`repeated int64`) — all slice IDs observed.
  - `segindex` (`repeated int32`) — all segment indices observed.
  - `cell_metrics` (`repeated CellMetrics`) — one entry per (slice, segment) cell.
  - `skew` (`Skew`) — CPU-time skew across segments.
  - `data_quality` (`DataQuality`) — completeness/freshness metadata.

**CellMetrics**:

| Field | Type | Description |
|-------|------|-------------|
| `slice_id` | `int64` | Slice ID. |
| `segindex` | `int32` | Segment index. |
| `runtime_metrics` | `RuntimeMetrics` | Process-level runtime metrics for this cell. |

#### GetGPHostsRunningQueriesReq / GetGPHostsRunningQueriesResponse

- **GetGPHostsRunningQueriesReq**: empty.
- **GetGPHostsRunningQueriesResponse**: `hosts` — `repeated RunningHostInfo`.

**RunningHostInfo**:

| Field | Type | Description |
|-------|------|-------------|
| `host_name` | `string` | Hostname. |
| `segindex` | `repeated int32` | Segment indices on this host. |
| `active_queries` | `int64` | Number of unique active (ssid, ccnt) pairs. |
| `active_slices` | `int64` | Number of unique active slices. |
| `cpu_usage` | `double` | Sum of CPU time (utime + stime) across all query processes, in clock ticks. |
| `memory_usage` | `int64` | Sum of RSS (resident set size) across all query processes, in bytes. |
| `disk_usage` | `int64` | Sum of disk I/O (read_bytes + write_bytes) across all query processes, in bytes. |
| `spill_bytes` | `int64` | Sum of spill bytes across all query processes. |
| `skew` | `Skew` | CPU-time skew across segments on this host. |
| `data_quality` | `DataQuality` | Completeness/freshness of the data. |
| `avg5` | `double` | 5-minute system load average (from `/proc/loadavg`). |
| `disk_reads` | `int64` | Completed disk read operations (from `/proc/stat`). |
| `disk_writes` | `int64` | Completed disk write operations (from `/proc/stat`). |
| `total_sessions` | `int64` | Number of unique sessions (ssid values) on this host, including idle ones. For coordinator processes (segindex == -1), the local hostname is used. |

#### GetGPHostRunningQueriesReq / GetGPHostRunningQueriesResponse

- **GetGPHostRunningQueriesReq**: `host_name` (string), `page_size` (`int64`, default 50), `page_token` (string offset token).
- **GetGPHostRunningQueriesResponse**:
  - `host_name` (`string`) — hostname.
  - `segindex` (`repeated int32`) — segment indices on this host.
  - `queries` (`repeated RunningQueryInfo`) — per-query details.
  - `data_quality` (`DataQuality`).
  - `next_page_token` (`string`) — pagination token.

**RunningQueryInfo**:

| Field | Type | Description |
|-------|------|-------------|
| `query_key` | `QueryKey` | Query identifier. For idle rows, `ccnt` is unset (`-1`). |
| `user_name` | `string` | Database user. Empty for idle rows. |
| `db_name` | `string` | Database name. Empty for idle rows. |
| `query_text` | `string` | Query text. Empty for idle rows. The UI shows an approximately 100-character preview with full text in a tooltip. |
| `runtime_metrics` | `RuntimeMetrics` | Process-level runtime metrics. |
| `skew` | `Skew` | CPU-time skew for this query row. Empty for idle rows. |
| `data_quality` | `DataQuality` | Completeness/freshness metadata. |
| `state` | `string` | Full procfs process state. The UI shows only the first word with the full state in a tooltip. |
| `is_idle` | `bool` | True when the row represents idle session processes grouped by session ID. |

#### GetGpPidProcInfoReq / GpPidProcInfoResponse

- **GetGpPidProcInfoReq**:
  - `query_key` (`QueryKey`): `ssid` is required; `ccnt` is optional. If only `ssid` is set, all process rows for that session are considered.
  - `hostname` (`string`) or `segindex` (`optional int32`): at least one must be set. `segindex` is optional so segment 0 can be filtered explicitly.
  - `slice_id` (`optional int64`): additional optional slice filter.
  - `page_size` (`int64`), `page_token` (`string`): offset-token pagination, default page size 50.
  - `field` (`repeated ProcInfoFieldWrapper`): optional sort fields. Default sort is CPU (`proc_stat.utime + proc_stat.stime`) descending.
- **GpPidProcInfoResponse**: `pid_proc_data` (`repeated GpPidProcInfo`), `next_page_token` (`string`).
- **GpPidProcInfo** (see "Common types" section below for full field list). By default, rows are compact and contain only fields required for runtime metrics (`utime`, `stime`, `vm_peak`, `vm_rss`, `proc_io`, `proc_spill`, process identity, command count, slice, command line, and state). Set `extended_procfs_stat: true` in `cloudberry-command-center.yaml` to collect and return full detailed `proc_stat` and `proc_status` fields.

### Enums used by GetGPInfo

- **RunningQueryType**: `RQT_UNSPECIFIED`, `RQT_TOP` (show top query), `RQT_LAST` (show last executed query).
- **StatKind**: `SK_UNSPECIFIED`, `SK_PRECISE` (per-query metrics), `SK_AGGREGATED` (interval-aggregated metrics; interval in `start_time`/`end_time`).
- **SortOrder**: `SORT_ORDER_UNSPECIFIED`, `SORT_ASC`, `SORT_DESC`.

### Query and segment data (GetGPInfo)

#### TotalQueryData

| Field | Type | Description |
|-------|------|-------------|
| `query_stat` | `QueryStat` | Coordinator query statistics. |
| `segment_query_metrics` | `repeated SegmentMetrics` | Per-segment metrics for this query. |

#### QueryStat

| Field | Type | Description |
|-------|------|-------------|
| `cluster_id` | `string` | Cluster identifier. |
| `hostname` | `string` | Coordinator hostname. |
| `collect_time` | `Timestamp` | When stats were collected. |
| `query_key` | `QueryKey` | Query identifier. |
| `query_info` | `QueryInfo` | Query attributes. |
| `stat_kind` | `StatKind` | Precise vs aggregated. |
| `query_status` | `QueryStatus` | Status enum. |
| `start_time` | `Timestamp` | Query start. |
| `end_time` | `Timestamp` | Query end. |
| `completed` | `bool` | Whether query completed. |
| `total_query_metrics` | `GPMetrics` | Sum of segment metrics. |
| `aggregated_metrics` | `AggregatedMetrics` | Set when `stat_kind == SK_AGGREGATED` (short queries). |
| `blocked_by_sess_id` | `int64` | Session ID blocking this query. |
| `wait_mode` | `string` | Desired lock mode. |
| `locked_item` | `string` | Locked relation or object type. |
| `locked_mode` | `string` | Lock mode held by blocking session. |
| `session_state` | `string` | Session state. |
| `message` | `string` | Error message for failed queries. |
| `slices` | `int64` | Number of registered slices. |
| `usage` | `UsageStat` | What the query adds to a usage report; see `api/proto/agent_coordinator/get_service.proto`. |

#### AggregatedMetrics (for SK_AGGREGATED)

| Field | Type | Description |
|-------|------|-------------|
| `calls` | `int64` | Number of executions. |
| `min_time` | `double` | Min execution time. |
| `max_time` | `double` | Max execution time. |
| `mean_time` | `double` | Mean execution time. |
| `stddev_time` | `double` | Stddev execution time. |
| `total_time` | `double` | Total execution time. |

#### SegmentMetrics

| Field | Type | Description |
|-------|------|-------------|
| `cluster_id` | `string` | Cluster ID. |
| `hostname` | `string` | Host. |
| `collect_time` | `Timestamp` | Collection time. |
| `segment_key` | `SegmentKey` | Segment identifier. |
| `query_status` | `QueryStatus` | Status. |
| `start_time` | `Timestamp` | Start. |
| `end_time` | `Timestamp` | End. |
| `segment_metrics` | `GPMetrics` | Metrics for this segment. |
| `query_key` | `QueryKey` | When used outside TotalQueryData. |
| `query_info` | `QueryInfo` | When used outside TotalQueryData. |

---

## ActionService

Service for terminating sessions/queries and moving a query to a resource group.

### RPCs

| RPC | Request | Response | Description |
|-----|---------|----------|-------------|
| **MoveQueryToResourceGroup** | `MoveQueryToResourceGroupRequest` | `google.protobuf.Empty` | Move the given query to the specified resource group. |
| **TerminateQuery** | `TerminateQueryRequest` | `TerminateResponse` | Cancel a running query by query key. Returns `FailedPrecondition`, and sends no signal, when that query is no longer the one its session runs. |
| **TerminateSession** | `TerminateSessionRequest` | `TerminateResponse` | Terminate a session by session key. |

### Request/response types

#### MoveQueryToResourceGroupRequest

| Field | Type | Description |
|-------|------|-------------|
| `query_key` | `QueryKey` | Query to move. |
| `resource_group_name` | `string` | Target resource group name. |

#### TerminateQueryRequest

| Field | Type | Description |
|-------|------|-------------|
| `query_key` | `QueryKey` | Query to terminate. |
| `reason`, `requested_by` | `string` | Optional. Why, and who asked. The session's client sees `CC <requested_by>: <reason>`, cut to 127 bytes. |
| `owner` | `string` | Optional. Cancel only a session of this user, checked in the database; any other session is `NotFound`. |

#### TerminateSessionRequest

| Field | Type | Description |
|-------|------|-------------|
| `session_key` | `SessionKey` | Session to terminate. |
| `reason`, `requested_by` | `string` | Optional. Why, and who asked. The session's client sees `CC <requested_by>: <reason>`, cut to 127 bytes. |

#### TerminateResponse

| Field | Type | Description |
|-------|------|-------------|
| `status_code` | `TerminateResponseStatusCode` | `SUCCESS` or `ERROR`. |
| `status_text` | `string` | Human-readable status. |

**TerminateResponseStatusCode**: `TERMINATE_RESPONSE_STATUS_CODE_UNSPECIFIED`, `TERMINATE_RESPONSE_STATUS_CODE_SUCCESS`, `TERMINATE_RESPONSE_STATUS_CODE_ERROR`.

---

## Common types (session and keys)

Defined in `api/proto/common/session.proto`.

### SessionKey

Cluster-wide unique session identifier.

| Field | Type | Description |
|-------|------|-------------|
| `sess_id` | `int64` | Session ID from `pg_stat_activity`. |
| `tm_id` | `int64` | Epoch of postmaster start; ensures uniqueness. |

### SessionInfo

Session attributes (aligned with `pg_stat_activity`).

| Field | Type | Description |
|-------|------|-------------|
| `pid` | `int64` | Backend process ID. |
| `database` | `string` | Database name. |
| `user` | `string` | Username. |
| `application_name` | `string` | Application name. |
| `client_addr` | `string` | Client IP. |
| `client_hostname` | `string` | Client hostname (if log_hostname enabled). |
| `client_port` | `int64` | Client port. |
| `backend_start` | `Timestamp` | Backend start time. |
| `xact_start` | `Timestamp` | Transaction start. |
| `query_start` | `Timestamp` | Query start. |
| `state_change` | `Timestamp` | Last state change. |
| `waiting_reason` | `string` | e.g. lock, replication, resgroup. |
| `waiting` | `bool` | Waiting on lock. |
| `state` | `string` | Session state. |
| `backend_xid` | `string` | Top-level transaction ID. |
| `backend_xmin` | `string` | Session xmin. |
| `rsgid` | `int64` | Resource group OID. |
| `rsgname` | `string` | Resource group name. |
| `rsgqueueduration` | `string` | Time queued, as text. Empty when not queued. `SESSION_FIELD_RSGQUEUEDURATION` sorts by `queued_seconds`. |
| `blocked_by_sess_id` | `int64` | Session ID blocking this one. `-1` when the caller may not see it. |
| `wait_mode` | `string` | Desired lock mode. |
| `locked_item` | `string` | Locked relation/object. |
| `locked_mode` | `string` | Lock mode held by blocker. |
| `queued_seconds` | `optional double` | Seconds spent waiting for a resource group or resource queue so far. Not set when not queued (`queuedSeconds: null` in `/api/sessions`). Estimated from `query_start` on Cloudberry. |

### SessionState

Full session snapshot returned by GetGPSessions / GetGPSession.

| Field | Type | Description |
|-------|------|-------------|
| `time` | `Timestamp` | Collection time. |
| `cluster_id` | `string` | Cluster ID. |
| `hostname` | `string` | Coordinator hostname. |
| `session_key` | `SessionKey` | Session identifier. |
| `session_info` | `SessionInfo` | Session attributes. |
| `running_query` | `QueryKey` | Current query key. |
| `running_query_info` | `QueryInfo` | Current query info. |
| `running_query_status` | `QueryStatus` | Current query status. |
| `total_metrics` | `GPMetrics` | Session-wide aggregated metrics. |
| `last_metrics` | `GPMetrics` | Session metrics in last 1h window. |
| `query_metrics` | `GPMetrics` | Metrics for current query. |
| `running_query_level` | `int64` | Nesting level of current query. |
| `running_queries_stack` | `repeated QueryDesc` | Stack of nested queries. |
| `blocked_session_level` | `int64` | Blocked level if blocked. |
| `running_query_error` | `string` | Error for current query. |
| `running_query_slices` | `int64` | Number of slices for current query. |

### QueryDesc

| Field | Type | Description |
|-------|------|-------------|
| `query_key` | `QueryKey` | Query identifier. |
| `query_info` | `QueryInfo` | Query attributes. |
| `query_status` | `QueryStatus` | Status. |
| `query_level` | `int64` | Nesting level. |
| `query_start` | `Timestamp` | Query start. |

---

## Common types (metrics and query keys)

Defined in `api/proto/common/metrics.proto`.

### QueryKey

Cluster-wide unique query identifier.

| Field | Type | Description |
|-------|------|-------------|
| `tmid` | `int32` | Distributed transaction timestamp (unix). |
| `ssid` | `int32` | Session ID from `pg_stat_activity`. |
| `ccnt` | `int32` | Command count (`gp_command_count`). |

### SegmentKey

| Field | Type | Description |
|-------|------|-------------|
| `dbid` | `int32` | Database id. |
| `segindex` | `int32` | Content: -1 = coordinator, 0..n-1 = segment; primary and mirror share segindex. |

### QueryStatus

| Value | Description |
|-------|-------------|
| `QUERY_STATUS_UNSPECIFIED` | Unknown. |
| `QUERY_STATUS_SUBMIT` | Submitted. |
| `QUERY_STATUS_START` | Started. |
| `QUERY_STATUS_DONE` | Done. |
| `QUERY_STATUS_QUERY_DONE` | Query done. |
| `QUERY_STATUS_ERROR` | Error. |
| `QUERY_STATUS_CANCELLING` | Cancelling. |
| `QUERY_STATUS_CANCELED` | Canceled. |
| `QUERY_STATUS_END` | End. |

### QueryInfo

| Field | Type | Description |
|-------|------|-------------|
| `generator` | `PlanGenerator` | GPORCA vs legacy planner. |
| `query_id` | `uint64` | Normalized query hash. |
| `plan_id` | `uint64` | Normalized plan hash. |
| `query_text` | `string` | Raw query text. |
| `plan_text` | `string` | Raw plan text. |
| `userName` | `string` | User. |
| `databaseName` | `string` | Database. |
| `rsgname` | `string` | Resource group. |
| `analyze_text` | `string` | EXPLAIN ANALYZE text. |
| `submit_time` | `Timestamp` | Submit time. |
| `start_time` | `Timestamp` | Start time. |
| `end_time` | `Timestamp` | End time. |
| `plan_json` | `string` | `EXPLAIN (FORMAT JSON)` plan; empty when the extension does not provide it. |
| `analyze_json` | `string` | `EXPLAIN (ANALYZE, FORMAT JSON)` plan; empty when the extension does not provide it. |

**PlanGenerator**: `PLAN_GENERATOR_UNSPECIFIED`, `PLAN_GENERATOR_PLANNER` (legacy), `PLAN_GENERATOR_OPTIMIZER` (GPORCA).

### GPMetrics

Container for system and Apache Cloudberry statistics (session or query).

| Field | Type | Description |
|-------|------|-------------|
| `systemStat` | `SystemStat` | Procfs-based system stats. |
| `instrumentation` | `MetricInstrumentation` | Plan node / buffer / interconnect stats. |
| `spill` | `SpillInfo` | Spill file stats. |

### GpPidProcInfo

Process-level information collected from `/proc` filesystem for each Apache Cloudberry backend process.

| Field | Type | Description |
|-------|------|-------------|
| `gp_segment_id` | `int64` | Segment ID. |
| `sess_id` | `int64` | Session ID. |
| `pid` | `int64` | Process ID. |
| `cmdline` | `string` | Full command line. |
| `state` | `string` | Process state (e.g. "running", "idle"). |
| `proc_stat` | `ProcStat` | Contents of `/proc/pid/stat`. |
| `proc_status` | `ProcStatus` | Contents of `/proc/pid/status`. |
| `proc_io` | `ProcIO` | Contents of `/proc/pid/io`. |
| `proc_spill` | `ProcSpill` | Spill file information. |
| `ccnt` | `int32` | Apache Cloudberry command count, normally parsed from cmdline (-1 if unavailable). Active coordinator samples can be reconciled with collector query identity when the title lags by one. |
| `slice_id` | `int64` | Apache Cloudberry slice ID parsed from cmdline (-1 if not available). |

### RuntimeMetrics

Aggregated runtime metrics for a single process or cell in the running-metrics matrix.

| Field | Type | Description |
|-------|------|-------------|
| `utime` | `int64` | User-mode CPU time in clock ticks. |
| `stime` | `int64` | Kernel-mode CPU time in clock ticks. |
| `vm_peak` | `int64` | Peak virtual memory size. |
| `vm_rss` | `int64` | Resident set size (RssAnon + RssFile + RssShmem). |
| `proc_io` | `ProcIO` | I/O statistics from `/proc/pid/io`. |
| `proc_spill` | `ProcSpill` | Spill file statistics. |
| `state` | `string` | Aggregated process state for this cell. |

### DataQuality

Metadata about completeness and freshness of collected data.

| Field | Type | Description |
|-------|------|-------------|
| `segments_expected` | `int64` | Number of segments expected to send data. |
| `segments_received` | `int64` | Number of segments that actually sent data. |
| `is_partial` | `bool` | True when data is incomplete. |
| `freshness_ms` | `int64` | Milliseconds since data was received. |

### Skew

CPU-time skew information across segments.

| Field | Type | Description |
|-------|------|-------------|
| `skew` | `double` | Skew ratio (max / mean CPU time). |
| `segindex` | `int32` | Segment index with the highest CPU time. |

---

## Metrics reference

Metric semantics and aggregation are documented in `api/proto/common/metrics.proto`. The following sections describe the metrics collected by Apache Cloudberry Command Center.

### SystemStat (procfs)

| Field | Source | Description | Aggregation |
|-------|--------|-------------|-------------|
| `runningTimeSeconds` | derived | User + kernel CPU time | sum |
| `userTimeSeconds` | `/proc/pid/stat` utime | CPU time in user space | sum |
| `kernelTimeSeconds` | `/proc/pid/stat` stime | CPU time in kernel space | sum |
| `vsize` | `/proc/pid/stat` vsize | Virtual memory size (bytes) | max |
| `rss` | `/proc/pid/stat` rss | Physical memory (RAM) | max |
| `VmPeakKb` | `/proc/pid/status` VmPeak | Peak virtual memory | max |
| `rchar` | `/proc/pid/io` rchar | Bytes read (read-like syscalls) | sum |
| `wchar` | `/proc/pid/io` wchar | Bytes written (write-like syscalls) | sum |
| `syscr` | `/proc/pid/io` syscr | Read syscalls | sum |
| `syscw` | `/proc/pid/io` syscw | Write syscalls | sum |
| `read_bytes` | `/proc/pid/io` read_bytes | Bytes read from storage | sum |
| `write_bytes` | `/proc/pid/io` write_bytes | Bytes written to storage | sum |
| `cancelled_write_bytes` | `/proc/pid/io` cancelled_write_bytes | Writes not persisted | sum |

### MetricInstrumentation

| Field | Description | Aggregation |
|-------|-------------|-------------|
| `ntuples` | Tuples produced by plan nodes | sum |
| `nloops` | Plan node execution count | sum |
| `tuplecount` | Tuples emitted in current cycle | sum |
| `firsttuple` | Time to first tuple | sum |
| `startup` | Startup (cost estimation) time | sum |
| `total` | Total execution time | sum |
| `shared_blks_hit` / `_read` / `_dirtied` / `_written` | Shared buffer blocks | sum |
| `local_blks_hit` / `_read` / `_dirtied` / `_written` | Local buffer blocks | sum |
| `temp_blks_read` / `temp_blks_written` | Temp blocks | sum |
| `blk_read_time` / `blk_write_time` | Block I/O time | sum |
| `sent` / `received` | `NetworkStat` (total_bytes, tuple_bytes, chunks) for Motion layer | sum |
| `startup_time` | Startup (planning + queue) time | sum |
| `inherited_calls` | Nested (sub-)query executions | sum |
| `inherited_time` | Time in nested queries | sum |
| `interconnect` | `InterconnectStat` | Network stat for Interconnect layer |

### InterconnectStat

| Field | Description | Aggregation |
|-------|-------------|-------------|
| `total_recv_queue_size` | Receive queue size | max |
| `total_capacity` | Send queue capacity | max |
| `total_buffers` | Buffers before send | min |
| `active_connections_num` | Outgoing connections | max |
| `retransmits` | Retransmits | sum |
| `snd_pkt_num` / `recv_pkt_num` | Packets sent/received | sum |
| `mismatch_num` / `crc_errors` | Bad packets | sum |
| `disordered_pkt_num` / `duplicated_pkt_num` | Order/dup packets | sum |
| `recv_ack_num` / `status_query_msg_num` | ACKs and status messages | sum |
| `startup_cached_pkt_num` | Cached future packets (when gp_interconnect_cache_future_packets=on) | sum |
| Counting-time fields | Counts of when queue/buffer/capacity was computed | sum |

### SpillInfo

| Field | Description | Aggregation |
|-------|-------------|-------------|
| `fileCount` | Number of spill files | sum |
| `totalBytes` | Total spill size | sum |

### NetworkStat (inside instrumentation.sent/received)

| Field | Description | Aggregation |
|-------|-------------|-------------|
| `total_bytes` | Total bytes (with headers) | sum |
| `tuple_bytes` | Tuple payload bytes | sum |
| `chunks` | Chunk count | sum |

---

## Session fields and filters (GetGPSessions / GetGPQueries)

### SessionFieldWrapper

Used to request and sort by a session/query field.

| Field | Type | Description |
|-------|------|-------------|
| `field_name` | `SessionField` | Field to return/sort by. |
| `order` | `SortOrder` | ASC/DESC. |

### SessionField (selection of main values)

Session and query attributes used as field names:

- **Session**: `SESSION_FIELD_KEY`, `SESSION_FIELD_HOST`, `SESSION_FIELD_PID`, `SESSION_FIELD_DATABASE`, `SESSION_FIELD_USER`, `SESSION_FIELD_APPLICATION_NAME`, `SESSION_FIELD_CLIENT_ADDR`, `SESSION_FIELD_CLIENT_HOSTNAME`, `SESSION_FIELD_CLIENT_PORT`, `SESSION_FIELD_BACKEND_START`, `SESSION_FIELD_XACT_START`, `SESSION_FIELD_QUERY_START`, `SESSION_FIELD_STATE_CHANGE`, `SESSION_FIELD_WAITING_REASON`, `SESSION_FIELD_WAITING`, `SESSION_FIELD_STATE`, `SESSION_FIELD_BACKEND_XID`, `SESSION_FIELD_BACKEND_XMIN`, `SESSION_FIELD_RSGID`, `SESSION_FIELD_RSGNAME`, `SESSION_FIELD_RSGQUEUEDURATION`, `SESSION_FIELD_BLOCKED_BY`, `SESSION_FIELD_BLOCKED_REASON`, `SESSION_FIELD_RUNNING_QUERY`, `SESSION_FIELD_RUNNING_QUERY_STATUS`.
- **Query**: `QUERY_GENERATOR`, `QUERY_QUERY_ID`, `QUERY_PLAN_ID`, `QUERY_QUERY_TEXT`, `QUERY_PLAN_TEXT`, `QUERY_TEMPLATE_QUERY_TEXT`, `QUERY_TEMPLATE_PLAN_TEXT`, `QUERY_USERNAME`, `QUERY_DATABASENAME`, `QUERY_RSGNAME`.
- **Metrics (total/last/query)**: e.g. `TOTAL_RUNNINGTIMESECONDS`, `TOTAL_USERTIMESECONDS`, `TOTAL_KERNELTIMESECONDS`, `TOTAL_VSIZE`, `TOTAL_RSS`, `TOTAL_*` / `LAST_*` / `QUERY_*` for the same metric names (including spill, interconnect, network sent/recv). See proto `SessionField` enum for the full list (TOTAL_*, LAST_*, QUERY_*).

### SessionFilter

| Field | Type | Description |
|-------|------|-------------|
| `field_name` | `SessionFilterEnum` | Filter type. |
| `value` | `string` | Filter value. |

**SessionFilterEnum**: `SESSION_FILTER_ENUM_UNSPECIFIED`, `SESSION_FILTER_HOST`, `SESSION_FILTER_USER`, `SESSION_FILTER_DATABASE`, `SESSION_FILTER_APPLICATION_NAME`, `SESSION_FILTER_CLIENT_HOSTNAME`, `SESSION_FILTER_STATE`, `SESSION_FILTER_RSGNAME`, `SESSION_FILTER_SESS_ID`, `SESSION_FILTER_TM_ID`.

### DatabaseExtensionsInfo

Information about extensions in a specific database.

| Field | Type | Description |
|-------|------|-------------|
| `database_name` | `string` | Name of the database. |
| `extensions` | `repeated PgExtensionInfo` | List of extensions in this database. |
| `error` | `string` | Error message if extension query failed for this database. |

### PgExtensionInfo

Information about a single PostgreSQL extension.

| Field | Type | Description |
|-------|------|-------------|
| `ext_name` | `string` | Extension name. |
| `ext_owner` | `string` | Extension owner. |
| `ext_namespace` | `string` | Extension namespace. |
| `ext_relocatable` | `bool` | Whether the extension is relocatable. |
| `ext_version` | `string` | Extension version. |

The gRPC `Extension` also includes `default_version` and `comment` from
`pg_available_extensions`. The UI JSON API exposes them as `defaultVersion` and
`comment`, separately from `installedVersion`. They are empty when an installed
extension has no matching available control file.

The UI JSON API `GET /api/extensions` response also includes a top-level
`available[]` catalog from `pg_available_extensions` (`name`, `defaultVersion`,
`comment`). This lists all extensions available for installation, including
extensions not installed in any database.

---

## CSV HTTP API

The coordinator Command Center also exposes an **HTTP service** that mirrors the gRPC **GetGPInfo** service but returns data in **CSV format**. This is useful for quick data export, spreadsheet integration, and scripting with tools like `curl`.

The CSV HTTP server listens on the port configured by `csv_port` (default **1440**) and binds to `csv_listen_address` (default `::1`, localhost IPv6). It is available only on the **coordinator** role.

All endpoints accept only **GET** requests. Business logic (filtering, sorting, pagination) is delegated to the same `GetCoordinatorInfoServer` implementation used by gRPC, so results are identical, except that the CSV and JSON APIs leave out Command Center's own sessions unless `show_own=true`. gRPC clients opt in with `hide_own`.

### Endpoints

| Endpoint | gRPC equivalent | Description |
|----------|-----------------|-------------|
| `GET /csv/sessions` | `GetGPSessions` | List sessions with optional filters, sorting, and pagination. |
| `GET /csv/session` | `GetGPSession` | Get a single session by session key. |
| `GET /csv/queries` | `GetGPQueries` | List sessions in query-centric mode. |
| `GET /csv/query` | `GetGPQuery` | Get full query data (query stat + per-segment metrics) by query key. |
| `GET /csv/total_sessions_stat` | `GetTotalSessionsStat` | Get aggregate session count by state. |
| `GET /csv/extensions` | `GetGPExtensions` | Get installed extensions for all databases. |

### Query parameters

#### GET /csv/sessions

| Parameter | Type | Default | Description |
|-----------|------|---------|-------------|
| `show_system` | bool | `false` | Include system sessions. |
| `show_own` | bool | `false` | Include sessions of Command Center itself. When some are left out, the `X-Hidden-Own-Count` response header has their number. |
| `show_query_type` | string | `RQT_UNSPECIFIED` | `RQT_TOP` (top query) or `RQT_LAST` (last executed query). |
| `hide_empty_queries` | bool | `false` | Hide sessions with no running query. |
| `page_size` | int | `100` | Number of sessions per page. |
| `page_token` | string | | Token from previous response for next page. |
| `sort` | string | | Repeatable. Format: `FIELD_NAME:ASC` or `FIELD_NAME:DESC`. Field names match `SessionField` enum (e.g. `TOTAL_RUNNINGTIMESECONDS:DESC`). |
| `filter_host` | string | | Filter by hostname. |
| `filter_user` | string | | Filter by username. |
| `filter_database` | string | | Filter by database. |
| `filter_application_name` | string | | Filter by application name. |
| `filter_client_hostname` | string | | Filter by client hostname. |
| `filter_state` | string | | Filter by session state. |
| `filter_rsgname` | string | | Filter by resource group name. |
| `filter_sess_id` | string | | Filter by session ID. |
| `filter_tm_id` | string | | Filter by transaction manager ID. |

#### GET /csv/session

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `sess_id` | int64 | **yes** | Session ID to look up. |

#### GET /csv/queries

Same parameters as `/csv/sessions` except `show_system`, `show_query_type`, and `hide_empty_queries` are not applicable.

| Parameter | Type | Default | Description |
|-----------|------|---------|-------------|
| `show_own` | bool | `false` | Same as in `/csv/sessions`. |
| `page_size` | int | `100` | Number of results per page. |
| `page_token` | string | | Pagination token. |
| `sort` | string | | Repeatable. Same format as `/csv/sessions`. |
| `filter_*` | string | | Same filter parameters as `/csv/sessions`. |

#### GET /csv/query

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `ssid` | int32 | **yes** | Session ID component of the query key. |
| `ccnt` | int32 | **yes** | Command count component of the query key. |

#### GET /csv/total_sessions_stat

Returns aggregate session counts by state. The only parameter is `show_own`, as in `/csv/sessions`.

### Response format

All endpoints return `Content-Type: text/csv; charset=utf-8` with a `Content-Disposition: attachment` header.

- **Sessions endpoints** (`/csv/sessions`, `/csv/session`, `/csv/queries`): Each row is a flattened `SessionState` with ~220 columns covering session info, query info, and all metrics (total, last, query). If pagination produces a next page, the response includes an `X-Next-Page-Token` header.
- **Query endpoint** (`/csv/query`): Returns `TotalQueryData` as two sections in the same CSV stream. The first section has a `QueryStat` header row followed by the query statistics row. The second section starts immediately after with a `SegmentMetrics` header row followed by one row per segment in `segment_query_metrics`.
- **Total sessions stat** (`/csv/total_sessions_stat`): Two columns: `state` and `count`.
- **Extensions** (`/csv/extensions`): Each row represents an extension in a database with columns: `database_name`, `ext_name`, `ext_owner`, `ext_namespace`, `ext_relocatable`, `ext_version`, `error`.

### Example usage

```bash
# List all sessions sorted by CPU time descending
curl 'http://[::1]:1440/csv/sessions?sort=TOTAL_RUNNINGTIMESECONDS:DESC'

# Get a specific session
curl 'http://[::1]:1440/csv/session?sess_id=42'

# Get query details
curl 'http://[::1]:1440/csv/query?ssid=42&ccnt=1'

# Get session state summary
curl 'http://[::1]:1440/csv/total_sessions_stat'

# Paginate through sessions
curl 'http://[::1]:1440/csv/sessions?page_size=50'
# Use X-Next-Page-Token header from response for next page:
curl 'http://[::1]:1440/csv/sessions?page_size=50&page_token=TOKEN_FROM_HEADER'

# Get extensions for all databases
curl 'http://[::1]:1440/csv/extensions'
```

### Error responses

| HTTP Status | Condition |
|-------------|-----------|
| `400 Bad Request` | Missing or invalid required parameters. |
| `401 Unauthorized` | No valid session (when `auth.enabled`). |
| `403 Forbidden` | The role is below `basic`. |
| `405 Method Not Allowed` | Non-GET request. |
| `500 Internal Server Error` | gRPC method returned an error. |

### Configuration

Set `csv_port` in `cloudberry-command-center.yaml` to enable the CSV HTTP server. Set to `0` to disable.

```yaml
csv_port: 1440   # default
```

The `extensions_cache_ttl_sec` parameter controls how long extension information is cached (default: 900 seconds = 15 minutes):

```yaml
extensions_cache_ttl_sec: 900   # default
```

Procfs storage uses compact rows by default to reduce memory usage on clusters with large numbers of process points. Runtime metrics endpoints are unaffected. Detailed `GpPidProcInfo` fields outside runtime metrics require `extended_procfs_stat: true`:

```yaml
extended_procfs_stat: false   # default; set true for full detailed procfs rows
```

---

## JSON HTTP API (Web UI)

The JSON HTTP API serves the same data as the CSV and gRPC APIs but returns JSON responses,
designed for consumption by the browser-based web UI. It is served on the port configured by
`ui_port` (disabled by default, set to `1441` to enable).

All responses use `Content-Type: application/json; charset=utf-8`. Protobuf messages are
serialized using `protojson` with camelCase field names and zero-value fields included.

### Roles

When `auth.enabled` is true, every route has a lowest role in one table
(`internal/auth/policy.go`). A route without an entry is denied to everyone.

| Routes | self | basic | operator | admin |
|--------|------|-------|----------|-------|
| `/api/auth/*` (no login needed), `/api/events` | yes | yes | yes | yes |
| `/api/sessions`, `/api/session/*`, `/api/stats/sessions`, `/api/queries`, `/api/query/*`, `/api/history/*` and the exports, `/api/errors` | own | yes | yes | yes |
| `/api/action/terminate-query`, `/api/action/terminate-queries` | own | own | yes | yes |
| Other read endpoints, `/api/sql/*` (see also `sql_editor.allowed_roles`), `/csv/*` | no | yes | yes | yes |
| Other `/api/action/*`, `/api/alerts/ack`, `/api/operations/log`, `/api/backups/output` | no | no | yes | yes |
| `/api/audit-log`, `/api/roles`, `/api/settings`, `/api/alerts/test-notification`, `/api/alerts/rules/*`, `/api/recommendations/limits`, `/api/recommendations/schedule`, `/api/usage/reports*`, `/api/probes/save`, `/api/probes/delete`, `/api/configuration/hba*`, `/api/operations/cancel`, all `/api/backups/*` except `detail`, `schedules` and `output`, `/api/workload/rules/*`, changes under `/api/workload/groups/` | no | no | no | yes |

"Own" means that the server adds the user name to the request:

- Lists, counts, pages and exports have only the user's own rows. `filter_user` and the
  history `user` parameter are ignored.
- The detail, replay and running metrics of another user's object return 404, like a
  missing object. For other roles a missing object is still 200 with `null` or empty data.
- `blockedBySessId` is `-1` when another session blocks this one, and `lockedMode` is empty.
- Replay and running metrics need a session that is still connected.
- `/api/errors` has only the errors of the user's own queries, no server events. `hosts[]` has
  only `host`, `state` and `pulledAt`, and `droppedGroups` is 0.
- HTTP 500 responses have no details; they are in the server log.

`/api/events` sends only the time of each new snapshot.

### Read Endpoints

| Method | Path | Description |
|--------|------|-------------|
| `GET` | `/api/resource-manager` | Read `gp_resource_manager` from the active coordinator. Returns `{ "resourceManager": "queue" }`, `group`, or `group-v2`; returns HTTP 503 when detection fails. |
| `GET` | `/api/sessions` | List sessions (same query params as CSV: `show_system`, `show_own`, `show_query_type`, `hide_empty_queries`, `page_size`, `page_token`, `sort`, `filter_*`; repeat a filter to match any of several values). `hiddenOwn` is the number of sessions of Command Center itself that were left out. |
| `GET` | `/api/session/{sess_id}` | Get a single session by session ID |
| `GET` | `/api/queries` | List currently running queries (SUBMIT/START/CANCELLING only; query params: `show_own`, `page_size`, `page_token`, `sort`, `filter_*`, `activity` (`running`, `queued` or `blocked`), `min_duration_sec`, `min_spill_bytes`). `hiddenOwn` is the number of queries of Command Center itself that were left out. |
| `GET` | `/api/history/queries` | Search the ClickHouse archive. Query params: `from`, `to`, `user`, `database`, `rsgname`, `q` (`user`, `database`, `rsgname` and `q` match substrings), `q_regex` (regular expression for the SQL text), `application`, `error` (substrings), `status`, `stat_kind`, `min_duration_sec`, `max_duration_sec`, `min_cpu_sec`, `min_peak_memory_kb` (peak virtual memory), `min_spill_bytes`, `min_disk_read_bytes`, `min_disk_write_bytes`, `min_plan_cost`, `show_system`, `page`, `page_size`. The plan cost is the planner's total from the first line of the archived plan text, so rows without a plan never match a positive `min_plan_cost`. See "Search by pattern, application and error" below. |
| `GET` | `/api/sessions/export`, `/api/queries/export`, `/api/history/export` | Download everything that matches the filters of `/api/sessions`, `/api/queries` or `/api/history/queries`. See "Exports" below. |
| `GET` | `/api/query/{ssid}/{ccnt}` | Get a single query by SSID and CCNT |
| `GET` | `/api/query/{ssid}/{ccnt}/running-metrics` | Get procfs runtime metrics matrix cells for a query. Returns `cellMetrics[]` with `sliceId`, `segindex`, and `runtimeMetrics` (`utime`, `stime`, `vmPeak`, `vmRss`, `state`, `procIo`, `procSpill`), plus `skew` and `dataQuality`. Idle cells can be rendered separately using `runtimeMetrics.state == "idle"`. |
| `GET` | `/api/query/{ssid}/{ccnt}/node-progress` | Rows processed so far by each plan node of a running query. Every call samples the query, at most once every 2 seconds. `status` is `disabled` (`plan_node_progress_enabled` is off), `unsupported` (the database cannot report progress), `noData`, `running` or `ended` (`nodes[]` has the last values seen). `failedHosts` counts segment hosts that did not answer. Each `nodes[]` entry has `id`, `parentId`, `sliceId`, `name`, `relation`, `status` (`unknown`, `noOutput`, `running`, `finished`, `ended`), `rows`, `estimatedRows` (0 when not known), `loops`, `rowsPerSecond`, `processes`, `expectedProcesses`, `maxRows`, `maxSegment`, `spilled` and `lastSeen`. |
| `GET` | `/api/hosts/running-queries` | Get aggregated host-level statistics for all hosts with running queries. Returns `hosts[]` with `hostName`, `segindex[]`, `activeQueries`, `activeSlices`, `cpuUsage`, `memoryUsage`, `diskUsage`, `spillBytes`, `skew`, `dataQuality`, `avg5`, `diskReads`, `diskWrites`, `totalSessions`. |
| `GET` | `/api/hosts/{host_name}/running-queries` | Get paginated per-host process/query details. Query params: `page_size` (default 50), `page_token`. Idle session processes are grouped by session ID and returned with `isIdle=true`, parsed `queryKey.ccnt` when available, `dbName`/`queryText` from coordinator query metadata when available, and runtime metrics. |
| `GET` | `/api/procfs/pid-proc-info` | Get paginated procfs process rows for a query/session. Query params: `ssid` (required), `hostname` or `segindex` (at least one required), optional `ccnt`, optional `slice_id`, `page_size` (default 50), `page_token`. Returns `pidProcData[]` and `nextPageToken`. Default sort is CPU descending. Rows are compact by default; full detailed procfs fields require `extended_procfs_stat: true`. |
| `GET` | `/api/errors` | Errors from the server logs, see [Errors](#errors-from-the-server-logs). |
| `GET` | `/api/stats/sessions` | Get session state statistics (counts by state). Query param: `show_own`; returns `hiddenOwn` as in `/api/sessions`. |
| `GET` | `/api/extensions` | List installed extensions (optional `database_name` param) plus the `available[]` installable extension catalog. The lists are cached; `refresh=true` reads them again. `readAt` is the time they were read. Each `databases[]` entry may include `error`; if the available catalog fails the response still returns installed data with top-level `availableError`. |
| `GET` | `/api/extensions/consistency-check` | Compares the installed extensions on the segments with the coordinator, on every request. Per extension: `checkStatus` (`consistent` or `inconsistent`), `versionsByHost` (default version in the extension files, empty if missing) and `problems[]` (`host`, `message`). `hosts[]` lists the compared hosts: the coordinator and the hosts with an acting primary. The standby coordinator, hosts with only mirrors, and shared libraries are not checked. `databaseErrors[]` lists databases that could not be read. |
| `GET` | `/api/databases` | List available databases |
| `GET` | `/api/auth/me` | State of the login: `enabled`, `authenticated`, `user`, and the ways to sign in: `databaseLogin` and `providers[]` (`name`, `displayName`). |
| `GET` | `/api/auth/oidc/login` | Start a single sign-on in the browser. Query params: `provider`, `return` (page of the UI to open afterwards; anything else becomes `/`). Redirects to the provider. |
| `GET` | `/api/auth/oidc/callback/{provider}` | Redirect URL for the provider. Sets the session cookie and redirects to the `return` page, on failure with `sso_error` = `cancelled`, `expired`, `denied`, `unavailable` or `failed`. |
| `GET` | `/api/operations` | Runs of cluster utilities, newest first: `enabled`, `available`, `reason`, `operations[]` (`id`, `kind`, `title`, `target`, `user`, `state`, `started`, `finished`, `steps[]`, `items[]`, `checking`, `message`, `nextSteps[]`). `state` is `running`, `succeeded`, `failed`, `canceled` or `interrupted` (unknown). The commands in `steps[]` are empty below operator. |
| `GET` | `/api/operations/detail` | One operation. Query param: `id`. |
| `GET` | `/api/operations/log` | A part of the output: `text`, `offset`, `next`, `size`. Query params: `id`, `offset` (`-1` is the last part). Operator and admin. |
| `POST` | `/api/operations/cancel` | Asks the running utility of `{id}` to stop. `400` with the reason when that is not safe. Admin only, audited. |
| `GET` | `/api/backups` | History of `gpbackup`: `available`, `message`, `historyFile`, `summary`, `backups[]`, and `tools` (`directory`, `missing[]`, `hint`; `null` when not known). |
| `GET` | `/api/backups/detail` | One backup, query param `timestamp`: `backup`, `contents` (`schemas[]`, `tables[]`; `null` when it cannot be read), `problems[]` (missing files), `unchecked` (why the files were not checked), `neededBy[]`, `operationId`. |
| `GET` | `/api/backups/output` | `report` and `log` of `gpbackup` for `timestamp`, passwords and keys removed; empty when not found. Operator and admin. |
| `GET` | `/api/backups/objects` | `databases[]`, and `schemas[]` and `tables[]` of the query param `database`. Admin only. |
| `POST` | `/api/backups/run/preview` | What a backup would do, for `{database, type, schemas[], tables[], leafPartitionData, compression, compressionLevel, jobs, backupDir, pluginConfig, withStats}`: `changes[]`, `commands[]`, `warnings[]`, `blockers[]`, `confirm`, `hash`. Admin only, like all previews. |
| `POST` | `/api/backups/run` | Starts it: `{options, hash, confirm, reason}`. Returns the operation. `403` while operations are off, `409` when another backup or restore runs or the preview is out of date. Admin only, audited. |
| `POST` | `/api/backups/restore/preview`, `/api/backups/restore` | The same for a restore. The options are `{timestamp, database, replaceRows, schemas[], tables[], jobs, pluginConfig, analyze}`. |
| `GET` | `/api/backups/schedules` | `schedules[]` with `nextAt` and the last `runs[]`, and `readOnly` (why none runs). |
| `POST` | `/api/backups/schedules/preview` | A preview for a schedule that need not be saved, with the `next[]` times and `chains[]` (what retention would delete). |
| `POST` | `/api/backups/schedules/save`, `/api/backups/schedules/delete` | An empty `id` adds a schedule. `409` when `version` is not the current one. Admin only, audited with the old and the new value. |
| `POST` | `/api/backups/cleanup/preview`, `/api/backups/cleanup` | Deletes the old backups of the schedule `id` now. `confirm` is the name of the schedule. |
| `GET` | `/api/configuration/hba` | `pg_hba.conf` of the coordinator: `content`, `hash`, parsed `rules[]` (with `comment`, `warning`, `error`), `errors[]` of `pg_hba_file_rules`, `notLoaded`, `editable`, `interrupted`. While editing is off, passwords in options are hidden. Admin only, like all `hba` routes. |
| `POST` | `/api/configuration/hba/match` | The first rule for `{user, database, address, ssl, replication}`; an empty `address` is the Unix socket. `rule` is `null` when none matches. `content` checks a text that is not saved. |
| `POST` | `/api/configuration/hba/preview` | Checks `{hash, content}` without writing: `diff`, `errors[]`, `blocked[]` (who would lose access), `warnings[]`. `403` while editing is off, `409` when the file changed. |
| `POST` | `/api/configuration/hba/save` | Replaces the file with `{hash, content}` and reloads the server. `400` refused, `403` editing is off, `409` the file changed, `422` the change failed and the old file is back. Audited with the diff. |
| `GET` | `/api/configuration/hba/versions` | The files replaced by a save, newest first: `id`, `replacedAt`, `replacedBy`. |
| `GET` | `/api/configuration/hba/version` | The `content` of one version. Query param: `id`. |
| `GET` | `/api/configuration/hba/standby` | Compares the file of the standby coordinator: `configured`, `sameRules`, `diff`, or `error` when it could not be read. |
| `GET` | `/api/settings` | Read-only effective Command Center configuration snapshot. Requires the admin role when authentication is enabled. |
| `GET` | `/api/metrics/trends` | Host and cluster trends, see [Metric trends](#metric-trends). |
| `GET` | `/api/cluster/info` | Database identity parsed from the coordinator `SELECT version()` string: `system`, `version`, `postgresVersion`, `build`, `platform`, and the raw `raw` value. |
| `GET` | `/api/cluster/xid-age` | Worst per-database XID/MXID age across the coordinator and all segments, plus wraparound percentage and remaining transactions. |
| `GET` | `/api/cluster/replication` | Per-content primary/mirror WAL stream state, sync state/error, write/flush/replay lag, and LSN positions. |
| `GET` | `/api/cluster/vacuum` | Current per-segment VACUUM progress, autovacuum worker count, and the VACUUM backlog of the last maintenance scan. |
| `GET` | `/api/cluster/failover-history` | Segment changes from `gp_configuration_history`, newest first. Query params: `from` and `to` (RFC 3339, both optional), `page` (default 1), `page_size` (default 50, at most 200). |
| `GET` | `/api/storage` | Database sizes and spill files, cached for 2 minutes and shared by concurrent requests (`fromCache`, `stale`; `?refresh=true` reloads now), and disk use with `forecasts[]`. `schemas[]`, `tables[]` and `skew[]` come from the last maintenance scan (`scannedAt`, `skewCheckedAt`, `databaseErrors`). |
| `GET` | `/api/tables/activity`, `/api/tables/growth`, `/api/tables/history` | Use and size of tables, see [Table insights](#table-insights). |
| `GET` | `/api/recommendations` | Result, schedule and state of the maintenance scan. It never starts one, see [Maintenance scan](#maintenance-scan). |
| `GET` | `/api/databases/tree` | Databases, schemas and top-level tables, cached for 1 minute (`?refresh=true` reloads). Leaf partitions are collapsed under their root (`partitionCount`); use `/api/databases/table` to list them. An unreadable database keeps its entry with `error` and is listed in `databaseErrors`. |

### Metric trends

`GET /api/metrics/trends?from=&to=&step=&host=&scope=`

`from` and `to` are RFC 3339 times, `step` is in seconds, `host` limits the host series to one
host, and `scope=segments` leaves the coordinator host out of the cluster values. The last 30
minutes come from memory (`source: "memory"`), older ranges of up to 31 days from ClickHouse
(`source: "clickhouse"`; host series only with `host`). `longRange` says whether ranges over 30
minutes are available and, if not, the `reason`. Without ClickHouse a wider range returns what is in memory.

Each frame has `cluster.metrics` and `hosts[].metrics`, and `max` with the highest value when a
frame covers several samples. A metric that is missing is not known; it does not mean 0. CPU values
are fractions from 0 to 1. `hostReadBytesPerSec` / `hostWriteBytesPerSec` cover all disk I/O of the
host, `queryReadBytesPerSec` / `queryWriteBytesPerSec` only the query processes.

### Assignment Rules

The rules are stored in the database, by the extension
[query_assignment](../extensions/query_assignment/README.md).

| Endpoint | Role | Result |
|----------|------|--------|
| `GET /api/workload/assignment` | basic | `supported` is false without resource groups. `status` is `ready`, `not_available`, `not_loaded` or `not_created`. With `rules` in the order they are tried in, `enabled` for all rules, `ruleVersion`, and the names of `groups`, `roles` and `databases`. `editReason` says why the rules cannot be changed. |
| `GET /api/workload/assignment/check?role=&database=&application=&tags=` | basic | The `group` that a session would get, the `rule` that chose it, and the `roleGroup`. `fallback` is true when the group of the rule cannot be used. `role` is required. |
| `POST /api/workload/assignment/save` | admin | Replaces all rules. Written to the audit log with the old and new values. |

```json
{
  "rules": [
    {"name": "nightly", "group": "batch", "role": "", "database": "", "application": "", "tags": "app=etl;run=nightly", "enabled": true}
  ],
  "enabled": true,
  "ruleVersion": "1648ba90f4ca78722df8bd3b732ececb"
}
```

`rules`, `enabled` and `ruleVersion` are required. `409` means that the rules have changed since
`ruleVersion`, or that the extension is not ready. `403` means that editing is off
(`workload.assignment_edit_enabled`).

Rows of `/api/queries` and `/api/sessions`, and a running query or session, have `queryTags` and
`assignmentRule` when the session's last transaction had tags or matched a rule.

### Maintenance scan

| Method | Path | Role | Description |
|--------|------|------|-------------|
| `GET` | `/api/recommendations` | basic | `recommendations[]`, `counts` by kind, `thresholds` with `limits` (who changed them), `databases[]` (`scannedAt`, `durationMs`, `tables`, `warnings[]`), `databaseErrors[]` and `scan` |
| `POST` | `/api/recommendations/run` | operator | Start a full scan. `202` with the state; `409` when one is running. |
| `POST` | `/api/recommendations/limits` | admin | `{"version": 0, "limits": {"vacuumMinDeadTuples": 1000, "vacuumDeadTuplePercent": 20, "vacuumBloatPercent": 30, "vacuumAoInvisiblePercent": 10, "analyzeMinModifiedRows": 1000, "analyzeModifiedPercent": 20, "indexBloatPercent": 100, "freezeMinAge": 200000000, "skewMinCoefficient": 50}}`; `limits: null` goes back to the config file. The next scan uses them. `version` is `limits.version` of the `GET`; `409` as below. |
| `POST` | `/api/recommendations/schedule` | admin | `{"enabled": true, "start": "01:00", "end": "05:00", "version": 0}`. `version` is `scan.version` of the schedule that was edited; `409` when it was changed meanwhile or when `recommendations.state_file` is not set. |

`scan` has `schedule`, `fromConfig`, `version`, `editable`, `timeZone`, `nextRun`, `running` and
`lastRun`. The `outcome` of a run is `completed`, `partial` (some databases failed), `failed`,
`out_of_time` or `interrupted`.

A recommendation has `kind` (`VACUUM`, `FREEZE`, `ANALYZE`, `REINDEX`, `SKEW`), `severity`, `score`
(100 is the threshold), `reason`, `measurements[]`, `suggestion` (SQL), `lock` and `cost`. A finding
about partitions is reported once for the table, with `partitionCount` and the worst `partitions[]`.

### Table insights

All three are read-only and need the basic role. Bad parameters return `400`.

- `GET /api/tables/activity?database=&search=&use=&days=30&minBytes=&sort=size&order=desc&page=1&pageSize=20`
  lists the largest tables of each database. `use` is `cold` (no read for `days`, and observed for at
  least as long), `unclear` (no known read, but observed for a shorter time) or `read`. `sort` is
  `size`, `lastRead`, `lastWrite` or `name`. The answer has the sums `cold`, `unclear`, `read` and
  `other` (tables that are not listed). `databases[]` says where the data comes from: `source` is
  `gp_relaccess_stats` or `counters`, and `relaccess` is `active`, `disabled`, `not_installed`,
  `not_loaded`, `not_available` or `failed`. With `counters`, `lastRead` and `lastWrite` are the time
  of the scan that saw the change, and `reads` and `writes` are `null`.
- `GET /api/tables/growth?days=30&database=&search=&page=1&pageSize=20` returns `databases[]`,
  `points[]` for a chart and `items[]`, the fastest growing tables first. `bytesPerDay` is `null` when
  the sizes span less than a day.
- `GET /api/tables/history?database=&schema=&table=&days=30` returns `use` and the size `points[]` of
  one table. `use` is `null` when the last scan does not list the table.

`growth` and `history` read ClickHouse. `history.available` is `false`, with a `reason`, when it is
not configured or its schema is too old; `502` means that it did not answer.

### Errors from the server logs

`GET /api/errors` returns the groups of log records that the agents collected
(`log_errors` in the configuration). The `self` role gets the errors of its own
queries only: groups with a query in which every sample names exactly this user.

Query parameters, all optional: `host`, `segment` (-1 is the coordinator),
`severity` (`WARNING`, `ERROR`, `FATAL`, `PANIC`), `sqlstate` (a code or its
first characters, for example `22`), `scope` (`query` or `server`), `ssid`,
`ccnt`, `from` / `to` (RFC 3339; a group matches when it overlaps the range),
`sort` (`time`, newest first, or `count`), `page` (from 1) and `page_size`
(default 20, at most 200).

| Field | Description |
|-------|-------------|
| `enabled` | False when `log_errors.enabled` is false on the coordinator. The lists are empty then. |
| `source` | `memory` or `archive`: where `counts`, `totalGroups` and `groups[]` come from. |
| `longRange` | `available` is true when there is an archive, otherwise `reason` says what is missing. `memorySeconds` is how far back the memory goes (`log_errors.retention`). |
| `counts` | Log records per severity. The `severity` filter does not apply here, the others do. |
| `totalGroups`, `groups[]` | Number of matching groups, and one page of them. A group has `host`, `segindex`, `dbid`, `ssid` and `ccnt` (0 for a server event), `severity`, `sqlstate`, `count`, `firstTime`, `lastTime` and `samples[]`. |
| `samples[]` | Distinct messages with `time`, `message`, `hint`, `user`, `database`, `remoteHost`, `pid` and `sliceId`. `detail`, `context` and `statement` are present only with `capture_statement`. |
| `hosts[]` | Reading state of every host: `state` is `ok`, `problem`, `disabled`, `unsupported` (older agent) or `unreachable`. `sources[]` has one entry per instance with `logFile`, `error`, `backlogBytes`, `skippedBytes` and `malformedRecords`. |
| `droppedGroups` | Groups removed because of `max_cluster_groups`; per host because of `max_groups`. |

The archive in ClickHouse is read when the range starts before what memory holds, and for a
`ssid` without errors in memory when `from` is missing or memory can be incomplete. It can be
about 10 seconds behind. A query with some errors in memory is answered from memory, even when
`max_cluster_groups` removed others. `hosts[]` and `droppedGroups` are always from memory. HTTP 502 means
that ClickHouse did not answer or has no `log_errors_part` table.

### Settings Endpoint

#### GET /api/settings

Returns a read-only snapshot of the running Command Center instance and its
effective configuration. When authentication is enabled, the caller must be an
admin: unauthenticated requests return `401` and all other roles return
`403`. The endpoint never returns passwords, session secrets, or certificate and
key file paths.

```json
{
  "generatedAt": "2026-12-18T10:16:34Z",
  "readOnly": true,
  "instance": {
    "clusterId": "cbdb-220",
    "role": "coordinator",
    "uptimeSeconds": 125,
    "uiPort": 1441,
    "grpcPort": 1432,
    "csvPort": 1440,
    "grpcListenAddress": "0.0.0.0",
    "csvListenAddress": "0.0.0.0",
    "uiListenAddress": "0.0.0.0",
    "build": {
      "version": "v0.0.0-20261218101634-90ca727c24e5",
      "revision": "90ca727c24e5703a6823fcc2bb36c6ba7d8f84b8",
      "buildTime": "2026-12-18T10:16:34Z",
      "goVersion": "go1.25.10",
      "vcsModified": false
    }
  },
  "security": {
    "authEnabled": true,
    "signInMethods": ["Database role", "Example SSO"],
    "sessionTtlSeconds": 43200,
    "adminRoles": ["gpadmin"],
    "operatorRoles": ["cc_operator"],
    "defaultRole": "basic",
    "basicRoles": [],
    "auditLogLimit": 1000,
    "uiTlsEnabled": true,
    "grpcTlsEnabled": true,
    "grpcClientCertRequired": true,
    "csvTlsEnabled": true
  },
  "monitoring": {
    "procfsEnabled": true,
    "planNodeProgressEnabled": false,
    "procfsRefreshSeconds": 15,
    "procfsRetentionSeconds": 1800,
    "sessionRefreshSeconds": 30,
    "queriesRefreshSeconds": 1,
    "alertsEnabled": true,
    "alertEvaluationSeconds": 15,
    "alertHistoryLimit": 500,
    "alertRuleCount": 20,
    "enabledAlertRuleCount": 18,
    "probesEnabled": true,
    "probeIntervalSeconds": 60,
    "probeCustomSql": false,
    "workloadRulesEnabled": true,
    "workloadRuleEvaluationSeconds": 15,
    "workloadRuleHistoryLimit": 200,
    "workloadRuleCount": 2,
    "workloadRuleEnabledCount": 2,
    "workloadRuleDryRunCount": 2,
    "workloadRuleEnforceCount": 0
  },
  "sqlEditor": {
    "enabled": true,
    "maxRows": 500,
    "statementTimeoutSeconds": 30,
    "historyLimit": 100,
    "writeRoles": ["admin"]
  }
}
```

Durations are returned as seconds. `instance.build.revision` and `buildTime`
come from Go build metadata and may be empty for builds without VCS info.
`security.adminRoles` / `operatorRoles` / `defaultRole` / `basicRoles`, `sqlEditor.allowedRoles` / `writeRoles` and all count
fields reflect the effective startup configuration. The `Settings` page in the
UI renders this response as a read-only view; changing values requires editing
`cloudberry-command-center.yaml` and restarting the service.

### MPP Guardrail Endpoints

| Method | Path | Description |
|--------|------|-------------|
| `GET` | `/api/cluster/xid-age` | `databases[]` entries have `database`, `xidAge`, `mxidAge`, `xidWraparoundPercent`, `mxidWraparoundPercent`, `wraparoundPercent` (worst of XID/MXID), and `remaining`. `age()` and `mxid_age()` are evaluated locally on the coordinator and each segment before taking the worst value. `maxXidAge`, `maxMxidAge`, `maxXidWraparoundPercent`, `maxMxidWraparoundPercent`, and `maxWraparoundPercent` are the report maxima. All databases (including templates) are included; ages are cumulative, not time-window values. `wraparoundLimit` is `2147483647`. |
| `GET` | `/api/cluster/replication` | `summary` contains `streams`, `streaming`, `synchronized`, `notSynchronized`, and `maxReplayLagSeconds`. Each `streams[]` entry has `content` (`-1` = coordinator standby), `primaryHost`, `mirrorHost`, `state`, `syncState`, `syncError`, `writeLagSeconds`, `flushLagSeconds`, `replayLagSeconds` (nullable), and `sentLsn`/`writeLsn`/`flushLsn`/`replayLsn`. |
| `GET` | `/api/cluster/vacuum` | `progress[]` unions coordinator-local `pg_stat_progress_vacuum` (segmentId `-1`) with `gp_dist_random('pg_stat_progress_vacuum')` and includes `segmentId`, `pid`, `database`, `relation`, `phase`, and heap-block/dead-tuple counters. `inProgress` and `autovacuumWorkers` are summary counts. `backlog[]` has the VACUUM recommendations of the last maintenance scan, with `backlogTotal` and an optional non-fatal `backlogError`. |
| `GET` | `/api/cluster/failover-history` | `events[]` with `total`, `page` and `pageSize`. `current` counts the segments that are `down` or in `notPreferredRole` now. Each entry has `time`, `dbid`, `content` (null if the segment no longer exists), `hostname` and `port` (the current ones, because the history records only the dbid; empty and `0` if unknown), and the original `description`. Rows written by the fault tolerance service (FTS) also have `state` (`role`, `status`, `mode`, as in `gp_segment_configuration`) and `event`: `promoted`, `demoted`, `down`, `up`, `in_sync`, `out_of_sync`, or `state_reported` if the earlier state is not known. |

The XID and replication responses also feed built-in alert rules `xid_age_high`
(threshold in percent of the XID or MXID wraparound limit, default 50; detail
includes both ages) and `replication_lag` (threshold in seconds, default 60).
Both are reported through the existing `/api/alerts` active/history/acknowledgement
flow.

If an alert data source fails, other sources continue to be evaluated and the
existing alerts for the unavailable source are preserved. A `data_collection_error`
warning is raised while its source is failing.

### Search by pattern, application and error

- `q_regex` is matched against the SQL text with [RE2](https://github.com/google/re2/wiki/Syntax).
  It is case-sensitive and matches anywhere in the text; `(?i)` ignores the case and `^` starts
  at the beginning. The limits are 500 bytes and 15 seconds, and a pattern with many or large
  repeat counts, such as `(.*[0-9].{100}){5}`, is refused as too complex. An invalid pattern
  returns HTTP 400 with the reason, and a search that takes too long returns HTTP 504. The
  `self` role finds only its own queries, whatever the pattern is.
- `application` is a part of the application name. The archive keeps this name with the
  session samples (`session_send_metric_interval`), not with the statements. A statement is
  found when its session was sampled with this name up to an hour before or after the time
  range, so statements of very short sessions can be missing.
- `error` is a part of the error text, which rows return as `errorMessage`. Statements archived
  by an older version have no error text. Combined (`SK_AGGREGATED`) rows never have one, and
  no application name either.

### Usage

`GET /api/usage?from=&to=&timezone=&group_by=&sort=&order=&page=&page_size=`

| Parameter | Description |
|-----------|-------------|
| `from`, `to` | Required RFC 3339 times, at most 186 days apart. A statement counts when it ended in the range. |
| `timezone` | IANA name for the days of `days[]`; default `UTC`. |
| `group_by` | `role` (default), `role_group`, `database`, `resource_group` or `application`. |
| `role`, `role_group`, `database`, `resource_group`, `application` | Exact names. An empty value is a value too: no name, or in no role group. |
| `sort` | `name` or a field of the numbers below; default `cpuSeconds`. |
| `order` | `desc` (default) or `asc`. |
| `page`, `page_size` | Default 1 and 50, at most 200 rows. |

The response has `total`, `previousTotal`, `days[]` and `rows[]` (`name`, `kind`, `current`,
`previous`). The numbers are `queries`, `runSeconds`, `queueSeconds`, `cpuSeconds`, `readBytes`,
`writeBytes`, `spillBytes`, `errors` and `canceled`; see "Usage reports" in the README for what they
mean. `kind` is empty, `unknown` (not recorded), `none` (in no role group) or `rest` (all groups
after the first 10000). `previousComplete` is false when the archive does not cover the previous
period, so that a comparison would mislead. `completeUntil` is the time up to which all short
queries have arrived, `archiveFrom` the start of the archive of this cluster, `legacyQueries` the
number of queries recorded before schema version 7, and `running` the queries that run now and are
not counted (`null` when not known). Without the archive the response is
`{"available": false, "message": "...", "maxDays": 186}`.

`GET /api/usage/export` takes the same parameters and `format`; see "Exports".

`/api/history/queries` and `/api/history/export` with `usage=true` return the archived rows behind
a number. They need `from` and `to` and take the exact names as `usage_role`, `usage_role_group`,
`usage_database`, `usage_resource_group` and `usage_application`. The `self` role gets HTTP 400.

Scheduled reports, all for admins. Saving, deleting and sending are written to the audit log.

| Method | Path | Description |
|--------|------|-------------|
| `GET` | `/api/usage/reports` | `available`, `message`, `channels[]` with the allowed `recipients`, and `reports[]` with `nextAt`, `runs[]` and, when a report can no longer be sent, `problem`. |
| `POST` | `/api/usage/reports/save` | Create (no `id`) or change a report: `name`, `enabled`, `groupBy`, `sortBy`, `frequency` (`daily`, `weekly`, `monthly`), `weekday` (0 = Sunday), `monthDay` (1 to 28), `time` (`HH:MM`), `timezone`, `channel`, `recipients`, `version`. HTTP 409 when somebody else changed the report. |
| `POST` | `/api/usage/reports/delete` | `{"id": "...", "version": 2}` |
| `POST` | `/api/usage/reports/send` | `{"id": "..."}` sends the report now. HTTP 502 when the delivery fails. |
| `POST` | `/api/usage/reports/preview` | Takes a report, saved or not, and returns `subject`, `html` and `fileName`. Sends nothing. |

### Exports

The export endpoints take the query params of their list endpoint, ignore the page
params, and add `format`: `csv` (default) or `json`; any other value returns HTTP 400.
Any signed-in user may export (the `self` role only its own rows), and each export is written to the audit log.

- **JSON**: `{"generatedAt": "...", "truncated": false, "rows": [...]}`. Rows have the
  field names of the list endpoint, and history rows also have `totalUserSeconds`,
  `totalKernelSeconds`, `totalVmPeakKb`, `totalReadBytes`, `totalWriteBytes` and
  `planCost` (0 when no plan was archived). History rows of both formats have `errorMessage`. `queryId` and `planId` are strings.
- **CSV**: a flat selection of the same fields. Nested fields have a dotted name, such
  as `queryKey.ssid`. Text that starts with `=`, `+`, `-`, `@`, a tab or a carriage
  return gets a leading `'`, so that a spreadsheet does not run it as a formula.
  Numbers are never changed. `null` is an empty cell.

`totalRss` is in memory pages, as archived, not in bytes.

A usage export has one row per group with the period, the numbers, the share of CPU time and
the numbers of the previous period (`previous`, `null` when the archive does not cover it).

A history export has at most the newest 10000 rows. When more rows match, the response
has the header `X-Truncated: true`, and JSON has `"truncated": true`. When an export
fails after it has started, the server aborts the connection, so an incomplete download
is reported as failed.

### Alert Endpoints

| Method | Path | Description |
|--------|------|-------------|
| `GET` | `/api/alerts` | Active alerts, history, rules and `notifications[]`, the state of each notification channel: `name`, `type`, `lastSuccessAt`, `lastError` and `lastErrorAt` (the last failure, cleared by a success; never holds an address or a secret), `pending` (events waiting) and `dropped` (events given up on). Query alerts carry the shortened SQL in `queryText`. |
| `POST` | `/api/alerts/ack` | Acknowledge an active alert: `{"id": "alert-000123"}`. Requires operator or admin. |
| `POST` | `/api/alerts/rules/save` | Create an alert rule, or change the one with `rule.id`: `{"version": 3, "rule": {"name": "Hot host", "condition": "host_cpu_high", "enabled": true, "severity": "critical", "threshold": 95, "forSeconds": 60, "channels": ["oncall"]}}`. `condition` is the id of a built-in rule. `version` is `rulesVersion` of `GET /api/alerts`. Requires admin and is audited with the old and new rule. HTTP 400 for an invalid rule or a rule of the config file, 404 for an unknown id, 409 when the rules changed meanwhile or cannot be edited (`rulesReadOnly`). |
| `POST` | `/api/alerts/rules/delete` | Delete a rule made in the UI: `{"version": 3, "id": "custom-1"}`. Requires admin; errors as above. |
| `POST` | `/api/alerts/rules/mute` | Hold back the notifications of any rule: `{"version": 3, "id": "segment_down", "minutes": 60}`, at most 30 days; `0` ends the mute. Requires admin; errors as above. |
| `GET` | `/api/alerts/rules/preview` | What a rule with `?condition=...&threshold=...` finds in the data of the last evaluation: `highest`, `total`, up to 5 `matches`, or `unavailable` with the reason. Requires admin. |
| `POST` | `/api/alerts/test-notification` | Send a test message: `{"channel": "oncall"}`. Requires admin and is audited. Only a configured channel name is accepted; other fields return HTTP 400. Returns `{"ok": true}`, HTTP 404 for an unknown channel, or HTTP 502 when delivery fails. |

### Workload Rule Endpoints

| Method | Path | Request Body | Description |
|--------|------|-------------|-------------|
| `GET` | `/api/workload/rules` | | Rules in the order of evaluation, `history` (newest first), `summary`, `lastCheck` and `version` |
| `POST` | `/api/workload/rules/save` | `{"version": 3, "rule": {...}}` | Create a rule, or change the one with `rule.id` |
| `POST` | `/api/workload/rules/delete` | `{"version": 3, "id": "custom-1"}` | Delete a rule |
| `POST` | `/api/workload/rules/reorder` | `{"version": 3, "ids": ["custom-2", "custom-1"]}` | Set the order; `ids` has every rule with `source: "ui"` once |
| `POST` | `/api/workload/rules/import` | `{"version": 3, "rules": [{...}]}` | Add rules at the end, all or none |
| `POST` | `/api/workload/rules/test` | `{"rule": {...}}` | What a rule, saved or not, matches now; changes nothing |

Reading needs basic, everything else admin. All changes are audited with the old and
new value, and return the new state in the form of the `GET`.

```json
{
  "name": "Cancel skewed ETL queries",
  "enabled": true,
  "conditions": [{"type": "query_cpu_skew_percent", "threshold": 60}, {"type": "query_cpu_seconds", "threshold": 1800}],
  "forSeconds": 60,
  "role": "etl", "database": "", "resourceGroup": "", "applicationName": "", "queryPattern": "",
  "includeSuperusers": false, "excludeIdleInTransaction": false,
  "action": "terminate_query", "targetResourceGroup": "",
  "enforce": false
}
```

The fields mean the same as in the config file, see "Workload rules" in the README.

- `version` is the one from the last `GET`. When the rules have changed since then, the
  answer is HTTP 409. It is also 409 when rules cannot be edited; `readOnlyReason` says why.
- HTTP 400 has a text that says what is wrong with the rule, 404 means there is no such rule.
- A new rule with `enforce: true` returns 400. Imported rules become dry runs, and get
  another name when theirs is taken.
- Rules with `source: "file"` come from the config file and cannot be changed.
- History entries have `conditions` with the `value` seen, and `result`: `dry_run`,
  `logged`, `success`, `skipped` (the query had ended or is protected) or `error`.
- The test returns `inScope` (sessions that the filters select), `total`, the first 50
  `matches`, `protected` (superuser sessions that match), `unseen` (sessions that run a
  statement which the collector did not report, so no rule applies) and `unknown` (per condition,
  sessions in scope without a known value).

### Probe Endpoints

| Method | Path | Description |
|--------|------|-------------|
| `GET` | `/api/probes` | `probes[]` with their settings and `recent[]`, the latest 60 results (oldest first): `time`, `status` (`ok`, `failed`, or `skipped` while the coordinator is down), `elapsedMs` (`null` without an answer) and `error`. `version` is needed for a change, `readOnly` says why nothing can be changed, and `customSql` is false when own probes do not run. |
| `GET` | `/api/probes/history` | Results of one probe. Query params: `id`, `from`, `to` (default: the last 24 hours, at most 31 days). Returns `points[]` (`time`, `averageMs`, `maxMs`, `runs`, `failed`, `skipped`), one per `stepSeconds`, and `failures[]`, the latest 50 failed runs. `source` is `clickhouse`, or `memory` with one point per run and a `note`. |
| `POST` | `/api/probes/save` | Create or change a probe: `{"version": 3, "probe": {"id": "probe-1", "name": "Orders", "database": "sales", "sql": "SELECT count(*) FROM orders", "intervalSeconds": 60, "timeoutSeconds": 10, "slowSeconds": 2, "enabled": true}}`. Without `id` it creates one. Requires admin and is audited. HTTP 409 when `version` is old or probes are read-only. |
| `POST` | `/api/probes/delete` | Delete a probe: `{"version": 4, "id": "probe-1"}`. Requires admin and is audited. The archived results stay. |

### Action Endpoints

| Method | Path | Request Body | Description |
|--------|------|-------------|-------------|
| `POST` | `/api/action/terminate-session` | `{"sess_id": 123, "tm_id": 0, "reason": "maintenance"}` | Terminate a session |
| `POST` | `/api/action/terminate-query` | `{"ssid": 42, "ccnt": 1, "reason": "maintenance"}` | Terminate a query |
| `POST` | `/api/action/terminate-queries` | `{"queries": [{"ssid": 42, "ccnt": 1}], "reason": "maintenance"}` | Cancel up to 100 queries |
| `POST` | `/api/action/terminate-sessions` | `{"database": "mydb", "username": "user", "query_id": 0, "reason": "maintenance"}` | Bulk terminate sessions |
| `POST` | `/api/action/move-query-rsg` | `{"ssid": 42, "ccnt": 1, "resource_group_name": "rg1"}` | Move query to resource group |

Single-session termination and query cancellation return gRPC `NotFound` (HTTP 404)
when the database lookup finds no session. Bulk termination also returns `NotFound`
when no sessions match the filters. A session that disappears after bulk selection
is reported as a per-session error, alongside the other bulk results.

Query cancellation checks `ccnt`. When the query has already ended, or the session
runs another one, the call returns gRPC `FailedPrecondition` (HTTP 409) and cancels
nothing. Refresh the list before trying again. Utility statements are not reported
by default (`gpsc.enable_utility`), so they can only be stopped by terminating the
session.

`terminate-queries` checks every query the same way and returns HTTP 200 with one
result per query, in request order: `{"results": [{"ssid": 42, "ccnt": 1, "status":
"cancelled"}]}`. `status` is `cancelled`, `changed` (ended or replaced, nothing was
cancelled), `not_found` (no such session) or `failed`; `message` explains the last
three. Up to four queries are cancelled at a time, duplicates are ignored, and a batch
is given up after one minute. The audit log gets one entry per query.

`reason` is optional. The session's client sees it as `CC <user>: <reason>`. Control
characters are removed, line breaks become spaces, and the text is cut to 127 bytes,
the size the server keeps, without splitting a character. gRPC requests have the same
`reason` field, and `requested_by` for the user name.

### Resource Group Endpoints

| Method | Path | Role | Description |
|--------|------|------|-------------|
| `GET` | `/api/workload/groups` | basic | Groups with settings, roles and current usage. `supported` is false when the cluster uses resource queues. |
| `GET` | `/api/workload/groups/history?group=&from=&to=&step=` | basic | Usage over time from ClickHouse, as in [Metric trends](#metric-trends): `runningQueries`, `queuedQueries`, `cpuUsage` (0 to 1) and `memoryUsedBytes`. CPU and memory are the average over the hosts in `metrics` and the highest host in `max`. Without ClickHouse, `available` is false and `reason` says why. |
| `GET` | `/api/workload/groups/io` | basic | Disk throughput of the groups with an `io_limit`. Measures for at least a second on every segment, so do not poll it. HTTP 404 when gp_toolkit has no such statistics. |
| `POST` | `/api/workload/groups/preview` | admin | The SQL and warnings of a change. The body is that of the change plus `action`: `create`, `alter`, `drop` or `assign-role`. |
| `POST` | `/api/workload/groups/create` | admin | `{"group": "etl", "settings": {"cpu_max_percent": 40, "concurrency": 10}}` |
| `POST` | `/api/workload/groups/alter` | admin | `{"group": "etl", "fingerprint": "...", "settings": {"concurrency": 5}}` |
| `POST` | `/api/workload/groups/drop` | admin | `{"group": "etl", "fingerprint": "..."}` |
| `POST` | `/api/workload/groups/assign-role` | admin | `{"group": "etl", "role": "loader", "currentGroup": "default_group"}` |

In a group, `running`, `queueing`, `cpuPercent` (of all cores of the host) and `memoryMb`
are `null` when not known; `usageAt` is the time of the measurement. `-1` as a limit
means no limit. `edit` says whether changes are possible and, if not, why.

The `settings` are `concurrency`, `cpu_max_percent`, `cpu_weight`, `memory_quota` (MB) and
`min_cost`. `ioLimits` replaces the disk limits and is left out to keep them:
`[{"tablespace": "pg_default", "readMBps": null, "writeMBps": 50, "readIOPS": null, "writeIOPS": null}]`.
`"*"` means all tablespaces, `null` no limit, and an empty list removes all limits. It needs
`ioLimitSupported`. `fingerprint` is the value from `/api/workload/groups`. The changing endpoints
return HTTP 403 unless `workload.group_edit_enabled` and `auth.enabled` are set, 400 for a change that is not
allowed, 404 for an unknown group or role, and 409 when the group, the tablespaces or the role's group
have changed since they were read, or the cluster does not use resource groups. A change with
warnings needs `confirmedWarnings`, the list of warnings from the preview; when they are
not those of the change any more, the answer is 409.

The statements cannot share a transaction. Once they have started, the answer is HTTP 200:

```json
{
  "outcome": "partial",
  "results": [
    {"sql": "ALTER RESOURCE GROUP \"etl\" SET concurrency 5", "status": "applied"},
    {"sql": "ALTER RESOURCE GROUP \"etl\" SET cpu_weight 200", "status": "failed", "error": "..."},
    {"sql": "ALTER RESOURCE GROUP \"etl\" SET min_cost 10", "status": "not_run"}
  ],
  "group": {"name": "etl"}
}
```

`outcome` is `applied`, `partial`, `failed` (nothing changed) or `unknown`: the connection
broke, and the statement with status `unknown` may have taken effect. `group` is the
group as read after the change. The audit log gets one entry per statement.

### Static Assets

All non-API paths serve the embedded SPA frontend. Unknown paths fall back to `index.html`
for client-side routing.

### Error Responses

| HTTP Status | Condition |
|-------------|-----------|
| `400 Bad Request` | Missing or invalid required parameters / invalid JSON body. |
| `401 Unauthorized` | No valid session. |
| `403 Forbidden` | The role may not use the route. |
| `404 Not Found` | Unknown route or object; also an object of another user for the `self` role. |
| `405 Method Not Allowed` | Wrong HTTP method (e.g., POST to a GET endpoint). |
| `500 Internal Server Error` | gRPC method returned an error. |
| `503 Service Unavailable` | Coordinator or action server not initialized. |

### Configuration

Set `ui_port` in `cloudberry-command-center.yaml` to enable the JSON HTTP / Web UI server. Set to `0` to disable (default).

```yaml
ui_port: 1441
ui_listen_address: "::1"   # default; see the README before you expose it
```

---

## Proto file layout

```
api/proto/
├── agent_coordinator/
│   ├── get_service.proto   # GetGPInfo
│   └── action_service.proto # ActionService
└── common/
    ├── metrics.proto       # GPMetrics, QueryKey, SegmentKey, QueryInfo, GpPidProcInfo, RuntimeMetrics, DataQuality, Skew
    └── session.proto      # SessionKey, SessionInfo, SessionState, QueryDesc
```

All timestamps use `google.protobuf.Timestamp` (RFC 3339 / Unix time).
