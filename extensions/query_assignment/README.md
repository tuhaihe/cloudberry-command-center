# query_assignment

An extension for Apache Cloudberry (2.x and main) that chooses the resource group of a
transaction from rules, before it starts. A rule matches the role, the database, the
application name and the tags of a session.

## Install

Resource groups must be on (`gp_resource_manager` is `group` or `group-v2`).

1. Build it with the `pg_config` of the cluster, and install it on **every** host:

   ```bash
   make install PG_CONFIG=/path/to/cloudberry/bin/pg_config
   ```

2. Add it to `shared_preload_libraries`. Look at the current value first and keep its
   libraries, then restart the database:

   ```bash
   gpconfig -s shared_preload_libraries
   gpconfig -c shared_preload_libraries -v 'gp_stats_collector,query_assignment'
   gpstop -ra
   ```

3. In the database that Command Center connects to:

   ```sql
   CREATE EXTENSION query_assignment;
   ```

The rules work for all databases. The extension is needed only where you change them.

## Query tags

A client sets `query_assignment.tags`, as `name=value` pairs separated by semicolons:

```bash
PGOPTIONS="-c query_assignment.tags=app=etl;run=nightly" psql ...
```

```sql
SET query_assignment.tags = 'app=etl;run=nightly';
```

Every user can set any tag. Tags are for sorting work into groups, not for access control.

## Rules

```sql
SELECT query_assignment.set_rules('[
  {"name": "nightly", "group": "batch", "tags": "app=etl;run=nightly"},
  {"name": "reports", "group": "bi", "role": "analyst", "database": "dw", "application": "report"}
]');
SELECT * FROM query_assignment.rules();
SELECT * FROM query_assignment.check_session('analyst', 'dw', 'report', '');
SELECT * FROM query_assignment.sessions();
SELECT query_assignment.set_enabled(false);  -- all rules off, from the next transaction
```

- `set_rules` replaces all rules. They are tried in their order and the first match wins. A
  condition that is missing matches everything. A session must have all tags of a rule.
- `"enabled": false` keeps a rule without using it.
- Without a match, or when the group of the rule does not exist or is `system_group`, the
  transaction runs in the normal group of its role.
- A group with a concurrency of 0 lets nothing run. Transactions that a rule sends there wait, as
  they do when it is the normal group of a role.
- A superuser is only matched by a rule that names the role. A general rule can therefore
  not put administrators into a full group.
- The role is the current one, so `SET ROLE` counts.
- Only superusers can change the rules. They are stored in `pg_db_role_setting`, which every
  user can read.

## When a rule applies

The group is chosen when a transaction starts and does not change until it ends. A change of
rules or tags applies from the next transaction. Functions and cursors use the group of their
transaction; a procedure that commits gets a new decision for the next transaction.

Queries that bypass resource groups (`SET`, `SHOW`, queries on catalog tables only, very cheap
queries) do not wait for a slot, but use the CPU limits of the chosen group.

## Test

`make installcheck` needs a running cluster with resource groups, the library loaded, and a
standby coordinator (`pg_regress` of Cloudberry waits for one). It replaces the rules of the
cluster and removes them at the end, so do not run it in production.

## Remove

```sql
ALTER ROLE ALL RESET query_assignment.rules;
DROP EXTENSION query_assignment;
```

Then take it out of `shared_preload_libraries`, restart the database, and run
`make uninstall` on every host.
