-- One row per host and refresh cycle. NULL means not known, never 0. CPU values
-- are fractions from 0 to 1.
CREATE TABLE IF NOT EXISTS cloudberry_command_center.host_metrics_part{{if .Replicated}} ON CLUSTER '{cluster}'{{end}}
(
    `cluster_id` LowCardinality(String),
    `hostname` LowCardinality(String),
    `collect_time` DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    `segment_count` UInt32,
    `cpu_usage` Nullable(Float64) CODEC(ZSTD(1)),
    `cpu_user` Nullable(Float64) CODEC(ZSTD(1)),
    `cpu_system` Nullable(Float64) CODEC(ZSTD(1)),
    `cpu_iowait` Nullable(Float64) CODEC(ZSTD(1)),
    `cpu_steal` Nullable(Float64) CODEC(ZSTD(1)),
    `load1` Nullable(Float64) CODEC(ZSTD(1)),
    `load5` Nullable(Float64) CODEC(ZSTD(1)),
    `load15` Nullable(Float64) CODEC(ZSTD(1)),
    `memory_used_bytes` Nullable(Float64) CODEC(ZSTD(1)),
    `memory_total_bytes` Nullable(Float64) CODEC(ZSTD(1)),
    `swap_used_bytes` Nullable(Float64) CODEC(ZSTD(1)),
    `swap_total_bytes` Nullable(Float64) CODEC(ZSTD(1)),
    `committed_bytes` Nullable(Float64) CODEC(ZSTD(1)),
    `commit_limit_bytes` Nullable(Float64) CODEC(ZSTD(1)),
    `net_rx_bytes_per_sec` Nullable(Float64) CODEC(ZSTD(1)),
    `net_tx_bytes_per_sec` Nullable(Float64) CODEC(ZSTD(1)),
    `host_read_bytes_per_sec` Nullable(Float64) CODEC(ZSTD(1)),
    `host_write_bytes_per_sec` Nullable(Float64) CODEC(ZSTD(1)),
    `query_read_bytes_per_sec` Nullable(Float64) CODEC(ZSTD(1)),
    `query_write_bytes_per_sec` Nullable(Float64) CODEC(ZSTD(1)),
    `query_memory_bytes` Nullable(Float64) CODEC(ZSTD(1)),
    `spill_bytes` Nullable(Float64) CODEC(ZSTD(1)),
    `active_queries` Nullable(Float64) CODEC(ZSTD(1))
)
ENGINE = {{if .Replicated}}ReplicatedReplacingMergeTree('/clickhouse/tables/{shard}/host_metrics_cdc1', '{replica}'){{else}}ReplacingMergeTree{{end}}
PARTITION BY toYYYYMM(collect_time, 'UTC')
ORDER BY (cluster_id, hostname, collect_time)
TTL toDate(collect_time, 'UTC') + toIntervalDay({{if .MetricsRetentionDays}}{{.MetricsRetentionDays}}{{else}}30{{end}})
SETTINGS index_granularity = 8192;
{{if .Replicated}}
CREATE TABLE IF NOT EXISTS cloudberry_command_center.host_metrics ON CLUSTER '{cluster}'
AS cloudberry_command_center.host_metrics_part ENGINE = Distributed('{cluster}', cloudberry_command_center, host_metrics_part, sipHash64(cluster_id));
{{end}}
-- One row per refresh cycle.
CREATE TABLE IF NOT EXISTS cloudberry_command_center.cluster_metrics_part{{if .Replicated}} ON CLUSTER '{cluster}'{{end}}
(
    `cluster_id` LowCardinality(String),
    `collect_time` DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    `running_queries` Nullable(Float64) CODEC(ZSTD(1)),
    `queued_queries` Nullable(Float64) CODEC(ZSTD(1)),
    `blocked_queries` Nullable(Float64) CODEC(ZSTD(1)),
    `sessions` Nullable(Float64) CODEC(ZSTD(1)),
    `max_connections` Nullable(Float64) CODEC(ZSTD(1))
)
ENGINE = {{if .Replicated}}ReplicatedReplacingMergeTree('/clickhouse/tables/{shard}/cluster_metrics_cdc1', '{replica}'){{else}}ReplacingMergeTree{{end}}
PARTITION BY toYYYYMM(collect_time, 'UTC')
ORDER BY (cluster_id, collect_time)
TTL toDate(collect_time, 'UTC') + toIntervalDay({{if .MetricsRetentionDays}}{{.MetricsRetentionDays}}{{else}}30{{end}})
SETTINGS index_granularity = 8192;
{{if .Replicated}}
CREATE TABLE IF NOT EXISTS cloudberry_command_center.cluster_metrics ON CLUSTER '{cluster}'
AS cloudberry_command_center.cluster_metrics_part ENGINE = Distributed('{cluster}', cloudberry_command_center, cluster_metrics_part, sipHash64(cluster_id));
{{end}}
-- One row per mount point every five minutes.
CREATE TABLE IF NOT EXISTS cloudberry_command_center.host_filesystem_part{{if .Replicated}} ON CLUSTER '{cluster}'{{end}}
(
    `cluster_id` LowCardinality(String),
    `hostname` LowCardinality(String),
    `mount_point` String,
    `device` String,
    `fs_type` LowCardinality(String),
    `collect_time` DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    `total_bytes` UInt64 CODEC(ZSTD(1)),
    `used_bytes` UInt64 CODEC(ZSTD(1)),
    `available_bytes` UInt64 CODEC(ZSTD(1))
)
ENGINE = {{if .Replicated}}ReplicatedReplacingMergeTree('/clickhouse/tables/{shard}/host_filesystem_cdc1', '{replica}'){{else}}ReplacingMergeTree{{end}}
PARTITION BY toYYYYMM(collect_time, 'UTC')
ORDER BY (cluster_id, hostname, mount_point, collect_time)
TTL toDate(collect_time, 'UTC') + toIntervalDay({{if .FilesystemRetentionDays}}{{.FilesystemRetentionDays}}{{else}}400{{end}})
SETTINGS index_granularity = 8192;
{{if .Replicated}}
CREATE TABLE IF NOT EXISTS cloudberry_command_center.host_filesystem ON CLUSTER '{cluster}'
AS cloudberry_command_center.host_filesystem_part ENGINE = Distributed('{cluster}', cloudberry_command_center, host_filesystem_part, sipHash64(cluster_id));
{{end}}
-- One row per resource group and host with the average over the primary segments
-- of that host, as gp_toolkit.gp_resgroup_status_per_host reports it. Rows with
-- an empty hostname hold the cluster-wide num_running and num_queueing.
CREATE TABLE IF NOT EXISTS cloudberry_command_center.resgroup_metrics_part{{if .Replicated}} ON CLUSTER '{cluster}'{{end}}
(
    `cluster_id` LowCardinality(String),
    `group_name` LowCardinality(String),
    `hostname` LowCardinality(String),
    `collect_time` DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    `cpu_usage` Nullable(Float64) CODEC(ZSTD(1)),
    `memory_usage_mb` Nullable(Float64) CODEC(ZSTD(1)),
    `num_running` Nullable(Int64),
    `num_queueing` Nullable(Int64)
)
ENGINE = {{if .Replicated}}ReplicatedReplacingMergeTree('/clickhouse/tables/{shard}/resgroup_metrics_cdc1', '{replica}'){{else}}ReplacingMergeTree{{end}}
PARTITION BY toYYYYMM(collect_time, 'UTC')
ORDER BY (cluster_id, group_name, hostname, collect_time)
TTL toDate(collect_time, 'UTC') + toIntervalDay({{if .MetricsRetentionDays}}{{.MetricsRetentionDays}}{{else}}30{{end}})
SETTINGS index_granularity = 8192;
{{if .Replicated}}
CREATE TABLE IF NOT EXISTS cloudberry_command_center.resgroup_metrics ON CLUSTER '{cluster}'
AS cloudberry_command_center.resgroup_metrics_part ENGINE = Distributed('{cluster}', cloudberry_command_center, resgroup_metrics_part, sipHash64(cluster_id));
{{end}}
