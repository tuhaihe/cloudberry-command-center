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
	"math"
	"sort"
)

// skewDetailsQ counts the rows of one table on each segment.
const skewDetailsQ = `
SELECT segid AS segment_id, segtupcount::bigint AS row_count
FROM gp_toolkit.gp_skew_details($1::oid)
ORDER BY segid`

// collectDatabaseSkew checks the maxTables largest tables of the current
// database. gp_toolkit.gp_skew_coefficients would count the rows of every
// table. The smallest of them come first, so that most tables are done when
// the time runs out. failed is the number of tables that could not be read.
func collectDatabaseSkew(ctx context.Context, conn *Connection, database string, locked []uint32, maxTables int) (tables []StorageSkew, failed int, err error) {
	candidates, err := largestStoredTables(ctx, conn, locked, maxTables, false)
	if err != nil {
		return nil, 0, err
	}
	// The cheap sizes come first, so they are there when the time runs out.
	oids := make([]uint32, 0, len(candidates))
	for _, table := range candidates {
		oids = append(oids, table.OID)
	}
	sizes := make([]storageSegmentSizeRow, 0)
	if err = queryOnDB(ctx, conn, skewSizesQ, &sizes, oidArray(oids)); err != nil {
		return nil, 0, fmt.Errorf("query per-segment table sizes: %w", err)
	}
	tables = make([]StorageSkew, 0, len(candidates))
	for i := len(candidates) - 1; i >= 0; i-- {
		segments := make([]StorageSkewSegment, 0)
		if queryOnDB(ctx, conn, skewDetailsQ, &segments, candidates[i].OID) != nil {
			if ctx.Err() != nil {
				failed += i + 1
				break
			}
			failed++
			continue
		}
		ref := candidates[i].tableRef
		tables = append(tables, StorageSkew{
			Database: database, Schema: ref.Schema, Table: ref.Table, OID: ref.OID,
			RootSchema: ref.RootSchema, RootTable: ref.RootTable, RootOID: ref.RootOID,
			Coefficient: skewCoefficient(segments), Segments: segments,
		})
	}
	mergeSkewSegmentSizes(tables, sizes)
	sortSkew(tables)
	return tables, failed, nil
}

const skewSizesQ = `
SELECT c.oid AS oid, c.gp_segment_id AS segment_id,
       pg_total_relation_size(c.oid)::bigint AS size_bytes
FROM gp_dist_random('pg_class') c
WHERE c.oid = ANY ($1::oid[])`

// skewCoefficient returns the coefficient of variation of the row counts in
// percent: stddev / avg * 100, as gp_toolkit.gp_skew_coefficient does.
func skewCoefficient(segments []StorageSkewSegment) float64 {
	if len(segments) < 2 {
		return 0
	}
	sum := 0.0
	for _, segment := range segments {
		sum += float64(segment.RowCount)
	}
	mean := sum / float64(len(segments))
	if mean <= 0 {
		return 0
	}
	squares := 0.0
	for _, segment := range segments {
		diff := float64(segment.RowCount) - mean
		squares += diff * diff
	}
	stddev := math.Sqrt(squares / float64(len(segments)-1))
	return stddev / mean * 100
}

func mergeSkewSegmentSizes(tables []StorageSkew, sizes []storageSegmentSizeRow) {
	byOID := make(map[uint32]map[int]int64)
	for _, row := range sizes {
		if byOID[row.OID] == nil {
			byOID[row.OID] = make(map[int]int64)
		}
		byOID[row.OID][row.SegmentID] = row.SizeBytes
	}
	for i := range tables {
		for j := range tables[i].Segments {
			tables[i].Segments[j].SizeBytes = byOID[tables[i].OID][tables[i].Segments[j].SegmentID]
		}
	}
}

func sortSkew(tables []StorageSkew) {
	sort.SliceStable(tables, func(i, j int) bool {
		if tables[i].Coefficient != tables[j].Coefficient {
			return tables[i].Coefficient > tables[j].Coefficient
		}
		if tables[i].Database != tables[j].Database {
			return tables[i].Database < tables[j].Database
		}
		return tables[i].OID < tables[j].OID
	})
}
