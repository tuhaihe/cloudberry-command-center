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
	"strconv"
	"strings"
	"time"
)

const (
	// scanMaxTables is how many of the largest tables of a database a scan
	// keeps one by one. The others are added up per schema.
	scanMaxTables = 1000
	// scanLockTimeout ends a size query that waits for a lock taken after the
	// scan looked at pg_locks.
	scanLockTimeout = "30s"
)

// TableInfo is one table in a scan. A partitioned table is one entry with the
// sums of its partitions.
type TableInfo struct {
	Schema     string `json:"schema" db:"schema_name"`
	Table      string `json:"table" db:"table_name"`
	OID        uint32 `json:"oid" db:"oid"`
	RelKind    string `json:"relKind" db:"rel_kind"`
	Partitions int    `json:"partitions" db:"partitions"`
	// Sizes cover all primary segments. TableBytes includes TOAST and the
	// auxiliary tables of append-optimized storage.
	TableBytes int64 `json:"tableBytes" db:"table_bytes"`
	IndexBytes int64 `json:"indexBytes" db:"index_bytes"`
	// Rows is the planner's row count, nil when a part was never analyzed.
	Rows      *int64     `json:"rows" db:"row_estimate"`
	CreatedAt *time.Time `json:"createdAt" db:"created_at"`

	// ScanCount and ChangeCount are the counters of the segments. They only
	// tell whether something happened between two scans.
	ScanCount   int64 `json:"scanCount" db:"scan_count"`
	ChangeCount int64 `json:"changeCount" db:"change_count"`

	TableActivity
}

// SizeBytes is the size of the table with its indexes.
func (t *TableInfo) SizeBytes() int64 { return t.TableBytes + t.IndexBytes }

// SchemaRest adds up the tables of one schema that are not in the list of the
// largest tables.
type SchemaRest struct {
	Schema     string `json:"schema" db:"schema_name"`
	Tables     int    `json:"tables" db:"tables"`
	TableBytes int64  `json:"tableBytes" db:"table_bytes"`
	IndexBytes int64  `json:"indexBytes" db:"index_bytes"`
}

// lockedRelationsQ finds relations with an exclusive lock, or a request for
// one, and the tables of locked indexes. The size functions would wait for it.
// One locked partition leaves out all partitions of its table, because a sum
// without it would be wrong. pg_partition_tree would wait for the lock too.
const lockedRelationsQ = `
WITH RECURSIVE locked AS (
  SELECT l.relation
  FROM pg_locks l
  WHERE l.locktype = 'relation'
    AND l.mode = 'AccessExclusiveLock'
    AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())
)
, owner AS (
  SELECT l.relation AS oid, COALESCE(i.indrelid, l.relation) AS tbl
  FROM locked l LEFT JOIN pg_index i ON i.indexrelid = l.relation
), family(oid, root) AS (
  SELECT COALESCE(pg_partition_root(tbl)::oid, tbl), COALESCE(pg_partition_root(tbl)::oid, tbl) FROM owner
  UNION
  SELECT i.inhrelid, f.root
  FROM family f
  JOIN pg_inherits i ON i.inhparent = f.oid
  JOIN pg_class c ON c.oid = i.inhrelid AND c.relispartition
)
SELECT oid, root FROM family
UNION
SELECT oid, COALESCE(pg_partition_root(tbl)::oid, tbl) FROM owner`

type lockedRelation struct {
	OID  uint32 `db:"oid"`
	Root uint32 `db:"root"`
}

// storedTablesCTE reads the size and the counters of every user table with
// storage. The functions run on each segment in one parallel query. The size
// views of gp_toolkit start a query per table instead, which takes 20 times as
// long with 20,000 tables. $1 is the array of locked relations to leave out.
const storedTablesCTE = `
WITH idx AS (
  SELECT i.indrelid, sum(pg_stat_get_numscans(i.indexrelid)) AS scans
  FROM gp_dist_random('pg_index') i
  GROUP BY i.indrelid
), seg AS (
  SELECT c.oid,
         COALESCE(sum(pg_table_size(c.oid)), 0) AS table_bytes,
         COALESCE(sum(pg_indexes_size(c.oid)), 0) AS index_bytes,
         sum(pg_stat_get_numscans(c.oid)) AS scans,
         sum(pg_stat_get_tuples_inserted(c.oid) + pg_stat_get_tuples_updated(c.oid) +
             pg_stat_get_tuples_deleted(c.oid)) AS changes,
         sum(pg_stat_get_live_tuples(c.oid)) AS live_rows,
         sum(pg_stat_get_dead_tuples(c.oid)) AS dead_rows,
         sum(pg_stat_get_mod_since_analyze(c.oid)) AS modified_rows
  FROM gp_dist_random('pg_class') c
  WHERE c.relkind IN ('r', 'm') AND c.oid <> ALL ($1::oid[])
  GROUP BY c.oid
), stored AS (
  SELECT seg.*, seg.scans + COALESCE(idx.scans, 0) AS all_scans,
         COALESCE(pg_partition_root(seg.oid)::oid, seg.oid) AS root,
         c.reltuples, c.relname, c.relkind, c.relam, c.relpersistence, n.nspname
  FROM seg
  JOIN pg_class c ON c.oid = seg.oid
  JOIN pg_namespace n ON n.oid = c.relnamespace
  LEFT JOIN idx ON idx.indrelid = seg.oid
  WHERE n.nspname !~ '^pg_' AND n.nspname NOT IN ('information_schema', 'gp_toolkit')
)`

