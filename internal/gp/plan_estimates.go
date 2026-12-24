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
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// EstimateFactor is how many times more rows than expected make a row
	// estimate wrong enough for a recommendation.
	EstimateFactor = 10
	// minActualRows ignores small tables, where a wrong estimate does no harm.
	minActualRows = 1000
	// maxEstimates bounds the tables taken from the query history.
	maxEstimates = 200
)

// PlanEstimate is a table scan that returned many more rows than the planner
// expected. Both numbers are per segment, as EXPLAIN shows them.
type PlanEstimate struct {
	Table     string // as EXPLAIN writes it: schema-qualified, quoted if needed
	Estimated float64
	Actual    float64
	Queries   int
	QueryTime time.Time // the newest query with this problem
}

// planScan matches a table scan in the text of EXPLAIN (ANALYZE, VERBOSE).
var planScan = regexp.MustCompile(`(?m)(?:Seq Scan|Index Scan(?: Backward)? using \S+|Index Only Scan(?: Backward)? using \S+|Bitmap Heap Scan) on ` +
	`((?:"(?:[^"]|"")+"|[^\s".]+)\.(?:"(?:[^"]|"")+"|[^\s".]+)).*?\(cost=\S+ rows=(\d+) width=\d+\) \(actual time=\S+ rows=(\d+) loops=\d+\)`)

// AddPlanEstimates reads the analyzed plan of one query and adds its wrong
// estimates to found, by table. Too high estimates do not count: a LIMIT or a
// join can stop a scan early.
func AddPlanEstimates(found map[string]*PlanEstimate, plan string, queryTime time.Time) {
	seen := make(map[string]bool)
	for _, match := range planScan.FindAllStringSubmatch(plan, -1) {
		estimated, errEstimated := strconv.ParseFloat(match[2], 64)
		actual, errActual := strconv.ParseFloat(match[3], 64)
		if errEstimated != nil || errActual != nil || actual < minActualRows || actual < EstimateFactor*max(estimated, 1) {
			continue
		}
		table := match[1]
		estimate := found[table]
		if estimate == nil {
			estimate = &PlanEstimate{Table: table}
			found[table] = estimate
		}
		if actual*max(estimate.Estimated, 1) > estimate.Actual*max(estimated, 1) {
			estimate.Estimated, estimate.Actual = estimated, actual
		}
		if !seen[table] {
			seen[table] = true
			estimate.Queries++
		}
		if queryTime.After(estimate.QueryTime) {
			estimate.QueryTime = queryTime
		}
	}
}

// WorstEstimates returns the tables whose estimates are most wrong.
func WorstEstimates(found map[string]*PlanEstimate) []PlanEstimate {
	result := make([]PlanEstimate, 0, len(found))
	for _, estimate := range found {
		result = append(result, *estimate)
	}
	slices.SortFunc(result, func(a, b PlanEstimate) int {
		return cmp.Or(cmp.Compare(b.factor(), a.factor()), cmp.Compare(a.Table, b.Table))
	})
	return result[:min(len(result), maxEstimates)]
}

func (e PlanEstimate) factor() float64 { return e.Actual / max(e.Estimated, 1) }

type estimateTableRow struct {
	tableRef
	Name        string     `db:"name"`
	LastAnalyze *time.Time `db:"last_analyze"`
}

// estimateTablesQ finds the tables of $1, one name per line.
var estimateTablesQ = `
SELECT names.name, c.oid, n.nspname AS schema_name, c.relname AS table_name,
       rc.oid AS root_oid, rn.nspname AS root_schema, rc.relname AS root_table,
       (SELECT max(o.statime) FROM pg_stat_last_operation o
        WHERE o.classid = 'pg_class'::regclass AND o.staactionname = 'ANALYZE' AND o.objid = c.oid) AS last_analyze
FROM unnest(string_to_array($1, E'\n')) AS names(name)
JOIN pg_class c ON c.oid = to_regclass(names.name) AND c.relkind IN ('r', 'p', 'm')
JOIN pg_namespace n ON n.oid = c.relnamespace` + fmt.Sprintf(rootColumns, "c.oid") + `
WHERE n.nspname !~ '^pg_' AND n.nspname <> 'information_schema'`

func checkEstimates(ctx context.Context, conn *Connection, estimates []PlanEstimate) ([]finding, error) {
	names := make([]string, len(estimates))
	byName := make(map[string]PlanEstimate, len(estimates))
	for i, estimate := range estimates {
		names[i] = estimate.Table
		byName[estimate.Table] = estimate
	}
	rows := make([]estimateTableRow, 0)
	if err := queryOnDB(ctx, conn, estimateTablesQ, &rows, strings.Join(names, "\n")); err != nil {
		return nil, err
	}
	findings := make([]finding, 0, len(rows))
	for _, row := range rows {
		findings = append(findings, estimateFindings(row, byName[row.Name])...)
	}
	return findings, nil
}

func estimateFindings(row estimateTableRow, estimate PlanEstimate) []finding {
	// An ANALYZE after the query may have solved it already.
	if row.LastAnalyze != nil && row.LastAnalyze.After(estimate.QueryTime) {
		return nil
	}
	return []finding{{
		tableRef: row.tableRef, kind: KindAnalyze, score: ratioScore(estimate.factor(), EstimateFactor),
		reason: fmt.Sprintf("Queries read %.0f times more rows than the planner expected", estimate.factor()),
		measurements: []RecommendationMeasurement{
			{Label: "Rows per segment", Value: fmt.Sprintf("%s read, %s expected", formatCount(int64(estimate.Actual)), formatCount(int64(estimate.Estimated)))},
			{Label: "Queries with this problem", Value: formatCount(int64(estimate.Queries))},
			{Label: "Last seen", Value: estimate.QueryTime.UTC().Format(time.RFC3339)},
		},
		statement:     "ANALYZE " + row.name() + ";",
		rootStatement: "ANALYZE " + row.rootName() + ";",
		lock:          lockAnalyze, cost: "Reads a sample of the rows, not the whole table.",
		hint: "If the estimate is still wrong after ANALYZE, the filter columns may depend on each other. CREATE STATISTICS can help then.",
	}}
}
