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
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/apache/cloudberry-command-center/internal/config"
)

func plainTable(oid uint32, name string) tableRef {
	return tableRef{OID: oid, Schema: "public", Table: name, RootOID: oid, RootSchema: "public", RootTable: name}
}

func partitionOf(root tableRef, oid uint32, name string) tableRef {
	root.OID, root.Table = oid, name
	return root
}

func TestVacuumFindings(t *testing.T) {
	thresholds := config.DefaultRecommendationsConfig()
	dead := tableStateRow{
		tableRef: plainTable(1, "orders"), AccessMethod: "heap",
		LiveRows: 4500, DeadRows: 2099, TableBytes: 2 << 20, ActualPages: 10, ExpectedPages: 9,
	}
	found := vacuumFindings(dead, thresholds)
	require.Len(t, found, 1)
	assert.Equal(t, "32% of the rows are dead", found[0].reason)
	assert.Equal(t, `VACUUM "public"."orders";`, found[0].statement)
	assert.NotEmpty(t, found[0].lock)
	assert.NotEmpty(t, found[0].cost)

	bloated := dead
	bloated.DeadRows, bloated.ActualPages = 0, 18
	found = vacuumFindings(bloated, thresholds)
	require.Len(t, found, 1)
	assert.Equal(t, "The table is 100% larger than its rows need", found[0].reason)
	assert.Equal(t, `VACUUM FULL "public"."orders";`, found[0].statement, "VACUUM has nothing left to do")
	assert.Equal(t, lockExclusive, found[0].lock)
	bloated.LiveRows = 0
	found = vacuumFindings(bloated, thresholds)
	assert.Equal(t, `VACUUM "public"."orders";`, found[0].statement, "the counters were reset")
	assert.Contains(t, found[0].hint, "VACUUM FULL")

	small := bloated
	small.TableBytes = 64 << 10
	assert.Empty(t, vacuumFindings(small, thresholds), "a table of a few pages is not bloated")

	appendOptimized := dead
	appendOptimized.AccessMethod = "ao_row"
	assert.Empty(t, vacuumFindings(appendOptimized, thresholds), "hidden rows are a check of their own")
	assert.Empty(t, vacuumFindings(dead, config.RecommendationsConfig{}), "0 turns a check off")
}

func TestAnalyzeFindings(t *testing.T) {
	thresholds := config.DefaultRecommendationsConfig()
	row := tableStateRow{tableRef: plainTable(1, "events"), AccessMethod: "heap", RowEstimate: -1, TableBytes: 5 << 20}
	found := analyzeFindings(row, thresholds)
	require.Len(t, found, 1)
	assert.Contains(t, found[0].reason, "never analyzed")

	analyzed := row
	analyzed.Analyzed, analyzed.RowEstimate = true, 20000
	assert.Empty(t, analyzeFindings(analyzed, thresholds))
	analyzed.ModifiedRows = 8000
	found = analyzeFindings(analyzed, thresholds)
	require.Len(t, found, 1)
	assert.Equal(t, "8,000 rows changed since the last ANALYZE", found[0].reason)
	assert.Equal(t, 200.0, found[0].score)
	assert.Empty(t, found[0].hint)
	analyzed.LiveRows = 20500
	found = analyzeFindings(analyzed, thresholds)
	assert.Equal(t, 100.0, found[0].score, "a load before the ANALYZE looks the same")
	assert.NotEmpty(t, found[0].hint)
}

func TestIndexFindings(t *testing.T) {
	thresholds := config.DefaultRecommendationsConfig()
	// 1,000,000 bigint keys: 20 bytes per entry, about 21 MB.
	expected := expectedIndexBytes(1_000_000, 8)
	assert.InDelta(t, 22_300_000, expected, 100_000)
	index := indexSizeRow{tableRef: plainTable(1, "orders"), Index: "Orders pk", IndexBytes: int64(expected * 1.5), Rows: 1_000_000, KeyWidth: 8}
	assert.Empty(t, indexFindings(index, thresholds))
	index.IndexBytes = int64(expected * 3)
	found := indexFindings(index, thresholds)
	require.Len(t, found, 1)
	assert.Equal(t, `REINDEX INDEX "public"."Orders pk";`, found[0].statement)
	assert.Contains(t, found[0].reason, "3.0 times")
	assert.Equal(t, lockExclusive, found[0].lock)
}

