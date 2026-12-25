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

# Historical statistics flow

This page describes how historical archive data is written by the Coordinator-host Apache Cloudberry Command Center process and how to add a custom archive writer.

## Overview

Historical data is produced from three independent streams:

1. **session statistics** produced by [`SendSessionMetrics`](../internal/coordinator/background.go:324);
2. **finished query statistics** produced from [`ArchiveQuery`](../internal/coordinator/archiver.go:79);
3. **finished segment metrics** produced from [`ArchiveQuery`](../internal/coordinator/archiver.go:79).

The Coordinator background startup creates the source channels in [`InitBG`](../internal/coordinator/background.go:814) and starts the writer pipeline through [`launchArchiveWriters`](../internal/coordinator/background.go:281).

## Writer pipeline

Archive writes are multiplexed through an interface defined in [`archive_writer.go`](../internal/coordinator/archive_writer.go:17). The interface has three batch-oriented methods:

- [`StoreSessions`](../internal/coordinator/archive_writer.go:26) writes session-stat batches;
- [`StoreQuery`](../internal/coordinator/archive_writer.go:29) writes finished-query-stat batches;
- [`StoreSegmensMetrics`](../internal/coordinator/archive_writer.go:33) writes finished-segment-metric batches. The misspelling is kept for compatibility with existing code.

The current implementation is file-based and lives in [`file_writer.go`](../internal/coordinator/file_writer.go:30). It writes JSONL data into rotating files and preserves the historical behavior from the previous implementation.

The processor implementation lives in [`batch_processor.go`](../internal/coordinator/batch_processor.go:30). There are three typed processors, but their behavior is intentionally identical:

1. read messages from a source channel for one batch interval;
2. place one batch into an internal pipe channel;
3. keep up to 60 queued batches by default;
4. process the oldest queued batch;
5. give each write one second by default;
6. count a successful batch as processed;
7. drop the batch on write error or timeout;
8. drop a newly collected batch if the pipe channel is full.

This design prevents the writer from accumulating unbounded historical data during a slow or unavailable archive destination.

```mermaid
flowchart LR
    Producers[session and archive producers] --> Source[typed source channels]
    Source --> Collector[one second batch collector]
    Collector --> Pipe[bounded pipe channel]
    Pipe --> Processor[oldest batch processor]
    Processor --> Writer[ArchiveWriter]
    Writer --> File[file writer]
    Writer -. future .-> Custom[custom database writer]
```

## Configuration

Legacy file archive settings remain in [`ArchiverConfigType`](../internal/config/config.go:37) and continue to be used for the file writer:

```yaml
arch_config:
  sessions_file: sessions.json
  queries_file: queries.json
  segments_file: segments.json
  max_file_size: 419430400
  file_record_limit: 1048576
```

A writer configuration section is available through [`WriterConfig`](../internal/config/config.go:54) and [`WriterTarget`](../internal/config/config.go:71). The list under `targets` is fanned out: each enabled target gets its own independent batch-processor pipeline (bounded queue, write timeout, drops), so a slow target never stalls or drops writes for the others. `targets[0]` must be an enabled `file` target.

```yaml
writers:
  batch_interval: 1s
  write_timeout: 1s
  batch_queue_size: 60
  targets:
    - type: file
      enabled: true
      sessions_file: sessions.json
      queries_file: queries.json
      segments_file: segments.json
      max_file_size: 419430400
      file_record_limit: 1048576
```

### ClickHouse target

A `type: clickhouse` target streams the same three JSONL streams directly into the production schema tables `cloudberry_command_center.sessions_part`, `cloudberry_command_center.statements_part` and `cloudberry_command_center.segments_part` using native batch inserts (one `PrepareBatch`/`Send` per pipe batch). Column values come from the same JSON the file writer emits, so file and ClickHouse stay consistent. It can run alongside the file target:

```yaml
writers:
  targets:
    - type: file
      enabled: true
      sessions_file: sessions.json
      queries_file: queries.json
      segments_file: segments.json
      max_file_size: 419430400
      file_record_limit: 1048576
    - type: clickhouse
      enabled: true
      addrs: ["clickhouse-1:9000", "clickhouse-2:9000"]
      database: cloudberry_command_center
      user: cloudberry_command_center_writer
      # password: leave empty here and supply via CLOUDBERRY_COMMAND_CENTER_CH_PASSWORD
      tls:
        enabled: true
        ca_file: /etc/cloudberry-command-center/ch-ca.pem
```

