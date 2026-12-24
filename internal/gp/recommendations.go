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
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/apache/cloudberry-command-center/internal/config"
)

// Kinds of recommendations.
const (
	KindVacuum  = "VACUUM"
	KindFreeze  = "FREEZE"
	KindAnalyze = "ANALYZE"
	KindReindex = "REINDEX"
	KindSkew    = "SKEW"
)

const (
	// maxFindings bounds the result of each check. The largest tables come
	// first.
	maxFindings = 1000
	// maxParts is how many partitions a recommendation lists one by one.
	maxParts = 20
	// minBloatBytes keeps tables of a few pages out of the bloat check.
	minBloatBytes = 1024 * 1024
	// indexMaxCount bounds the index bloat check to the largest indexes.
	indexMaxCount = 200
)

type RecommendationMeasurement struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type Recommendation struct {
	ID           string                      `json:"id"`
	Kind         string                      `json:"kind"`
	Severity     string                      `json:"severity"`
	Score        float64                     `json:"score"`
	Database     string                      `json:"database"`
	Schema       string                      `json:"schema"`
	Table        string                      `json:"table"`
	OID          uint32                      `json:"oid"`
	Reason       string                      `json:"reason"`
	Measurements []RecommendationMeasurement `json:"measurements"`
	Suggestion   string                      `json:"suggestion"`
	// Lock says what the statement blocks, Cost how much work it is.
	Lock string `json:"lock"`
	Cost string `json:"cost"`
	Hint string `json:"hint,omitempty"`
	// PartitionCount is the number of partitions that need the action.
	// Partitions has the first of them, worst first.
	PartitionCount int                  `json:"partitionCount,omitempty"`
	Partitions     []RecommendationPart `json:"partitions,omitempty"`
}

// RecommendationPart is one partition of a recommendation.
type RecommendationPart struct {
	Schema       string                      `json:"schema"`
	Table        string                      `json:"table"`
	Reason       string                      `json:"reason"`
	Measurements []RecommendationMeasurement `json:"measurements"`
	Suggestion   string                      `json:"suggestion"`
}

// finding is one problem of one table or partition. rootStatement does the
// same as statement for the whole partitioned table. It is empty when that
// would block or rewrite partitions that do not need it.
type finding struct {
	tableRef
	kind          string
	score         float64
	reason        string
	measurements  []RecommendationMeasurement
	statement     string
	rootStatement string
	lock          string
	cost          string
	hint          string
	bytes         int64 // what the statement has to read, for the sum of partitions
}

// tableRef names a table and, for a partition, its partitioned table.
type tableRef struct {
	OID        uint32 `db:"oid"`
	Schema     string `db:"schema_name"`
	Table      string `db:"table_name"`
	RootOID    uint32 `db:"root_oid"`
	RootSchema string `db:"root_schema"`
	RootTable  string `db:"root_table"`
}

func (t tableRef) name() string {
	return quoteSQLIdentifier(t.Schema) + "." + quoteSQLIdentifier(t.Table)
}
func (t tableRef) rootName() string {
	return quoteSQLIdentifier(t.RootSchema) + "." + quoteSQLIdentifier(t.RootTable)
}

// groupFindings makes one recommendation per action and table; partitions are
// details of their partitioned table. VACUUM and VACUUM FULL stay apart,
// because only one of them blocks the table.
func groupFindings(database string, findings []finding) []Recommendation {
	type key struct {
		kind, lock string
		root       uint32
	}
	groups := make(map[key][]finding)
	order := make([]key, 0)
	for _, f := range findings {
		k := key{f.kind, f.lock, f.RootOID}
		if groups[k] == nil {
			order = append(order, k)
		}
		groups[k] = append(groups[k], f)
	}

	result := make([]Recommendation, 0, len(order))
	for _, k := range order {
		group := groups[k]
		slices.SortStableFunc(group, func(a, b finding) int { return cmp.Compare(b.score, a.score) })
		worst := group[0]
		item := Recommendation{
			ID:       recommendationID(worst, database),
			Kind:     worst.kind,
			Severity: recommendationSeverity(worst.score),
			Score:    worst.score,
			Database: database, Schema: worst.RootSchema, Table: worst.RootTable, OID: worst.RootOID,
			Reason: worst.reason, Measurements: worst.measurements,
			Suggestion: worst.statement, Lock: worst.lock, Cost: worst.cost, Hint: worst.hint,
		}
		switch {
		case worst.OID != worst.RootOID:
			describePartitions(&item, group)
		case len(group) > 1:
			mergeFindings(&item, group)
		}
		result = append(result, item)
	}
	sortRecommendations(result)
	return result
}