func TestTransactionAgeFinding(t *testing.T) {
	found := transactionAgeFinding(transactionAgeRow{tableRef: plainTable(1, "old"), Age: 1_500_000_000, Limit: 200_000_000},
		config.DefaultRecommendationsConfig())
	assert.Equal(t, `VACUUM FREEZE "public"."old";`, found.statement)
	assert.Equal(t, "1,500,000,000 (70% of the wraparound limit)", found.measurements[0].Value)
}

func TestSkewFindings(t *testing.T) {
	table := StorageSkew{
		OID: 1, Schema: "public", Table: "t", RootOID: 1, RootSchema: "public", RootTable: "t", Coefficient: 141,
		Segments: []StorageSkewSegment{{SegmentID: 0, RowCount: 0}, {SegmentID: 1, RowCount: 5000, SizeBytes: 2048}},
	}
	found := skewFindings([]StorageSkew{table}, config.DefaultRecommendationsConfig())
	require.Len(t, found, 1)
	assert.Equal(t, "One segment holds 100% of the rows", found[0].reason)
	table.Segments[1].RowCount = 10
	assert.Empty(t, skewFindings([]StorageSkew{table}, config.DefaultRecommendationsConfig()), "too few rows")
}

func TestGroupFindingsShowsPartitionsUnderTheirTable(t *testing.T) {
	root := plainTable(10, "sales")
	partition := func(oid uint32, name string, score float64) finding {
		ref := partitionOf(root, oid, name)
		return finding{
			tableRef: ref, kind: KindVacuum, score: score, reason: name + " is bad", bytes: 1 << 20,
			statement: "VACUUM " + ref.name() + ";", rootStatement: "VACUUM " + ref.rootName() + ";",
		}
	}
	items := groupFindings("shop", []finding{
		{tableRef: plainTable(1, "small"), kind: KindVacuum, score: 110, reason: "small is bad", statement: "VACUUM small;"},
		partition(11, "sales_1", 120), partition(12, "sales_2", 300),
	})
	require.Len(t, items, 2)
	sales := items[0]
	assert.Equal(t, "sales", sales.Table)
	assert.Equal(t, uint32(10), sales.OID)
	assert.Equal(t, "high", sales.Severity)
	assert.Equal(t, 2, sales.PartitionCount)
	assert.Equal(t, "2 partitions need this. Worst, sales_2: sales_2 is bad", sales.Reason)
	assert.Equal(t, "VACUUM \"public\".\"sales_2\";\nVACUUM \"public\".\"sales_1\";", sales.Suggestion)
	assert.Equal(t, "small", items[1].Table)
	assert.Empty(t, items[1].Partitions)

	many := make([]finding, 0)
	for i := uint32(0); i < maxParts+5; i++ {
		many = append(many, partition(100+i, "p"+string(rune('a'+i)), 100))
	}
	items = groupFindings("shop", many)
	require.Len(t, items, 1)
	assert.Len(t, items[0].Partitions, maxParts)
	assert.Equal(t, maxParts+5, items[0].PartitionCount)
	assert.Equal(t, `VACUUM "public"."sales";`, items[0].Suggestion, "many partitions get one statement")
}

