-- One row per run of a probe query. elapsed_ms is NULL when the run gave no
-- answer.
CREATE TABLE IF NOT EXISTS cloudberry_command_center.probe_results_part{{if .Replicated}} ON CLUSTER '{cluster}'{{end}}
(
    `cluster_id` LowCardinality(String),
    `probe_id` LowCardinality(String),
    `probe_name` LowCardinality(String),
    `collect_time` DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    `status` LowCardinality(String),
    `elapsed_ms` Nullable(Float64) CODEC(ZSTD(1)),
    `error` String CODEC(ZSTD(1))
)
ENGINE = {{if .Replicated}}ReplicatedReplacingMergeTree('/clickhouse/tables/{shard}/probe_results_cdc1', '{replica}'){{else}}ReplacingMergeTree{{end}}
PARTITION BY toYYYYMM(collect_time, 'UTC')
ORDER BY (cluster_id, probe_id, collect_time)
TTL toDate(collect_time, 'UTC') + toIntervalDay({{if .MetricsRetentionDays}}{{.MetricsRetentionDays}}{{else}}30{{end}})
SETTINGS index_granularity = 8192;
{{if .Replicated}}
CREATE TABLE IF NOT EXISTS cloudberry_command_center.probe_results ON CLUSTER '{cluster}'
AS cloudberry_command_center.probe_results_part ENGINE = Distributed('{cluster}', cloudberry_command_center, probe_results_part, sipHash64(cluster_id));
{{end}}