// mergeFindings joins several findings for one table, such as two reasons for
// ANALYZE or two bloated indexes.
func mergeFindings(item *Recommendation, group []finding) {
	statements, reasons := make([]string, 0, len(group)), make([]string, 0, len(group))
	item.Measurements = nil
	for _, f := range group {
		if !slices.Contains(statements, f.statement) {
			statements = append(statements, f.statement)
		}
		reasons = append(reasons, f.reason)
		item.Measurements = append(item.Measurements, f.measurements...)
	}
	item.Reason = strings.Join(reasons, "; ")
	item.Suggestion = strings.Join(statements, "\n")
}

func describePartitions(item *Recommendation, group []finding) {
	partitions := make(map[uint32]bool)
	statements := make([]string, 0, len(group))
	bytes := int64(0)
	for _, f := range group {
		if !partitions[f.OID] {
			bytes += f.bytes
		}
		partitions[f.OID] = true
		if !slices.Contains(statements, f.statement) {
			statements = append(statements, f.statement)
		}
		if len(item.Partitions) < maxParts {
			item.Partitions = append(item.Partitions, RecommendationPart{
				Schema: f.Schema, Table: f.Table, Reason: f.reason, Measurements: f.measurements, Suggestion: f.statement,
			})
		}
	}
	worst := group[0]
	item.PartitionCount = len(partitions)
	item.Suggestion = strings.Join(statements, "\n")
	if len(partitions) > 1 {
		item.Reason = fmt.Sprintf("%d partitions need this. Worst, %s: %s", len(partitions), worst.Table, worst.reason)
		item.Measurements = []RecommendationMeasurement{
			{Label: "Partitions", Value: fmt.Sprintf("%d", len(partitions))},
			{Label: "Size of these partitions", Value: formatRecommendationBytes(bytes)},
		}
		if worst.kind != KindAnalyze {
			item.Cost = fmt.Sprintf("For %s: %s", worst.Table, worst.cost)
		}
	} else {
		item.Reason = fmt.Sprintf("Partition %s: %s", worst.Table, worst.reason)
	}
	if len(statements) > maxParts {
		if worst.rootStatement != "" {
			item.Suggestion = worst.rootStatement
		} else {
			item.Suggestion = strings.Join(statements[:maxParts], "\n")
			item.Hint = strings.TrimSpace(fmt.Sprintf("Only the first %d of %d statements are shown. %s", maxParts, len(statements), item.Hint))
		}
	}
}

func sortRecommendations(items []Recommendation) {
	slices.SortStableFunc(items, func(a, b Recommendation) int {
		return cmp.Or(
			cmp.Compare(b.Score, a.Score), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Database, b.Database),
			cmp.Compare(a.Schema, b.Schema), cmp.Compare(a.Table, b.Table),
		)
	})
}

// SortRecommendations puts the items of several databases in one order.
func SortRecommendations(items []Recommendation) { sortRecommendations(items) }

// rootColumns joins the partitioned table of oid column %[1]s.
const rootColumns = `
JOIN pg_class rc ON rc.oid = COALESCE(pg_partition_root(%[1]s)::oid, %[1]s)
JOIN pg_namespace rn ON rn.oid = rc.relnamespace`

type tableStateRow struct {
	tableRef
	AccessMethod  string     `db:"access_method"`
	RowEstimate   int64      `db:"row_estimate"`
	LiveRows      int64      `db:"live_rows"`
	DeadRows      int64      `db:"dead_rows"`
	ModifiedRows  int64      `db:"modified_rows"`
	TableBytes    int64      `db:"table_bytes"`
	IndexBytes    int64      `db:"index_bytes"`
	LastAnalyze   *time.Time `db:"last_analyze"`
	Analyzed      bool       `db:"analyzed"`
	ActualPages   float64    `db:"actual_pages"`
	ExpectedPages float64    `db:"expected_pages"`
}

