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
	"errors"
	"fmt"
	"time"
)

const (
	// ownerCondition limits a query on pg_stat_activity to the sessions of one
	// user. Both sides are text: a comparison as type name would first cut
	// :owner to 63 bytes, and so could match another user.
	ownerCondition = `AND CAST(usename AS text) = CAST(:owner AS text)`

	// A session can own more backends than its query dispatcher, for example
	// a reader gang on the coordinator. The dispatcher is always the oldest.
	sessionBackendQuery = `
	SELECT
		pid AS "Pid",
		query_start AS "QueryStart"
	FROM
		pg_stat_activity
	WHERE
		sess_id = :ssid
	`

	sessionBackendOrder = `
	ORDER BY
		backend_start
	LIMIT 1
	`

	// query_start and state are NULL when the agent's role may not see the
	// session's activity, so both conditions accept NULL.
	cancelQuery = `
	SELECT
		pg_cancel_backend(pid, CAST(:message AS text)) as "Result"
	FROM
		pg_stat_activity
	WHERE
		sess_id = :ssid
		AND pid = :pid
		AND query_start IS NOT DISTINCT FROM CAST(:query_start AS timestamptz)
		AND (state IS NULL OR state NOT LIKE 'idle%')
	`

	killQuery = `
	SELECT
    	pg_terminate_backend(pid, CAST(:message AS text)) as "Result"
	FROM
    	pg_stat_activity
	WHERE
		sess_id = :ssid
	`

	moveToResourceGroupQuery = `
	SELECT
    	gp_toolkit.pg_resgroup_move_query(pid, :resgroup) as Result, pid as Pid
	FROM
    	pg_stat_activity
	WHERE
		sess_id = :ssid
	`
)

var (
	ErrSessionNotFound = errors.New("session not found")

	// ErrQueryChanged means the session no longer runs the statement that
	// was seen by GetSessionBackend, so no signal was sent.
	ErrQueryChanged = errors.New("query has ended or changed")
)

// SessionBackend identifies the statement a session was running when
// GetSessionBackend read it.
type SessionBackend struct {
	Pid        int        `db:"Pid"`
	QueryStart *time.Time `db:"QueryStart"`

	// Owner is the user the session was looked up for, or "" for any user.
	Owner string `db:"-"`
}

type cancelResult struct {
	Result bool `db:"Result"`
}

type cancelResultRows interface {
	Next() bool
	StructScan(interface{}) error
	Err() error
}

// GetSessionBackend reads the session's dispatcher process and the start time
// of its current statement straight from the database. The cached session list
// is not used: it can be older than session_refresh_interval.
//
// With an owner, a session of another user is ErrSessionNotFound, as if it did
// not exist.
func GetSessionBackend(ctx context.Context, ssid int, owner string) (SessionBackend, error) {
	backend := SessionBackend{Owner: owner}
	if db == nil {
		return backend, fmt.Errorf("fail to connecto to database - not initialized")
	}
	params := map[string]interface{}{"ssid": ssid}
	rows, err := db.NamedExecQuery(ctx, limitToOwner(sessionBackendQuery, owner, params)+sessionBackendOrder, params)
	if err != nil {
		return backend, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return backend, err
		}
		return backend, fmt.Errorf("%w: %d", ErrSessionNotFound, ssid)
	}
	if err := rows.StructScan(&backend); err != nil {
		return backend, err
	}
	return backend, nil
}

// limitToOwner adds the owner condition to a query that ends in a WHERE clause.
func limitToOwner(query, owner string, params map[string]interface{}) string {
	if owner == "" {
		return query
	}
	params["owner"] = owner
	return query + ownerCondition
}

// CancelQuery cancels the statement described by backend. It returns
// ErrQueryChanged, without sending a signal, when the session has finished
// that statement or started another one. message is shown to the session's
// client; see SignalMessage.
func CancelQuery(ctx context.Context, ssid int, backend SessionBackend, message string) error {
	params := map[string]interface{}{
		"ssid":        ssid,
		"pid":         backend.Pid,
		"query_start": backend.QueryStart,
		"message":     message,
	}
	return signalBackends(ctx, limitToOwner(cancelQuery, backend.Owner, params), params, ErrQueryChanged, fmt.Errorf("try to cancel queries for session %d but failed", ssid))
}

// TerminateSession terminates every backend of the session, whatever it runs.
// message is shown to the session's client; see SignalMessage.
func TerminateSession(ctx context.Context, ssid int, message string) error {
	return signalBackends(ctx, killQuery, map[string]interface{}{"ssid": ssid, "message": message},
		fmt.Errorf("%w: %d", ErrSessionNotFound, ssid),
		fmt.Errorf("fail to terminate session %d after waiting 30 seconds", ssid))
}

// signalBackends runs a query that signals backends. It returns errMissing when
// no backend matched and errRejected when a signal was not delivered.
func signalBackends(ctx context.Context, query string, params map[string]interface{}, errMissing, errRejected error) error {
	if db == nil {
		return fmt.Errorf("fail to connecto to database - not initialized")
	}
	rows, err := db.NamedExecQuery(ctx, query, params)
	if err != nil {
		return err
	}
	if err := readCancelResults(rows, errMissing, errRejected); err != nil {
		_ = rows.Close()
		return err
	}
	return rows.Close()
}

func readCancelResults(rows cancelResultRows, errMissing, errRejected error) error {
	found := false
	for rows.Next() {
		var result cancelResult
		if err := rows.StructScan(&result); err != nil {
			return err
		}
		found = true
		if !result.Result {
			return errRejected
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !found {
		return errMissing
	}
	return nil
}

func MoveQueryToResourceGroup(ctx context.Context, ssid int, resgroup string) error {
	type pid struct {
		Result bool `db:"result"`
		Pid    int  `db:"pid"`
	}
	if db == nil {
		return fmt.Errorf("fail to connecto to database - not initialized")
	}
	params := map[string]interface{}{
		"ssid":     ssid,
		"resgroup": resgroup,
	}
	rows, err := db.NamedExecQuery(ctx, moveToResourceGroupQuery, params)
	if err != nil {
		return err
	}
	failedPids := make([]int, 0)
	for rows.Next() {
		p2 := &pid{}
		err = rows.StructScan(p2)
		if err != nil {
			return err
		}
		if !p2.Result {
			failedPids = append(failedPids, p2.Pid)
		}
	}
	err = rows.Close()
	if err != nil {
		return err
	}
	if rows.Err() != nil {
		return rows.Err()
	}
	if len(failedPids) > 0 {
		return fmt.Errorf("try to move queries for session %d to resource group %q but failed on pids: %d", ssid, resgroup, failedPids)
	}
	return nil
}
