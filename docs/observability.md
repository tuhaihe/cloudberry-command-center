<!--
  Licensed to the Apache Software Foundation (ASF) under one or more
  contributor license agreements. See the NOTICE file distributed
  with this work for additional information regarding copyright
  ownership. The ASF licenses this file to You under the Apache
  License, Version 2.0 (the "License"); you may not use this file
  except in compliance with the License. You may obtain a copy of the
  License at

     http://www.apache.org/licenses/LICENSE-2.0

  Unless required by applicable law or agreed to in writing, software
  distributed under the License is distributed on an "AS IS" BASIS,
  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
  implied. See the License for the specific language governing
  permissions and limitations under the License.
-->

# Prometheus, Grafana and Loki

Command Center has its own pages for live state, history and alerts. **It does not need
Prometheus, Grafana or Loki, and nothing on this page has to be installed to use it.**

This page is for teams that already run these tools and want to:

- see the database next to the metrics of other systems, or in their own dashboards;
- search query records and the audit log together with other logs;
- get an alert when Command Center itself is down, which it cannot send itself.

Command Center does not push anything. The tools read its `/metrics` endpoint, its files and its
ClickHouse database. The examples are in [`contrib/observability`](../contrib/observability):

| File | Use |
|------|-----|
| `prometheus/prometheus.yml` | Scrape configuration |
| `prometheus/alerts.yml` | Alerts for Command Center itself |
| `grafana/cluster-live.json` | Dashboard of live cluster and host metrics, needs Prometheus |
| `grafana/query-history.json` | Dashboard of finished queries, needs the ClickHouse archive |
| `alloy/config.alloy` | Sends the archive files and the audit log to Loki |

## Access to the metrics port

`/metrics` has **no login and no TLS**. Everyone who can reach the port can read the name, load and
mount points of every host, and the names of the resource groups. The same port also serves the Go
profiler under `/debug/pprof/`, which shows internals of the process and can slow it down.

The metrics have no SQL, user names, database names or session ids.

The port listens on **all interfaces** (`:1433`) when `app.instrumentation.addr` is not set. The
example configurations use the loopback address. Choose one of these:

- Prometheus or an agent of it runs on the coordinator host: keep the loopback address.

  ```yaml
  app:
    instrumentation:
      addr: "[::1]:1433"
  ```

- Prometheus runs on another host: listen on an address of the management network, and let the
  firewall accept only the Prometheus server.
- The network is not trusted: keep the loopback address and put a reverse proxy with TLS and a login
  in front of it. Forward only `/metrics`.

The login and the roles of the web UI do not apply to this port.

## Prometheus

Only the coordinator exports the metrics of the cluster, so one target per cluster is enough. A
scrape reads the newest snapshot from memory; it never queries the database or the segment hosts.
The snapshot is renewed every `procfs_refresh_interval` (15 seconds by default), so a shorter scrape
interval gives no more detail.

Set `cluster_id` in `cloudberry-command-center.yaml`. It is the `cluster` label of all these metrics
and `unknown` by default.

| Metric | Labels besides `cluster` | Meaning |
|--------|--------------------------|---------|
| `cloudberry_cluster_sessions`, `_max_connections` | | Client sessions and their limit |
| `cloudberry_cluster_queries` | `state` | `running`, `queued` (resource group or queue) or `blocked` (lock) |
| `cloudberry_host_cpu_usage_ratio` | `host` | Busy CPU time, 0 to 1 |
| `cloudberry_host_cpu_seconds_total` | `host`, `mode` | `user`, `system`, `iowait`, `idle`, `steal` |
| `cloudberry_host_load1`, `_load5`, `_load15` | `host` | Load average |
| `cloudberry_host_memory_used_bytes`, `_memory_size_bytes`, `_memory_committed_bytes`, `_memory_commit_limit_bytes` | `host` | Memory |
| `cloudberry_host_swap_used_bytes`, `_swap_size_bytes` | `host` | Swap space |
| `cloudberry_host_network_receive_bytes_total`, `_network_transmit_bytes_total` | `host` | Physical network interfaces |
| `cloudberry_host_disk_read_bytes_total`, `_disk_written_bytes_total` | `host` | Disks |
| `cloudberry_host_filesystem_size_bytes`, `_filesystem_used_bytes`, `_filesystem_avail_bytes` | `host`, `mount_point` | File systems |
| `cloudberry_host_active_queries`, `_query_memory_bytes`, `_spill_bytes` | `host` | Queries on the host. One query counts on every host it runs on. |
| `cloudberry_host_query_read_bytes_per_second`, `_query_written_bytes_per_second` | `host` | Disk I/O of database processes |
| `cloudberry_resource_group_running_queries`, `_queued_queries` | `resource_group` | Queries of the group |
| `cloudberry_resource_group_cpu_usage_ratio`, `_memory_used_bytes` | `resource_group`, `host` | Usage on the host |

- A value that is not known is absent, never 0. For example, an agent of an older version sends no
  network counters.
- A host whose agent does not answer disappears with the next snapshot. When collection stops, all
  `cloudberry_*` metrics disappear after three and a half refresh intervals.
