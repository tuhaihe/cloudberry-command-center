# Command Center for Apache Cloudberry (Incubating)

**Apache Cloudberry Command Center** is a diagnostic and monitoring agent for [Apache Cloudberry](https://cloudberry.apache.org/) clusters. It collects query and session telemetry from the database (via the **gp_stats_collector** extension), aggregates it across Coordinator and Segment hosts, and exposes it over gRPC for real-time and historical use.

## Features

- Collects query and session telemetry from the database (via the **gp_stats_collector** extension).
- Aggregates it across Coordinator and Segment hosts.
- Exposes it over gRPC for real-time and historical use.
- Provides an HTTP CSV export API mirroring the gRPC GetGPInfo service for easy scripting and spreadsheet integration.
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
  default_role: basic   # basic | self
  basic_roles: []       # only used with default_role: self
  audit_log_file: /opt/cc/audit.log
  audit_log_limit: 1000
```

Role mapping:

- **self** — only the user's own queries, sessions and history, and cancelling the user's own queries.
- **basic** — read-only monitoring of the whole cluster, with the SQL text of every user, and cancelling the user's own queries.
- **operator** — basic plus management actions (terminate session/query, move query to resource group).
- **admin** — operator plus the Audit Log view. Superusers and members of `admin_roles` are admins.

#### Users who must not see each other's SQL

By default every database role that can log in gets `basic`, and so sees the SQL
text of all users, which can contain personal data or secrets. We recommend
`default_role: self` where users should not see each other's SQL:

```yaml
auth:
  default_role: self
  basic_roles: [cc_viewers]   # members still get basic
```

- The server applies the limit; the UI only hides what would be denied. An object of
  another user gives the same 404 as a missing one, and the user name has to match
  exactly. A blocked query says only that another session blocks it.
- `self` cannot use the cluster pages, alerts, settings, the SQL editor
  (`sql_editor.allowed_roles` cannot change that), the CSV service or session
  termination.
- The owner of a live session is the user who logged in to it. The owner of an archived
  query is the user recorded with it. When an administrator runs a query under
  `SET SESSION AUTHORIZATION bob`, the archived query is one of bob's.
  The archive knows only the name: a new role with the name of a dropped one sees its history.
- A new session shows up for `self` after the next read of `pg_stat_activity`.
- `default_role: self` needs `auth.enabled: true`; Command Center does not start
  otherwise.
- The limit is only for the Web UI, its JSON API and the CSV service. The gRPC API uses
  mTLS between services and knows no end user, so anyone who can call it sees and
  cancels everything. The metrics and pprof address
  (`app.instrumentation.addr`) has no login either. Do not open these ports to users.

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
`operator_roles` members are Operator, and all other login roles get `default_role`. It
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

gRPC authentication is transport-level mTLS, not per-user RBAC: the UI roles, `self`
included, do not limit a gRPC client.

### CSV API authentication and TLS

The CSV listener is loopback-only by default (`csv_listen_address: "::1"`). When
`auth.enabled` is true, `/csv/*` requires the same signed session token as the Web
UI. Log in through `POST /api/auth/login` with a database role and reuse the
`cc_session` cookie, or send the token as `Authorization: Bearer <token>`. A
`basic` (read-only) role is enough because every CSV endpoint is a read-only GET.
The `self` role gets HTTP 403: CSV endpoints return data of all users.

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
kept when the path is empty). The **Alerts** page shows Active, History, Rules and
Notification channels tabs; operators and admins can acknowledge an active alert. Every evaluation
cycle checks the coordinator connection and reads segment health, sessions, active
queries (duration and spill), connection use and the latest
host CPU, memory and disk data.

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
  host_disk_high:
    threshold: 85       # percent used, as shown by df
    for: 5m
  host_disk_critical:
    threshold: 95
    for: 1m
  connections_high:
    threshold: 80       # percent of max_connections - superuser_reserved_connections
    for: 1m
  query_long_running:
    threshold: 3600     # seconds
  query_queued_long:
    threshold: 600      # seconds waiting for a resource group or resource queue
  query_spill_large:
    threshold: 10737418240  # bytes (10 GiB)
  blocked_session:
    threshold: 300      # seconds
  coordinator_unreachable:
    for: 30s
  xid_age_high:
    threshold: 50       # percent of transaction ID (XID or MXID) wraparound limit
  replication_lag:
    threshold: 60       # seconds
```

Every built-in rule accepts `enabled`, `severity` (`warning` or `critical`),
`threshold`, and `for` (how long the condition must persist before firing).
Rule IDs are `coordinator_unreachable`, `segment_down`, `mirror_not_in_sync`, `xid_age_high`,
`replication_lag`, `cluster_unbalanced`, `query_long_running`, `query_spill_large`,
`blocked_session`, `host_cpu_high`, `host_memory_high`,
`host_disk_high`, `host_disk_critical`, `connections_high`,
`query_queued_long`, and `data_collection_error`. Defaults:
segment/mirror/unbalance rules are critical or warning without a numeric
threshold; query long-running 3600s, spill 10 GiB, blocked 300s, transaction ID
(XID or MXID) age 50% of the wraparound limit, replication lag 60s, host CPU/memory
90% for 60s. Numeric thresholds `<= 0` skip that rule. XID/MXID ages are computed
locally on the coordinator and every segment before taking the worst value.

`coordinator_unreachable` (critical) opens its own connection in every evaluation
cycle and runs `SELECT 1` with a 3 second limit. While it fails, the rules that need
the database are paused: their active alerts neither resolve nor fire again.

Command Center exits about 30 seconds after it loses the database. If a notification
channel is configured, it first waits up to 2 minutes for the
`coordinator_unreachable` alert to be sent; with the default settings this takes about
one minute after the outage starts. No alert is sent when the database is already
down at startup, so also monitor the Command Center process and its `/ping` endpoint
from outside.

`host_disk_high` (warning) and `host_disk_critical` (critical) raise one alert per
host and mount point. A disk has at most one of the two: the alert moves to
`host_disk_critical` when the disk fills up further and back when space is freed, and
a resolved notification is sent only when the disk is below both thresholds. Percent
used is used / (used + available), as in `df`. An alert stays active while its host
sends no data. Only hosts with a primary segment or the coordinator are checked.

`connections_high` (warning) counts client sessions on the coordinator, without
background processes and WAL senders.

`query_long_running` and `blocked_session` read what the sessions of the database run
now. They therefore include maintenance statements such as `VACUUM` and statements
that wait for a lock before they start, and their alerts stay active when Command
Center restarts. `query_spill_large` uses data that Command Center keeps in memory, so
a restart resolves its alerts.

`query_queued_long` (warning) covers queries that wait for a resource group or a
resource queue. The wait is counted from the start of the query, and queries of
superusers are included.

If one alert data source fails (for example the XID or replication query), the
remaining sources are still evaluated, the existing alerts for the unavailable
source are preserved, and a `data_collection_error` warning is raised (default
`for: 60s`; set `data_collection_error.enabled: false` to turn it off).
`mirror_not_in_sync` and `cluster_unbalanced` raise one alert per content id, skip
contents without a mirror, and `mirror_not_in_sync` is skipped for a content that
already has a `segment_down` alert. Pending `for` timers are not kept across
restarts.

#### Alert notifications

Command Center can send alert events to webhooks and by email. An event is sent when
an alert fires, when it rises from warning to critical, and when it resolves.

```yaml
alerts:
  state_file: /var/lib/cloudberry-command-center/alerts_state.json
  notifications:
    ui_base_url: "https://cc.example.com"  # optional; used for links to the Alerts page
    group_wait: 30s                        # events of one channel are collected this long
    repeat_interval: 4h                    # reminder for unacknowledged critical alerts; 0 = off
    include_query_text: false              # true adds the SQL text, which may hold business data
    channels:
      - name: oncall
        type: webhook
        min_severity: warning              # warning (default) or critical
        rules: []                          # rule IDs; empty means all rules
        send_resolved: true                # default true
        url_env: CC_ALERT_WEBHOOK_URL
        token_env: CC_ALERT_WEBHOOK_TOKEN  # optional; sent as "Authorization: Bearer <token>"
        timeout: 10s                       # default 10s for webhook, 30s for email
      - name: dba-mail
        type: email
        min_severity: critical
        smtp_addr: "smtp.example.com:587"
        tls: starttls                      # starttls (default), tls, or none
        username_env: CC_SMTP_USER         # optional; set both or neither
        password_env: CC_SMTP_PASSWORD
        from: "cc@example.com"
        to: ["dba@example.com"]
```

**Secrets.** The webhook URL, the token and the SMTP credentials are read only from
the environment variables named by the `*_env` settings. The coordinator does not
start when a named variable is missing. With `tls: none` credentials are not allowed,
and with `tls: starttls` delivery fails when the server does not offer STARTTLS.

**Email server.** Command Center is only an SMTP client. You do not need to set up a
mail server for it: use your company's mail server or relay, or the SMTP service of
your mail provider. It does not deliver directly to the recipients' mail servers. If
no SMTP service is available, use a webhook channel.

The port usually decides the `tls` setting:

| Server | `smtp_addr` | `tls` | Credentials |
|---|---|---|---|
| Mail provider or relay with STARTTLS | `smtp.example.com:587` | `starttls` | usually required |
| Mail provider or relay with implicit TLS | `smtp.example.com:465` | `tls` | usually required |
| Internal relay that accepts the coordinator host | `relay.example.com:25` | `none` | not allowed |

For example, for a server with implicit TLS:

```yaml
      - name: dba-mail
        type: email
        smtp_addr: "smtp.example.com:465"
        tls: tls
        username_env: CC_SMTP_USER
        password_env: CC_SMTP_PASSWORD
        from: "cc@example.com"
        to: ["dba@example.com", "oncall@example.com"]
```

Set the variables in the environment of the Command Center process, for example from
a file that only its user can read:

```bash
# smtp.env, mode 0600:
#   CC_SMTP_USER='cc@example.com'
#   CC_SMTP_PASSWORD='...'
set -a; . /path/to/smtp.env; set +a
./cloudberry-command-center
```

- Many providers need an app password or authorization code instead of the login
  password.
- `from` must be an address that the server lets this account send from.
- The server's certificate must be valid for the host in `smtp_addr` and trusted by
  the coordinator host.
- The coordinator host must be able to reach the server. Many networks block outgoing
  port 25; use 587 or 465 there.

After a restart, send a test message from the Alerts page. It is successful when the
server accepts the message; if nothing arrives, check the spam folder and the mail
server's log.

**Delivery.** Events are saved in `alerts.state_file` together with the alert, so
they survive a restart. Without `state_file` they are kept in memory only, and a
warning is logged at startup. Delivery is at least once: a receiver may see the same
event again and should drop an `eventId` it already knows.

- The first critical event is sent at once. Other events wait up to `group_wait` and
  are sent together, at most 100 per message.
- A failed delivery is retried after 10 seconds, 30 seconds, 1 minute, 5 minutes, and
  then every 15 minutes, for up to 24 hours. A new critical event shortens the wait
  to 10 seconds.
- HTTP 4xx responses, except 408 and 429, are not retried. Neither are SMTP 5xx
  replies to the sender, recipients or message. Redirects are not followed.
- An email is sent when the server accepts at least one recipient. Refused
  recipients are reported in the channel status and are not retried.
- Each channel holds up to 1000 waiting events. When it is full, the oldest resolved
  events are dropped first, then the oldest warnings.
- A new channel gets no events for alerts that were already active, except when such
  an alert later becomes critical. The same is true after upgrading from a version
  without notifications.

The Alerts page shows the last success, the last error and the number of waiting
events for each channel. Admins can send a test message from there.

**Webhook format.** The body is JSON. To post to a chat tool that needs its own
format, put a small adapter in between.

```json
{
  "version": 1,
  "clusterId": "prod",
  "events": [{
    "eventId": "alert-000123-lx2k9f3a:fired:1",
    "type": "fired",
    "alert": {
      "id": "alert-000123", "ruleId": "host_cpu_high", "severity": "critical",
      "title": "Host sdw3 CPU 97.0%", "detail": "threshold 90.00%", "target": "host=sdw3",
      "value": 97, "threshold": 90, "unit": "percent", "firedAt": "2026-12-22T08:00:00Z"
    },
    "url": "https://cc.example.com/alerts"
  }]
}
```

`type` is `fired`, `escalated`, `resolved`, or `test`. A reminder is a `fired` event
with `"repeat": true` and a new `eventId`. Resolved events have `resolvedAt`.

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

### Maintenance scan and table insights

Once a day Command Center scans every database: sizes and use of the tables, and the checks
behind **Advisor → Recommendations** and **Data → Storage**. The pages show the last result, so
opening them costs nothing. The scan works on one database at a time and stops at the end of its
time window; the next one starts with the databases that were left out.

```yaml
recommendations:
  # Keeps the last result, the start of the activity observation and a schedule
  # changed in the UI. Without it they are lost at a restart, and the schedule
  # can only be changed here.
  state_file: /var/lib/cloudberry-command-center/recommendations.json
  scan_enabled: true
  scan_start: "01:00"   # local time of the coordinator host; may cross midnight
  scan_end: "05:00"
  # Limits. 0 turns a check off.
  vacuum_min_dead_tuples: 1000
  vacuum_dead_tuple_percent: 20
  vacuum_bloat_percent: 30
  vacuum_ao_invisible_percent: 10
  analyze_min_modified_rows: 1000
  analyze_modified_percent: 20
  analyze_never_min_table_bytes: 1048576
  index_bloat_percent: 100      # at least twice as large as a new index
  index_min_bytes: 10485760
  freeze_min_age: 200000000     # transactions
  skew_min_coefficient: 50
  skew_min_rows: 1000
  # Skew counts all rows, and hidden rows need a query per table, so both
  # checks cover only the largest tables of each database.
  skew_max_tables: 50
  ao_hidden_max_tables: 50
```

An operator can start a scan with **Run now**, and an admin can change the schedule. When there is
no result yet, Command Center makes a quick scan without the checks for skew and hidden rows, which can take long.
`cache_ttl` of earlier versions has no effect any more.

- The scan lists the 1,000 largest tables of each database one by one, and the rest as a sum per
  schema. A partitioned table counts as one table.
- Tables with an exclusive lock are left out and keep their last known size.
- Every statement in a recommendation comes with its lock and cost. Command Center never runs it.
- The check of row estimates compares the plans of finished queries with the rows they read. It
  needs ClickHouse and `gp_stats_collector`, which sends such plans only for queries longer than
  `gpsc.min_analyze_time`.

#### Cold tables

**Storage → Cold Tables** lists tables that nobody read for a number of days. A table counts as not
read only when it was observed for that long; until then it is shown as "Too early to say".

The exact answer comes from the extension `gp_relaccess_stats`, which is part of Cloudberry after
2.2. It records the time and the user of the last read and write of each table. Command Center uses
it in each database where it is active, but never installs it:

```sh
gpconfig -s shared_preload_libraries
gpconfig -c shared_preload_libraries -v '<current value>,gp_relaccess_stats'
gpstop -ar
```

```sql
-- in each database, as a superuser; works for new sessions
CREATE EXTENSION gp_relaccess_stats;
ALTER DATABASE "sales" SET gp_relaccess_stats.enabled = on;
```

What to know about its data:

- New records stay in the memory of the coordinator until they are saved. The scan saves them once
  a day. A crash or a failover loses the records since then, so the observation starts again.
- It has room for `gp_relaccess_stats.max_tables` tables (65,536). When it is full, new tables are
  not recorded, and the observation starts again too.
- A backup with `COPY` counts as a read. Reads by functions on the segments are not recorded.
- The use of a partitioned table is that of the table and all its partitions.

Without the extension Command Center compares the statistics counters of the segments between two
scans. This shows only that a table was used in between, not when or by whom, and it also counts
backups. Sessions with `track_counts = off` are not seen.

When `gp_relsizes_stats` is installed and has data of today or yesterday, the lists also show when
the files of a table changed. Command Center measures sizes itself, because that extension has no
index sizes and keeps no history.

#### Growth and disk forecast

With ClickHouse each scan saves the size of the 1,000 largest tables of each database and one sum
for the rest of each schema (schema version 4). **Storage → Growth** shows the growth of databases
and tables. **Storage → Host Disks** estimates when a disk is full, from up to 90 days of file
system history: it compares the usual growth of the last 7, 30 and 90 days and the average of the
whole period, and shows how far they disagree. There is no estimate with less than 7 days of
history, and none for more than a year. Without ClickHouse only the current sizes are shown.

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
| `--migrate-only` | Load the config, connect to ClickHouse, apply pending migrations and the configured retention, and exit. |
| `--verify-schema` | Load the config, connect to ClickHouse, verify the schema version, report retention differences, and exit. |

Exit codes: `0` on success, `2` on failure. The `--migrate-only`/`--verify-schema` commands always render the standalone (non-clustered) DDL; the clustered variant is bootstrapped out of band.

The current schema version is **4**. Version 2 added the `plan_json` / `analyze_json` columns to
`statements_part` and `segments_part` (empty string when the extension sends no payload,
`NULL` only for rows written before the upgrade). Version 3 adds the metric history of hosts,
the cluster, file systems and resource groups, which the trend charts use for ranges over 30 minutes.
Version 4 adds the table sizes over time and the `analyze_text` column in `statements_part`.
Without ClickHouse the charts show the last 30 minutes, kept in memory.

Upgrade the agents on the segment hosts too: older agents do not send the CPU, network, disk and
swap counters, and those charts stay empty for their hosts.

Upgrading the schema: run the migration before starting the new binary. The service start
path does not migrate, and `--verify-schema` reports an upgrade requirement until it is applied.

```sh
cloudberry-command-center --config-path /etc/cloudberry-command-center --migrate-only
```

#### Retention

`clickhouse.retention_days` sets how many days the `sessions`, `statements` and `segments`
tables keep. The default is `0`: leave the TTL the tables already have. New tables start with
60 days for sessions and 180 days for statements and segments.

The metric history has its own options: `metrics_retention_days` (default 30) for hosts, cluster
and resource groups, and `filesystem_retention_days` (default 400) for file systems and table sizes. `0` leaves the TTL unchanged.
Use these options instead of changing the TTL by hand, because `--migrate-only` sets it back.

A value above 0 makes `--migrate-only` run `ALTER TABLE ... MODIFY TTL` on tables with a
different TTL. **A shorter TTL deletes the older rows.** The command prints the old and new
value of each table first. The service itself never changes a TTL. `--verify-schema`, and
`--migrate-only` with `schema_management: verify_only`, only print the differences.

> **Upgrade note:** earlier versions accepted `retention_days` but ignored it. If your config
> already sets `retention_days: 30`, the next `--migrate-only` applies it and ClickHouse deletes
> sessions, statements and segments older than 30 days. Remove the line, or set it to `0`, to keep
> the current TTLs. Run `--verify-schema` first to see what would change.

These options of the `clickhouse:` block never had an effect and were removed: `sinks.*`,
`min_duration_ms`, `session_snapshot_interval_sec`, `batch_size`, `flush_interval`,
`buffer_max_rows` and `on_buffer_overflow`. A config file that still has them loads as before.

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
