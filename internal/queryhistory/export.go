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

package queryhistory

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"time"
)

// ErrExportChanged means that more rows matched while the export was read than
// when it was started, so Export.Truncated was wrong.
var ErrExportChanged = errors.New("the archive changed during the export")

// ExportRow is a list row with the resource columns that can be filtered on.
type ExportRow struct {
	QuerySummary
	TotalUserSeconds   float64 `json:"totalUserSeconds" ch:"total_user_seconds"`
	TotalKernelSeconds float64 `json:"totalKernelSeconds" ch:"total_kernel_seconds"`
	TotalVmPeakKb      uint64  `json:"totalVmPeakKb" ch:"total_vmpeakkb"`
	TotalReadBytes     uint64  `json:"totalReadBytes" ch:"total_readbytes"`
	TotalWriteBytes    uint64  `json:"totalWriteBytes" ch:"total_writebytes"`
	PlanCost           float64 `json:"planCost" ch:"plan_cost"`
}

// Export is an open export. Range over Rows once; that also releases the
// database connection. An error ends the sequence.
type Export struct {
	// Truncated reports that more rows match than Rows returns.
	Truncated bool
	Rows      iter.Seq2[*ExportRow, error]
}

const exportSelectColumns = summarySelectColumns + `,
  ifNull(total_user_seconds, 0) AS total_user_seconds,
  ifNull(total_kernel_seconds, 0) AS total_kernel_seconds,
  toUInt64(ifNull(total_vmpeakkb, 0)) AS total_vmpeakkb,
  toUInt64(ifNull(total_readbytes, 0)) AS total_readbytes,
  toUInt64(ifNull(total_writebytes, 0)) AS total_writebytes,
  ` + planCostExpression + ` AS plan_cost`

// Export returns the newest rows matching p, at most limit. Page fields of p
// are ignored. Rows are read from the database while the caller ranges over
// them, because query texts can be large; whether the result is truncated is
// known before that.
func (s *Service) Export(ctx context.Context, p SearchParams, limit int) (*Export, error) {
	now := time.Now()
	p = normalizeSearchParams(p, now)
	if p.To.IsZero() {
		// Both queries below must look at the same time window.
		p.To = now
	}
	conn, table, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	where, args := s.buildWhere(table, p)
	args = append(args, limit+1)

	var countRows []countRow
	countCtx, cancel := searchContext(ctx, p)
	defer cancel()
	if err = conn.Select(countCtx, &countRows,
		fmt.Sprintf("SELECT count() AS total FROM (SELECT 1 FROM %s %s LIMIT ?)", source(table, p), where), args...); err != nil {
		return nil, searchError(countCtx, "count statements", err)
	}
	truncated := len(countRows) > 0 && countRows[0].Total > uint64(limit)

	// The time limit of a pattern ends at the first row: all rows are matched and
	// sorted by then, and the caller can be slow.
	ctx, stop := context.WithCancelCause(ctx)
	firstRow := func() {}
	if p.QueryPattern != "" {
		timer := time.AfterFunc(patternTimeout, func() { stop(ErrSearchTimeout) })
		firstRow = func() { timer.Stop() }
	}
	rows, err := conn.Query(ctx, fmt.Sprintf("SELECT %s FROM %s %s%s LIMIT ?",
		exportSelectColumns, source(table, p), where, orderNewestFirst), args...)
	if err != nil {
		err = searchError(ctx, "select statements", err)
		stop(nil)
		return nil, err
	}
	return &Export{Truncated: truncated, Rows: func(yield func(*ExportRow, error) bool) {
		defer stop(nil)
		defer func() { _ = rows.Close() }()
		for count := 0; rows.Next(); count++ {
			firstRow()
			if count == limit {
				if !truncated {
					yield(nil, ErrExportChanged)
				}
				return
			}
			row := &ExportRow{}
			if err := rows.ScanStruct(row); err != nil {
				yield(nil, fmt.Errorf("scan statement: %w", err))
				return
			}
			if !yield(row, nil) {
				return
			}
		}
		if err := errors.Join(rows.Err(), ctx.Err()); err != nil {
			yield(nil, searchError(ctx, "read statements", err))
		}
	}}, nil
}
