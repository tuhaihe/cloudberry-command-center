{{if .Replicated}}
DROP TABLE IF EXISTS cloudberry_command_center.host_metrics ON CLUSTER '{cluster}';
DROP TABLE IF EXISTS cloudberry_command_center.cluster_metrics ON CLUSTER '{cluster}';
DROP TABLE IF EXISTS cloudberry_command_center.host_filesystem ON CLUSTER '{cluster}';
DROP TABLE IF EXISTS cloudberry_command_center.resgroup_metrics ON CLUSTER '{cluster}';
{{end}}
DROP TABLE IF EXISTS cloudberry_command_center.host_metrics_part{{if .Replicated}} ON CLUSTER '{cluster}'{{end}};
DROP TABLE IF EXISTS cloudberry_command_center.cluster_metrics_part{{if .Replicated}} ON CLUSTER '{cluster}'{{end}};
DROP TABLE IF EXISTS cloudberry_command_center.host_filesystem_part{{if .Replicated}} ON CLUSTER '{cluster}'{{end}};
DROP TABLE IF EXISTS cloudberry_command_center.resgroup_metrics_part{{if .Replicated}} ON CLUSTER '{cluster}'{{end}};
