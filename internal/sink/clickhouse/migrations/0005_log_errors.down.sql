{{if .Replicated}}
DROP TABLE IF EXISTS cloudberry_command_center.log_errors ON CLUSTER '{cluster}';
{{end}}
DROP TABLE IF EXISTS cloudberry_command_center.log_errors_part{{if .Replicated}} ON CLUSTER '{cluster}'{{end}};
