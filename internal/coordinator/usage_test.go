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

package coordinator

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"google.golang.org/protobuf/types/known/timestamppb"

	pbm "github.com/apache/cloudberry-command-center/api/proto/agent_coordinator"
	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

func TestQueryUsage(t *testing.T) {
	process := func(segindex int32, cpu float64) *pbm.SegmentMetrics {
		return &pbm.SegmentMetrics{
			SegmentKey: &pbc.SegmentKey{Segindex: segindex},
			SegmentMetrics: &pbc.GPMetrics{
				SystemStat: &pbc.SystemStat{UserTimeSeconds: cpu, KernelTimeSeconds: 1, ReadBytes: 10, WriteBytes: 20},
				Spill:      &pbc.SpillInfo{TotalBytes: 30},
			},
		}
	}
	end := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	query := func(status pbc.QueryStatus) *pbm.TotalQueryData {
		return &pbm.TotalQueryData{
			QueryStat: &pbm.QueryStat{QueryStatus: status,
				StartTime: timestamppb.New(end.Add(-1500 * time.Millisecond)), EndTime: timestamppb.New(end)},
			SegmentQueryMetrics: []*pbm.SegmentMetrics{process(-1, 5), process(0, 2), process(1, 3), {SegmentKey: &pbc.SegmentKey{Segindex: 2}}},
		}
	}

	usage := queryUsage(query(pbc.QueryStatus_QUERY_STATUS_ERROR), &storage.RunningQuery{Queued: 4 * time.Second})
	assert.Equal(t, uint64(1), usage.Statements)
	assert.Equal(t, 1.5, usage.RunSeconds)
	assert.Equal(t, 4.0, usage.QueueSeconds)
	assert.Equal(t, uint64(1), usage.Errors)
	assert.Zero(t, usage.Canceled)
	assert.Equal(t, 13.0, usage.CpuSeconds)
	assert.Equal(t, uint64(30), usage.ReadBytes)
	assert.Equal(t, uint64(60), usage.WriteBytes)
	assert.Equal(t, uint64(90), usage.SpillBytes)
	assert.Equal(t, uint64(1), queryUsage(query(pbc.QueryStatus_QUERY_STATUS_CANCELED), &storage.RunningQuery{}).Canceled)

	// The caller counts the statement, its time and its coordinator work.
	nested := queryUsage(query(pbc.QueryStatus_QUERY_STATUS_ERROR), &storage.RunningQuery{HasCaller: true})
	assert.Zero(t, nested.Statements+nested.Errors)
	assert.Zero(t, nested.RunSeconds)
	assert.Equal(t, 7.0, nested.CpuSeconds)
	assert.Equal(t, uint64(20), nested.ReadBytes)
}
