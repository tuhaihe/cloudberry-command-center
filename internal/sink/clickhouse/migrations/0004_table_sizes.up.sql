-- One row per table and maintenance scan, for the largest tables of a database.
-- A row with an empty table_name has the sum of the other tables of the schema.
CREATE TABLE IF NOT EXISTS cloudberry_command_center.table_sizes_part{{if .Replicated}} ON CLUSTER '{cluster}'{{end}}
(
    `cluster_id` LowCardinality(String),
    `database_name` LowCardinality(String),
    `schema_name` LowCardinality(String),
    `table_name` String,
    `collect_time` DateTime64(3, 'UTC') CODEC(DoubleDelta, ZSTD(1)),
    `tables` UInt32 CODEC(ZSTD(1)),
    `table_bytes` UInt64 CODEC(ZSTD(1)),
    `index_bytes` UInt64 CODEC(ZSTD(1))
)
ENGINE = {{if .Replicated}}ReplicatedReplacingMergeTree('/clickhouse/tables/{shard}/table_sizes_cdc1', '{replica}'){{else}}ReplacingMergeTree{{end}}
PARTITION BY toYYYYMM(collect_time, 'UTC')
ORDER BY (cluster_id, database_name, schema_name, table_name, collect_time)
TTL toDate(collect_time, 'UTC') + toIntervalDay({{if .FilesystemRetentionDays}}{{.FilesystemRetentionDays}}{{else}}400{{end}})
SETTINGS index_granularity = 8192;
{{if .Replicated}}
CREATE TABLE IF NOT EXISTS cloudberry_command_center.table_sizes ON CLUSTER '{cluster}'
AS cloudberry_command_center.table_sizes_part ENGINE = Distributed('{cluster}', cloudberry_command_center, table_sizes_part, sipHash64(cluster_id));
{{end}}
-- The text of EXPLAIN ANALYZE, with estimated and real rows. gp_stats_collector
-- sends it for queries longer than gpsc.min_analyze_time.
ALTER TABLE cloudberry_command_center.statements_part{{if .Replicated}} ON CLUSTER '{cluster}'{{end}}
    ADD COLUMN IF NOT EXISTS `analyze_text` Nullable(String) CODEC(ZSTD(3)) AFTER `analyze_json`;
{{if .Replicated}}
ALTER TABLE cloudberry_command_center.statements ON CLUSTER '{cluster}'
    ADD COLUMN IF NOT EXISTS `analyze_text` Nullable(String) CODEC(ZSTD(3)) AFTER `analyze_json`;
{{end}}