// tableStateQ returns only tables that reach a threshold; 0 turns a check off.
// The statistics views of the coordinator do not know the rows on the
// segments, so the counters come from the segments.
var tableStateQ = storedTablesCTE + `, state AS (
  SELECT s.*, COALESCE(am.amname, '') AS amname, o.last_analyze,
         o.last_analyze IS NOT NULL OR EXISTS (SELECT 1 FROM pg_statistic x WHERE x.starelid = s.oid) AS analyzed,
         COALESCE(b.btdrelpages, 0)::float8 AS actual_pages, COALESCE(b.btdexppages, 0)::float8 AS expected_pages
  FROM stored s
  LEFT JOIN pg_am am ON am.oid = s.relam
  LEFT JOIN gp_toolkit.gp_bloat_expected_pages b ON b.btdrelid = s.oid
  LEFT JOIN (
    SELECT objid, max(statime) AS last_analyze
    FROM pg_stat_last_operation
    WHERE classid = 'pg_class'::regclass AND staactionname = 'ANALYZE'
    GROUP BY objid
  ) o ON o.objid = s.oid
)
SELECT s.oid, s.nspname AS schema_name, s.relname AS table_name,
       rc.oid AS root_oid, rn.nspname AS root_schema, rc.relname AS root_table,
       s.amname AS access_method, s.reltuples::bigint AS row_estimate,
       s.live_rows::bigint AS live_rows, s.dead_rows::bigint AS dead_rows, s.modified_rows::bigint AS modified_rows,
       s.table_bytes::bigint AS table_bytes, s.index_bytes::bigint AS index_bytes, s.last_analyze, s.analyzed,
       s.actual_pages, s.expected_pages
FROM state s` + fmt.Sprintf(rootColumns, "s.oid") + `
WHERE s.relkind = 'r' AND (
  ($2::float8 > 0 AND s.amname = 'heap' AND s.dead_rows >= $3
    AND s.dead_rows * 100 >= $2::float8 * (s.live_rows + s.dead_rows) AND s.dead_rows > 0)
  OR ($4::float8 > 0 AND s.amname = 'heap' AND s.table_bytes >= $8 AND s.expected_pages > 0
    AND (s.actual_pages - s.expected_pages) * 100 >= $4::float8 * s.expected_pages)
  OR ($5::float8 > 0 AND s.analyzed AND s.modified_rows >= $6 AND s.modified_rows > 0
    AND s.modified_rows * 100 >= $5::float8 * s.reltuples)
  OR ($7::bigint > 0 AND NOT s.analyzed AND s.table_bytes >= $7)
)
ORDER BY s.table_bytes DESC, s.oid
LIMIT ` + fmt.Sprint(maxFindings)

func checkTables(ctx context.Context, conn *Connection, locked []uint32, t config.RecommendationsConfig) ([]finding, error) {
	rows := make([]tableStateRow, 0)
	if err := queryOnDB(ctx, conn, tableStateQ, &rows, oidArray(locked),
		t.VacuumDeadTuplePercent, t.VacuumMinDeadTuples, t.VacuumBloatPercent,
		t.AnalyzeModifiedPercent, t.AnalyzeMinModifiedRows, t.AnalyzeNeverMinTableBytes, minBloatBytes); err != nil {
		return nil, err
	}
	findings := make([]finding, 0, len(rows))
	for _, row := range rows {
		findings = append(findings, vacuumFindings(row, t)...)
		findings = append(findings, analyzeFindings(row, t)...)
	}
	return findings, nil
}

const (
	lockVacuum    = "Queries and writes go on. Other maintenance and DDL on the table wait."
	lockVacuumAO  = "Queries and writes go on, but both wait for a moment while old segment files are dropped."
	lockAnalyze   = "Queries and writes go on. Other maintenance and DDL on the table wait."
	lockExclusive = "Blocks all queries and writes on the table until it is done."
)

// vacuumedDeadPercent is the share of dead rows below which VACUUM has nothing
// left to do against bloat.
const vacuumedDeadPercent = 5

