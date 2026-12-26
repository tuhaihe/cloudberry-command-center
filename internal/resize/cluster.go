// Licensed to the Apache Software Foundation (ASF) under one or more
// contributor license agreements. See the NOTICE file distributed
// with this work for additional information regarding copyright
// ownership. The ASF licenses this file to You under the Apache
// License, Version 2.0 (the "License"); you may not use this file
// except in compliance with the License. You may obtain a copy of the
// License at
//
//    http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
// implied. See the License for the specific language governing
// permissions and limitations under the License.

package resize

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jackc/pgconn"
	"github.com/jackc/pgx/v4"

	"github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
)

// cluster is what the previews need to know about the cluster.
type cluster struct {
	Segments []Segment
	BinDir   string // of the coordinator
	Owner    string // the role that initialized the cluster, usually gpadmin
	Locales  []string
	// Tablespaces are those that a user created.
	Tablespaces  []string
	Interconnect string
	// CanShrink is set when gpshrink keeps the segments until they are empty.
	CanShrink bool
	// Streaming is set when the standby coordinator receives the changes. The
	// catalog has no word about it.
	Streaming bool
}

func (c *cluster) coordinator() Segment {
	for _, s := range c.Segments {
		if s.Content == -1 && s.Role == "p" {
			return s
		}
	}
	return Segment{}
}

// unhealthy says what must be repaired before the number of segments changes.
func (c *cluster) unhealthy() []string {
	var down, swapped, behind []string
	mirrored := len(ofRole(c.Segments, "m")) > 0
	for _, s := range c.Segments {
		name := fmt.Sprintf("content %d on %s", s.Content, s.Hostname)
		switch {
		case s.Status != "u":
			down = append(down, name)
		case s.Role != s.PreferredRole:
			swapped = append(swapped, name)
		case s.Mode != "s" && s.Content >= 0 && s.Role == "p" && mirrored:
			behind = append(behind, name)
		}
	}
	var problems []string
	if len(down) > 0 {
		problems = append(problems, "Segments are down: "+some(down)+". Recover them first.")
	}
	if len(swapped) > 0 {
		problems = append(problems, "Segments are not in their preferred role: "+some(swapped)+". Rebalance them first.")
	}
	if len(behind) > 0 {
		problems = append(problems, "Mirrors are not in sync: "+some(behind)+". Wait until they are.")
	}
	return problems
}

// some lists the first names of a long list.
func some(names []string) string {
	const most = 5
	if len(names) > most {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:most], ", "), len(names)-most)
	}
	return strings.Join(names, ", ")
}

// tableUse is about the tables of one database that are on too many or too few
// segments.
type tableUse struct {
	Database string
	Count    int
	Bytes    int64
	Largest  []int64 // bytes, the largest first
	// Estimated is set when a lock kept the real sizes away.
	Estimated bool
	// Fixed are the tables that gpshrink cannot move.
	Fixed []string
	// NoStats counts tables with rows but without statistics.
	NoStats int
}

// TableRef names a table that should be moved first.
type TableRef struct {
	Database string `json:"database"`
	OID      uint32 `json:"oid"`
}

// Table is a row of the progress table of a utility.
type Table struct {
	Database string `json:"database"`
	OID      uint32 `json:"oid"`
	Name     string `json:"name"`
	Status   string `json:"status"` // "waiting", "running", "done" or "dropped"
	Bytes    int64  `json:"bytes"`
	// Seconds is how long a finished one took.
	Seconds *float64 `json:"seconds"`
}

// database is one connection to the coordinator. Tests replace it.
type database interface {
	Cluster(ctx context.Context) (*cluster, error)
	State(ctx context.Context) (State, error)
	// Tables looks in all databases for tables that are not on exactly size segments.
	// Their sizes are only read withBytes.
	Tables(ctx context.Context, size int, withBytes bool) ([]tableUse, error)
	Progress(ctx context.Context, utility, status, search string, limit, offset int) ([]Table, int, error)
	// Largest returns the bytes of the largest tables that wait.
	Largest(ctx context.Context, utility string, count int) ([]int64, error)
	// Prepare sets the order of the tables for gpexpand.
	Prepare(ctx context.Context, order string, first []TableRef, size int) error
	// MarkStopped lets gpshrink go on after it recorded that all tables are done.
	MarkStopped(ctx context.Context) error
	DropRecords(ctx context.Context) error
	Close()
}

type coordinator struct {
	pg   config.PGConfig
	conn *pgx.Conn
}