An enabled `clickhouse` target requires a non-empty `addrs`; the password is read from the `CLOUDBERRY_COMMAND_CENTER_CH_PASSWORD` env var when omitted from the file. Connections are opened lazily, so an unreachable server at startup does not crash the process or affect the file target — its batches are dropped per-batch until it recovers. Apply the schema out of band with `cloudberry-command-center --dump-schema` / `--migrate-only` (add `--replicated` for the clustered `ReplicatedReplacingMergeTree` + `Distributed` variant).

#### Schema versions

The embedded migrations carry a schema version. It is stored in `cloudberry_command_center._schema_meta`
and checked by `--verify-schema`. The current expected version is **7**.

| Version | Migration | Change |
|---------|-----------|--------|
| 1 | `0001_init` | Initial schema: `sessions_part`, `statements_part`, `segments_part` (plus the `Distributed` wrappers in the replicated variant). |
| 2 | `0002_plan_json` | `plan_json` and `analyze_json` columns in `statements_part` and `segments_part`. |
| 3 | `0003_metrics` | Metric history: `host_metrics_part`, `cluster_metrics_part`, `host_filesystem_part`, `resgroup_metrics_part` (plus the `Distributed` wrappers in the replicated variant). |
| 6 | `0006_probes` | Results of the probe queries: `probe_results_part` (plus the `Distributed` wrapper in the replicated variant). |
| 4 | `0004_table_sizes` | `table_sizes_part` with the table sizes of each maintenance scan (plus the `Distributed` wrapper in the replicated variant), and the `analyze_text` column in `statements_part`. |
| 5 | `0005_log_errors` | Errors from the server logs: `log_errors_part` (plus the `Distributed` wrapper in the replicated variant). |
| 7 | `0007_usage_reports` | `agg_key`, `application_name` and the `usage_*` columns in `statements_part`; `agg_key` is added to the sorting key. |

Schema v7 has the numbers of the Usage page. The older `total_*` columns cannot be added up:
they count CPU time inside functions twice, and aggregated rows hold several statements.

- `usage_statements` - statements that clients sent; 0 for a statement inside a function.
- `usage_run_seconds`, `usage_queue_seconds`, `usage_errors`, `usage_canceled` - sums over those statements.
- `usage_cpu_seconds`, `usage_read_bytes`, `usage_write_bytes`, `usage_spill_bytes` - sums over the
  coordinator and all segments, without the part that the calling statement reports already.
- `application_name` - `NULL` when the session ended before it was read.
- `agg_key` - tells aggregated rows apart that differ only in resource group or application.

The `usage_*` columns are `NULL` in rows written before the upgrade. Read the table with `FINAL`:
a batch that was written twice has double rows until ClickHouse merges the parts.

Schema v2 adds `plan_json` and `analyze_json` (`Nullable(String) CODEC(ZSTD(3))`) right
after `plan_text`. They carry the `EXPLAIN (FORMAT JSON)` and `EXPLAIN (ANALYZE, FORMAT JSON)`
payloads from `QueryInfo`.

Values to expect in the new columns:

- `''` (empty string) - the row was written by the service, but the extension sent no
  payload (JSON plans disabled or an older extension). The writer serializes with
  `EmitUnpopulated`, so the empty field is still present in the JSONL.
- `NULL` - the row was written before the upgrade to v2.
- `segments_part` always holds `''`: `ArchiveQuery` trims `QueryInfo` for segment rows
  (they do not carry `plan_text` either).
- `SK_AGGREGATED` rows carry the first non-empty `plan_json`/`analyze_json` seen in the
  bucket, the same way `plan_text` is taken from the first query of the bucket.

Operator note for the upgrade: run `cloudberry-command-center --migrate-only` with the new binary **before**
starting the service. The service start path never migrates and never verifies the schema.
Against a v1 database `--verify-schema` returns `ErrSchemaUpgradeRequired`, and a running
ClickHouse target drops every `statements`/`segments` batch, because the columns it inserts
do not exist. The file target is not affected.

#### Metric history (schema v3 and v6)

| Table | One row per | Interval | Default TTL |
|-------|-------------|----------|-------------|
| `host_metrics_part` | host | procfs refresh (15 s) | 30 days |
| `cluster_metrics_part` | cluster | procfs refresh (15 s) | 30 days |
| `host_filesystem_part` | host and mount point | 5 minutes | 400 days |
| `resgroup_metrics_part` | resource group and host, plus one row with an empty `hostname` for the cluster-wide `num_running` and `num_queueing` | 30 seconds, only when resource groups are active | 30 days |
| `probe_results_part` | run of a probe query | interval of the probe | 30 days |

