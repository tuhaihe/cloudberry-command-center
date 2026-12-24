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
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeArchive answers the count query with total and the row query with rows
// numbered from 1.
type fakeArchive struct {
	driver.Conn
	total   uint64
	rows    int
	readErr error
	args    [][]any
	queries []string
	closed  bool
	hang    bool // until the context of the query ends
	ctx     context.Context
}

func (f *fakeArchive) Select(_ context.Context, dest any, query string, args ...any) error {
	f.queries, f.args = append(f.queries, query), append(f.args, args)
	reflect.ValueOf(dest).Elem().Set(reflect.ValueOf([]countRow{{Total: f.total}}))
	return nil
}

func (f *fakeArchive) Query(ctx context.Context, query string, args ...any) (driver.Rows, error) {
	f.queries, f.args = append(f.queries, query), append(f.args, args)
	f.ctx = ctx
	return &fakeArchiveRows{archive: f}, nil
}

type fakeArchiveRows struct {
	driver.Rows
	archive *fakeArchive
	next    int
}

func (r *fakeArchiveRows) Next() bool {
	if r.archive.hang {
		<-r.archive.ctx.Done()
		return false
	}
	r.next++
	return r.next <= r.archive.rows
}
func (r *fakeArchiveRows) Err() error { return r.archive.readErr }
func (r *fakeArchiveRows) Close() error {
	r.archive.closed = true
	return nil
}
func (r *fakeArchiveRows) ScanStruct(dest any) error {
	dest.(*ExportRow).Ccnt = uint64(r.next)
	return nil
}

func TestExport(t *testing.T) {
	broken := errors.New("connection reset")
	for _, tc := range []struct {
		name          string
		archive       fakeArchive
		wantRows      int
		wantTruncated bool
		wantErr       error
	}{
		{"empty", fakeArchive{}, 0, false, nil},
		{"exactly the limit", fakeArchive{total: 3, rows: 3}, 3, false, nil},
		{"over the limit", fakeArchive{total: 4, rows: 4}, 3, true, nil},
		{"grew after the count", fakeArchive{total: 3, rows: 4}, 3, false, ErrExportChanged},
		{"read error", fakeArchive{total: 3, rows: 2, readErr: broken}, 2, false, broken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archive := tc.archive
			service := &Service{conn: &archive, table: "cc.statements"}
			service.cfg.Database = "cc"
			export, err := service.Export(context.Background(), SearchParams{User: "alice"}, 3)
			require.NoError(t, err)
			assert.Equal(t, tc.wantTruncated, export.Truncated, "known before the rows are read")

			count, readErr := 0, error(nil)
			for row, err := range export.Rows {
				if err != nil {
					readErr = err
					break
				}
				count++
				assert.EqualValues(t, count, row.Ccnt)
			}
			assert.Equal(t, tc.wantRows, count)
			assert.ErrorIs(t, readErr, tc.wantErr)
			assert.True(t, archive.closed)

			require.Len(t, archive.args, 2)
			assert.Equal(t, archive.args[0], archive.args[1], "both queries look at the same rows")
			assert.Equal(t, 4, archive.args[0][len(archive.args[0])-1])
			for i, query := range archive.queries {
				assert.Equal(t, len(archive.args[i]), strings.Count(query, "?"))
				assert.NotContains(t, query, "alice")
			}
		})
	}
}

func TestExportWithPatternHasATimeLimitUntilTheFirstRow(t *testing.T) {
	defer func(old time.Duration) { patternTimeout = old }(patternTimeout)
	patternTimeout = 20 * time.Millisecond

	read := func(archive *fakeArchive) error {
		service := &Service{conn: archive, table: "cc.statements"}
		service.cfg.Database = "cc"
		export, err := service.Export(context.Background(), SearchParams{QueryPattern: "a.*b"}, 3)
		require.NoError(t, err)
		for _, err := range export.Rows {
			if err != nil {
				return err
			}
			time.Sleep(2 * patternTimeout)
			require.NoError(t, archive.ctx.Err(), "a slow reader is no reason to stop")
		}
		return nil
	}
	assert.ErrorIs(t, read(&fakeArchive{hang: true}), ErrSearchTimeout)
	assert.NoError(t, read(&fakeArchive{total: 2, rows: 2}))
}
