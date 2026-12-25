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

package grpc

import (
	"context"
	"testing"

	"github.com/prometheus/procfs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

func TestCPUUsage(t *testing.T) {
	assert.Equal(t, 0.0, cpuUsage(procfs.CPUStat{}))
	assert.Equal(t, 0.75, cpuUsage(procfs.CPUStat{User: 30, System: 45, Idle: 25}))
	assert.Equal(t, 0.5, cpuUsage(procfs.CPUStat{User: 25, System: 25, Idle: 40, Iowait: 10}))
}

func TestCPUUsageBetweenUsesDelta(t *testing.T) {
	// Since boot the host was mostly idle (10% busy), but during the last
	// interval it was 90% busy: the delta must report the recent value.
	prev := procfs.CPUStat{User: 1000, Idle: 9000}
	cur := procfs.CPUStat{User: 1090, Idle: 9010}
	assert.InDelta(t, 0.9, cpuUsageBetween(prev, cur), 1e-9)
	assert.InDelta(t, 0.1, cpuUsage(prev), 1e-9)
	// No elapsed ticks falls back to the cumulative value instead of NaN.
	assert.InDelta(t, cpuUsage(cur), cpuUsageBetween(cur, cur), 1e-9)
}

func TestCurrentCPUUsageKeepsPreviousSample(t *testing.T) {
	server := &GetQueryInfoServer{}
	first := procfs.CPUStat{User: 100, Idle: 900}
	assert.InDelta(t, 0.1, server.currentCPUUsage(first), 1e-9)
	second := procfs.CPUStat{User: 150, Idle: 950}
	assert.InDelta(t, 0.5, server.currentCPUUsage(second), 1e-9)
}

func TestCoordinatorKeepsItsQueriesWhenItPullsFromItself(t *testing.T) {
	for _, coordinator := range []bool{false, true} {
		queries := storage.NewRunningQueriesStorage()
		key := &storage.NodeKey{QKey: storage.QueryKey{Ssid: 1, Ccnt: 1}, SKey: storage.SegmentKey{Segindex: -1}}
		_, err := queries.StoreInfoInStorage(key, int32(pbc.QueryStatus_QUERY_STATUS_START), storage.MeasuredQueryTimes{}, &pbc.QueryInfo{QueryText: "select 1"}, nil, nil)
		require.NoError(t, err)
		server := &GetQueryInfoServer{Logger: zap.NewNop().Sugar(), MaxMessageSize: 1 << 20, RQStorage: queries, Coordinator: coordinator}
		response, err := server.GetMetricQueries(context.Background(), &pb.GetQueriesInfoReq{ClearSent: true})
		require.NoError(t, err)
		_, kept := queries.GetQuery(key.QKey)
		assert.Equal(t, coordinator, kept)
		assert.Equal(t, coordinator, len(response.QueriesData) == 0)
	}
}
