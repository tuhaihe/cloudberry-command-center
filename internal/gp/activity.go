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

package gp

import (
	"context"
	"fmt"
	"time"
)

// Where the activity of the tables of a database comes from.
const (
	// ActivityFromExtension is gp_relaccess_stats: exact times and users.
	ActivityFromExtension = "gp_relaccess_stats"
	// ActivityFromCounters compares the statistics counters of the segments
	// between two scans. It tells only that a table was used since the last
	// scan, not when or by whom.
	ActivityFromCounters = "counters"
)

// Setup states of gp_relaccess_stats in one database.
const (
	RelaccessActive       = "active"
	RelaccessDisabled     = "disabled"      // installed, but it does not record
	RelaccessNotInstalled = "not_installed" // loaded, but not created in the database
	RelaccessNotLoaded    = "not_loaded"    // available, but not preloaded
	RelaccessNotAvailable = "not_available" // not part of this Cloudberry version
	RelaccessFailed       = "failed"        // active, but it could not be read
)

// TableActivity is what is known about the use of a table. An empty value is
// unknown, not "never".
type TableActivity struct {
	// ObservedSince is the start of the uninterrupted observation.
	ObservedSince time.Time `json:"observedSince"`
	// LastRead and LastWrite are exact with ActivityFromExtension. With
	// ActivityFromCounters they are the time of the scan that saw the change,
	// so the real time is earlier.
	LastRead   *time.Time `json:"lastRead" db:"last_read"`
	LastWrite  *time.Time `json:"lastWrite" db:"last_write"`
	LastReader string     `json:"lastReader,omitempty" db:"last_reader"`
	LastWriter string     `json:"lastWriter,omitempty" db:"last_writer"`
	// Reads and Writes count statements; nil with ActivityFromCounters.
	Reads  *int64 `json:"reads" db:"read_count"`
	Writes *int64 `json:"writes" db:"write_count"`
	// FilesChangedAt is the newest change of a data file, from
	// gp_relsizes_stats. The last write is not later, but maintenance such as
	// VACUUM changes files too.
	FilesChangedAt *time.Time `json:"filesChangedAt" db:"files_changed_at"`
}

// UnreadSince is the time after which no read is known: the last read or, if
// that is older or unknown, the start of the observation.
func (a *TableActivity) UnreadSince() time.Time {
	if a.LastRead != nil && a.LastRead.After(a.ObservedSince) {
		return *a.LastRead
	}
	return a.ObservedSince
}

// ActivityStatus describes the observation of one database.
type ActivityStatus struct {
	Source string `json:"source"`
	// Relaccess is the setup state of gp_relaccess_stats.
	Relaccess string `json:"relaccess"`
	// FileTimes says whether gp_relsizes_stats gives the time of file changes.
	FileTimes bool `json:"fileTimes"`
	// ObservedSince is the start of the observation of the database. A table
	// can have a later one.
	ObservedSince time.Time `json:"observedSince"`
	// Restarted says why the observation started again in the last scan.
	Restarted string `json:"restarted,omitempty"`
	Error     string `json:"error,omitempty"`
	// Marker changes when the server lost its statistics.
	Marker string `json:"marker"`
	// RecordsLost makes the next scan start the observation again. All
	// databases share the memory of gp_relaccess_stats, but only the first one
	// scanned sees that it is full.
	RecordsLost bool `json:"recordsLost,omitempty"`
	Overflow    bool `json:"-"`
}

type activitySetup struct {
	Available       bool   `db:"available"`
	Loaded          bool   `db:"loaded"`
	Installed       bool   `db:"installed"`
	Enabled         bool   `db:"enabled"`
	Overflow        bool   `db:"dump_on_overflow"`
	SizesInstalled  bool   `db:"sizes_installed"`
	CoordinatorMark string `db:"coordinator_mark"`
}

// activitySetupQ reads reset_val, because Command Center turns the recording
// off in its own sessions.
const activitySetupQ = `
SELECT EXISTS (SELECT 1 FROM pg_available_extensions WHERE name = 'gp_relaccess_stats') AS available,
       EXISTS (SELECT 1 FROM pg_settings WHERE name = 'gp_relaccess_stats.enabled') AS loaded,
       EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'gp_relaccess_stats') AS installed,
       COALESCE((SELECT reset_val = 'on' FROM pg_settings WHERE name = 'gp_relaccess_stats.enabled'), false) AS enabled,
       COALESCE((SELECT reset_val = 'on' FROM pg_settings WHERE name = 'gp_relaccess_stats.dump_on_overflow'), false) AS dump_on_overflow,
       EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'gp_relsizes_stats') AS sizes_installed,
       COALESCE((SELECT stats_reset::text FROM pg_stat_bgwriter), '') AS coordinator_mark`

