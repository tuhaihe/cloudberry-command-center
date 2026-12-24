{{if .Replicated}}
ALTER TABLE cloudberry_command_center.statements ON CLUSTER '{cluster}'
    DROP COLUMN IF EXISTS `analyze_text`;
DROP TABLE IF EXISTS cloudberry_command_center.table_sizes ON CLUSTER '{cluster}';
{{end}}
ALTER TABLE cloudberry_command_center.statements_part{{if .Replicated}} ON CLUSTER '{cluster}'{{end}}
    DROP COLUMN IF EXISTS `analyze_text`;
DROP TABLE IF EXISTS cloudberry_command_center.table_sizes_part{{if .Replicated}} ON CLUSTER '{cluster}'{{end}};