func vacuumFindings(row tableStateRow, t config.RecommendationsConfig) []finding {
	if row.AccessMethod != "heap" {
		return nil
	}
	reasons := make([]string, 0, 2)
	score := 0.0
	deadPercent := percent(row.DeadRows, row.LiveRows+row.DeadRows)
	if t.VacuumDeadTuplePercent > 0 && row.DeadRows > 0 &&
		row.DeadRows >= t.VacuumMinDeadTuples && deadPercent >= t.VacuumDeadTuplePercent {
		reasons = append(reasons, fmt.Sprintf("%.0f%% of the rows are dead", deadPercent))
		score = ratioScore(deadPercent, t.VacuumDeadTuplePercent)
	}
	measurements := []RecommendationMeasurement{
		{Label: "Dead rows", Value: fmt.Sprintf("%s of %s (%.1f%%)", formatCount(row.DeadRows), formatCount(row.LiveRows+row.DeadRows), deadPercent)},
	}
	statement, rootStatement, lock := "VACUUM "+row.name()+";", "VACUUM "+row.rootName()+";", lockVacuum
	cost := fmt.Sprintf("Reads up to %s (table and indexes).", formatRecommendationBytes(row.TableBytes+row.IndexBytes))
	hint := "VACUUM makes the space reusable for new rows."
	if row.ExpectedPages > 0 && row.TableBytes >= minBloatBytes {
		bloat := max(0, (row.ActualPages-row.ExpectedPages)/row.ExpectedPages*100)
		measurements = append(measurements, RecommendationMeasurement{
			Label: "Bloat estimate",
			Value: fmt.Sprintf("%.0f%% (%s pages, %s expected)", bloat, formatCount(int64(row.ActualPages)), formatCount(int64(row.ExpectedPages))),
		})
		if t.VacuumBloatPercent > 0 && bloat >= t.VacuumBloatPercent {
			reasons = append(reasons, fmt.Sprintf("the table is %.0f%% larger than its rows need", bloat))
			score = max(score, ratioScore(bloat, t.VacuumBloatPercent))
			hint += " It does not make the files much smaller. VACUUM FULL does, but it rewrites the table and blocks all access meanwhile."
			// Without live rows the counters were reset and say nothing.
			if row.LiveRows > 0 && deadPercent < vacuumedDeadPercent {
				statement, rootStatement, lock = "VACUUM FULL "+row.name()+";", "", lockExclusive
				cost = fmt.Sprintf("Rewrites the table and its indexes. Needs up to %s of free disk space.",
					formatRecommendationBytes(int64(float64(row.TableBytes)*row.ExpectedPages/row.ActualPages)+row.IndexBytes))
				hint = "The free space can already be reused, so VACUUM has little to do. VACUUM FULL gives the space back and makes scans faster. It is not needed when the table will soon grow again."
			}
		}
	}
	if len(reasons) == 0 {
		return nil
	}
	measurements = append(measurements, RecommendationMeasurement{Label: "Table size", Value: formatRecommendationBytes(row.TableBytes)})
	return []finding{{
		tableRef: row.tableRef, kind: KindVacuum, score: score,
		reason: sentence(reasons), measurements: measurements,
		statement: statement, rootStatement: rootStatement,
		lock: lock, cost: cost, hint: hint, bytes: row.TableBytes + row.IndexBytes,
	}}
}

func analyzeFindings(row tableStateRow, t config.RecommendationsConfig) []finding {
	f := finding{
		tableRef: row.tableRef, kind: KindAnalyze,
		statement:     "ANALYZE " + row.name() + ";",
		rootStatement: "ANALYZE " + row.rootName() + ";",
		lock:          lockAnalyze, cost: "Reads a sample of the rows, not the whole table.", bytes: row.TableBytes,
	}
	changed := percent(row.ModifiedRows, max(row.RowEstimate, 1))
	switch {
	case !row.Analyzed && t.AnalyzeNeverMinTableBytes > 0 && row.TableBytes >= t.AnalyzeNeverMinTableBytes:
		f.score = 120
		f.reason = "The table was never analyzed, so the planner has no statistics for it"
		f.measurements = []RecommendationMeasurement{{Label: "Last ANALYZE", Value: "never"}}
	case row.Analyzed && t.AnalyzeModifiedPercent > 0 && row.ModifiedRows > 0 &&
		row.ModifiedRows >= t.AnalyzeMinModifiedRows && changed >= t.AnalyzeModifiedPercent:
		f.score = ratioScore(changed, t.AnalyzeModifiedPercent)
		f.reason = fmt.Sprintf("%s rows changed since the last ANALYZE", formatCount(row.ModifiedRows))
		f.measurements = []RecommendationMeasurement{
			{Label: "Changed rows", Value: fmt.Sprintf("%s, the planner expects %s rows", formatCount(row.ModifiedRows), formatCount(max(row.RowEstimate, 0)))},
		}
		if row.LastAnalyze != nil {
			f.measurements = append(f.measurements, RecommendationMeasurement{Label: "Last ANALYZE", Value: row.LastAnalyze.Format(time.RFC3339)})
		}
		// The segments report changes with a delay. A load and an ANALYZE right
		// after it in one session look like changes after the ANALYZE.
		if math.Abs(float64(row.LiveRows-row.RowEstimate)) <= 0.1*float64(row.RowEstimate) {
			f.score = min(f.score, 100)
			f.hint = "The number of rows is still right. If the table was analyzed directly after a load in the same session, these changes may be the load itself."
		}
	default:
		return nil
	}
	f.measurements = append(f.measurements, RecommendationMeasurement{Label: "Table size", Value: formatRecommendationBytes(row.TableBytes)})
	return []finding{f}
}

