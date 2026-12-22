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
	"time"
)

// connectionUsageTimeout bounds GetConnectionUsage.
const connectionUsageTimeout = 3 * time.Second

// connectionUsageQ counts client backends only: background processes and WAL
// senders do not use max_connections slots. Greenplum 6 has no backend_type
// column; reading it through JSON gives NULL there instead of an error.
const connectionUsageQ = `
SELECT
  (SELECT count(*) FROM pg_stat_activity a
    WHERE coalesce(row_to_json(a)->>'backend_type', 'client backend') = 'client backend') AS clients,
  current_setting('max_connections')::bigint AS maxconnections,
  current_setting('superuser_reserved_connections')::bigint AS reserved`

// ConnectionUsage is the use of connection slots on the coordinator.
type ConnectionUsage struct {
	Clients        int64
	MaxConnections int64
	Reserved       int64
}

// GetConnectionUsage reads the connection use of the coordinator, uncached.
func GetConnectionUsage(ctx context.Context) (ConnectionUsage, error) {
	currentDB, err := currentGPConnection()
	if err != nil {
		return ConnectionUsage{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, connectionUsageTimeout)
	defer cancel()
	var rows []ConnectionUsage
	if err = currentDB.ExecQueryNoRetry(ctx, connectionUsageQ, &rows); err != nil {
		return ConnectionUsage{}, err
	}
	if len(rows) != 1 {
		return ConnectionUsage{}, errors.New("connection usage query returned no row")
	}
	return rows[0], nil
}
