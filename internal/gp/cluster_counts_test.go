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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/storage"
)

func TestClusterCounts(t *testing.T) {
	sessions := NewSessionsStorage(zap.NewNop().Sugar(), nil, nil)
	assert.Empty(t, sessions.ClusterCounts(), "unknown before the first refresh")

	str := func(v string) *string { return &v }
	yes, blocker := true, 1
	require.NoError(t, sessions.RefreshSessionList([]*GpStatActivity{
		{SessID: 1, State: str("active")},
		{SessID: 2, State: str("idle")},
		{SessID: 3, State: str("active"), Waiting: &yes, WaitingReason: str("resgroup")},
		{SessID: 4, State: str("active"), Waiting: &yes, WaitingReason: str("replication")},
		{SessID: 5, State: str("active"), BlockedBySessID: &blocker},
		{SessID: -1, Pid: 9, BackendType: "walwriter"},
	}, true))
	assert.Equal(t, storage.MetricValues{
		storage.MetricSessions: 5,
		storage.MetricRunning:  1,
		storage.MetricQueued:   1,
		storage.MetricBlocked:  1,
	}, sessions.ClusterCounts())
}