Agents send cumulative counters and the coordinator computes the rates. A value that is not known
is `NULL`, never 0: after a host reboot, when a counter goes down, after a gap of more than three
refresh periods, and for agents that do not send the counter.

The samples go through their own bounded queue. When ClickHouse is slow or down, samples are
dropped and counted in `writer_dropped_messages_total{stream="metrics"}`; live collection does not wait.

#### Table sizes (schema v4)

`table_sizes_part` has one row per scan for each of the 1,000 largest tables of a database, and one
row with an empty `table_name` for the rest of each schema, with their number in `tables`. A
partitioned table is one row. The default TTL is 400 days and follows
`clickhouse.filesystem_retention_days`.

`analyze_text` has the text of `EXPLAIN ANALYZE` when the extension sends it. The maintenance scan
compares the estimated with the real rows in it.

#### Errors from the server logs (schema v5)

`log_errors_part` has the groups of log records that the agents count (`log_errors`), with all
fields and samples. `detail`, `context` and `statement` of a sample are empty unless
`capture_statement` is on. The coordinator writes the groups that changed every 10 seconds. A failed
batch is tried again; when more than 50,000 groups wait, new ones are dropped and counted in
`writer_dropped_messages_total{stream="log_errors"}`. After a restart the coordinator gets and
writes again what the agents still hold.

The table is a `ReplacingMergeTree(seq)` with the key `cluster_id`, `hostname`, `epoch`, `group_id`:

- Read it with `FINAL`, or older states of a group count as well.
- An agent gets a new `epoch` with every start and sends its groups again. To count a group once, add
  `LIMIT 1 BY hostname, data_dir, ssid, ccnt, severity, sqlstate, first_time`, with the highest
  `records` first.
- `collect_time` is the time of the last record. The default TTL is 30 days and follows
  `clickhouse.metrics_retention_days`.

#### Retention and replicated schemas

The TTLs follow `clickhouse.metrics_retention_days` and `clickhouse.filesystem_retention_days`, see
"Retention" in the README. `--migrate-only` covers the standalone schema only. For a replicated
schema, print the statements and run them yourself:

```sh
cloudberry-command-center --dump-migration --from 2 --to 7 --replicated
```

#### Databases created under the old name

Builds before the rename to Apache Cloudberry Command Center created the schema in a
database named `yagpcc`, with the version table `_yagpcc_meta` and its `yagpcc_version`
column. The current binary only uses `cloudberry_command_center`, so on an existing
installation either start with a fresh database (`--migrate-only` creates it) or rename
the old one before starting the service. For a single-node (non-replicated) schema:

```sql
RENAME DATABASE yagpcc TO cloudberry_command_center;
RENAME TABLE cloudberry_command_center._yagpcc_meta TO cloudberry_command_center._schema_meta;
ALTER TABLE cloudberry_command_center._schema_meta RENAME COLUMN yagpcc_version TO agent_version;
```

In the replicated variant, run the statements `ON CLUSTER '{cluster}'` and recreate the
`Distributed` tables (`sessions`, `statements`, `segments`), since their engine arguments
name the database. Also rename the writer user or keep using it through
`clickhouse.user`.

## File archive record size

Each file archive event remains one JSON line. The file writer enforces a
configurable `file_record_limit` in bytes, including the trailing newline.
Set it under `arch_config` or on a file target in `writers.targets`; a nonzero
target value takes precedence over `arch_config`. Omitted or zero values use
the inherited limit, defaulting to 1 MiB (1,048,576 bytes). Negative values are
rejected. Keep this limit at or below the downstream transport limit (currently
Unified Agent `file_input.max_bytes_in_line: 1024kb`).
`max_file_size` controls file rotation and does not change this record limit.

Records that fit are emitted unchanged. For oversized records, only the
following text fields may be shortened:

- Sessions: `GpStatInfo.Query`, `RunningQueryInfo.QueryText`, and
  `RunningQueryInfo.PlanText`.
- Queries and segments: `queryInfo.queryText`, `queryInfo.planText`, and the
  deprecated `queryInfo.templateQueryText` / `queryInfo.templatePlanText` fields
  when populated.
- Before any text is shortened, `queryInfo.analyzeJson` and then `queryInfo.planJson`
  are dropped whole (set to `''`) while the record is still over the limit: a cut JSON
  plan would be unparseable. The ClickHouse target keeps the full payloads.