func connectTo(ctx context.Context, pg config.PGConfig, name string) (*pgx.Conn, error) {
	conn, err := auth.ConnectCoordinator(ctx, pg, func(c *pgx.ConnConfig) {
		if c.RuntimeParams == nil {
			c.RuntimeParams = map[string]string{}
		}
		c.RuntimeParams["application_name"] = "cloudberry-command-center-resize"
		c.Database = name
	})
	if err != nil {
		return nil, fmt.Errorf("connect to the database %s: %w", name, err)
	}
	// Do not wait for a slot of a resource group. An error only means that this
	// server has no such setting.
	_, _ = conn.Exec(ctx, "SET gp_resource_group_bypass = on")
	return conn, nil
}

// connect uses the database in which the utilities keep their records.
func connect(ctx context.Context, pg config.PGConfig) (database, error) {
	conn, err := connectTo(ctx, pg, "postgres")
	if err != nil {
		return nil, err
	}
	return &coordinator{pg, conn}, nil
}

func (c *coordinator) Close() { _ = c.conn.Close(context.Background()) }

// strings of a query with one column.
func (c *coordinator) strings(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := c.conn.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

func (c *coordinator) segments(ctx context.Context) ([]Segment, error) {
	rows, err := c.conn.Query(ctx, `
		SELECT dbid::int, content::int, role::text, preferred_role::text, mode::text, status::text, port,
			hostname, address, datadir
		FROM gp_segment_configuration ORDER BY content, preferred_role DESC`)
	if err != nil {
		return nil, fmt.Errorf("read the segments: %w", err)
	}
	defer rows.Close()
	var segments []Segment
	for rows.Next() {
		var s Segment
		if err := rows.Scan(&s.DBID, &s.Content, &s.Role, &s.PreferredRole, &s.Mode, &s.Status, &s.Port,
			&s.Hostname, &s.Address, &s.DataDir); err != nil {
			return nil, err
		}
		segments = append(segments, s)
	}
	return segments, rows.Err()
}

func (c *coordinator) Cluster(ctx context.Context) (*cluster, error) {
	segments, err := c.segments(ctx)
	if err != nil {
		return nil, err
	}
	found := &cluster{Segments: segments}
	if err = c.conn.QueryRow(ctx, `
		SELECT (SELECT setting FROM pg_config WHERE name = 'BINDIR'), (SELECT rolname::text FROM pg_roles WHERE oid = 10),
			coalesce(current_setting('gp_interconnect_type', true), ''),
			EXISTS (SELECT 1 FROM pg_stat_replication WHERE state = 'streaming')`).
		Scan(&found.BinDir, &found.Owner, &found.Interconnect, &found.Streaming); err != nil {
		return nil, fmt.Errorf("read the settings of the cluster: %w", err)
	}
	if found.Tablespaces, err = c.strings(ctx, `SELECT spcname::text FROM pg_tablespace WHERE oid >= 16384 ORDER BY 1`); err != nil {
		return nil, fmt.Errorf("read the tablespaces: %w", err)
	}
	if found.Locales, err = c.strings(ctx, `
		SELECT DISTINCT unnest(ARRAY[datcollate, datctype])::text FROM pg_database ORDER BY 1`); err != nil {
		return nil, fmt.Errorf("read the locales: %w", err)
	}
	// Without this check gpshrink removes segments that still have data, for
	// example after a table was created meanwhile or when the time is over. It must
	// use the result, too.
	if err = c.conn.QueryRow(ctx, `
		SELECT coalesce(t ~ 'def check_numsegments' AND t ~ 'can_remove = [a-z_.]*check_numsegments\(\)' AND t ~ 'if not can_remove:', false)
		FROM pg_read_file($1, 0, 10000000, true) t`,
		filepath.Join(found.BinDir, "gpshrink")).Scan(&found.CanShrink); err != nil {
		return nil, fmt.Errorf("read gpshrink: %w", err)
	}
	return found, nil
}

func (c *coordinator) databases(ctx context.Context) ([]string, error) {
	return c.strings(ctx, `SELECT datname::text FROM pg_database WHERE datallowconn ORDER BY 1`)
}

func (c *coordinator) Tables(ctx context.Context, size int, withBytes bool) ([]tableUse, error) {
	names, err := c.databases(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the databases: %w", err)
	}
	var found []tableUse
	for _, name := range names {
		use, err := c.tablesOf(ctx, name, size, withBytes)
		if err != nil {
			return nil, fmt.Errorf("look at the tables of %s: %w", name, err)
		}
		found = append(found, use)
	}
	return found, nil
}

func (c *coordinator) tablesOf(ctx context.Context, name string, size int, withBytes bool) (tableUse, error) {
	use := tableUse{Database: name}
	conn, err := connectTo(ctx, c.pg, name)
	if err != nil {
		return use, err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	// The policy of a foreign table follows the cluster, except for a writable
	// external one, which has no data here.
	const tables = `
		WITH t AS (
			SELECT c.oid, c.oid::regclass::text AS name, c.relkind, c.reltuples, c.relpages, p.numsegments
			FROM gp_distribution_policy p JOIN pg_class c ON c.oid = p.localoid JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE c.relkind <> 'f' AND c.relpersistence <> 't' AND n.nspname NOT IN ('gpexpand', 'gpshrink', 'pg_bitmapindex')
		)`
	err = conn.QueryRow(ctx, tables+`
		SELECT (SELECT count(*) FROM t WHERE numsegments <> $1 AND relkind <> 'p'),
			(SELECT coalesce(array_agg(name ORDER BY name), '{}') FROM t WHERE relkind = 'd' AND numsegments <> $1),
			(SELECT count(*) FROM t WHERE relkind IN ('r', 'm') AND reltuples <> 0 AND oid >= 16384
				AND NOT EXISTS (SELECT 1 FROM pg_statistic WHERE starelid = t.oid))`, size).
		Scan(&use.Count, &use.Fixed, &use.NoStats)
	if err != nil || !withBytes || use.Count == 0 {
		return use, err
	}
	const add = `
		SELECT coalesce(sum(bytes), 0)::bigint, coalesce((array_agg(bytes ORDER BY bytes DESC))[1:96], '{}') FROM moved`
	// Reading a size waits for a table that somebody locked, for example while it
	// is moved.
	if _, err = conn.Exec(ctx, `SET lock_timeout = '3s'`); err != nil {
		return use, err
	}
	err = conn.QueryRow(ctx, tables+`, moved AS (
			SELECT t.oid, coalesce(s.bytes, 0) AS bytes FROM t LEFT JOIN (
				SELECT oid, sum(pg_total_relation_size(oid))::bigint AS bytes FROM gp_dist_random('pg_class')
				WHERE relkind NOT IN ('i', 'I', 'v', 'c', 'f') AND oid >= 16384 GROUP BY oid
			) s USING (oid) WHERE t.numsegments <> $1
		)`+add, size).Scan(&use.Bytes, &use.Largest)
	var refused *pgconn.PgError
	if errors.As(err, &refused) && refused.Code == "55P03" { // lock_not_available
		use.Estimated = true
		err = conn.QueryRow(ctx, tables+`, moved AS (
			SELECT greatest(relpages, 0)::bigint * current_setting('block_size')::bigint AS bytes FROM t WHERE numsegments <> $1
		)`+add, size).Scan(&use.Bytes, &use.Largest)
	}
	return use, err
}

// records are the names in the schema of each utility.
var records = map[string]struct{ started, finished string }{
	"gpexpand": {"expansion_started", "expansion_finished"},
	"gpshrink": {"shrink_started", "shrink_finished"},
}

func (c *coordinator) State(ctx context.Context) (State, error) {
	for _, utility := range []string{"gpexpand", "gpshrink"} {
		state, err := c.stateOf(ctx, utility)
		if err != nil || state.Phase != PhaseNone {
			return state, err
		}
	}
	return State{Phase: PhaseNone}, nil
}

func (c *coordinator) stateOf(ctx context.Context, utility string) (State, error) {
	var raw rawState
	var table, detail bool
	err := c.conn.QueryRow(ctx, `
		SELECT coalesce(pg_read_file($1, 0, 1000000, true), ''), to_regnamespace($2) IS NOT NULL,
			to_regclass($2 || '.status') IS NOT NULL, to_regclass($2 || '.status_detail') IS NOT NULL`,
		utility+".status", utility).Scan(&raw.File, &raw.Schema, &table, &detail)
	if err != nil {
		return State{}, fmt.Errorf("read the state of %s: %w", utility, err)
	}
	if table {
		statuses, unreadable := c.strings(ctx, `SELECT status FROM `+utility+`.status ORDER BY updated DESC LIMIT 1`)
		if unreadable != nil {
			raw.Error = unreadable.Error()
		} else if len(statuses) > 0 {
			raw.Status = statuses[0]
		}
	}
	state := raw.state(utility)
	if input := raw.inputFile(); input != "" {
		if err = c.conn.QueryRow(ctx, `SELECT coalesce(pg_read_file($1, 0, 10000000, true), '')`, input).Scan(&state.input); err != nil {
			return state, fmt.Errorf("read the input file of %s: %w", utility, err)
		}
	}
	if detail && raw.Error == "" {
		state.Progress, err = c.progress(ctx, utility)
	}
	return state, err
}

func (c *coordinator) progress(ctx context.Context, utility string) (*Progress, error) {
	names := records[utility]
	p := &Progress{}
	var runBytes int64
	var runSeconds float64
	// The rate is the one of the tables that ended since the last start.
	err := c.conn.QueryRow(ctx, fmt.Sprintf(`
		WITH d AS (SELECT * FROM %[1]s.status_detail WHERE status <> 'NO LONGER EXISTS'),
		run AS (SELECT max(updated) AS began FROM %[1]s.status WHERE status LIKE '%% STARTED')
		SELECT count(*), count(*) FILTER (WHERE status = 'COMPLETED'), coalesce(sum(source_bytes), 0)::bigint,
			coalesce(sum(source_bytes) FILTER (WHERE status = 'COMPLETED'), 0)::bigint,
			count(*) FILTER (WHERE status = 'IN PROGRESS'),
			coalesce(sum(source_bytes) FILTER (WHERE status = 'COMPLETED' AND %[2]s >= (SELECT began FROM run)), 0)::bigint,
			coalesce(extract(epoch FROM max(%[3]s) FILTER (WHERE %[2]s >= (SELECT began FROM run)) - (SELECT began FROM run)), 0)::float8
		FROM d`, utility, names.started, names.finished)).
		Scan(&p.Tables, &p.TablesDone, &p.Bytes, &p.BytesDone, &p.Running, &runBytes, &runSeconds)
	if err != nil {
		return nil, fmt.Errorf("read the progress of %s: %w", utility, err)
	}
	p.estimate(runBytes, runSeconds)
	return p, nil
}

// statuses are our names for those of the utilities.
var statuses = map[string]string{
	"NOT STARTED": "waiting", "IN PROGRESS": "running", "COMPLETED": "done", "NO LONGER EXISTS": "dropped",
}

func (c *coordinator) Progress(ctx context.Context, utility, status, search string, limit, offset int) ([]Table, int, error) {
	names, ok := records[utility]
	if !ok {
		return []Table{}, 0, nil
	}
	theirs := ""
	for name, ours := range statuses {
		if ours == status {
			theirs = name
		}
	}
	rows, err := c.conn.Query(ctx, fmt.Sprintf(`
		SELECT dbname, table_oid, fq_name, status, coalesce(source_bytes, 0)::bigint,
			extract(epoch FROM %[3]s - %[2]s)::float8, count(*) OVER ()
		FROM %[1]s.status_detail
		WHERE ($1 = '' OR status = $1) AND ($2 = '' OR position(lower($2) IN lower(dbname || '.' || fq_name)) > 0)
		ORDER BY CASE status WHEN 'IN PROGRESS' THEN 0 WHEN 'NOT STARTED' THEN 1 ELSE 2 END,
			CASE WHEN status = 'NOT STARTED' THEN rank END, %[3]s DESC NULLS LAST, source_bytes DESC, dbname, table_oid
		LIMIT $3 OFFSET $4`, utility, names.started, names.finished), theirs, search, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("read the tables of %s: %w", utility, err)
	}
	defer rows.Close()
	tables, total := []Table{}, 0
	for rows.Next() {
		var t Table
		if err := rows.Scan(&t.Database, &t.OID, &t.Name, &t.Status, &t.Bytes, &t.Seconds, &total); err != nil {
			return nil, 0, err
		}
		t.Status = statuses[t.Status]
		tables = append(tables, t)
	}
	return tables, total, rows.Err()
}

func (c *coordinator) Largest(ctx context.Context, utility string, count int) (bytes []int64, err error) {
	if _, ok := records[utility]; !ok {
		return nil, nil
	}
	err = c.conn.QueryRow(ctx, `
		SELECT coalesce(array_agg(source_bytes::bigint), '{}') FROM (
			SELECT source_bytes FROM `+utility+`.status_detail WHERE status IN ('NOT STARTED', 'IN PROGRESS')
			ORDER BY 1 DESC NULLS LAST LIMIT $1) l WHERE source_bytes IS NOT NULL`, count).Scan(&bytes)
	if err != nil {
		return nil, fmt.Errorf("read the sizes of the tables: %w", err)
	}
	return bytes, nil
}

func (c *coordinator) Prepare(ctx context.Context, order string, first []TableRef, size int) error {
	if err := c.markMoved(ctx, size); err != nil {
		return err
	}
	by := map[string]string{"smallest": "d.source_bytes", "largest": "d.source_bytes DESC"}[order]
	if by == "" {
		return InvalidError("the order is smallest or largest")
	}
	chosen, err := json.Marshal(append([]TableRef{}, first...)) // [] and not null
	if err != nil {
		return err
	}
	_, err = c.conn.Exec(ctx, `
		UPDATE gpexpand.status_detail t SET rank = r.rank FROM (
			SELECT d.dbname, d.table_oid, row_number() OVER (ORDER BY f.n NULLS LAST, `+by+`, d.dbname, d.table_oid) AS rank
			FROM gpexpand.status_detail d LEFT JOIN (
				SELECT e.value ->> 'database' AS dbname, (e.value ->> 'oid')::oid AS table_oid, e.n
				FROM jsonb_array_elements($1::jsonb) WITH ORDINALITY AS e (value, n)
			) f ON f.dbname = d.dbname AND f.table_oid = d.table_oid
		) r WHERE r.dbname = t.dbname AND r.table_oid = t.table_oid AND t.status IN ('NOT STARTED', 'IN PROGRESS')`, string(chosen))
	if err != nil {
		return fmt.Errorf("set the order of the tables: %w", err)
	}
	return nil
}

// markMoved marks the tables that are on all segments already, for example
// because somebody expanded them by hand. gpexpand would try them in each run and
// fail. The leaves of partitioned tables look moved from the start, so they are
// left alone.
func (c *coordinator) markMoved(ctx context.Context, size int) error {
	names, err := c.strings(ctx, `
		SELECT DISTINCT dbname FROM gpexpand.status_detail
		WHERE status IN ('NOT STARTED', 'IN PROGRESS') AND root_partition_oid IS NULL`)
	if err != nil {
		return fmt.Errorf("read the tables to move: %w", err)
	}
	for _, name := range names {
		moved, err := c.moved(ctx, name, size)
		if err != nil {
			return fmt.Errorf("look at the tables of %s: %w", name, err)
		}
		if len(moved) == 0 {
			continue
		}
		if _, err = c.conn.Exec(ctx, `
			UPDATE gpexpand.status_detail SET status = 'COMPLETED', expansion_started = localtimestamp, expansion_finished = localtimestamp
			WHERE dbname = $1 AND table_oid = ANY ($2::bigint[]::oid[]) AND root_partition_oid IS NULL
				AND status IN ('NOT STARTED', 'IN PROGRESS')`, name, moved); err != nil {
			return fmt.Errorf("mark the tables that moved already: %w", err)
		}
	}
	return nil
}

func (c *coordinator) moved(ctx context.Context, name string, size int) ([]int64, error) {
	exists := false
	if err := c.conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, name).Scan(&exists); err != nil || !exists {
		return nil, err // gpexpand notices that the database is gone
	}
	conn, err := connectTo(ctx, c.pg, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	var oids []int64
	err = conn.QueryRow(ctx, `
		SELECT coalesce(array_agg(p.localoid::bigint), '{}') FROM gp_distribution_policy p JOIN pg_class c ON c.oid = p.localoid
		WHERE p.numsegments = $1 AND NOT c.relispartition`, size).Scan(&oids)
	return oids, err
}

func (c *coordinator) MarkStopped(ctx context.Context) error {
	_, err := c.conn.Exec(ctx, `INSERT INTO gpshrink.status VALUES ('SHRINK STOPPED', localtimestamp)`)
	return err
}

func (c *coordinator) DropRecords(ctx context.Context) error {
	// "gpexpand -c" asks questions, and without an answer it writes a wrong state.
	_, err := c.conn.Exec(ctx, `DROP SCHEMA gpexpand CASCADE`)
	return err
}

// parseInput reads an input file of gpexpand or gpshrink.
func parseInput(text string) []Segment {
	var segments []Segment
	for line := range strings.Lines(text) {
		f := strings.Split(strings.TrimSpace(line), "|")
		if len(f) != 7 {
			continue
		}
		port, _ := strconv.Atoi(f[2])
		dbid, _ := strconv.Atoi(f[4])
		content, _ := strconv.Atoi(f[5])
		segments = append(segments, Segment{Hostname: f[0], Address: f[1], Port: port, DataDir: f[3],
			DBID: dbid, Content: content, Role: f[6], PreferredRole: f[6]})
	}
	return segments
}
