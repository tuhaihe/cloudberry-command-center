-- Aggregated rows of the same query can differ in resource group and application
-- only. agg_key keeps them apart, so that ReplacingMergeTree does not drop one.
ALTER TABLE cloudberry_command_center.statements_part{{if .Replicated}} ON CLUSTER '{cluster}'{{end}}
    ADD COLUMN IF NOT EXISTS `agg_key` UInt64,
    MODIFY ORDER BY (cluster_id, hostname, user_name, database_name, query_id, plan_id, sess_id, tm_id, ccnt, collect_time, agg_key);

-- Numbers of the usage report. NULL in rows from before this version.
ALTER TABLE cloudberry_command_center.statements_part{{if .Replicated}} ON CLUSTER '{cluster}'{{end}}
    ADD COLUMN IF NOT EXISTS `application_name` Nullable(String) CODEC(ZSTD(1)),
    ADD COLUMN IF NOT EXISTS `usage_statements` Nullable(UInt64) CODEC(ZSTD(1)),
    ADD COLUMN IF NOT EXISTS `usage_run_seconds` Nullable(Float64) CODEC(ZSTD(1)),
    ADD COLUMN IF NOT EXISTS `usage_queue_seconds` Nullable(Float64) CODEC(ZSTD(1)),
    ADD COLUMN IF NOT EXISTS `usage_errors` Nullable(UInt64) CODEC(ZSTD(1)),
    ADD COLUMN IF NOT EXISTS `usage_canceled` Nullable(UInt64) CODEC(ZSTD(1)),
    ADD COLUMN IF NOT EXISTS `usage_cpu_seconds` Nullable(Float64) CODEC(ZSTD(1)),
    ADD COLUMN IF NOT EXISTS `usage_read_bytes` Nullable(UInt64) CODEC(ZSTD(1)),
    ADD COLUMN IF NOT EXISTS `usage_write_bytes` Nullable(UInt64) CODEC(ZSTD(1)),
    ADD COLUMN IF NOT EXISTS `usage_spill_bytes` Nullable(UInt64) CODEC(ZSTD(1));
{{if .Replicated}}
ALTER TABLE cloudberry_command_center.statements ON CLUSTER '{cluster}'
    ADD COLUMN IF NOT EXISTS `agg_key` UInt64,
    ADD COLUMN IF NOT EXISTS `application_name` Nullable(String) CODEC(ZSTD(1)),
    ADD COLUMN IF NOT EXISTS `usage_statements` Nullable(UInt64) CODEC(ZSTD(1)),
    ADD COLUMN IF NOT EXISTS `usage_run_seconds` Nullable(Float64) CODEC(ZSTD(1)),
    ADD COLUMN IF NOT EXISTS `usage_queue_seconds` Nullable(Float64) CODEC(ZSTD(1)),
    ADD COLUMN IF NOT EXISTS `usage_errors` Nullable(UInt64) CODEC(ZSTD(1)),
    ADD COLUMN IF NOT EXISTS `usage_canceled` Nullable(UInt64) CODEC(ZSTD(1)),
    ADD COLUMN IF NOT EXISTS `usage_cpu_seconds` Nullable(Float64) CODEC(ZSTD(1)),
    ADD COLUMN IF NOT EXISTS `usage_read_bytes` Nullable(UInt64) CODEC(ZSTD(1)),
    ADD COLUMN IF NOT EXISTS `usage_write_bytes` Nullable(UInt64) CODEC(ZSTD(1)),
    ADD COLUMN IF NOT EXISTS `usage_spill_bytes` Nullable(UInt64) CODEC(ZSTD(1));
{{end}}