Shortened values retain a UTF-8 prefix and end with `...[truncated]`. The writer
checks the actual serialized size, accounting for JSON escaping. IDs and
metrics retain their values, including integers above 2^53. Only the serialized
file copy is modified; in-memory data and other archive targets are unaffected.
A record that still cannot fit after shortening the allowed fields is skipped,
with a warning containing its stream and size (not its contents). Later records
in the batch are still processed.

`file_archive_records_total{stream="sessions|queries|segments", outcome="unchanged|truncated|dropped"}`
counts all records checked by the file size guard, including unchanged records.
Outcomes describe size-limit processing, not confirmation of delivery.
Already truncated historical records cannot be recovered by this change.

## Metrics

Writer pipeline metrics are defined in [`AgentMetricsType`](../internal/metrics/metrics.go:23) and initialized by [`InitMetrics`](../internal/app/app.go:226):

- `writer_processed_messages_total{stream="sessions|queries|segments"}` — messages written successfully;
- `writer_dropped_messages_total{stream="sessions|queries|segments"}` — messages dropped due to write failure, timeout, full pipe, or shutdown;
- `writer_duration_seconds{stream="sessions|queries|segments"}` — write duration per processed batch attempt;
- `writer_batch_size{stream="sessions|queries|segments"}` — collected batch sizes;
- `writer_queued_batches{stream="sessions|queries|segments"}` — reserved for queue pressure reporting.

## Adding a custom database writer

To add an archive writer for your own database, use the file writer as a reference and implement the same interface.

### 1. Create a writer implementation

Add a new file under [`internal/coordinator`](../internal/coordinator), for example `mydb_writer.go`, and implement the interface from [`archive_writer.go`](../internal/coordinator/archive_writer.go:17):

```go
package coordinator

import (
    "context"

    pbm "github.com/apache/cloudberry-command-center/api/proto/agent_coordinator"
    "github.com/apache/cloudberry-command-center/internal/gp"
)

type MyDBWriter struct {
    // client, connection pool, logger, settings, etc.
}

func (w *MyDBWriter) StoreSessions(ctx context.Context, sessions []*gp.SessionDataWrite) error {
    // Convert sessions to rows and write them using ctx.
    return nil
}

func (w *MyDBWriter) StoreQuery(ctx context.Context, queries []*pbm.QueryStatWrite) error {
    // Convert query stats to rows and write them using ctx.
    return nil
}

func (w *MyDBWriter) StoreSegmensMetrics(ctx context.Context, metrics []*pbm.SegmentMetricsWrite) error {
    // Convert segment metrics to rows and write them using ctx.
    return nil
}
```

Important implementation rules:

- respect the incoming `ctx`; it carries the one-second write deadline;
- return an error if the batch cannot be fully written; the pipeline will drop that batch and continue;
- do not block forever or retry outside the received context;
- keep methods batch-oriented, because they are called once per pipe batch;
- make writes idempotent if your database can receive duplicate batches after future retries or multi-target fan-out are added.

### 2. Add configuration

Extend [`WriterTarget`](../internal/config/config.go:71) with settings for your target, or create a nested config object if the target requires many fields. Example:

```yaml
writers:
  targets:
    - type: mydb
      enabled: true
      dsn: postgres://archive-user@example/archive
```

Keep existing file archive fields in [`arch_config`](../internal/config/config.go:88) unchanged for backward compatibility.

### 3. Wire the writer at startup

Update [`launchArchiveWriters`](../internal/coordinator/background.go:281) so it constructs your writer when the matching target type is enabled. Then pass your writer methods into the existing processors:

```go
go RunSessionBatchProcessor(ctx, logger, batchConfig, sessChan, myWriter.StoreSessions)
go RunQueryBatchProcessor(ctx, logger, batchConfig, queryChan, myWriter.StoreQuery)
go RunSegmentBatchProcessor(ctx, logger, batchConfig, segChan, myWriter.StoreSegmensMetrics)
```

For the first custom implementation, keep only one enabled target at a time unless you also implement explicit multi-target fan-out semantics.

### 4. Add tests

Add focused tests near [`batch_processor_test.go`](../internal/coordinator/batch_processor_test.go:36):

- successful session, query, and segment batch writes;
- write error causes a dropped batch;
- context timeout is respected;
- config is parsed and validated;
- no unbounded accumulation occurs when the writer is slow.

Run [`make unittest`](../Makefile) before submitting changes.
