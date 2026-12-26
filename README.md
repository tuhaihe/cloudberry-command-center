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
- **Usage reports** — CPU time, queries, queue time, spill and disk use per role, role group, database, resource group or application, also sent by e-mail on a schedule. Needs the ClickHouse archive.

## Documentation

| Document | Description |
|----------|-------------|
| [**Service architecture**](docs/service-architecture.md) | Services, roles, interfaces (UDS, TCP, libpq, HTTP), data flow, and default listen ports. |
| [Architecture overview](docs/architecture.md) | High-level design and system diagram (with Mermaid). |
| [API description](docs/API.md) | gRPC API reference (GetGPInfo, ActionService), CSV HTTP API, messages, and metrics. |
| [Per-process resource statistics](docs/proc-stats-flow.md) | Procfs (`GetPidProcStat`) data flow per running query and proposed coordinator-only 5/15/30-minute top-style averages (per-session and cluster-wide rollup). |
| [Troubleshooting](docs/troubleshooting.md) | Lockfile location, permissions, and configuration. |
| [**Performance tuning**](docs/performance-tuning.md) | Memory limits (`GOMEMLIMIT`), config knobs (procfs, segment pull, stored queries, aggregation), Prometheus metrics reference, and pprof profiling guide. |
| [Prometheus, Grafana and Loki](docs/observability.md) | Optional: `/metrics`, dashboards, log shipping and an alert for when Command Center is down. |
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

## Packages

`make rpm` (on Rocky Linux 8, 9 or 10) and `make deb` (on Ubuntu 22.04 or 24.04)
build the UI and the binary and write a package to `devbin/packages/`. The binary
is static, so one RPM and one DEB per architecture serve all these versions. The
**Convenience packages** workflow builds both for amd64 and arm64 and tests them
in clean containers.

Both packages install the same files:

| Path | Content |
|------|---------|
| `/usr/bin/cloudberry-command-center` | Binary |
| `/usr/share/cloudberry-command-center/` | Config templates, LICENSE, NOTICE, DISCLAIMER and third-party licences |
| `cloudberry-command-center.service` | systemd unit for both roles, runs as `gpadmin` |
| `/etc/cloudberry-command-center/` | Empty; your config goes here |
| `/var/lib/cloudberry-command-center/` | Created on first start: working directory for logs and collected data |

The `gpadmin` user must exist. Install the package on every host, then create the
config from the template for the role of the host, edit it and start the agent,
segment hosts first:

```bash
sudo install -m 0640 -g gpadmin /usr/share/cloudberry-command-center/segment.yaml \
  /etc/cloudberry-command-center/cloudberry-command-center.yaml
sudo systemctl enable --now cloudberry-command-center
```

A new installation neither enables nor starts the agent, and it refuses to start
without a config or with the `place_here` password of the template. An upgrade
restarts a running agent. The packages do not own your config: upgrades and
removal leave it alone, only `apt purge` deletes it. Collected data always stays.

To keep the ClickHouse password out of the config, put
`CLOUDBERRY_COMMAND_CENTER_CH_PASSWORD=...` in
`/etc/cloudberry-command-center/environment` (mode `0600`).

## Source releases

Set the version in `pom.xml`, `debian/changelog` and `web/package.json`, tag the
commit, check the tag out, then run:

```bash
packaging/command-center-release.sh --tag 0.1.0-incubating-rc1 --gpg-user you@apache.org
```

It checks the versions, the licence files and that the tree is clean, and writes
the tarball, its SHA-512 checksum and the signature to `../artifacts`. It never
tags, pushes or uploads.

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

### Collector overhead

By default, the `gp_stats_collector` extension of Cloudberry 2.2 measures time and
buffer use in every plan node of every query. We compared the CPU time of queries on
Cloudberry 2.2.0 with these measurements on and off:

| Query | Extra CPU time |
|-------|----------------|
| Sequential scan with `count` | about 16% to 21% |
| Hash join | about 17% to 18% |
| Grouped aggregate | about 14% to 20% |
| Nested loop, 9 million inner rows | about 31% to 32% |
| Short query (17 ms) | no measurable change |

These queries do very little work per row, so they are close to the worst case. The
numbers come from one test machine with other work on it. Measure your own workload
before you decide.

Two settings ask for the measurements, and both are on by default. Turning off only
one of them changes nothing:

| Setting | What you lose when it is off |
|---------|------------------------------|
| `gpsc.enable_analyze` | The `EXPLAIN ANALYZE` text in the query history |
| `pg_query_state.enable` | `gpsc.pg_query_state`, which reports the progress of running queries. To keep it, turn off only `pg_query_state.enable_timing` and `pg_query_state.enable_buffers`: counting rows costs little |

To turn off the measurements but keep the progress reports, run this on the coordinator:

```bash
gpconfig -c gpsc.enable_analyze -v off
gpconfig -c pg_query_state.enable_timing -v off
gpconfig -c pg_query_state.enable_buffers -v off
gpstop -u
```

### Plan node progress

The query detail page can show how many rows each plan node of a running query has
processed, summed over the segments and compared with the planner estimate. This is
off by default. To switch it on, add this to the **coordinator** config:

