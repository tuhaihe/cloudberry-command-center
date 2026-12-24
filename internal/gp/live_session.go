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
	"maps"
	"time"

	pbm "github.com/apache/cloudberry-command-center/api/proto/agent_coordinator"
	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
)

// ErrStatementChanged means that the session does something else than what
// GetLiveSession saw, so nothing was done to it.
var ErrStatementChanged = errors.New("the session has moved on to something else")

// ClientSession is a session that a user opened, with its top-level query.
type ClientSession struct {
	State *pbc.SessionState
	// LoginUser is the user who logged in. State.SessionInfo.User can be the
	// role of a SET ROLE.
	LoginUser string
	// ListedQuery and ListedQueryStart are what pg_stat_activity says. State
	// has the times of the last query that the collector reported.
	ListedQuery      string
	ListedQueryStart time.Time
}

// ClientSessions returns every session that a user opened, also those without
// a query. Background processes, and sessions that pg_stat_activity did not
// list yet, are left out.
func (s *SessionsStorage) ClientSessions() ([]ClientSession, error) {
	s.mx.RLock()
	sessions := maps.Clone(s.sessMap)
	s.mx.RUnlock()
	result := make([]ClientSession, 0, len(sessions))
	for key, info := range sessions {
		info.SessionLock.RLock()
		session := ClientSession{LoginUser: info.SessionData.LoginUser}
		background := isBackgroundSession(info.SessionData.GpStatInfo)
		if listed := info.SessionData.GpStatInfo; listed != nil {
			session.ListedQuery = emptyStrForNil(listed.Query)
			if listed.QueryStart != nil {
				session.ListedQueryStart = *listed.QueryStart
			}
		}
		info.SessionLock.RUnlock()
		if session.LoginUser == "" || background {
			continue
		}
		state, err := s.GetSessionDesc(key, info, false, pbm.RunningQueryType_RQT_TOP, -1)
		if err != nil {
			return nil, fmt.Errorf("read session %d: %w", key.SessID, err)
		}
		session.State = state
		result = append(result, session)
	}
	return result, nil
}

// LiveSession is what the database says about a session right now.
type LiveSession struct {
	SessID          int        `db:"SessID"`
	Pid             int        `db:"Pid"`
	User            string     `db:"Usename"`
	Superuser       bool       `db:"Superuser"`
	ApplicationName string     `db:"ApplicationName"`
	BackendStart    *time.Time `db:"BackendStart"`
	QueryStart      *time.Time `db:"QueryStart"`
	StateChange     *time.Time `db:"StateChange"`
	State           string     `db:"State"`
	// StateSeconds is the time since StateChange by the clock of the database.
	StateSeconds float64 `db:"StateSeconds"`
	// Queued is true while the query waits for its resource queue or group.
	Queued bool `db:"Queued"`
	// MustWait allows an action only while Queued is true.
	MustWait bool `db:"-"`
}

const (
	// The same waits as in the session list.
	queuedCondition = `COALESCE(wait_event_type IN ('ResourceGroup', 'ResourceQueue')
			OR (wait_event_type = 'Lock' AND wait_event = 'resource queue'), false)`

	// The dispatcher is the oldest backend of a session.
	liveSessionQuery = `
	SELECT
		a.sess_id AS "SessID",
		a.pid AS "Pid",
		a.usename AS "Usename",
		COALESCE(r.rolsuper, true) AS "Superuser",
		COALESCE(a.application_name, '') AS "ApplicationName",
		a.backend_start AS "BackendStart",
		a.query_start AS "QueryStart",
		a.state_change AS "StateChange",
		COALESCE(a.state, '') AS "State",
		COALESCE(CAST(extract(epoch from clock_timestamp() - a.state_change) AS double precision), 0) AS "StateSeconds",
		` + queuedCondition + ` AS "Queued"
	FROM
		pg_stat_activity a
		LEFT JOIN pg_roles r ON r.oid = a.usesysid
	WHERE
		a.sess_id = :ssid
		AND a.usename IS NOT NULL
	ORDER BY
		a.backend_start
	LIMIT 1
	`

	// The action and the check are one statement, so that the session cannot
	// start something else between them.
	sameStatementCondition = `
	FROM
		pg_stat_activity
	WHERE
		sess_id = :ssid
		AND pid = :pid
		AND backend_start IS NOT DISTINCT FROM CAST(:backend_start AS timestamptz)
		AND query_start IS NOT DISTINCT FROM CAST(:query_start AS timestamptz)
		AND state_change IS NOT DISTINCT FROM CAST(:state_change AS timestamptz)
		AND COALESCE(state, '') = CAST(:state AS text)
		AND (NOT CAST(:must_wait AS boolean) OR ` + queuedCondition + `)
	`
	cancelSameStatementQuery    = `SELECT pg_cancel_backend(pid, CAST(:argument AS text)) AS "Result"` + sameStatementCondition
	terminateSameStatementQuery = `SELECT pg_terminate_backend(pid, CAST(:argument AS text)) AS "Result"` + sameStatementCondition
	moveSameStatementQuery      = `SELECT pg_catalog.pg_resgroup_move_query(pid, CAST(:argument AS text)) AS "Result"` + sameStatementCondition
)

// GetLiveSession reads a session straight from the database.
func GetLiveSession(ctx context.Context, sessID int) (LiveSession, error) {
	var session LiveSession
	if db == nil {
		return session, errors.New("the database connection is not initialized")
	}
	rows, err := db.namedExecQueryNoRetry(ctx, liveSessionQuery, []interface{}{map[string]interface{}{"ssid": sessID}})
	if err != nil {
		return session, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return session, err
		}
		return session, fmt.Errorf("%w: %d", ErrSessionNotFound, sessID)
	}
	return session, rows.StructScan(&session)
}

// CancelIfSame cancels the statement that session was read with. It returns
// ErrStatementChanged, and does nothing, when the session has moved on. message
// is shown to the client.
func CancelIfSame(ctx context.Context, session LiveSession, message string) error {
	return actIfSame(ctx, cancelSameStatementQuery, session, message)
}

// TerminateIfSame ends the session under the same condition as CancelIfSame.
func TerminateIfSame(ctx context.Context, session LiveSession, message string) error {
	return actIfSame(ctx, terminateSameStatementQuery, session, message)
}

// MoveIfSame moves the running query to a resource group under the same
// condition as CancelIfSame.
func MoveIfSame(ctx context.Context, session LiveSession, resourceGroup string) error {
	return actIfSame(ctx, moveSameStatementQuery, session, resourceGroup)
}

func actIfSame(ctx context.Context, query string, session LiveSession, argument string) error {
	if db == nil {
		return errors.New("the database connection is not initialized")
	}
	// The caller decides about another attempt, after a new check.
	rows, err := db.namedExecQueryNoRetry(ctx, query, []interface{}{map[string]interface{}{
		"ssid": session.SessID, "pid": session.Pid,
		"backend_start": session.BackendStart, "query_start": session.QueryStart,
		"state_change": session.StateChange, "state": session.State,
		"must_wait": session.MustWait, "argument": argument,
	}})
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	return readCancelResults(rows, ErrStatementChanged, errors.New("the database refused the action"))
}
