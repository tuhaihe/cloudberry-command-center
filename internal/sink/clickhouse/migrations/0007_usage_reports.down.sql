-- agg_key stays: ClickHouse cannot drop a column of the sorting key, and older
-- versions leave it at 0.
{{if .Replicated}}
ALTER TABLE cloudberry_command_center.statements ON CLUSTER '{cluster}'
    DROP COLUMN IF EXISTS `application_name`,
    DROP COLUMN IF EXISTS `usage_statements`,
    DROP COLUMN IF EXISTS `usage_run_seconds`,
    DROP COLUMN IF EXISTS `usage_queue_seconds`,
    DROP COLUMN IF EXISTS `usage_errors`,
    DROP COLUMN IF EXISTS `usage_canceled`,
    DROP COLUMN IF EXISTS `usage_cpu_seconds`,
    DROP COLUMN IF EXISTS `usage_read_bytes`,
    DROP COLUMN IF EXISTS `usage_write_bytes`,
    DROP COLUMN IF EXISTS `usage_spill_bytes`;
{{end}}
ALTER TABLE cloudberry_command_center.statements_part{{if .Replicated}} ON CLUSTER '{cluster}'{{end}}
    DROP COLUMN IF EXISTS `application_name`,
    DROP COLUMN IF EXISTS `usage_statements`,
    DROP COLUMN IF EXISTS `usage_run_seconds`,
    DROP COLUMN IF EXISTS `usage_queue_seconds`,
    DROP COLUMN IF EXISTS `usage_errors`,
    DROP COLUMN IF EXISTS `usage_canceled`,
    DROP COLUMN IF EXISTS `usage_cpu_seconds`,
    DROP COLUMN IF EXISTS `usage_read_bytes`,
    DROP COLUMN IF EXISTS `usage_write_bytes`,
    DROP COLUMN IF EXISTS `usage_spill_bytes`;