```yaml
plan_node_progress_enabled: true
```

It needs:

- `gp_stats_collector` 1.2 or newer (Cloudberry 2.2), installed in the database that
  Command Center connects to: `CREATE EXTENSION gp_stats_collector`, or
  `ALTER EXTENSION gp_stats_collector UPDATE`.
- `pg_query_state.enable` set to `on` (the default of the extension).
- The same Command Center version on all hosts, with a matching
  [collector socket](#collector-socket).

A query is sampled only while someone has its page open, at most once every 2 seconds.
Limits:

- There is no time per node.
- `CREATE TABLE AS` and materialized views report no progress.
- The page of a cursor or of a function call shows no progress for the statements that
  run inside it, because the database gives them other numbers.
- `INSERT`, `UPDATE` and `DELETE` show no estimate for the nodes of the writing slice.
- A node that ends between two samples keeps the last value seen.

> **Leave this off in production** until your Cloudberry version has the fix from
> [apache/cloudberry#2038](https://github.com/apache/cloudberry/pull/2038). Without it,
> asking for progress can disturb the query being watched.

### Web UI

To enable the web UI, add `ui_port` to the **coordinator** config:

```yaml
ui_port: 1441
```

The UI is disabled by default (`ui_port: 0`). When enabled, the web UI is available at `http://[::1]:1441/`.

The UI listens on the loopback address only. To reach it from other hosts, set
`ui_listen_address` to a host name, an IPv4 or IPv6 address (without brackets),
`0.0.0.0` or `::` (all interfaces, IPv4 and IPv6):

```yaml
ui_listen_address: 0.0.0.0   # default "::1"; expose only when needed
```

Enable [authentication](#web-ui-authentication) and `ui_tls` first. Without
authentication, everyone who can reach the address can use the UI, including its
actions; Command Center only logs a warning about this at startup. The CSV
listener logs the same warning.

### Command Center's own queries

Command Center connects to the database with the application name
`cloudberry-command-center`. The Queries and Sessions pages, the session totals
on the Dashboard and the CSV API leave out these sessions and show how many they
left out. Use the **Command Center** switch, or `show_own=true` in the APIs, to
see them.

- A session is left out only if it has this application name **and** the role in
  `coordinator_connection.user`. Use a dedicated role for Command Center, so that
  no other client can match both.
- SQL editor statements are always shown.
- A connection opened in the last few seconds can appear until Command Center
  finds its name in `pg_stat_activity`.
  Keep `coordinator_connection.max_idle_conn` above 0 (default 8): without idle
  connections, every monitoring query opens a new one.
- `/csv/queries` also has finished queries. Those of a service connection that
  is already closed can appear there for a short time.
- Host load, "Active queries" on the Dashboard, locks and the query history
  include Command Center's own queries. The history has no application name.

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
- **admin** — operator plus the Audit Log view and changing resource groups (when enabled). Superusers and members of `admin_roles` are admins.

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
- `self` sees only archived queries and errors with the configured `cluster_id`. Give each cluster that
  writes to the same ClickHouse database its own `cluster_id`. After a change of
  `cluster_id`, `self` no longer sees the older queries; the other roles still do.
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
- A login succeeds only when the coordinator asked for the password and verified
  it. If the matching `pg_hba.conf` rule is `trust`, `peer`, `ident` or `cert`, the
  login is rejected, because any password would be accepted. The user sees the usual
  "invalid username or password"; the Command Center log names the `pg_hba.conf`
  cause. There is no setting to turn this check off. Empty passwords are rejected
  before any database connection is opened.
- After 5 failed logins for one username, or 20 from one client IP, within
  5 minutes, `POST /api/auth/login` returns `429 Too Many Requests` with a
  `Retry-After` header. At most 8 login attempts run concurrently.
- JSON request bodies are limited to 1 MiB (`413` above that).

`gpinitsystem` trusts `gpadmin` from the local host by default, so on a typical
install `gpadmin` cannot sign in to the Web UI until a password rule applies. Add a
rule for the people who use the Web UI, above any broader `trust` rule (the first
match wins), then run `gpstop -u` to reload:

```
# TYPE  DATABASE  USER       ADDRESS                     METHOD
host    all       +cc_users  <command-center-host>/32    scram-sha-256
```

Here `cc_users` is an example group role whose members may sign in, and the address
is the one from which Command Center connects to the coordinator (`127.0.0.1/32` when
it connects over loopback). Each member needs a password, stored in a form that the
method supports: `md5` rules accept both MD5 and SCRAM passwords, `scram-sha-256`
only SCRAM. `password`, `ldap`, `pam` and `radius` rules work too. Add the rule on the
standby coordinator as well, so that logins keep working after a failover.

A rule that covers `gpadmin` itself also applies to every other tool that connects
as `gpadmin` the same way, and to Command Center when
`coordinator_connection.user` is `gpadmin`. Give those the password too, for example
with `~/.pgpass` and `coordinator_connection.password`.

The **Admin → Users & Roles** page lists non-system database roles and the UI
permission each role would receive: superuser and `admin_roles` members are Admin,
`operator_roles` members are Operator, and all other login roles get `default_role`. It
uses PostgreSQL role membership (`pg_has_role`) and is read-only; manage role
membership in the database or change the configured role lists and restart.

Authentication applies to the Web UI, JSON API and, when `auth.enabled` is true, the
CSV API. gRPC transport security is configured separately with TLS/mTLS described below.

### Single sign-on (OpenID Connect)

Users can sign in through an OpenID Connect provider such as Keycloak, Dex or a cloud
identity service. The provider says who the user is; the database still decides what the
user may do. Register Command Center at the provider as a confidential web client with
the authorization code flow and this redirect URL, then restart Command Center with:

`https://cc.example.com/api/auth/oidc/callback/corp`

```yaml
auth:
  external_url: https://cc.example.com   # the address users open, without a path
  oidc:
    - name: corp                         # last part of the redirect URL
      display_name: Example SSO          # text on the button
      issuer_url: https://sso.example.com/realms/main
      client_id: command-center
      client_secret_env: CC_OIDC_CLIENT_SECRET   # or client_secret; empty for a public client
      username_claim: preferred_username         # required, see "Identity"
      # scopes: [openid, profile, email]
      # groups_claim: groups
      # allowed_groups: [cc-users]       # empty: no limit
      # allow_superusers: false
```

- **Identity.** `username_claim` in the ID token must be the exact name of a database role,
  upper and lower case included. Choose a claim that users cannot change themselves; many
  providers let users edit `preferred_username`. The role must exist, have `LOGIN` and not be past
  `VALID UNTIL`. It then gets `self`, `basic`, `operator` or `admin` from the same rules as
  a database login. It needs no password, and `pg_hba.conf` is not asked.
- **E-mail addresses.** A name with an `@` counts only when it is also the `email` claim of
  the token and `email_verified` is `true`. A provider that does not send `email_verified`
  cannot be used with e-mail addresses as names.
- **Groups.** With `allowed_groups` the user needs at least one of them in `groups_claim`
  of the ID token, written exactly as the provider sends it (Keycloak can send `/cc-users`).
- **Superusers** and the role in `coordinator_connection.user` are refused by default, so
  that a mistake at the provider does not give full control of the database. This covers
  `gpadmin`. For administrators use a role that is not a superuser and is a member of
  `admin_roles`. `allow_superusers: true` lifts the limit for one provider.
- **Sessions** work as after a database login: the same `session_ttl`, the same re-check of
  the role, the same cookie. Command Center does not ask the provider again before the
  session ends. A user who is disabled at the provider keeps the session until then, so use
  a shorter `session_ttl`, or `ALTER ROLE ... NOLOGIN`, which ends it at the next re-check.
- **Sign-out** ends the Command Center session, not the one at the provider.
- **Only single sign-on.** `disable_database_login: true` turns the login with a database
  password off. Command Center logs a warning at startup when nobody, or no superuser, can
  sign in any more. Keep the database login until a role from `admin_roles` has signed in
  through the provider. To get back in, remove the setting and restart.
- **Proxy.** The redirect URL and the `Secure` flag of the cookies come from `external_url`,
  not from request headers. Plain `http://` is accepted only for localhost.
- **Private CA.** Add the CA of the provider to the trust store of the operating system.
- **Outage.** Command Center starts without the provider and reads its metadata at the first
  sign-in. The database login keeps working while the provider is down.

[SECURITY.md](SECURITY.md#single-sign-on) has the threat notes.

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
A session from single sign-on works too, but only a browser can start one: scripts need
the database login, so they cannot get a new token with `disable_database_login: true`.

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
  probe_failed:
    for: 90s
  probe_slow:
    threshold: 5        # seconds
    for: 90s
  log_error_burst:
    threshold: 100      # ERROR, FATAL and PANIC records of one host in 10 minutes
  backup_overdue:
    threshold: 7        # days without a successful backup
```

**Rules made in the UI.** On **Alerts → Rules** an admin can create, copy, edit, enable,
mute and delete rules. Such a rule uses the condition of a built-in rule with its own
threshold, time, severity and channels, so there can be several for one condition. The
form shows the highest value right now and what would fire. The rules are stored in a
file next to `alerts.state_file` (`alerts_state.rules.json` for the path above); without
`state_file` they cannot be edited. Rules from the config file are read-only in the UI.
To replace one, copy it, change the copy, and set `enabled: false` for the original.

- When a rule is changed, disabled or deleted while it has active alerts, the alerts that
  no longer match end as **closed**. Channels that got such an alert receive a `closed`
  event, never `resolved`, because the condition may still hold.
- A muted rule still raises alerts on the page, but sends nothing. Config file rules can be
  muted too. If an alert is still active and not acknowledged when the mute ends, it is
  sent then. The end of an alert that was sent before the mute is still reported.
- Channel addresses and passwords stay in the config file and the environment. A rule only
  names its channels. `min_severity` of a channel also applies here, `rules` does not.

Every built-in rule accepts `enabled`, `severity` (`warning` or `critical`),
`threshold`, and `for` (how long the condition must persist before firing).
Rule IDs are `coordinator_unreachable`, `segment_down`, `mirror_not_in_sync`, `xid_age_high`,
`replication_lag`, `cluster_unbalanced`, `query_long_running`, `query_spill_large`,
`blocked_session`, `host_cpu_high`, `host_memory_high`,
`host_disk_high`, `host_disk_critical`, `connections_high`,
`query_queued_long`, `probe_failed`, `probe_slow`, `log_panic`, `log_error_burst`,
`backup_failed`, `backup_missed`, `backup_overdue`, and `data_collection_error`. Defaults:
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

`probe_failed` and `probe_slow` (warning) look at the last run of each
[probe query](#probe-queries). With the default `for: 90s` and an interval of one
minute, two runs in a row must fail before the alert is raised. Both rules are paused
while the coordinator is unreachable.

`log_panic` (critical) and `log_error_burst` (warning) look at the last 10 minutes of
the [server logs](#errors-from-the-server-logs) and need `log_errors.enabled`.
`log_panic` raises one alert per host and segment, with the SQLSTATE and the message of
the latest PANIC. `log_error_burst` counts the ERROR, FATAL and PANIC records of each
host. Older records that arrive late, for example after a restart, are not counted.
While `log_errors` is off on the coordinator, both rules are paused. For a host that is
unreachable, has the collection disabled or cannot read any log, active alerts stay as
they are until the host reports again.

`backup_failed` (critical), `backup_missed` and `backup_overdue` (warning) watch the
[backups](#backups). `backup_failed` looks at the latest backup of each schedule, and at
the latest backup of each database that ran outside a schedule in the last 7 days.
`backup_missed` fires when a planned backup could not start in time. `backup_overdue`
only checks databases that have a schedule or had a successful backup before. If a
database ever had a backup of the whole database, only such backups count. Backups
without data never count.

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
        report_to: ["finance@example.com"] # optional; may only get scheduled usage reports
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

`type` is `fired`, `escalated`, `resolved`, `closed`, or `test`. A `closed` event ends an
alert because its rule was changed, disabled or deleted; `alert.closeReason` says which.
Alerts of rules made in the UI also have `alert.ruleName`. A reminder is a `fired` event
with `"repeat": true` and a new `eventId`. Resolved events have `resolvedAt`.

### Probe queries

Command Center regularly runs small queries to see whether the database answers and how
fast. The results are on the **Cluster** page in the tab **Probes**. Two probes are
built in:

- **Connect** opens a new connection and runs `SELECT 1`. The time includes the login.
- **All segments** reads one row from every primary segment.

```yaml
probes:
  enabled: true
  interval: 1m           # of the built-in probes; at least 10s
  timeout: 10s           # shorter than the interval
  custom_sql: false      # lets admins add their own SQL in the UI
  state_file: /var/lib/cloudberry-command-center/probes.json   # needed for own SQL
```

With `custom_sql: true` and a `state_file`, admins can add up to 20 probes in the UI, each
with a database, an interval (30 seconds to 24 hours), a timeout and an optional limit
for the `probe_slow` alert. Every change is in the audit log with the old and the new
values.

> **The SQL of a probe runs as the user of `coordinator_connection`**, which is often a
> superuser. It runs in a read-only transaction, and only one `SELECT`, `WITH`, `VALUES`
> or `TABLE` statement is accepted. That is no full protection: a function with side
> effects, such as `pg_terminate_backend` or `pg_read_file`, still works. Set
> `custom_sql` only when you trust every admin of Command Center with that account.
> Everyone with the role `basic` or higher sees the SQL and the errors of all probes.

A probe never runs twice at the same time, at most four own probes run in parallel, and
a run ends after 1,000 rows. The sessions have the `application_name`
`cloudberry-command-center-probe`. When a query cannot be cancelled, for example because
a segment host does not answer, the next runs fail until its session is gone; the query
is not sent again. While the coordinator accepts no connections, only **Connect** goes
on, and the other probes are recorded as not run. Command Center itself exits about 30
seconds after it loses the database (see [Alerts](#alerts)), so the history has a gap
for a longer outage.

The latest 500 results of each probe are in memory. With
[ClickHouse archiving](#clickhouse-archiving) all results are kept for
`metrics_retention_days`.

### Errors from the server logs

Command Center can read the CSV logs of the database instances (`gpdb-*.csv`)
and show the errors in the **Errors** page and, per query, on all segments in
the query details. Each agent finds the instances that run on its host, follows
their logs over rotation, and keeps counts plus a few sample messages, not the
log itself. The coordinator collects them from every host over gRPC.

The feature is off by default, because it reads files that only the database
owner can read and shows server messages to everyone who can log in to the Web
UI or reach the gRPC port of an agent. Only the `self` role is limited: it sees
the errors of its own queries, in the query details. Turn the feature on in the
configuration of the coordinator **and** of every segment host:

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
- **Archive**: with a `clickhouse` target in `writers.targets` and schema version 7
  (run `--migrate-only` first), the coordinator also writes the errors to ClickHouse,
  with the same fields and under the same `capture_statement` rule. The page then offers
  ranges longer than `retention`, and the query details find the errors of older queries.
  The page says whether the errors come from memory or from the archive. While
  ClickHouse is down, up to 50,000 changed groups wait and are written later. The
  archive keeps `clickhouse.metrics_retention_days`.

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

### Cluster operations

Admins can run some utilities of the cluster from the UI. This is off by default. While it is
off, the pages still show the state and what an operation would do.

```yaml
cluster_operations:
  enabled: false       # needs auth.enabled: true
  state_dir: /var/lib/cloudberry-command-center/operations   # absolute path, required to run
```

Command Center must run on the host of the active coordinator, as the user who owns the
database (usually `gpadmin`), and that user needs the same SSH access to the other hosts as on
the command line.

- **Preview.** You see what will change, the exact commands, and the reasons that keep it from
  starting. When the cluster changes before you start, you get a new preview instead.
- **One at a time.** Operations that change the segments or the standby exclude each other.
  Backup and restore exclude each other too, but they do not block a recovery. A utility that
  somebody started by hand on the coordinator host counts as well.
- **Restart.** A running utility goes on when Command Center restarts, and the page finds it
  again. With systemd this needs `KillMode=process` in the unit, as in the packages; with an
  older unit the UI refuses to start an operation.
- **Result.** An operation succeeded only when the utility ended without an error and a check of
  the cluster confirms it. When nobody can tell, the result is "unknown".
- **Records.** The state and the output of the last 100 operations are in `state_dir` (mode 0600,
  passwords and keys removed). Every start, end and cancel is in the Audit Log.

### Backups

**Operations → Backups** shows the history of `gpbackup`, and admins can back up, restore and
plan backups there. It needs [cluster operations](#cluster-operations) and, on every host,
[Apache Cloudberry Backup](https://github.com/apache/cloudberry-backup) with `gpbackup`,
`gprestore` and `gpbackman`. The page says which of them are missing on the coordinator. While
operations are off, the history and all previews still work.

- **Backup.** Full or incremental, of a whole database, some schemas or some tables. An incremental
  backup needs an earlier one with leaf partition data and the same database, schemas, place,
  compression and number of segments; the preview names it. Incremental backups of single tables are
  not offered.
- **Storage.** A directory with the same path on every host, or a storage plugin. For a plugin you
  give the path of its configuration file on the coordinator. The file must belong to the user of
  Command Center or to root, and nobody else may write to it or replace it. Command Center reads only the name of
  the plugin from it and never shows, copies or asks for credentials.
- **Restore.** Into a new database by default. A database that exists needs its name typed. There you
  either create the objects, and none of them may exist, or empty the tables and load the rows of
  the backup. Before the start, Command Center checks that every file is there, on the coordinator
  and on the segments, for the backup and all backups that it is built on. This needs a superuser or
  `pg_read_server_files`, and it is not possible for files of a plugin. A backup of a cluster with
  another number of segments is restored with `--resize-cluster`.
  `gprestore` reads the files of a segment on the host where its primary runs. After a failover, rebalance
  the cluster before you restore. A backup that was taken while segments ran on the hosts of their
  mirrors has files there; the preview of such a backup says so. Storage that all hosts share avoids this.
  Take a new backup after `gpexpand` has redistributed all tables: `gprestore` 2.2.0 cannot create
  the partitioned tables of a backup that was taken before that, between the two phases.
- **Schedules.** Daily, weekly or monthly, at a time in the time zone that you choose. When the clocks
  go forward over that time, the backup runs an hour later that day. A schedule of incremental
  backups takes a full one when it has none to continue, and every so many days.
- **Late and missed.** While another backup or restore runs, or Command Center is down, a planned
  backup waits as long as the schedule allows. After that it is missed: it does not run, and there is an
  alert. A restart of Command Center never runs a planned backup twice.
- **Retention.** Off by default. After a successful backup, old backups of that schedule are deleted
  with `gpbackman`. A full backup goes only together with all incremental ones that need it, when the
  latest of them is old enough, and a number of full backups of the same database and objects
  always stays. While a schedule is paused, nothing is deleted. Backups that somebody else
  made are never deleted, and neither is a chain that somebody else's incremental backup continues.
  Nothing in directories is deleted while segments run on the hosts of their mirrors. `gpbackman` stops at the
  first backup whose files it does not find, so Command Center tries such a backup again after all others.
  The schedule shows what it would delete.
- **Alerts.** `backup_failed`, `backup_missed` and `backup_overdue`, see [Alerts](#alerts).

The schedules are in `backup-schedules.json` in `cluster_operations.state_dir`. They run on this
coordinator only; after a failover, copy the file to the new one. Backups with `gpbackup` by hand
appear in the history too, and a running one blocks the start of another.

### Client access (pg_hba.conf)

Admins see the rules of the coordinator on **Operations → Database Config → Client access**:
in order, with their comments, the errors the server reports in `pg_hba_file_rules`, and a
warning for `trust` rules that let many in. A check tells which rule matches a user,
database and address. The coordinator role of Command Center needs superuser rights to read the file.

Editing is off by default:

```yaml
hba_editor:
  enabled: false       # needs auth.enabled: true
  history_dir: /var/lib/cloudberry-command-center/hba   # absolute path, required to edit
```

To edit, Command Center must run on the coordinator host as the owner of the file. A save

1. is refused when the file changed since it was opened, when a line is not valid, or when it
   would lock out Command Center, the user who saves, the standby coordinator or the
   cluster's superuser on the coordinator host;
2. keeps the old file in `history_dir` (the last 100), replaces the file with the same
   owner and mode, checks `pg_hba_file_rules` and reloads the server;
3. puts the old file back when the server reports an error or does not accept a new
   connection of Command Center;
4. is written to the Audit Log with the diff. Passwords in options (`ldapbindpasswd`,
   `radiussecrets`) are hidden there, but an admin who may edit sees them in the text.

If Command Center stops in the middle of a save, the next start puts the old file back.
To go back by hand, copy a file from `history_dir` over `pg_hba.conf` and run `gpstop -u`.

A failover needs the same rules on the standby coordinator. Command Center compares both files
and shows the difference, but never changes the file of the standby or of a segment. It reads the file of a
standby on another host with `ssh <host> cat <file>`, with the keys of its own OS user and
without asking for a password.

### Resource queues

For clusters with `gp_resource_manager = queue`, the **Workload → Resources**
page shows a read-only **Resource Queues** view from `pg_resqueue`,
`gp_toolkit.gp_resqueue_status`, `pg_resqueue_attributes` and
`pg_roles.rolresqueue`: limits, live holders/waiters/cost/memory, assigned roles
and per-queue attributes. Resource queues cannot be changed here.

### Resource groups

On clusters with `gp_resource_manager = group` or `group-v2`, the same page shows the
**Resource Groups**: settings, assigned roles, running and queued queries, and CPU and
memory per host. The usage is at most a minute old. History charts need the metric
history in ClickHouse, see [ClickHouse archiving](#clickhouse-archiving).

Administrators can also create, change and drop groups and assign roles to them, when
this is switched on. It is off by default and needs a restart:

```yaml
workload:
  group_edit_enabled: true
```

- It needs the login of the web UI (`auth.enabled: true`).
- The database account of Command Center (`coordinator_connection`) must be a superuser
  or a member of `pg_manage_resource_groups`, where the database has that role.
- The exact SQL is shown before it runs. The change is refused when somebody else
  changed the group in the meantime. Each statement is written to the audit log.
- The database cannot run these statements in a transaction, and each changes one
  setting. When one fails, the later ones are not run and the earlier ones **stay in
  effect**. The result lists every statement.
- When the CPU limits of all groups add up to more than 100%, the database accepts it,
  so Command Center only asks for a confirmation.
- The built-in groups cannot be dropped, `system_group` cannot be changed, and the
  group of a superuser cannot be changed here.
- Disk I/O limits (`io_limit`) are set per tablespace, in MB/s and IOPS per host. They need
  `gp_resource_manager = group-v2`, and data directories on a real disk or partition that
  the database can find. Otherwise the database refuses the change.
- `cpuset` is read-only. The CPU limit of a group with a `cpuset` cannot
  be set, because that would remove the `cpuset`.

### Maintenance scan and table insights

Once a day Command Center scans every database: sizes and use of the tables, and the checks
behind **Advisor → Recommendations** and **Data → Storage**. The pages show the last result, so
opening them costs nothing. The scan works on one database at a time and stops at the end of its
time window; the next one starts with the databases that were left out.

```yaml
recommendations:
  # Keeps the last result, the start of the activity observation and a schedule
  # and limits changed in the UI. Without it they are lost at a restart, and the
  # schedule and limits can only be changed here.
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

An operator can start a scan with **Run now**, and an admin can change the schedule
and the main limits (**Edit limits**), which the next scan uses. The settings that bound the cost of a
scan (`skew_max_tables`, `ao_hidden_max_tables`) can only be changed in the config file. When there is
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

A workload rule watches sessions and queries, and cancels a query, ends a
session, moves a query to another resource group, or only records what it saw.
The **Workload → Workload Rules** page shows the rules and the history of what
they did. Admins can create, edit, copy, enable, reorder, test, delete, import and
export rules there; changes work from the next check on.

Rules can also be set in the config file. The page shows those read-only, and
changes to them need a restart:

```yaml
workload_rules:
  enabled: true
  evaluation_interval: 15s
  history_limit: 200          # entries for actions, and as many for dry runs
  max_actions_per_cycle: 10   # the rest waits for the next check
  state_file: /var/lib/cloudberry-command-center/workload_rules_state.json
  rules:
    - id: skewed-etl
      name: Cancel skewed ETL queries
      enabled: true
      conditions:             # all of them must hold
        - {type: query_cpu_skew_percent, threshold: 60}
        - {type: query_cpu_seconds, threshold: 1800}
      for: 1m
      role: etl
      query_pattern: '^\s*insert\s+into\s+fact_'
      action: terminate_query
      enforce: false
    - id: viewer-idle
      name: End idle viewer sessions
      enabled: true
      condition: idle_seconds # short form for a single condition
      threshold: 1800
      action: terminate_session
      role: cc_viewer
      enforce: false
```

Rules made on the page are stored next to `state_file`, in a file with the
ending `.rules.json`. Without `state_file` rules cannot be edited on the page.

**Conditions.** A condition holds when the value reaches the threshold. A value
that is not known never matches. A query that was already running when Command Center
started is not seen by the rules, and neither is a utility statement such as
`VACUUM` while `gpsc.enable_utility` is off.

| Condition | Value | Known when |
|---|---|---|
| `query_duration_seconds` | Time since the query was sent, waiting included | always |
| `query_queued_seconds` | Time in a resource queue or resource group queue | the query waits |
| `query_cpu_seconds` | CPU time of all processes on all hosts | see below |
| `query_cpu_skew_percent` | 100 × (1 − average ÷ highest CPU time of the segments) | every host reported, and the busiest segment used 10 s |
| `query_memory_bytes` | Private memory now, without shared buffers | see below; needs segment agents of this version |
| `query_spill_bytes` | Size of the spill files now | see below |
| `query_disk_io_bytes` | Bytes read from and written to disk | see below |
| `query_slices` | Slices in the plan | the query runs |
| `query_orca_cost`, `query_postgres_cost` | Cost estimate of ORCA or of the Postgres planner; the two have different scales | the query runs and that planner made the plan |
| `idle_seconds` | Time since the last statement of the session ended | the session is idle |

CPU time, skew, memory, spill and disk I/O come from the process samples that the
agents take every `procfs_refresh_interval`. They are unknown when the query is not
in a sample yet or the last sample is older than three intervals (at least one
minute). CPU time and disk I/O are counted from the first to the last sample of the
query, so what the query used in up to two intervals is missing. There is no
condition for the number of rows, because the database reports it only when the
query has ended.

`idle_seconds` cannot be combined with other conditions and allows only
`terminate_session` and `log`; add `exclude_idle_in_transaction: true` to leave
out open transactions. A waiting query cannot be moved.

**Filters.** `role` (the user who logged in), `database`, `resource_group` and
`application_name` must be equal. `query_pattern` is an
[RE2](https://github.com/google/re2/wiki/Syntax) expression of at most 500
characters. It ignores case and searches the first 8 kB of the SQL text.

**Actions.** `terminate_query`, `terminate_session`, `move_resource_group` (with
`target_resource_group`) and `log`. With `enforce: false`, the default, a rule is
a dry run and only records. Rules made on the page always start this way.

**Order.** Rules of the config file come first, then those of the page in the
order shown there. The first enforcing rule whose conditions held for the time in
`for` acts, and a query gets at most one action. Dry runs and `log` rules record
once per query and do not stop later rules. A failed action is tried three times,
at least 15 seconds apart; after that, or when it was skipped, the next rules get
their turn.

**Safety limits.**

- A rule with `enforce: true` needs a role, database, resource group or application name.
- Superusers are left alone unless the rule sets `include_superusers: true`.
  Sessions of Command Center itself are never touched, and sessions of `gpadmin`
  are never ended.
- Right before an action the session is read again. When it is not the same query
  any more, nothing is done and the history says "skipped". This is also the result
  for a result set that the client fetches in parts: each part counts as a new
  statement.
- When the superusers or the sessions cannot be read, no rule is checked.

Every action is written to the Audit Log as user `workload-rule:<id>`, and every
change of a rule with its old and new value.

### Assignment rules and query tags

Workload rules act on queries that already run. Assignment rules choose the resource
group **before** a transaction starts, by role, database, application name and query
tags. The first rule that matches wins; without a match, the normal group of the role is
used. They need resource groups and the database extension `query_assignment`, which is in
[extensions/query_assignment](extensions/query_assignment/README.md) with its install steps.

Clients tag their queries in the connection options or with `SET`:

```sql
SET query_assignment.tags = 'app=etl;run=nightly';
```

The rules are on the **Assignment** tab of **Workload → Workload Rules**, with a check that
shows which group a session would get. The query list and the pages of a query and a
session show the tags and the rule of the session's last transaction. Tags are not in the
query history, because the collector does not send them.

Administrators can change the rules in the UI when this is switched on. It is off by
default and needs a restart:

```yaml
workload:
  assignment_edit_enabled: true
```

- It needs the login of the web UI (`auth.enabled: true`), and a superuser as the database
  account of Command Center (`coordinator_connection`).
- The extension must be created in the database of `coordinator_connection`.
- The rules are stored only in the database, and every change is written to the audit log.

### Usage reports

The **Workload → Usage** page shows who used the cluster: CPU time, queries, run time,
queue time, spill, disk read and write, failed and canceled queries for a time range,
grouped by role, role group, database, resource group or application, with the change
to the previous period of the same length. Every row links to its queries in Query
History. The numbers come from the ClickHouse archive of this cluster, so the page
needs `clickhouse.enabled`, an enabled ClickHouse writer target and schema version 7
(run `--migrate-only` before you start a new version). Everybody but the `self` role sees it.

To charge departments, create one group role per department and grant it to its
members. The page uses the current membership, including groups in groups:

```sql
CREATE ROLE finance NOLOGIN;
GRANT finance TO alice, bob;
```

A role in two groups counts in both.

What the numbers mean:

- Only finished statements count, in the period in which they ended. Statements inside
  functions count to the statement that called the function. Long statements that ended
  in the period count in full, also when they began earlier.
- CPU time, spill and disk use are sums over the coordinator and all segments. Run time
  is the sum over the statements, so parallel statements add up.
- Queue time is read every 2 seconds. Shorter waits, and the application of sessions
  shorter than that, are often not recorded.
- Short statements reach the archive in batches. The page says until when a period is complete.
- Not captured: utility statements, statements that fail while they are planned, and
  statements that ran while Command Center was down. Rows written before schema version 7
  have no application and queue time; the page says how many there are.

**Scheduled reports.** On the **Scheduled reports** tab admins define daily, weekly or
monthly reports. Command Center sends each one as an e-mail with a summary and a CSV
file, without SQL text. This needs a state file and an e-mail channel:

```yaml
usage_reports:
  state_file: /var/lib/cloudberry-command-center/usage_reports.json
alerts:
  enabled: true
  notifications:
    channels:
      - name: reports
        type: email
        smtp_addr: "smtp.example.com:587"
        username_env: CC_SMTP_USER
        password_env: CC_SMTP_PASSWORD
        from: "cc@example.com"
        report_to: ["finance@example.com", "head-of-it@example.com"]
```

- An admin can only choose addresses from `to` and `report_to` of the channel. A channel
  with only `report_to` gets no alerts.
- Reports that were due while Command Center was down are sent once after the start, but
  not those older than 7 days, except the latest one. A temporary failure is tried again. When the
  connection breaks before the mail server confirms the mail, the result is "Unknown" and
  the mail is not sent again, because it may have arrived.
- A standby coordinator has its own state file. Copy the file after a failover to keep the reports.

### ClickHouse archiving

The coordinator can archive telemetry to ClickHouse in addition to (or alongside) the file writer. Add a `clickhouse` entry to `writers.targets` and the top-level `clickhouse:` block for schema management. The ClickHouse password may be supplied out of the config file via the `CLOUDBERRY_COMMAND_CENTER_CH_PASSWORD` environment variable. See [Historical stats flow](docs/historical-stats-flow.md) for a full example and the schema layout.

With this archive, **Queries → History** searches finished statements by time, user, database,
SQL text (plain or as a regular expression), application name, status, error text, resource group
and minimum duration, CPU time or spill. The filters are kept in the URL. The limits are described
in [docs/API.md](docs/API.md#search-by-pattern-application-and-error).

The binary exposes schema-management subcommands (they exit after running, and are intended for operator scripts/CI):

| Flag | Effect |
|------|--------|
| `--dump-schema` | Print the cumulative ClickHouse DDL to stdout and exit (no connection required). Add `--replicated` for the clustered `ReplicatedReplacingMergeTree` + `ON CLUSTER` + `Distributed` variant. |
| `--dump-migration --from N --to M` | Print the SQL to migrate the schema between versions and exit (no connection required). |
| `--migrate-only` | Load the config, connect to ClickHouse, apply pending migrations and the configured retention, and exit. |
| `--verify-schema` | Load the config, connect to ClickHouse, verify the schema version, report retention differences, and exit. |

Exit codes: `0` on success, `2` on failure. The `--migrate-only`/`--verify-schema` commands always render the standalone (non-clustered) DDL; the clustered variant is bootstrapped out of band.

The current schema version is **7**. Version 2 added the `plan_json` / `analyze_json` columns to
`statements_part` and `segments_part` (empty string when the extension sends no payload,
`NULL` only for rows written before the upgrade). Version 3 adds the metric history of hosts,
the cluster, file systems and resource groups, which the trend charts use for ranges over 30 minutes.
Version 4 adds the table sizes over time and the `analyze_text` column in `statements_part`,
version 5 the errors from the server logs, version 6 the probe results and version 7 the usage reports.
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

The metric history has its own options: `metrics_retention_days` (default 30) for hosts, cluster,
resource groups, probe results and log errors, and `filesystem_retention_days` (default 400) for file systems and table sizes. `0` leaves the TTL unchanged.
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

## Checking a host before installation

`--check-host` runs the OS checks of the Config Advisor on the local host and exits. It needs no database, config file or running agent, so you can use it before you install a cluster. It changes nothing. Run it on every host as the database user (for example `gpadmin`), because the process limits are those of the calling shell while no database is running:

```bash
cloudberry-command-center --check-host --data-dir /data1 --data-dir /data2
```

| Flag | Effect |
|------|--------|
| `--data-dir DIR` | Also check the filesystem, read-ahead and I/O scheduler of the disk for this data directory. May be repeated; the directory does not have to exist yet. |
| `--json` | Print the result as JSON. |

| Exit code | Meaning |
|-----------|---------|
| `0` | All checks are fine. |
| `1` | At least one warning, or a setting that is not set or could not be read (`unknown`). |
| `2` | The check could not run, for example because of a wrong flag. |
| `3` | At least one critical result. The current OS checks report at most warnings. |

A normal user often cannot read `sshd_config`; that check is then `unknown`. Checks that need a running cluster are listed as skipped.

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