type storedTableRow struct {
	tableRef
	TableBytes int64 `db:"table_bytes"`
	IndexBytes int64 `db:"index_bytes"`
}

// largestStoredQ lists the $2 largest tables that hold data themselves. With
// $3 only append-optimized ones.
var largestStoredQ = storedTablesCTE + `
SELECT s.oid, s.nspname AS schema_name, s.relname AS table_name,
       rc.oid AS root_oid, rn.nspname AS root_schema, rc.relname AS root_table,
       s.table_bytes::bigint AS table_bytes, s.index_bytes::bigint AS index_bytes
FROM (
  SELECT stored.*
  FROM stored
  LEFT JOIN pg_am am ON am.oid = stored.relam
  WHERE stored.relkind = 'r' AND (NOT $3::boolean OR am.amname IN ('ao_row', 'ao_column'))
  ORDER BY table_bytes DESC, stored.oid
  LIMIT $2
) s` + fmt.Sprintf(rootColumns, "s.oid") + `
ORDER BY s.table_bytes DESC, s.oid`

func largestStoredTables(ctx context.Context, conn *Connection, locked []uint32, limit int, appendOptimized bool) ([]storedTableRow, error) {
	rows := make([]storedTableRow, 0)
	if err := queryOnDB(ctx, conn, largestStoredQ, &rows, oidArray(locked), limit, appendOptimized); err != nil {
		return nil, fmt.Errorf("find the largest tables: %w", err)
	}
	return rows, nil
}

type hiddenRowsRow struct {
	HiddenRows int64 `db:"hidden_rows"`
	TotalRows  int64 `db:"total_rows"`
}

const hiddenRowsQ = `
SELECT COALESCE(sum(hidden_tupcount), 0)::bigint AS hidden_rows,
       COALESCE(sum(total_tupcount), 0)::bigint AS total_rows
FROM gp_toolkit.__gp_aovisimap_hidden_info($1::oid::regclass)`

func checkHiddenRows(ctx context.Context, conn *Connection, locked []uint32, t config.RecommendationsConfig) ([]finding, error) {
	tables, err := largestStoredTables(ctx, conn, locked, t.AOHiddenMaxTables, true)
	if err != nil {
		return nil, err
	}
	findings := make([]finding, 0)
	for _, table := range tables {
		rows := make([]hiddenRowsRow, 0, 1)
		if err := queryOnDB(ctx, conn, hiddenRowsQ, &rows, table.OID); err != nil {
			return findings, err
		}
		if len(rows) > 0 {
			findings = append(findings, hiddenRowFindings(table, rows[0], t)...)
		}
	}
	return findings, nil
}

func hiddenRowFindings(table storedTableRow, hidden hiddenRowsRow, t config.RecommendationsConfig) []finding {
	hiddenPercent := percent(hidden.HiddenRows, hidden.TotalRows)
	if hidden.HiddenRows == 0 || hiddenPercent < t.VacuumAOInvisiblePercent {
		return nil
	}
	return []finding{{
		tableRef: table.tableRef, kind: KindVacuum, score: ratioScore(hiddenPercent, t.VacuumAOInvisiblePercent),
		reason: fmt.Sprintf("%.0f%% of the rows in this append-optimized table are deleted or outdated", hiddenPercent),
		measurements: []RecommendationMeasurement{
			{Label: "Hidden rows", Value: fmt.Sprintf("%s of %s (%.1f%%)", formatCount(hidden.HiddenRows), formatCount(hidden.TotalRows), hiddenPercent)},
			{Label: "Table size", Value: formatRecommendationBytes(table.TableBytes)},
		},
		statement:     "VACUUM " + table.name() + ";",
		rootStatement: "VACUUM " + table.rootName() + ";",
		lock:          lockVacuumAO,
		cost: fmt.Sprintf("Copies the live rows of the affected segment files, up to %s, and then frees the old files.",
			formatRecommendationBytes(int64(float64(table.TableBytes)*(1-hiddenPercent/100)))),
		bytes: table.TableBytes + table.IndexBytes,
	}}
}