func (s activitySetup) state() string {
	switch {
	case s.Installed && s.Loaded && s.Enabled:
		return RelaccessActive
	case s.Installed && s.Loaded:
		return RelaccessDisabled
	case s.Loaded:
		return RelaccessNotInstalled
	case s.Available:
		return RelaccessNotLoaded
	default:
		return RelaccessNotAvailable
	}
}

// segmentMarkQ changes when a segment loses its counters: after a crash, a
// reset or a failover to the mirror.
const segmentMarkQ = `
SELECT COALESCE(string_agg(mark, ' ' ORDER BY mark), '') AS mark
FROM (
  SELECT gp_segment_id || '=' || COALESCE(pg_stat_get_bgwriter_stat_reset_time()::text, '') || '/' ||
         COALESCE(pg_stat_get_db_stat_reset_time((SELECT oid FROM pg_database WHERE datname = current_database()))::text, '') AS mark
  FROM gp_dist_random('gp_id')
) m`

const (
	relaccessFillQ = `SELECT relaccess.relaccess_stats_fillfactor()`
	// relaccessUpdateQ saves what the coordinator holds in memory into the
	// table of the extension. It cannot be cancelled and takes locks that the
	// recording needs, so it must never run twice at the same time. It drops
	// its temporary tables without a schema, so a user table with the same name
	// must not be in the search path.
	relaccessUpdateQ = `SET LOCAL search_path = pg_catalog, pg_temp; SELECT relaccess.relaccess_stats_update()`
)

// relaccessTablesQ reads the activity of the tables in $1. A statement on a
// partitioned table is recorded for the table it names, so all partitions
// count. A read of an inheritance parent also reads its children, so parents
// count too. pg_partition_tree would wait for a locked partition. The extension stores 2000-01-01 for "never", and the owner of the
// table as the user of that time.
const relaccessTablesQ = `
WITH RECURSIVE up(tbl, rel) AS (
  SELECT t, t FROM unnest($1::oid[]) t
  UNION
  SELECT up.tbl, i.inhparent FROM up JOIN pg_inherits i ON i.inhrelid = up.rel
), down(tbl, rel) AS (
  SELECT t, t FROM unnest($1::oid[]) t
  UNION
  SELECT down.tbl, i.inhrelid
  FROM down
  JOIN pg_inherits i ON i.inhparent = down.rel
  JOIN pg_class c ON c.oid = i.inhrelid AND c.relispartition
), family AS (
  SELECT tbl, rel FROM up
  UNION
  SELECT tbl, rel FROM down
), used AS (
  SELECT f.tbl, s.*,
         CASE WHEN s.last_read > '2000-01-02' THEN s.last_read END AS read_at,
         CASE WHEN s.last_write > '2000-01-02' THEN s.last_write END AS write_at
  FROM family f
  JOIN relaccess.relaccess_stats s ON s.relid = f.rel
)
SELECT tbl AS oid,
       max(read_at)::timestamptz AS last_read,
       max(write_at)::timestamptz AS last_write,
       COALESCE((SELECT rolname FROM pg_roles WHERE oid =
         (array_agg(last_reader_id ORDER BY read_at DESC) FILTER (WHERE read_at IS NOT NULL))[1]), '') AS last_reader,
       COALESCE((SELECT rolname FROM pg_roles WHERE oid =
         (array_agg(last_writer_id ORDER BY write_at DESC) FILTER (WHERE write_at IS NOT NULL))[1]), '') AS last_writer,
       sum(GREATEST(n_select_queries - n_update_queries - n_delete_queries, 0))::bigint AS read_count,
       sum(n_insert_queries + n_update_queries + n_delete_queries + n_truncate_queries)::bigint AS write_count
FROM used
GROUP BY tbl`

// fileTimesQ reads the newest file change of each table. The extension replaces
// its table in every run, so an old run says nothing about later writes.
const fileTimesQ = `
SELECT COALESCE(pg_partition_root(c.oid)::oid, c.oid) AS oid, max(h.mtime)::timestamptz AS files_changed_at
FROM relsizes_stats_schema.table_sizes_history h
JOIN pg_namespace n ON n.nspname = h.nspname
JOIN pg_class c ON c.relnamespace = n.oid AND c.relname = h.relname
WHERE h.insert_date >= current_date - 1
GROUP BY 1
HAVING COALESCE(pg_partition_root(c.oid)::oid, c.oid) = ANY ($1::oid[])`

type tableActivityRow struct {
	OID uint32 `db:"oid"`
	TableActivity
}

