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

package probes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgconn"
	"github.com/jackc/pgx/v4"

	"github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/workload"
)

const (
	applicationName = workload.OwnApplicationNamePrefix + "-probe"

	connectTimeout = 10 * time.Second
	closeTimeout   = 2 * time.Second
	// answerSlack is how much longer than statement_timeout a run waits. The
	// server then normally ends the query itself and says why.
	answerSlack = 3 * time.Second
	// maxRows ends a run early: a probe measures the time, it keeps no rows.
	maxRows = 1000
)

var errStillRunning = errors.New("an earlier run still hangs in the database, so the query was not sent again")

// connectError is a failure before there was a connection.
type connectError struct{ err error }

func (e connectError) Error() string { return e.err.Error() }
func (e connectError) Unwrap() error { return e.err }

// runProbe runs the probe once. hanging is the server process of an earlier run
// that Command Center gave up on, or 0. While it exists the query is not sent
// again, or a query that cannot be cancelled would take one more connection at
// every interval. The process that hangs now is returned.
func runProbe(ctx context.Context, pg config.PGConfig, probe Probe, hanging uint32) (time.Duration, uint32, error) {
	if probe.ID == ConnectID {
		elapsed, err := runConnect(ctx, pg, probe)
		return elapsed, 0, err
	}
	return runQuery(ctx, pg, probe, hanging)
}

func connect(ctx context.Context, pg config.PGConfig, probe Probe) (*pgx.Conn, error) {
	conn, err := auth.ConnectCoordinator(ctx, pg, func(connConfig *pgx.ConnConfig) {
		if probe.Database != "" {
			connConfig.Database = probe.Database
		}
		if connConfig.RuntimeParams == nil {
			connConfig.RuntimeParams = make(map[string]string)
		}
		// Not SET or BEGIN: Cloudberry sends these to every segment, and a probe
		// that needs only the coordinator would then hang with a segment.
		connConfig.RuntimeParams["application_name"] = applicationName
		connConfig.RuntimeParams["default_transaction_read_only"] = "on"
		connConfig.RuntimeParams["statement_timeout"] = fmt.Sprint(probe.TimeoutSeconds * 1000)
	})
	if err != nil {
		return nil, connectError{err}
	}
	return conn, nil
}

func closeConn(conn *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	_ = conn.Close(ctx)
}

// runConnect measures how long a client waits for a new connection and its
// first answer.
func runConnect(ctx context.Context, pg config.PGConfig, probe Probe) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(probe.TimeoutSeconds)*time.Second)
	defer cancel()
	started := time.Now()
	conn, err := connect(ctx, pg, probe)
	if err != nil {
		return 0, err
	}
	defer closeConn(conn)
	if _, err = conn.PgConn().Exec(ctx, probe.SQL).ReadAll(); err != nil {
		return 0, err
	}
	return time.Since(started), nil
}

// runQuery measures the query alone, without the time to connect.
func runQuery(ctx context.Context, pg config.PGConfig, probe Probe, hanging uint32) (time.Duration, uint32, error) {
	connectCtx, cancelConnect := context.WithTimeout(ctx, connectTimeout)
	defer cancelConnect()
	conn, err := connect(connectCtx, pg, probe)
	if err != nil {
		return 0, hanging, err
	}
	defer closeConn(conn)

	if hanging != 0 {
		var exists bool
		if err = conn.QueryRow(connectCtx, "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = $1 AND application_name = $2)",
			int64(hanging), applicationName).Scan(&exists); err != nil {
			return 0, hanging, err
		}
		if exists {
			return 0, hanging, errStillRunning
		}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(probe.TimeoutSeconds)*time.Second+answerSlack)
	defer cancel()
	started := time.Now()
	complete, err := readRows(ctx, conn, probe.SQL)
	elapsed := time.Since(started)
	if !complete {
		return elapsed, conn.PgConn().PID(), err
	}
	return elapsed, 0, err
}

// readRows reports whether the server is done with the query. When it is not, the
// query was cancelled, but the server may take its time to end it.
func readRows(ctx context.Context, conn *pgx.Conn, sql string) (complete bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	rows, err := conn.Query(ctx, sql)
	if err != nil {
		return answered(err), err
	}
	for count := 1; rows.Next(); count++ {
		if count == maxRows {
			cancel()
			rows.Close()
			return false, nil
		}
	}
	return answered(rows.Err()), rows.Err()
}

// answered reports whether the server itself ended the query.
func answered(err error) bool {
	var pgErr *pgconn.PgError
	return err == nil || errors.As(err, &pgErr)
}

// coordinatorDown reports whether a run failed because no coordinator accepts
// connections. An error such as "too many clients" is an answer.
func coordinatorDown(err error) bool {
	var failed connectError
	if !errors.As(err, &failed) {
		return false
	}
	var pgErr *pgconn.PgError
	return !errors.As(err, &pgErr) || strings.HasPrefix(pgErr.Code, "57P") // starting up or shutting down
}

// errorText says why a run failed. It has no address and no user name, which
// the text of a connection error starts with.
func errorText(err error, probe Probe) string {
	var failed connectError
	var pgErr *pgconn.PgError
	connecting := errors.As(err, &failed)
	noAnswer := errors.Is(err, context.DeadlineExceeded)
	if errors.As(err, &pgErr) {
		noAnswer = pgErr.Code == "57014" // cancelled by statement_timeout
	}
	var text string
	switch {
	case noAnswer && connecting && probe.ID != ConnectID:
		return fmt.Sprintf("Cannot connect: no answer within %d seconds", int(connectTimeout.Seconds()))
	case noAnswer:
		return fmt.Sprintf("No answer within %d seconds", probe.TimeoutSeconds)
	case pgErr != nil:
		text = fmt.Sprintf("%s (SQLSTATE %s)", pgErr.Message, pgErr.Code)
	default:
		cause := err
		for next := errors.Unwrap(cause); next != nil; next = errors.Unwrap(cause) {
			cause = next
		}
		text = cause.Error()
	}
	if connecting {
		text = "Cannot connect: " + text
	}
	text = strings.ToValidUTF8(text, "")
	if utf8.RuneCountInString(text) > maxErrorRunes {
		text = string([]rune(text)[:maxErrorRunes]) + "…"
	}
	return text
}