type transactionAgeRow struct {
	tableRef
	Age        int64 `db:"xid_age"`
	Limit      int64 `db:"freeze_max_age"`
	TableBytes int64 `db:"table_bytes"`
}

// transactionAgeQ finds the oldest tables over all segments. TOAST tables and
// the auxiliary tables of append-optimized tables count for their table.
var transactionAgeQ = `
WITH old AS (
  SELECT c.oid, max(age(c.relfrozenxid)) AS xid_age
  FROM gp_dist_random('pg_class') c
  WHERE c.relkind IN ('r', 'm', 't', 'o', 'b', 'M') AND c.relfrozenxid <> '0'::xid
    AND age(c.relfrozenxid) >= $1
  GROUP BY c.oid
  ORDER BY xid_age DESC
  LIMIT ` + fmt.Sprint(5*maxFindings) + `
), owner AS (
  SELECT COALESCE(t.oid, ao.relid, old.oid) AS oid, max(old.xid_age) AS xid_age
  FROM old
  LEFT JOIN pg_class t ON t.reltoastrelid = old.oid
  LEFT JOIN (
    SELECT relid, unnest(ARRAY[segrelid, blkdirrelid, visimaprelid]) AS aux FROM pg_appendonly
  ) ao ON ao.aux = old.oid
  GROUP BY 1
)
SELECT c.oid, n.nspname AS schema_name, c.relname AS table_name,
       rc.oid AS root_oid, rn.nspname AS root_schema, rc.relname AS root_table,
       owner.xid_age::bigint AS xid_age, current_setting('autovacuum_freeze_max_age')::bigint AS freeze_max_age,
       COALESCE(c.relpages, 0)::bigint * current_setting('block_size')::bigint AS table_bytes
FROM owner
JOIN pg_class c ON c.oid = owner.oid AND c.relkind IN ('r', 'm')
JOIN pg_namespace n ON n.oid = c.relnamespace` + fmt.Sprintf(rootColumns, "c.oid") + `
WHERE n.nspname !~ '^pg_'
ORDER BY owner.xid_age DESC, c.oid
LIMIT ` + fmt.Sprint(maxFindings)

func checkTransactionAge(ctx context.Context, conn *Connection, t config.RecommendationsConfig) ([]finding, error) {
	rows := make([]transactionAgeRow, 0)
	if err := queryOnDB(ctx, conn, transactionAgeQ, &rows, t.FreezeMinAge); err != nil {
		return nil, err
	}
	findings := make([]finding, 0, len(rows))
	for _, row := range rows {
		findings = append(findings, transactionAgeFinding(row, t))
	}
	return findings, nil
}

// xidWraparound is the highest possible transaction age.
const xidWraparound = math.MaxInt32

func transactionAgeFinding(row transactionAgeRow, t config.RecommendationsConfig) finding {
	return finding{
		tableRef: row.tableRef, kind: KindFreeze, score: ratioScore(float64(row.Age), float64(t.FreezeMinAge)),
		reason: fmt.Sprintf("The oldest transaction ID in the table is %s transactions old", formatCount(row.Age)),
		measurements: []RecommendationMeasurement{
			{Label: "Transaction age", Value: fmt.Sprintf("%s (%.0f%% of the wraparound limit)", formatCount(row.Age), float64(row.Age)/xidWraparound*100)},
			{Label: "autovacuum_freeze_max_age", Value: formatCount(row.Limit)},
		},
		statement:     "VACUUM FREEZE " + row.name() + ";",
		rootStatement: "VACUUM FREEZE " + row.rootName() + ";",
		lock:          lockVacuum,
		cost:          "Reads the whole table once and rewrites each page that is not frozen yet, which also creates WAL.",
		hint:          "The database stops taking writes when a transaction age comes close to the wraparound limit. Start with the oldest tables.",
		bytes:         row.TableBytes,
	}
}

type indexSizeRow struct {
	tableRef
	Index      string  `db:"index_name"`
	IndexBytes int64   `db:"index_bytes"`
	TableBytes int64   `db:"table_bytes"`
	Rows       float64 `db:"rows"`
	KeyWidth   float64 `db:"key_width"`
}

