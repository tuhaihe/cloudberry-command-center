{{if .Replicated}}
DROP TABLE IF EXISTS cloudberry_command_center.probe_results ON CLUSTER '{cluster}';
{{end}}
DROP TABLE IF EXISTS cloudberry_command_center.probe_results_part{{if .Replicated}} ON CLUSTER '{cluster}'{{end}};
