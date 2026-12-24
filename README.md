# Command Center for Apache Cloudberry (Incubating)

**Apache Cloudberry Command Center** is a diagnostic and monitoring agent for [Apache Cloudberry](https://cloudberry.apache.org/) clusters. It collects query and session telemetry from the database (via the **gp_stats_collector** extension), aggregates it across Coordinator and Segment hosts, and exposes it over gRPC for real-time and historical use.

## Features

- Collects query and session telemetry from the database (via the **gp_stats_collector** extension).
- Aggregates it across Coordinator and Segment hosts.
- Exposes it over gRPC for real-time and historical use.
- Provides an HTTP CSV export API mirroring the gRPC GetGPInfo service for easy scripting and spreadsheet integration.
- Optionally collects errors from the server logs of all hosts and links them to the queries that raised them.
- Optionally archives telemetry (sessions, statements, segments) to **ClickHouse** via native batch inserts, running as a fan-out target alongside the file archive writer.
- **Web UI** — a browser-based Command Center for monitoring sessions, queries, cluster health, and managing resources (terminate sessions/queries, move queries between resource groups).

## Documentation

| Document | Description |
|----------|-------------|
| [**Service architecture**](docs/service-architecture.md) | Services, roles, interfaces (UDS, TCP, libpq, HTTP), data flow, and default listen ports. |
| [Architecture overview](docs/architecture.md) | High-level design and system diagram (with Mermaid). |
| [API description](docs/API.md) | gRPC API reference (GetGPInfo, ActionService), CSV HTTP API, messages, and metrics. |
| [Per-process resource statistics](docs/proc-stats-flow.md) | Procfs (`GetPidProcStat`) data flow per running query and proposed coordinator-only 5/15/30-minute top-style averages (per-session and cluster-wide rollup). |
| [Troubleshooting](docs/troubleshooting.md) | Lockfile location, permissions, and configuration. |
| [**Performance tuning**](docs/performance-tuning.md) | Memory limits (`GOMEMLIMIT`), config knobs (procfs, segment pull, stored queries, aggregation), Prometheus metrics reference, and pprof profiling guide. |
| [Historical stats flow](docs/historical-stats-flow.md) | Archive writer pipeline: file and ClickHouse fan-out targets, `writers.targets` config, and the ClickHouse schema/DDL. |

## Building

**Prerequisites:**
- Go 1.25+ (see `go.mod`).
- protoc compiler (see https://protobuf.dev/installation/ `apt install -y protobuf-compiler`)
- `protoc-gen-go`, `protoc-gen-go-grpc`, and `buf` CLI are auto-installed by the Makefile (`go install` in the `genproto` target); just make sure `$GOPATH/bin` (usually `~/go/bin`) is in your `PATH`.
  - protoc-gen-go, use https://protobuf.dev/reference/go/go-generated/ `go install google.golang.org/protobuf/cmd/protoc-gen-go@latest`
  - protoc-gen-go-grpc, use `go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest`
  - **buf CLI**, install with `go install github.com/bufbuild/buf/cmd/buf@v1.71.0`
- Node.js 18+ and npm (only needed for building the web UI)

Build the binary (generates protos and outputs to `devbin/cloudberry-command-center`):

```bash
make build
```

Build with the web UI embedded:

```bash
make build-all
```

Or build the UI separately and then the Go binary:

```bash
make build-ui    # builds web/ → copies dist to internal/httpui/dist
make build       # compiles Go binary with embedded UI assets
```

Or build without regenerating protos:

```bash
go build -o devbin/cloudberry-command-center ./cmd/server
```

The binary is produced at `devbin/cloudberry-command-center`.

## Configuration

The application reads **`cloudberry-command-center.yaml`** from the current working directory by default. A valid config file is required to run. Use `--config-path` to specify a different directory.

Config files differ by role:

- **Coordinator** — runs on the Apache Cloudberry coordinator host: connects to the cluster, pulls data from segments, and exposes the aggregated gRPC API. Requires `role: coordinator` and `coordinator_connection` (and typically `segment_pull_rate_sec`, `segment_pull_threads`).
- **Segment** — runs on each segment host: collects local metrics and serves them to the coordinator. Requires `role: segment` and `listen_port`.

Example configs are in **`cmd/server/`**:

| File | Role | Use as |
|------|------|--------|
| `cmd/server/coordinator.yaml` | coordinator | Template for coordinator node: set `coordinator_connection.addrs`, `coordinator_connection.password`, and optionally `sslrootcert`. |
| `cmd/server/segment.yaml` | segment | Template for segment nodes. |

No CA bundle is shipped with the source. If your coordinator TLS configuration
requires a custom CA certificate, set `coordinator_connection.sslrootcert` to the
CA file supplied by your cluster operator.

Copy or adapt the right file to `cloudberry-command-center.yaml` in the directory from which you will run the binary, or use `--config-path` to point to its location (see [Running](#running)).

Minimal structure:

**Coordinator** (`cloudberry-command-center.yaml`):

```yaml
role: coordinator
listen_port: 1432
segment_pull_rate_sec: 3
segment_pull_threads: 2
coordinator_connection:
  addrs:
    - host1:6432
    - host2:6432
  sslmode: allow
  password: "your_password"
app:
  logging:
    level: debug
```

**Segment** (`cloudberry-command-center.yaml`):

```yaml
role: segment
listen_port: 1432
app:
  logging:
    level: debug
```

Adjust `listen_port`, logging, and other options as needed (see `internal/config/config.go` for full options).

### Collector socket

The agent's `uds_file` defaults to `/tmp/gpsc_agent.sock`, matching the default
`gpsc.uds_path` in Cloudberry's **gp_stats_collector** extension. Both paths must
match on each host for query telemetry to reach the agent.

If you customize the collector's `gpsc.uds_path`, set `uds_file` to the same path
in the local agent's `cloudberry-command-center.yaml`:

```yaml
uds_file: /path/to/collector.sock
```

When upgrading an existing deployment, check for an explicit `uds_file` setting:
it overrides the default and must still match `gpsc.uds_path`.

### Web UI

To enable the web UI, add `ui_port` to the **coordinator** config:

```yaml
ui_port: 1441
```

The UI is disabled by default (`ui_port: 0`). When enabled, the web UI is available at `http://[::1]:1441/`.

### Web UI authentication

Authentication is enabled by default. Users sign in with a Cloudberry database
role; the password is checked by opening a short-lived database connection as
that role (normal `pg_hba.conf` rules apply).

```yaml
auth:
  enabled: true
  session_secret: "change-me-to-a-long-random-string"
  session_ttl: 12h
  admin_roles: [gpadmin]
  operator_roles: [cc_operator]
  audit_log_file: /opt/cc/audit.log
  audit_log_limit: 1000
```

Role mapping:

- **basic** — read-only monitoring APIs.
- **operator** — basic plus management actions (terminate session/query, move query to resource group).
- **admin** — operator plus the Audit Log view. Superusers and members of `admin_roles` are admins.

Management actions and login/logout are written to the Audit Log page with user,
role, target, outcome, HTTP status and client IP. When `session_secret` is empty,
a random per-process secret is used, so sessions do not survive a restart.

Login hardening:

- With database login enabled, user passwords travel from Command Center to the
  coordinator. Set `coordinator_connection.sslmode` to `require` or `verify-full`
  (the example config uses `allow`, which does not force TLS).
- Empty passwords are rejected before any database connection is opened. Make
  sure Command Center reaches the coordinator through an `md5`/`scram-sha-256`
  pg_hba rule, not `trust`: with `trust`, any non-empty password is accepted for
  the matching roles (gpinitsystem trusts `gpadmin` from the local host by default).
- After 5 failed logins for one username, or 20 from one client IP, within
  5 minutes, `POST /api/auth/login` returns `429 Too Many Requests` with a
  `Retry-After` header. At most 8 login attempts run concurrently.
- JSON request bodies are limited to 1 MiB (`413` above that).

The **Admin → Users & Roles** page lists non-system database roles and the UI
permission each role would receive: superuser and `admin_roles` members are Admin,
`operator_roles` members are Operator, and all other login roles are Basic. It
uses PostgreSQL role membership (`pg_has_role`) and is read-only; manage role
membership in the database or change the configured role lists and restart.

Authentication applies to the Web UI, JSON API and, when `auth.enabled` is true, the
CSV API. gRPC transport security is configured separately with TLS/mTLS described below.

### HTTPS and gRPC TLS

The Web UI serves plain HTTP by default when `ui_tls.enabled` is false. To serve
HTTPS directly, set a certificate and key:

```yaml
ui_tls:
  enabled: true
  cert_file: /etc/cloudberry-command-center/tls/server.crt
  key_file: /etc/cloudberry-command-center/tls/server.key
```

`ui_port` then accepts HTTPS only; there is no HTTP-to-HTTPS redirect. The login
cookie automatically becomes `Secure` when the request arrives over TLS.

gRPC (coordinator ↔ segment) can use one-way TLS or mutual TLS:

```yaml
grpc_tls:
  enabled: true
  cert_file: /etc/cloudberry-command-center/tls/server.crt
  key_file: /etc/cloudberry-command-center/tls/server.key
  ca_file: /etc/cloudberry-command-center/tls/ca.crt
  require_client_cert: true
  # Optional client-side server-name override; defaults to the target hostname.
  server_name: cdw

# Optional; empty means all interfaces, as before. Do not include brackets.
grpc_listen_address: 0.0.0.0
```

When `grpc_tls.enabled` is true, the certificate must match the hostnames used by
`gp_segment_configuration` (or set `server_name`). With
`require_client_cert: true`, both the gRPC server and the coordinator's segment
client use `cert_file` / `key_file`, and each side verifies the other against
`ca_file`. The same key pair may be shared by `ui_tls` and `grpc_tls`.
Certificates are loaded at startup; rotate them by replacing the files and
restarting the processes. `grpc_listen_address` restricts the gRPC listener to
a specific interface, for example `127.0.0.1` or `::1`.

gRPC authentication is transport-level mTLS, not per-user RBAC.

### CSV API authentication and TLS

The CSV listener is loopback-only by default (`csv_listen_address: "::1"`). When
`auth.enabled` is true, `/csv/*` requires the same signed session token as the Web
UI. Log in through `POST /api/auth/login` with a database role and reuse the
`cc_session` cookie, or send the token as `Authorization: Bearer <token>`. A
`basic` (read-only) role is enough because every CSV endpoint is a read-only GET.

```yaml
csv_listen_address: 0.0.0.0   # default "::1"; expose only when needed
csv_tls:
  enabled: true
  cert_file: /etc/cloudberry-command-center/tls/server.crt
  key_file: /etc/cloudberry-command-center/tls/server.key
```

For example, a script can log in once and reuse the cookie across the UI and CSV
ports on the same host:

```sh
curl -k -c cookies.txt -H 'Content-Type: application/json' \
  -d '{"username":"cc_viewer","password":"…"}' \
  https://host:1441/api/auth/login
curl -k -b cookies.txt https://host:1440/csv/sessions
```

The session token can also be sent as a bearer token. CSV TLS uses the same
certificate/key format as `ui_tls`, is configured independently, and has no
HTTP-to-HTTPS redirect. When `csv_tls.enabled` is false, a warning is logged if
authentication is enabled for the CSV listener.

### Alerts

The coordinator evaluates built-in alert rules in the background and keeps
active alerts plus resolved history in `alerts.state_file` (in-memory history is
kept when the path is empty). The **Alerts** page shows Active, History and Rules
tabs; operators and admins can acknowledge an active alert. Every evaluation
cycle reads segment health, active queries (duration and spill) and the latest
host CPU/memory frame.

```yaml
alerts:
  enabled: true
  evaluation_interval: 15s
  history_limit: 500     # must be > 0
  resolve_for: 30s       # condition must stay absent this long before an alert resolves
  state_file: /var/lib/cloudberry-command-center/alerts_state.json
  host_cpu_high:
    threshold: 90       # percent, 0-100
    for: 60s
  query_long_running:
    threshold: 3600     # seconds
  query_spill_large:
    threshold: 10737418240  # bytes (10 GiB)
  blocked_session:
    threshold: 300      # seconds
  xid_age_high:
    threshold: 50       # percent of transaction ID (XID or MXID) wraparound limit
  replication_lag:
    threshold: 60       # seconds
```

Every built-in rule accepts `enabled`, `severity` (`warning` or `critical`),
`threshold`, and `for` (how long the condition must persist before firing).
Rule IDs are `segment_down`, `mirror_not_in_sync`, `xid_age_high`,
`replication_lag`, `cluster_unbalanced`, `query_long_running`, `query_spill_large`,
`blocked_session`, `host_cpu_high`, `host_memory_high`, and `data_collection_error`. Defaults:
segment/mirror/unbalance rules are critical or warning without a numeric
threshold; query long-running 3600s, spill 10 GiB, blocked 300s, transaction ID
(XID or MXID) age 50% of the wraparound limit, replication lag 60s, host CPU/memory
90% for 60s. Numeric thresholds `<= 0` skip that rule. XID/MXID ages are computed
locally on the coordinator and every segment before taking the worst value.

If one alert data source fails (for example the XID or replication query), the
remaining sources are still evaluated, the existing alerts for the unavailable
source are preserved, and a `data_collection_error` warning is raised (default
`for: 60s`; set `data_collection_error.enabled: false` to turn it off).
`mirror_not_in_sync` and `cluster_unbalanced` raise one alert per content id, skip
contents without a mirror, and `mirror_not_in_sync` is skipped for a content that
already has a `segment_down` alert. Pending `for` timers are not kept across
restarts. Notifications
(webhook/email) are not implemented yet.

### Errors from the server logs

Command Center can read the CSV logs of the database instances (`gpdb-*.csv`)
and show the errors in the **Errors** page and, per query, on all segments in
the query details. Each agent finds the instances that run on its host, follows
their logs over rotation, and keeps counts plus a few sample messages, not the
log itself. The coordinator collects them from every host over gRPC.

The feature is off by default, because it reads files that only the database
owner can read and shows server messages to everyone who can log in to the Web
UI or reach the gRPC port of an agent. Turn it on in the configuration of the
coordinator **and** of every segment host:

```yaml
log_errors:
  enabled: true
  min_level: warning        # warning, error, fatal or panic
  capture_statement: false  # see below
  interval: 5s              # time between two reads, and between two pulls
  max_read_bytes: 33554432  # log bytes read per host and interval
  retention: 24h            # how long errors are kept in memory
  max_groups: 5000          # per host
  max_cluster_groups: 50000 # all hosts, on the coordinator
  max_samples: 3            # distinct messages per group, at most 100
  state_file: /var/lib/cloudberry-command-center/log_errors_state.json
```

- Errors of a query are grouped by session, command, segment, severity and
  SQLSTATE. Records without a query (failed logins, crashes) are server
  events, grouped by minute.
- **User data**: statement, detail and context of a record can hold SQL text and
  row values, so they are left out unless `capture_statement` is true. The
  message is always kept, and it can quote a single value, for example
  `invalid input syntax for type integer: "abc"`.
- **Permissions**: run the agent as the operating system user of the database
  (`gpadmin`). When a log cannot be read, the page names the host, the instance
  and the reason.
- **Restart**: read positions and counts are saved in `state_file` (mode 0600),
  so a restart neither loses nor repeats errors. The path is relative to the
  working directory; every agent on a host needs its own. A new agent starts
  with the newest part of the log.
- **Limits**: an instance that is more than four times `max_read_bytes` behind
  skips the oldest part of its log. Skipped bytes are counted and shown. When a
  group limit is reached, the least severe and oldest groups go first.
- An agent of an older version is shown as such; everything else keeps working.

### SQL Editor

The **Data → SQL Editor** page runs single SQL statements as the configured
coordinator DB user (`coordinator_connection`), not as the signed-in UI role's DB role
(the UI stores only a signed session). Database object privileges therefore come from
that configured user. The editor is **disabled by default** and, when enabled, access
is limited by `allowed_roles` (default only `admin`). Do not add `basic` or `operator`
unless the configured DB account is appropriately unprivileged.

```yaml
sql_editor:
  enabled: false        # opt in; default false
  allowed_roles: [admin]
  write_roles: [admin]
  max_rows: 500
  statement_timeout: 30s
  history_limit: 100
  history_file: /var/lib/cloudberry-command-center/sql_history.json
```

Read-only is the default: each request runs in a READ ONLY transaction with a
local statement timeout, returns at most `max_rows` rows (marked truncated when
more exist), and is rolled back. Read-only does not change the configured DB account's
function-level privileges. A user whose role is in both `allowed_roles` and
`write_roles` may explicitly enable **Allow writes**; successful write-mode
statements commit. Every executed statement (read or write) is recorded in Audit Log
as `sql.read` or `sql.write`. Multiple statements in one request are rejected.
`Explain` and `Explain Analyze` use the read-only transaction and the same plan text
viewer as query details. Query history is per authenticated user and persisted when
`history_file` is set; CSV export is generated in the browser. Per-user query history
is not a replacement for database logging or the admin Audit Log.

### Resource queues

For clusters with `gp_resource_manager = queue`, the **Workload → Resources**
page shows a read-only **Resource Queues** view from `pg_resqueue`,
`gp_toolkit.gp_resqueue_status`, `pg_resqueue_attributes` and
`pg_roles.rolresqueue`: limits, live holders/waiters/cost/memory, assigned roles
and per-queue attributes. Resource queue editing is not implemented in this
slice. Clusters using resource groups currently get an informational message;
the resource group view/editor and workload rules remain follow-up work.

### Workload rules

The **Workload → Workload Rules** page shows configuration-driven rules and their
action/dry-run history. Rules are defined under `workload_rules.rules`; changes
require a restart. `enforce` defaults to false (dry-run): the decision is recorded
without touching the query. With `enforce: true`, an action is sent through the
same ActionsServer used by the UI action buttons.

```yaml
workload_rules:
  enabled: true
  evaluation_interval: 15s
  history_limit: 200
  state_file: /var/lib/cloudberry-command-center/workload_rules_state.json
  rules:
    - id: long-query-cancel
      name: Cancel queries over 1h
      enabled: true
      condition: query_duration_seconds
      threshold: 3600
      for: 30s
      action: terminate_query
      enforce: false
    - id: viewer-idle
      name: Terminate idle viewer sessions
      enabled: true
      condition: idle_seconds
      threshold: 1800
      action: terminate_session
      role: cc_viewer
      enforce: false
```

Supported conditions: `idle_seconds`, `query_duration_seconds` and
`query_spill_bytes` (threshold in seconds or bytes). Optional scope fields are
`role` (database role / session user), `database` and `resource_group`. Actions:
`terminate_query`, `terminate_session`, `move_resource_group` (with
`target_resource_group`). `for` requires the condition to hold continuously before
one action is emitted per continuous match; history records dry-run, success and
error results. State (pending/fired/history) is persisted when `state_file` is set.
Safety limits: a rule with `enforce: true` must set at least one scope field;
`idle_seconds` only supports `terminate_session`; rules never match sessions whose
`application_name` starts with `cloudberry-command-center`, and skip superuser
sessions unless the rule sets `include_superusers: true`. Every enforced action
(success or failure) is written to the admin Audit Log as user
`workload-rule:<id>`. The first slice does not include CPU/memory/planner-cost
conditions, query-tag scope, or editing rules in the UI.

### ClickHouse archiving

The coordinator can archive telemetry to ClickHouse in addition to (or alongside) the file writer. Add a `clickhouse` entry to `writers.targets` and the top-level `clickhouse:` block for schema management. The ClickHouse password may be supplied out of the config file via the `CLOUDBERRY_COMMAND_CENTER_CH_PASSWORD` environment variable. See [Historical stats flow](docs/historical-stats-flow.md) for a full example and the schema layout.

The binary exposes schema-management subcommands (they exit after running, and are intended for operator scripts/CI):

| Flag | Effect |
|------|--------|
| `--dump-schema` | Print the cumulative ClickHouse DDL to stdout and exit (no connection required). Add `--replicated` for the clustered `ReplicatedReplacingMergeTree` + `ON CLUSTER` + `Distributed` variant. |
| `--dump-migration --from N --to M` | Print the SQL to migrate the schema between versions and exit (no connection required). |
| `--migrate-only` | Load the config, connect to ClickHouse, apply pending migrations, and exit. |
| `--verify-schema` | Load the config, connect to ClickHouse, verify the schema version, and exit. |

Exit codes: `0` on success, `2` on failure. The `--migrate-only`/`--verify-schema` commands always render the standalone (non-clustered) DDL; the clustered variant is bootstrapped out of band.

The current schema version is **2**. It adds the `plan_json` / `analyze_json` columns to
`statements_part` and `segments_part` (empty string when the extension sends no payload,
`NULL` only for rows written before the upgrade).

Upgrading to schema v2: run the migration before starting the new binary. The service start
path does not migrate, and `--verify-schema` reports an upgrade requirement until it is applied.

```sh
cloudberry-command-center --config-path /etc/cloudberry-command-center --migrate-only
```

## Running

1. Use a config file for the correct role (coordinator or segment) and save it as **`cloudberry-command-center.yaml`** in the directory where you will run the binary.
2. From that directory, run:

```bash
./devbin/cloudberry-command-center
```

By default, the binary looks for `cloudberry-command-center.yaml` in the current working directory. You can override this with `--config-path <directory>`:

```bash
./devbin/cloudberry-command-center --config-path /path/to/config
```