- The resource group metrics are collected every 30 seconds, and only when a ClickHouse target is
  enabled and the cluster uses resource groups. They come from the database, so a host whose agent is
  down still has them.
- The network and disk counters cover physical devices. A container without such a device has none.

The older metrics about Command Center itself keep their names, see
[Prometheus metrics](performance-tuning.md#prometheus-metrics). Some look similar but count something
else: `total_sessions` and `total_queries` are the objects that Command Center keeps in memory, not
the sessions and queries of the database.

### Alert when Command Center is down

The alerts of Command Center stop when it stops. `prometheus/alerts.yml` covers this case:

| Alert | Fires when |
|-------|------------|
| `CommandCenterDown` | `/metrics` cannot be read for 2 minutes |
| `CommandCenterNotCollecting` | Command Center runs but has had no current data for 2 minutes |
| `CloudberryHostNotReporting` | One host has been missing for 2 minutes while others report |

Command Center exits when it loses the database, and waits for the database after a restart. Let a
service manager restart it. Without a restart, `CommandCenterDown` fires when the database stops.

Run Prometheus and Alertmanager on another host than the coordinator, so that they do not fail
together. The rules expect the job name `cloudberry-command-center` from the example.

## Grafana

Import a dashboard with **Dashboards → New → Import** and choose the data source at the top of the
dashboard. The dashboards have no fixed data source and can be imported more than once.

- `cluster-live.json` needs a Prometheus data source.
- `query-history.json` needs the
  [ClickHouse plugin](https://grafana.com/grafana/plugins/grafana-clickhouse-datasource/) and a
  [ClickHouse archive target](historical-stats-flow.md). Change **ClickHouse database** if the archive
  does not use the default name.

Give Grafana its own read-only ClickHouse user, not the user of Command Center. Everyone who can edit
panels or use Explore can read every table that this user can read. The `sessions`, `statements` and
`segments` tables have full SQL texts and plans, which the dashboard does not show. Grant only the
columns it needs:

```sql
CREATE USER grafana IDENTIFIED BY '...' SETTINGS readonly = 1;
GRANT SELECT(cluster_id, collect_time, sess_id, ccnt, query_id, user_name, database_name, rsgname,
             stat_kind, query_status, start_time, end_time, calls, total_user_seconds,
             total_kernel_seconds, total_spill_totalbytes)
  ON cloudberry_command_center.statements_part TO grafana;
```

With the replicated schema, grant the same columns on `statements` too.

## Loki

`alloy/config.alloy` reads the archive files (`sessions.json`, `queries.json`, `segments.json`) and
the audit log. All have one JSON object per line. Run
[Grafana Alloy](https://grafana.com/docs/alloy/latest/) on the coordinator host and set the
environment variables named at the top of the file. The archive needs a `file` target, and the audit
log needs `auth.audit_log_file`.

The only labels are `cluster` and `stream` (`sessions`, `queries`, `segments` or `audit`). Every other
field stays in the line; search it with `json`:

```logql
{cluster="prod", stream="queries"} | json | queryStatus="QUERY_STATUS_ERROR"
```

Loki 3 adds the label `service_name` itself. Set `discover_service_name: []` under `limits_config` in
Loki to turn that off.

### SQL texts and access control

SQL texts, plans and error messages often contain data of the tables, such as names and amounts. The
example **empties these fields before a line leaves the host**. The query id stays, so that the query
can be found in Command Center.

To keep the texts, remove the `stage.replace` block. Before you do:

- Loki has no permissions per label or per field. Everyone who can query the tenant can read all SQL
  of all users, also those who may not see it in the database or in Command Center. Use a separate
  [tenant](https://grafana.com/docs/loki/latest/operations/multi-tenancy/) and a separate Grafana data
  source for a small group.
- Send the lines with TLS and a login (`tls_config` and `basic_auth` in `loki.write`).
- Set a retention period for the tenant. Texts stay in Loki after they are deleted in Command Center.
- Loki refuses lines over 256 KB by default (`max_line_size`). Command Center writes up to 1 MiB.

Even without texts the lines have user, database and application names and client addresses, and the
audit log shows who did what. Do not give everyone access to them.

On the coordinator host, the archive files are readable for all local users with the usual umask, and
they contain full SQL. Put them in a directory that only the user of Command Center and the group of
Alloy can enter. The audit log is readable only for the user of Command Center; let Alloy read it with
`setfacl -m u:alloy:r /path/to/audit.log`.

### Rotation

When an archive file is larger than `max_file_size` (400 MB by default), Command Center renames it to
`*.json.1`, replacing the previous one, and starts a new file. Alloy reads the renamed file to its end
and goes on with the new one.

- Do not add `*.json.1` to the configuration. Its lines would be sent twice.
- Alloy remembers one position per file name. When it is stopped during a rotation, the lines that it
  had not read are lost for Loki. They are still in `*.json.1`, and in ClickHouse if that is used.
- Loki refuses lines older than 7 days by default (`reject_old_samples_max_age`). This affects old
  files on the first start.