// collectActivity fills the activity of the tables of one database and
// continues the observation of the previous scan.
func collectActivity(ctx context.Context, conn *Connection, scan, previous *DatabaseScan) error {
	setups := make([]activitySetup, 0, 1)
	if err := queryOnDB(ctx, conn, activitySetupQ, &setups); err != nil || len(setups) == 0 {
		return fmt.Errorf("read the setup of the activity statistics: %w", err)
	}
	setup := setups[0]
	status := &scan.Activity
	status.Source, status.Relaccess = ActivityFromCounters, setup.state()

	oids := make([]uint32, len(scan.Tables))
	for i := range scan.Tables {
		oids[i] = scan.Tables[i].OID
	}

	if status.Relaccess == RelaccessActive {
		rows, full, err := readRelaccess(ctx, conn, oids)
		if err != nil {
			if ctx.Err() != nil {
				return err
			}
			status.Relaccess, status.Error = RelaccessFailed, err.Error()
		} else {
			status.Source, status.Marker = ActivityFromExtension, setup.CoordinatorMark
			status.Overflow = full && !setup.Overflow
			mergeTableActivity(scan.Tables, rows)
		}
	}
	if status.Source == ActivityFromCounters {
		marks := make([]string, 0, 1)
		if err := queryOnDB(ctx, conn, segmentMarkQ, &marks); err != nil || len(marks) == 0 {
			return fmt.Errorf("read the reset time of the counters: %w", err)
		}
		status.Marker = marks[0]
	}
	continueObservation(scan, previous)

	if setup.SizesInstalled {
		rows := make([]tableActivityRow, 0)
		if err := queryOnDB(ctx, conn, fileTimesQ, &rows, oidArray(oids)); err != nil {
			scan.Warnings = append(scan.Warnings, fmt.Sprintf("gp_relsizes_stats could not be read: %v", err))
		}
		status.FileTimes = len(rows) > 0
		times := make(map[uint32]*time.Time, len(rows))
		for _, row := range rows {
			times[row.OID] = row.FilesChangedAt
		}
		for i := range scan.Tables {
			scan.Tables[i].FilesChangedAt = times[scan.Tables[i].OID]
		}
	}
	return nil
}

func readRelaccess(ctx context.Context, conn *Connection, oids []uint32) ([]tableActivityRow, bool, error) {
	fill := make([]int, 0, 1)
	if err := queryOnDB(ctx, conn, relaccessFillQ, &fill); err != nil {
		return nil, false, err
	}
	if _, err := conn.db.ExecContext(ctx, relaccessUpdateQ); err != nil {
		return nil, false, err
	}
	rows := make([]tableActivityRow, 0)
	if err := queryOnDB(ctx, conn, relaccessTablesQ, &rows, oidArray(oids)); err != nil {
		return nil, false, err
	}
	return rows, len(fill) > 0 && fill[0] >= 100, nil
}

func mergeTableActivity(tables []TableInfo, rows []tableActivityRow) {
	byOID := make(map[uint32]TableActivity, len(rows))
	for _, row := range rows {
		byOID[row.OID] = row.TableActivity
	}
	for i := range tables {
		activity, ok := byOID[tables[i].OID]
		if !ok {
			activity.Reads, activity.Writes = new(int64), new(int64)
		}
		tables[i].TableActivity = activity
	}
}

// continueObservation sets how long each table has been observed without a gap.
// Every doubt restarts the observation: it may delay the answer "nobody reads
// this table", but never gives it too early.
func continueObservation(scan, previous *DatabaseScan) {
	status := &scan.Activity
	status.ObservedSince = scan.ScannedAt
	switch {
	case previous == nil:
	case previous.Activity.Source != status.Source:
		status.Restarted = "The source of the activity data changed."
	case previous.Activity.Marker != status.Marker:
		status.Restarted = "The server lost or reset its statistics, for example after a crash or a failover."
	case status.Overflow || (previous.Activity.RecordsLost && status.Source == ActivityFromExtension):
		status.Restarted = "gp_relaccess_stats was full and did not record new tables. Raise gp_relaccess_stats.max_tables."
	default:
		status.ObservedSince = previous.Activity.ObservedSince
	}

	if status.Source == ActivityFromExtension {
		for i := range scan.Tables {
			table := &scan.Tables[i]
			table.ObservedSince = status.ObservedSince
			if table.CreatedAt != nil && table.CreatedAt.After(table.ObservedSince) {
				table.ObservedSince = *table.CreatedAt
			}
		}
		return
	}

	before := make(map[uint32]*TableInfo)
	if previous != nil && status.Restarted == "" {
		for i := range previous.Tables {
			before[previous.Tables[i].OID] = &previous.Tables[i]
		}
	}
	for i := range scan.Tables {
		table := &scan.Tables[i]
		table.ObservedSince = scan.ScannedAt
		old := before[table.OID]
		// The counters of a dropped partition leave the sum, which may hide a
		// read of the others.
		if old == nil || table.ScanCount < old.ScanCount || table.ChangeCount < old.ChangeCount {
			continue
		}
		table.ObservedSince, table.LastRead, table.LastWrite = old.ObservedSince, old.LastRead, old.LastWrite
		if table.ScanCount > old.ScanCount {
			table.LastRead = &scan.ScannedAt
		}
		if table.ChangeCount > old.ChangeCount {
			table.LastWrite = &scan.ScannedAt
		}
	}
}
