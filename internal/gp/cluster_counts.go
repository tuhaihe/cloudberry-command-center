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
	"strings"
	"sync"
	"time"

	"github.com/apache/cloudberry-command-center/internal/storage"
)

// ClusterCounts returns the session and query counts of the last session
// refresh. It is empty before the first refresh: the list always contains at
// least the connection of this service.
func (s *SessionsStorage) ClusterCounts() storage.MetricValues {
	var sessions, running, queued, blocked float64
	for _, session := range s.GetSessions() {
		session.SessionLock.RLock()
		info := session.SessionData.GpStatInfo
		session.SessionLock.RUnlock()
		if info == nil || isBackgroundSession(info) {
			continue
		}
		sessions++
		// The refresh replaces the state of a waiting session.
		switch strings.ToLower(emptyStrForNil(info.State)) {
		case "active":
			running++
		case "blocked":
			blocked++
		case "waiting":
			if reason := emptyStrForNil(info.WaitingReason); reason == "resgroup" || reason == "resqueue" {
				queued++
			}
		}
	}
	if sessions == 0 {
		return storage.MetricValues{}
	}
	return storage.MetricValues{
		storage.MetricSessions: sessions,
		storage.MetricRunning:  running,
		storage.MetricQueued:   queued,
		storage.MetricBlocked:  blocked,
	}
}

// max_connections changes only with a restart of the coordinator.
const maxConnectionsCacheTTL = 5 * time.Minute

var maxConnectionsCache struct {
	sync.Mutex
	value     int
	fetchedAt time.Time
}

// GetMaxConnections returns max_connections of the coordinator.
func GetMaxConnections(ctx context.Context) (int, error) {
	maxConnectionsCache.Lock()
	defer maxConnectionsCache.Unlock()
	if maxConnectionsCache.value > 0 && time.Since(maxConnectionsCache.fetchedAt) < maxConnectionsCacheTTL {
		return maxConnectionsCache.value, nil
	}
	if db == nil {
		return 0, fmt.Errorf("internal - DB not initialized")
	}
	var values []int
	if err := db.ExecQueryNoRetry(ctx, "SELECT current_setting('max_connections')::int", &values); err != nil {
		return 0, err
	}
	if len(values) != 1 {
		return 0, fmt.Errorf("unexpected max_connections query result")
	}
	maxConnectionsCache.value = values[0]
	maxConnectionsCache.fetchedAt = time.Now()
	return values[0], nil
}