// indexSizeQ reads the largest plain B-tree indexes with the data for an
// estimate of their size: rows, and the average width of the key from the
// statistics. Expression and partial indexes have no such statistics. An index
// whose table changed a lot since the last ANALYZE is left out, because the
// number of rows would be wrong. A replicated table has all rows on each segment.
var indexSizeQ = `
WITH big AS (
  SELECT c.oid, sum(pg_relation_size(c.oid)) AS index_bytes
  FROM gp_dist_random('pg_class') c
  JOIN pg_class i ON i.oid = c.oid
  JOIN pg_am am ON am.oid = i.relam AND am.amname = 'btree'
  JOIN pg_namespace n ON n.oid = i.relnamespace
  WHERE c.relkind = 'i' AND n.nspname !~ '^pg_' AND n.nspname NOT IN ('information_schema', 'gp_toolkit')
    AND c.oid <> ALL ($2::oid[])
  GROUP BY c.oid
  HAVING sum(pg_relation_size(c.oid)) >= $1
  ORDER BY index_bytes DESC
  LIMIT ` + fmt.Sprint(indexMaxCount) + `
), changed AS (
  SELECT c.oid, sum(pg_stat_get_mod_since_analyze(c.oid)) AS modified_rows
  FROM gp_dist_random('pg_class') c
  WHERE c.oid IN (SELECT x.indrelid FROM pg_index x JOIN big ON big.oid = x.indexrelid)
  GROUP BY c.oid
)
SELECT t.oid, tn.nspname AS schema_name, t.relname AS table_name,
       rc.oid AS root_oid, rn.nspname AS root_schema, rc.relname AS root_table,
       ic.relname AS index_name, big.index_bytes::bigint AS index_bytes,
       COALESCE(t.relpages, 0)::bigint * current_setting('block_size')::bigint AS table_bytes,
       t.reltuples::float8 * CASE WHEN p.policytype = 'r' THEN p.numsegments ELSE 1 END AS rows,
       w.key_width
FROM big
JOIN pg_index x ON x.indexrelid = big.oid
JOIN pg_class ic ON ic.oid = big.oid
JOIN pg_class t ON t.oid = x.indrelid
JOIN pg_namespace tn ON tn.oid = t.relnamespace
JOIN changed ON changed.oid = t.oid
LEFT JOIN gp_distribution_policy p ON p.localoid = t.oid
JOIN LATERAL (
  SELECT sum(s.stawidth * (1 - s.stanullfrac))::float8 AS key_width, count(*) AS columns
  FROM pg_statistic s
  WHERE s.starelid = t.oid AND NOT s.stainherit AND s.staattnum = ANY (x.indkey::int2[])
) w ON w.columns = x.indnatts` + fmt.Sprintf(rootColumns, "t.oid") + `
WHERE x.indisvalid AND x.indpred IS NULL AND x.indexprs IS NULL AND t.reltuples > 0
  AND changed.modified_rows * 5 <= t.reltuples
ORDER BY big.index_bytes DESC, ic.oid`

func checkIndexBloat(ctx context.Context, conn *Connection, locked []uint32, t config.RecommendationsConfig) ([]finding, error) {
	rows := make([]indexSizeRow, 0)
	if err := queryOnDB(ctx, conn, indexSizeQ, &rows, max(t.IndexMinBytes, 1), oidArray(locked)); err != nil {
		return nil, err
	}
	findings := make([]finding, 0)
	for _, row := range rows {
		findings = append(findings, indexFindings(row, t)...)
	}
	return findings, nil
}

// expectedIndexBytes is the size of a newly built B-tree without
// deduplication: 12 bytes for each entry, the key aligned to 8 bytes, and pages
// filled to 90%. A real index with equal keys is smaller.
func expectedIndexBytes(rows, keyWidth float64) float64 {
	const pageBytes, pageOverhead, entryOverhead, fill = 8192, 40, 12, 0.9
	entry := entryOverhead + math.Ceil(keyWidth/8)*8
	return math.Ceil(rows*entry/((pageBytes-pageOverhead)*fill)) * pageBytes
}

