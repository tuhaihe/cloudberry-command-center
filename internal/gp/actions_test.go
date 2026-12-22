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
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

type testCancelRows struct {
	results            []bool
	index              int
	scanErr, streamErr error
}

func (r *testCancelRows) Next() bool {
	if r.index == len(r.results) {
		return false
	}
	r.index++
	return true
}
func (r *testCancelRows) StructScan(dest interface{}) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	dest.(*cancelResult).Result = r.results[r.index-1]
	return nil
}
func (r *testCancelRows) Err() error { return r.streamErr }

func TestReadCancelResults(t *testing.T) {
	failure := errors.New("database failure")
	rejected := errors.New("signal rejected")
	for name, missing := range map[string]error{"cancel": ErrQueryChanged, "terminate": ErrSessionNotFound} {
		for _, tc := range []struct {
			name string
			rows testCancelRows
			want error
		}{
			{name: "missing", want: missing},
			{name: "success", rows: testCancelRows{results: []bool{true}}},
			{name: "multiple successes", rows: testCancelRows{results: []bool{true, true}}},
			{name: "rejected signal", rows: testCancelRows{results: []bool{false}}, want: rejected},
			{name: "partial failure", rows: testCancelRows{results: []bool{true, false}}, want: rejected},
			{name: "scan failure", rows: testCancelRows{results: []bool{true}, scanErr: failure}, want: failure},
			{name: "empty stream failure", rows: testCancelRows{streamErr: failure}, want: failure},
			{name: "stream failure after success", rows: testCancelRows{results: []bool{true}, streamErr: failure}, want: failure},
		} {
			t.Run(tc.name+" "+name, func(t *testing.T) {
				err := readCancelResults(&tc.rows, missing, rejected)
				if tc.want != nil {
					require.ErrorIs(t, err, tc.want)
				} else {
					require.NoError(t, err)
				}
			})
		}
	}
}

// fakeCoordinator is a database/sql driver that answers every query with the
// same rows and records what was sent.
type fakeCoordinator struct {
	columns []string
	rows    [][]driver.Value
	query   string
	args    []driver.NamedValue
}

func (f *fakeCoordinator) Connect(context.Context) (driver.Conn, error) { return f, nil }
func (f *fakeCoordinator) Driver() driver.Driver                        { return nil }
func (f *fakeCoordinator) Prepare(string) (driver.Stmt, error)          { return nil, driver.ErrSkip }
func (f *fakeCoordinator) Begin() (driver.Tx, error)                    { return nil, driver.ErrSkip }
func (f *fakeCoordinator) Close() error                                 { return nil }

func (f *fakeCoordinator) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	f.query, f.args = query, args
	return &fakeCoordinatorRows{columns: f.columns, rows: f.rows}, nil
}

type fakeCoordinatorRows struct {
	columns []string
	rows    [][]driver.Value
}

func (r *fakeCoordinatorRows) Columns() []string { return r.columns }
func (r *fakeCoordinatorRows) Close() error      { return nil }
func (r *fakeCoordinatorRows) Next(dest []driver.Value) error {
	if len(r.rows) == 0 {
		return io.EOF
	}
	copy(dest, r.rows[0])
	r.rows = r.rows[1:]
	return nil
}

func useFakeCoordinator(t *testing.T, fake *fakeCoordinator) {
	t.Helper()
	const addr = "fake-coordinator"
	conn := sqlx.NewDb(sql.OpenDB(fake), "pgx")
	oldDB := db
	db = NewConnection(zap.NewNop().Sugar(), &config.PGConfig{Addrs: []string{addr}}, nil)
	dbMutex.Lock()
	connectionMap[addr] = conn
	dbMutex.Unlock()
	t.Cleanup(func() {
		db = oldDB
		dbMutex.Lock()
		delete(connectionMap, addr)
		dbMutex.Unlock()
		_ = conn.Close()
	})
}

