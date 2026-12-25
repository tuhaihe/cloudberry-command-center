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

package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v4"

	"github.com/apache/cloudberry-command-center/internal/config"
)

// DefaultConnectTimeout bounds each connection attempt to one coordinator
// address when the caller does not set its own ConnConfig.ConnectTimeout.
const DefaultConnectTimeout = 5 * time.Second

// preferredAddrs remembers, per configured address list, the address that
// last accepted a connection. After a standby promotion the dead coordinator
// is then not retried first on every login.
var preferredAddrs sync.Map // key: joined address list, value: string

// ConnectCoordinator opens a connection to the first reachable coordinator in
// pg.Addrs, the same address list the monitoring connection fails over
// across. configure, when set, adjusts the connection config (user, password,
// database, runtime parameters) before each attempt.
//
// Errors that would repeat on every address — authentication failures and a
// missing database — are returned at once instead of trying the next address.
func ConnectCoordinator(ctx context.Context, pg config.PGConfig, configure func(*pgx.ConnConfig)) (*pgx.Conn, error) {
	if len(pg.Addrs) == 0 {
		return nil, errors.New("no coordinator address configured")
	}
	key := strings.Join(pg.Addrs, ",")
	var lastErr error
	for _, addr := range orderedAddrs(pg.Addrs, key) {
		dsn := config.ConnString(addr, pg.DB, pg.User, pg.Password, pg.SSLMode, pg.SSLRootCert, pg.StatementTimeout)
		connConfig, err := pgx.ParseConfig(dsn)
		if err != nil {
			return nil, fmt.Errorf("parse coordinator connection config: %w", err)
		}
		connConfig.ConnectTimeout = DefaultConnectTimeout
		if configure != nil {
			configure(connConfig)
		}
		conn, err := connectAddr(ctx, connConfig)
		if err == nil {
			preferredAddrs.Store(key, addr)
			return conn, nil
		}
		lastErr = err
		if !shouldTryNextAddr(err) || ctx.Err() != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

// connectAddr connects to one address. sslmode allow and prefer make a second
// attempt with or without TLS. pgx also makes it after a wrong SCRAM password,
// and then reports only the second error, such as "server refused TLS
// connection". Here a wrong password ends it, and an answer of the server is
// not hidden by a later error that is none.
func connectAddr(ctx context.Context, connConfig *pgx.ConnConfig) (*pgx.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, DefaultConnectTimeout)
	defer cancel()
	fallbacks := connConfig.Fallbacks
	connConfig.Fallbacks = nil
	conn, err := pgx.ConnectConfig(ctx, connConfig)
	for _, fallback := range fallbacks {
		if err == nil || !shouldTryNextTLS(err) {
			break
		}
		connConfig.Host, connConfig.Port, connConfig.TLSConfig = fallback.Host, fallback.Port, fallback.TLSConfig
		var next error
		conn, next = pgx.ConnectConfig(ctx, connConfig)
		if next == nil || sqlState(next) != "" || sqlState(err) == "" {
			err = next
		}
	}
	return conn, err
}

// shouldTryNextTLS reports whether the other TLS setting can help. 28000 also
// means that pg_hba.conf has no rule for a connection with this setting.
func shouldTryNextTLS(err error) bool {
	code := sqlState(err)
	return code != "28P01" && code != "3D000" && code != "42501"
}

func orderedAddrs(addrs []string, key string) []string {
	ordered := append([]string(nil), addrs...)
	preferred, ok := preferredAddrs.Load(key)
	if !ok {
		return ordered
	}
	for i, addr := range ordered {
		if addr == preferred && i > 0 {
			copy(ordered[1:i+1], ordered[:i])
			ordered[0] = addr
			break
		}
	}
	return ordered
}

// shouldTryNextAddr reports whether a connect error may be specific to this
// address (unreachable host, standby in recovery) rather than to the request.
func shouldTryNextAddr(err error) bool {
	code := sqlState(err)
	return code == "" || (!strings.HasPrefix(code, "28") && code != "3D000")
}

// IsAuthError reports whether err is a PostgreSQL authentication or
// authorization failure (SQLSTATE class 28), such as a wrong password.
func IsAuthError(err error) bool {
	return strings.HasPrefix(sqlState(err), "28")
}

// sqlState returns the SQLSTATE of a server error, or "" for anything else
// (network errors, timeouts).
func sqlState(err error) string {
	var stateErr interface{ SQLState() string }
	if errors.As(err, &stateErr) {
		return stateErr.SQLState()
	}
	return ""
}
