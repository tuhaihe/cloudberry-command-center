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

	"github.com/apache/cloudberry-command-center/internal/storage"
)

func TestClusterCounts(t *testing.T) {
	assert.Empty(t, ClusterCounts(nil), "unknown without a list")

	str := func(v string) *string { return &v }
	blocker := 1
	assert.Equal(t, storage.MetricValues{
		storage.MetricSessions: 7,
		storage.MetricRunning:  2,
		storage.MetricQueued:   2,
		storage.MetricBlocked:  2,
	}, ClusterCounts([]*GpStatActivity{
		nil,
		{SessID: 1, State: str("active"), BackendType: "client backend"},
		{SessID: 2, State: str("idle in transaction")},
		{SessID: 3, State: str("active"), WaitingReason: str("resgroup")},
		{SessID: 4, State: str("active"), WaitingReason: str("replication")},
		{SessID: 5, State: str("active"), BlockedBySessID: &blocker},
		{SessID: 6, State: str("active"), WaitingReason: str("lock")},
		{SessID: 7, State: str("active"), WaitingReason: str("resqueue")},
		{SessID: 8, State: str("active"), BackendType: "walsender"},
		{SessID: -1, BackendType: "walwriter"},
	}))
}