func indexFindings(row indexSizeRow, t config.RecommendationsConfig) []finding {
	expected := expectedIndexBytes(row.Rows, row.KeyWidth)
	bloat := (float64(row.IndexBytes) - expected) / expected * 100
	if bloat < t.IndexBloatPercent {
		return nil
	}
	return []finding{{
		tableRef: row.tableRef, kind: KindReindex, score: ratioScore(bloat, t.IndexBloatPercent),
		reason: fmt.Sprintf("Index %s is about %.1f times as large as a new one", row.Index, float64(row.IndexBytes)/expected),
		measurements: []RecommendationMeasurement{
			{Label: "Size of " + row.Index, Value: fmt.Sprintf("%s, a new index needs about %s",
				formatRecommendationBytes(row.IndexBytes), formatRecommendationBytes(int64(expected)))},
		},
		statement: "REINDEX INDEX " + quoteSQLIdentifier(row.Schema) + "." + quoteSQLIdentifier(row.Index) + ";",
		lock:      lockExclusive,
		cost: fmt.Sprintf("Reads the table and needs about %s of free disk space for the new index of each statement.",
			formatRecommendationBytes(int64(expected))),
		hint:  "The expected size is an estimate from the planner statistics.",
		bytes: row.TableBytes,
	}}
}

func skewFindings(tables []StorageSkew, t config.RecommendationsConfig) []finding {
	findings := make([]finding, 0)
	for _, table := range tables {
		rows, bytes, largest := int64(0), int64(0), int64(0)
		for _, segment := range table.Segments {
			rows += segment.RowCount
			bytes += segment.SizeBytes
			largest = max(largest, segment.RowCount)
		}
		if table.Coefficient < t.SkewMinCoefficient || rows < max(t.SkewMinRows, 1) {
			continue
		}
		ref := tableRef{
			OID: table.OID, Schema: table.Schema, Table: table.Table,
			RootOID: table.RootOID, RootSchema: table.RootSchema, RootTable: table.RootTable,
		}
		statement := "ALTER TABLE " + ref.rootName() + " SET DISTRIBUTED BY (<column>);"
		findings = append(findings, finding{
			tableRef: ref, kind: KindSkew, score: ratioScore(table.Coefficient, t.SkewMinCoefficient),
			reason: fmt.Sprintf("One segment holds %.0f%% of the rows", percent(largest, rows)),
			measurements: []RecommendationMeasurement{
				{Label: "Skew coefficient", Value: fmt.Sprintf("%.0f%%, 0%% is even", table.Coefficient)},
				{Label: "Rows", Value: fmt.Sprintf("%s on %d segments", formatCount(rows), len(table.Segments))},
			},
			statement: statement, rootStatement: statement,
			lock: lockExclusive,
			cost: fmt.Sprintf("Rewrites the table and its indexes. Needs about %s of free disk space.", formatRecommendationBytes(bytes)),
			hint: "Choose a column with many different values that queries use for joins.", bytes: bytes,
		})
	}
	return findings
}

func percent(value, total int64) float64 {
	if total <= 0 || value <= 0 {
		return 0
	}
	return float64(value) / float64(total) * 100
}

// ratioScore is 100 at the threshold and at most 1000.
func ratioScore(value, threshold float64) float64 {
	if threshold <= 0 {
		return 0
	}
	return min(value/threshold*100, 1000)
}

func recommendationSeverity(score float64) string {
	if score >= 200 {
		return "high"
	}
	return "medium"
}

// recommendationID is unique for the groups of groupFindings.
func recommendationID(f finding, database string) string {
	action := f.kind
	switch {
	case f.kind == KindVacuum && f.lock == lockExclusive:
		action += " FULL"
	case f.kind == KindVacuum && f.lock == lockVacuumAO:
		action += " AO"
	}
	return fmt.Sprintf("%s:%s.%s.%s", action, database, f.RootSchema, f.RootTable)
}

// sentence joins reasons and starts with a capital letter.
func sentence(parts []string) string {
	text := strings.Join(parts, "; ")
	return strings.ToUpper(text[:1]) + text[1:]
}

// formatCount writes a number with thousands separators.
func formatCount(value int64) string {
	digits := fmt.Sprint(value)
	start := len(digits) % 3
	if start == 0 {
		start = 3
	}
	if value < 0 || len(digits) <= 3 {
		return digits
	}
	var out strings.Builder
	out.WriteString(digits[:start])
	for i := start; i < len(digits); i += 3 {
		out.WriteString("," + digits[i:i+3])
	}
	return out.String()
}

func formatRecommendationBytes(value int64) string {
	if value < 1024 {
		return fmt.Sprintf("%d B", value)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	size := float64(value) / 1024
	index := 0
	for size >= 1024 && index < len(units)-1 {
		size /= 1024
		index++
	}
	return fmt.Sprintf("%.1f %s", size, units[index])
}