// largestTablesQ returns the $2 largest tables, and the rest of each schema as
// one row with an empty name.
const largestTablesQ = storedTablesCTE + `, roots AS (
  SELECT root, count(*) AS partitions, sum(table_bytes) AS table_bytes, sum(index_bytes) AS index_bytes,
         CASE WHEN bool_and(reltuples >= 0) THEN sum(reltuples) END AS row_estimate,
         sum(all_scans) AS scans, sum(changes) AS changes
  FROM stored
  GROUP BY root
), ranked AS (
  SELECT r.*, c.relname, c.relkind, n.nspname,
         row_number() OVER (ORDER BY r.table_bytes + r.index_bytes DESC, r.root) AS place
  FROM roots r
  JOIN pg_class c ON c.oid = r.root
  JOIN pg_namespace n ON n.oid = c.relnamespace
)
SELECT r.root AS oid, r.nspname AS schema_name, r.relname AS table_name, r.relkind::text AS rel_kind,
       CASE WHEN r.relkind = 'p' THEN r.partitions ELSE 0 END AS partitions, 1 AS tables,
       r.table_bytes::bigint AS table_bytes, r.index_bytes::bigint AS index_bytes,
       r.row_estimate::bigint AS row_estimate,
       r.scans::bigint AS scan_count, r.changes::bigint AS change_count, o.created_at
FROM ranked r
LEFT JOIN (
  SELECT objid, max(statime) AS created_at
  FROM pg_stat_last_operation
  WHERE classid = 'pg_class'::regclass AND staactionname = 'CREATE'
  GROUP BY objid
) o ON o.objid = r.root
WHERE r.place <= $2
UNION ALL
SELECT 0, nspname, '', '', 0, count(*), sum(table_bytes)::bigint, sum(index_bytes)::bigint, NULL, 0, 0, NULL
FROM ranked
WHERE place > $2
GROUP BY nspname`

type largestTableRow struct {
	TableInfo
	Tables int `db:"tables"`
}

// oidArray formats OIDs as an array literal for a ::oid[] parameter.
func oidArray(oids []uint32) string {
	items := make([]string, len(oids))
	for i, oid := range oids {
		items[i] = strconv.FormatUint(uint64(oid), 10)
	}
	return "{" + strings.Join(items, ",") + "}"
}

// lockedRelations returns the relations to leave out and how many tables,
// with their partitions, they belong to.
func lockedRelations(ctx context.Context, conn *Connection) ([]uint32, int, error) {
	rows := make([]lockedRelation, 0)
	if err := queryOnDB(ctx, conn, lockedRelationsQ, &rows); err != nil {
		return nil, 0, fmt.Errorf("find locked relations: %w", err)
	}
	oids, tables := splitLocked(rows)
	return oids, tables, nil
}

func splitLocked(rows []lockedRelation) ([]uint32, int) {
	oids := make([]uint32, len(rows))
	roots := make(map[uint32]bool)
	for i, row := range rows {
		oids[i] = row.OID
		roots[row.Root] = true
	}
	return oids, len(roots)
}

func collectLargestTables(ctx context.Context, conn *Connection, skip []uint32, limit int) ([]TableInfo, []SchemaRest, error) {
	rows := make([]largestTableRow, 0)
	if err := queryOnDB(ctx, conn, largestTablesQ, &rows, oidArray(skip), limit); err != nil {
		return nil, nil, fmt.Errorf("read table sizes: %w", err)
	}
	tables := make([]TableInfo, 0, len(rows))
	rest := make([]SchemaRest, 0)
	for _, row := range rows {
		if row.OID != 0 {
			tables = append(tables, row.TableInfo)
			continue
		}
		rest = append(rest, SchemaRest{
			Schema: row.Schema, Tables: row.Tables, TableBytes: row.TableBytes, IndexBytes: row.IndexBytes,
		})
	}
	return tables, rest, nil
}