func TestGroupFindingsKeepsVacuumFullApart(t *testing.T) {
	root := plainTable(10, "sales")
	findings := make([]finding, 0)
	for i := uint32(0); i < 2*(maxParts+5); i++ {
		row := tableStateRow{
			tableRef: partitionOf(root, 100+i, fmt.Sprintf("p%d", i)), AccessMethod: "heap", TableBytes: 1 << 30,
			LiveRows: 1000, ActualPages: 1000, ExpectedPages: 100,
		}
		if i%2 == 0 {
			row.DeadRows = 1_000_000
		}
		findings = append(findings, vacuumFindings(row, config.DefaultRecommendationsConfig())...)
	}
	items := groupFindings("shop", findings)
	require.Len(t, items, 2)
	assert.NotEqual(t, items[0].ID, items[1].ID)
	for _, item := range items {
		assert.Equal(t, maxParts+5, item.PartitionCount)
		if item.Lock == lockExclusive {
			assert.Equal(t, maxParts, strings.Count(item.Suggestion, "VACUUM FULL "), "never the whole table")
			assert.NotContains(t, item.Suggestion, `"sales"`)
		} else {
			assert.Equal(t, `VACUUM "public"."sales";`, item.Suggestion)
		}
	}
}

func TestGroupFindingsMergesReasonsOfOneTable(t *testing.T) {
	table := plainTable(1, "t")
	items := groupFindings("shop", []finding{
		{tableRef: table, kind: KindAnalyze, score: 120, reason: "Changed", statement: "ANALYZE t;"},
		{tableRef: table, kind: KindAnalyze, score: 150, reason: "Wrong estimate", statement: "ANALYZE t;"},
	})
	require.Len(t, items, 1)
	assert.Equal(t, "Wrong estimate; Changed", items[0].Reason)
	assert.Equal(t, "ANALYZE t;", items[0].Suggestion)
}

func TestFormatCount(t *testing.T) {
	for value, want := range map[int64]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567", 200000000: "200,000,000"} {
		assert.Equal(t, want, formatCount(value))
	}
}

const analyzedPlan = `Gather Motion 3:1  (slice1; segments: 3)  (cost=0.00..431.00 rows=3 width=8) (actual time=1.1..9.8 rows=9000 loops=1)
  ->  Hash Join  (cost=0.00..431.00 rows=1 width=8) (actual time=1.0..9.0 rows=3000 loops=1)
        ->  Seq Scan on public.heap1 h  (cost=0.00..431.00 rows=1 width=8) (actual time=0.1..8.0 rows=66700 loops=1)
        ->  Dynamic Seq Scan on "My Schema"."big.t"  (cost=0.00..431.00 rows=20 width=8) (actual time=0.1..8.0 rows=4000 loops=1)
        ->  Index Only Scan using heap2_c on public.heap2  (cost=0.17..10.33 rows=66 width=0) (actual time=0.1..8.0 rows=500 loops=1)
        ->  Seq Scan on public.heap3  (cost=0.00..431.00 rows=5000 width=8) (actual time=0.1..8.0 rows=6000 loops=1)
        ->  Seq Scan on public.never  (cost=0.00..431.00 rows=1 width=8) (never executed)`

func TestPlanEstimates(t *testing.T) {
	at := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	found := make(map[string]*PlanEstimate)
	AddPlanEstimates(found, analyzedPlan, at)
	AddPlanEstimates(found, analyzedPlan, at.Add(-time.Hour))
	worst := WorstEstimates(found)
	require.Len(t, worst, 2)
	assert.Equal(t, PlanEstimate{Table: "public.heap1", Estimated: 1, Actual: 66700, Queries: 2, QueryTime: at}, worst[0])
	assert.Equal(t, `"My Schema"."big.t"`, worst[1].Table)

	row := estimateTableRow{tableRef: plainTable(1, "heap1")}
	items := estimateFindings(row, worst[0])
	require.Len(t, items, 1)
	assert.Contains(t, items[0].reason, "66700 times more rows")
	later := at.Add(time.Minute)
	row.LastAnalyze = &later
	assert.Empty(t, estimateFindings(row, worst[0]), "analyzed after the query")
}
