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
	"encoding/hex"
	"errors"
	"fmt"
)

// QueryStateBackend is the coordinator process of a session, and whether the
// database can report the progress of its query.
type QueryStateBackend struct {
	PID       int32  `db:"pid"`
	User      string `db:"username"`
	Active    bool   `db:"active"`
	Supported bool   `db:"supported"` // gp_stats_collector 1.2 is installed in this database
	Enabled   bool   `db:"enabled"`   // pg_query_state.enable is on
}

// QueryStateProcess is one process that runs a part of a query. A negative
// Segindex means the coordinator host.
type QueryStateProcess struct {
	Segindex int32 `db:"segid"`
	PID      int32 `db:"pid"`
}

// GetQueryStateBackend returns nil when the session does not exist.
func GetQueryStateBackend(ctx context.Context, ssid int32) (*QueryStateBackend, error) {
	if db == nil {
		return nil, errors.New("database connection is not initialized")
	}
	var backends []*QueryStateBackend
	err := db.ExecQueryNoRetry(ctx, fmt.Sprintf(`
SELECT pid, COALESCE(usename, '') AS username, COALESCE(state = 'active', false) AS active,
       to_regprocedure('gpsc.pg_query_state(integer,bytea)') IS NOT NULL AS supported,
       COALESCE(current_setting('pg_query_state.enable', true) = 'on', false) AS enabled
FROM pg_stat_activity
WHERE sess_id = %d AND backend_type = 'client backend'
ORDER BY backend_start LIMIT 1`, ssid), &backends)
	if err != nil || len(backends) == 0 {
		return nil, err
	}
	return backends[0], nil
}

// ListQueryStateProcesses returns the segment processes of the query that the
// coordinator process pid runs. The list is empty when no query runs, or when
// the query cannot be inspected yet.
func ListQueryStateProcesses(ctx context.Context, pid int32) ([]QueryStateProcess, error) {
	if db == nil {
		return nil, errors.New("database connection is not initialized")
	}
	var processes []QueryStateProcess
	err := db.ExecQueryNoRetry(ctx, fmt.Sprintf(`SELECT segid, pid FROM gpsc.pg_query_state_backends(%d)`, pid), &processes)
	return processes, err
}

// RequestQueryState asks all processes of a query to send their plan node
// samples, marked with traceID, to the local Command Center agent.
func RequestQueryState(ctx context.Context, pid int32, traceID []byte) error {
	if db == nil {
		return errors.New("database connection is not initialized")
	}
	var ignored []int
	return db.ExecQueryNoRetry(ctx, fmt.Sprintf(
		`SELECT count(*) FROM gpsc.pg_query_state(%d, '\x%s'::bytea)`, pid, hex.EncodeToString(traceID)), &ignored)
}