func TestCancelQueryMatchesOnlyTheSeenStatement(t *testing.T) {
	// pg_stat_activity has microsecond precision; none of it may be lost.
	start := time.Date(2026, 1, 2, 3, 4, 5, 123456000, time.UTC)

	fake := &fakeCoordinator{columns: []string{"Pid", "QueryStart"}, rows: [][]driver.Value{{int64(100), start}}}
	useFakeCoordinator(t, fake)
	backend, err := GetSessionBackend(context.Background(), 7, "")
	require.NoError(t, err)
	require.Equal(t, SessionBackend{Pid: 100, QueryStart: &start}, backend)

	fake.columns, fake.rows = []string{"Result"}, [][]driver.Value{{true}}
	require.NoError(t, CancelQuery(context.Background(), 7, backend, "it's over"))
	require.Contains(t, fake.query, "query_start IS NOT DISTINCT FROM CAST($4 AS timestamptz)")
	require.Contains(t, fake.query, "pg_cancel_backend(pid, CAST($1 AS text))")
	require.Len(t, fake.args, 4)
	require.Equal(t, "it's over", fake.args[0].Value)
	require.Equal(t, int64(7), fake.args[1].Value)
	require.Equal(t, int64(100), fake.args[2].Value)
	require.Equal(t, start, fake.args[3].Value)

	// The session moved on: the guard matches no row.
	fake.rows = nil
	require.ErrorIs(t, CancelQuery(context.Background(), 7, backend, "it's over"), ErrQueryChanged)

	// A hidden query_start is sent as NULL.
	fake.rows = [][]driver.Value{{true}}
	require.NoError(t, CancelQuery(context.Background(), 7, SessionBackend{Pid: 100}, "x"))
	require.Nil(t, fake.args[3].Value)
}

func TestCancelQueryOfOneUser(t *testing.T) {
	// Any name is data: it is bound, never quoted into the statement.
	const owner = `O'Neil "x"; --`
	fake := &fakeCoordinator{columns: []string{"Pid", "QueryStart"}, rows: [][]driver.Value{{int64(100), nil}}}
	useFakeCoordinator(t, fake)
	backend, err := GetSessionBackend(context.Background(), 7, owner)
	require.NoError(t, err)
	require.Equal(t, SessionBackend{Pid: 100, Owner: owner}, backend)
	require.Regexp(t, `sess_id = \$1\s+AND CAST\(usename AS text\) = CAST\(\$2 AS text\)\s+ORDER BY`, fake.query)
	require.Len(t, fake.args, 2)
	require.Equal(t, owner, fake.args[1].Value)

	fake.columns, fake.rows = []string{"Result"}, [][]driver.Value{{true}}
	require.NoError(t, CancelQuery(context.Background(), 7, backend, "x"))
	require.Contains(t, fake.query, "query_start IS NOT DISTINCT FROM CAST($4 AS timestamptz)")
	require.Regexp(t, `AND CAST\(usename AS text\) = CAST\(\$5 AS text\)\s*$`, fake.query)
	require.Len(t, fake.args, 5)
	require.Equal(t, owner, fake.args[4].Value)

	fake.rows = nil
	_, err = GetSessionBackend(context.Background(), 7, owner)
	require.EqualError(t, err, "session not found: 7", "the same as for a missing session")
}

func TestTerminateSessionHasNoQueryGuard(t *testing.T) {
	fake := &fakeCoordinator{columns: []string{"Result"}, rows: [][]driver.Value{{true}}}
	useFakeCoordinator(t, fake)
	require.NoError(t, TerminateSession(context.Background(), 7, "it's over"))
	require.Contains(t, fake.query, "pg_terminate_backend(pid, CAST($1 AS text))")
	require.Equal(t, "it's over", fake.args[0].Value)
	require.NotContains(t, fake.query, "query_start")
	require.Len(t, fake.args, 2)

	fake.rows = nil
	require.ErrorIs(t, TerminateSession(context.Background(), 7, "it's over"), ErrSessionNotFound)
	_, err := GetSessionBackend(context.Background(), 7, "")
	require.ErrorIs(t, err, ErrSessionNotFound)
}
