-- One row per state of a group of log records, as the agents count them. seq
-- grows with every change of a group, so the latest state replaces the others.
-- Read the table with FINAL. An agent that restarts gets a new epoch and sends
-- its groups again, so a reader must also keep only one epoch of a group.
-- collect_time is the time of the last record. The partition uses first_time,
-- which is the same in all states of a group.
CREATE TABLE IF NOT EXISTS cloudberry_command_center.log_errors_part{{if .Replicated}} ON CLUSTER '{cluster}'{{end}}
(
    `cluster_id` LowCardinality(String),
    `hostname` LowCardinality(String),
    `epoch` String CODEC(ZSTD(1)),
    `group_id` UInt64 CODEC(ZSTD(1)),
    `seq` UInt64 CODEC(ZSTD(1)),
    `data_dir` LowCardinality(String),
    `dbid` Int32 CODEC(ZSTD(1)),
    `segindex` Int32 CODEC(ZSTD(1)),
    `ssid` Int32 CODEC(ZSTD(1)),
    `ccnt` Int32 CODEC(ZSTD(1)),
    `postmaster_start` Int64 CODEC(ZSTD(1)),
    `severity` LowCardinality(String),
    `sqlstate` LowCardinality(String),
    `records` Int64 CODEC(ZSTD(1)),
    `first_time` DateTime64(3, 'UTC') CODEC(ZSTD(1)),
    `collect_time` DateTime64(3, 'UTC') CODEC(ZSTD(1)),
    `samples.time` Array(DateTime64(3, 'UTC')) CODEC(ZSTD(1)),
    `samples.message` Array(String) CODEC(ZSTD(3)),
    `samples.hint` Array(String) CODEC(ZSTD(3)),
    `samples.user` Array(String) CODEC(ZSTD(1)),
    `samples.database` Array(String) CODEC(ZSTD(1)),
    `samples.remote_host` Array(String) CODEC(ZSTD(1)),
    `samples.pid` Array(Int64) CODEC(ZSTD(1)),
    `samples.slice_id` Array(Int32) CODEC(ZSTD(1)),
    `samples.detail` Array(String) CODEC(ZSTD(3)),
    `samples.context` Array(String) CODEC(ZSTD(3)),
    `samples.statement` Array(String) CODEC(ZSTD(3))
)
ENGINE = {{if .Replicated}}ReplicatedReplacingMergeTree('/clickhouse/tables/{shard}/log_errors_cdc1', '{replica}', seq){{else}}ReplacingMergeTree(seq){{end}}
PARTITION BY toYYYYMM(first_time, 'UTC')
ORDER BY (cluster_id, hostname, epoch, group_id)
TTL toDate(collect_time, 'UTC') + toIntervalDay({{if .MetricsRetentionDays}}{{.MetricsRetentionDays}}{{else}}30{{end}})
SETTINGS index_granularity = 8192;
{{if .Replicated}}
CREATE TABLE IF NOT EXISTS cloudberry_command_center.log_errors ON CLUSTER '{cluster}'
AS cloudberry_command_center.log_errors_part ENGINE = Distributed('{cluster}', cloudberry_command_center, log_errors_part, sipHash64(cluster_id));
{{end}}
