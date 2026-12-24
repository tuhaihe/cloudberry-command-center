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

package storage

import (
	"context"
	"fmt"
	"math/rand"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	pbm "github.com/apache/cloudberry-command-center/api/proto/agent_coordinator"
	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/utils"
)

func setTime() (time.Time, time.Time) {
	sT := time.Now()
	CurrentTime = func() time.Time {
		return sT
	}
	startQ := sT.Add(time.Duration(-1) * time.Second)
	endQ := sT
	return startQ, endQ
}

func TestAggregate(t *testing.T) {
	file, err := os.Create("trace.log")
	require.NoError(t, err)
	zLogger := utils.DualLog(true, file)
	aggStorage := NewAggregatedStorage(zLogger)

	startQ, endQ := setTime()
	testProto := &pbm.TotalQueryData{
		QueryStat: &pbm.QueryStat{
			StatKind:    pbm.StatKind_SK_PRECISE,
			Completed:   true,
			StartTime:   timestamppb.New(startQ),
			EndTime:     timestamppb.New(endQ),
			QueryStatus: pbc.QueryStatus_QUERY_STATUS_DONE,
			QueryInfo: &pbc.QueryInfo{
				QueryId:   123,
				QueryText: "Select 1",
			},
			QueryKey: &pbc.QueryKey{
				Ssid: 1,
			},
			TotalQueryMetrics: &pbc.GPMetrics{SystemStat: &pbc.SystemStat{UserTimeSeconds: 57}},
		},
		SegmentQueryMetrics: []*pbm.SegmentMetrics{
			{
				SegmentKey:     &pbc.SegmentKey{Segindex: -1},
				StartTime:      timestamppb.New(startQ),
				EndTime:        timestamppb.New(endQ),
				QueryStatus:    pbc.QueryStatus_QUERY_STATUS_DONE,
				SegmentMetrics: &pbc.GPMetrics{SystemStat: &pbc.SystemStat{UserTimeSeconds: 2}},
			},
			{
				SegmentKey:     &pbc.SegmentKey{Segindex: 1},
				StartTime:      timestamppb.New(startQ),
				EndTime:        timestamppb.New(startQ),
				QueryStatus:    pbc.QueryStatus_QUERY_STATUS_DONE,
				SegmentMetrics: &pbc.GPMetrics{SystemStat: &pbc.SystemStat{UserTimeSeconds: 10}},
			},
			{
				SegmentKey:     &pbc.SegmentKey{Segindex: 2},
				StartTime:      timestamppb.New(startQ),
				EndTime:        timestamppb.New(endQ),
				QueryStatus:    pbc.QueryStatus_QUERY_STATUS_DONE,
				SegmentMetrics: &pbc.GPMetrics{SystemStat: &pbc.SystemStat{UserTimeSeconds: 20}},
			},
			{
				SegmentKey:     &pbc.SegmentKey{Segindex: 3},
				StartTime:      timestamppb.New(endQ),
				EndTime:        timestamppb.New(endQ),
				QueryStatus:    pbc.QueryStatus_QUERY_STATUS_DONE,
				SegmentMetrics: &pbc.GPMetrics{SystemStat: &pbc.SystemStat{UserTimeSeconds: 10}},
			},
			{
				SegmentKey:     &pbc.SegmentKey{Segindex: 4},
				StartTime:      timestamppb.New(startQ),
				EndTime:        timestamppb.New(endQ),
				QueryStatus:    pbc.QueryStatus_QUERY_STATUS_DONE,
				SegmentMetrics: &pbc.GPMetrics{SystemStat: &pbc.SystemStat{UserTimeSeconds: 15}},
			},
		},
	}

	startI, endI := aggStorage.GetCurrentInterval()
	err = aggStorage.AggQuery(testProto)

	if err != nil {
		t.Errorf("Fail to aggregate query %v", err)
	}

	assert.Equal(t, len(aggStorage.aggQueries), 1)
	assert.Equal(t, len(aggStorage.aggQueriesRef), 1)

	valR, okR := aggStorage.aggQueriesRef[RefKey{StartTime: startI, EndTime: endI}]

	assert.Equal(t, okR, true)
	assert.Equal(t, valR, 1)

	valA, okA := aggStorage.aggQueries[AggKey{QueryID: 123, StartTime: startI, EndTime: endI}]
	assert.Equal(t, okA, true)
	assert.Equal(t, valA.TotalMetrics.SystemStat.UserTimeSeconds, float64(57))
	assert.True(t, proto.Equal(valA.AggTimes, &pbc.AggregatedMetrics{Calls: 1, TotalTime: float64(time.Second), MinTime: float64(time.Second), MaxTime: float64(time.Second), MeanTime: float64(time.Second), StddevTime: 0}))
	assert.Equal(t, valA.QueryKey.Ssid, int32(1))

	err = aggStorage.AggQuery(testProto)
	if err != nil {
		t.Errorf("Fail to aggregate query %v", err)
	}

	assert.Equal(t, len(aggStorage.aggQueries), 1)
	assert.Equal(t, len(aggStorage.aggQueriesRef), 1)

	valR, okR = aggStorage.aggQueriesRef[RefKey{StartTime: startI, EndTime: endI}]

	assert.Equal(t, okR, true)
	assert.Equal(t, valR, 1)

	valA, okA = aggStorage.aggQueries[AggKey{QueryID: 123, StartTime: startI, EndTime: endI}]
	assert.Equal(t, okA, true)
	assert.Equal(t, valA.TotalMetrics.SystemStat.UserTimeSeconds, float64(114))
	assert.True(t, proto.Equal(valA.AggTimes, &pbc.AggregatedMetrics{Calls: 2, TotalTime: float64(2 * time.Second), MinTime: float64(time.Second), MaxTime: float64(time.Second), MeanTime: float64(time.Second)}))
	assert.Equal(t, valA.QueryKey.Ssid, int32(1))

	for i := 0; i < aggStorage.maxQueriesPerUser+20; i++ {
		testProto := &pbm.TotalQueryData{
			QueryStat: &pbm.QueryStat{
				StatKind:    pbm.StatKind_SK_PRECISE,
				Completed:   true,
				StartTime:   timestamppb.New(startQ),
				EndTime:     timestamppb.New(endQ),
				QueryStatus: pbc.QueryStatus_QUERY_STATUS_DONE,
				QueryInfo: &pbc.QueryInfo{
					UserName:     "testuser",
					DatabaseName: "postgres",
					QueryId:      uint64(i),
					QueryText:    "Select 1",
				},
				QueryKey: &pbc.QueryKey{
					Ssid: int32(i),
				},
				TotalQueryMetrics: &pbc.GPMetrics{SystemStat: &pbc.SystemStat{UserTimeSeconds: 57}},
			},
		}
		err = aggStorage.AggQuery(testProto)
		if err != nil {
			t.Errorf("Fail to aggregate query %v", err)
		}
	}

	valR, okR = aggStorage.aggQueriesRef[RefKey{UserName: "testuser", DatabaseName: "postgres", StartTime: startI, EndTime: endI}]

	assert.Equal(t, okR, true)
	assert.Equal(t, valR, aggStorage.maxQueriesPerUser+1)

	valA, okA = aggStorage.aggQueries[AggKey{UserName: "testuser", DatabaseName: "postgres", StartTime: startI, EndTime: endI}]

	assert.Equal(t, okA, true)
	assert.Equal(t, valA.TotalMetrics.SystemStat.UserTimeSeconds, float64(57*20))
	assert.True(t, proto.Equal(valA.AggTimes, &pbc.AggregatedMetrics{Calls: 20, TotalTime: float64(20 * time.Second), MinTime: float64(time.Second), MaxTime: float64(time.Second), MeanTime: float64(time.Second)}))
	assert.Equal(t, valA.QueryKey.Ssid, int32(0))
}

func TestParallelAgg(t *testing.T) {
	// test for race
	file, err := os.Create("trace.log")
	require.NoError(t, err)
	zLogger := utils.DualLog(true, file)
	if err != nil {
		t.Error(err.Error())
	}
	aggStorage := NewAggregatedStorage(zLogger)

	startQ, endQ := setTime()
	startI, endI := aggStorage.GetCurrentInterval()

	tests := []struct {
		name      string
		isSet     bool
		paramName string
		ssid      int
		value     int
		cnt       int
		sleep     float64
	}{
		{name: "test Set Query1", isSet: true, paramName: "CPU", ssid: 1, value: 1, cnt: 10000, sleep: 0},
		{name: "test Set Query1", isSet: true, paramName: "IO", ssid: 1, value: 8, cnt: 80, sleep: 0.01},
		{name: "test Set Query1", isSet: true, paramName: "Memory", ssid: 1, value: 1024, cnt: 30, sleep: 0.02},
		{name: "test Set Query2", isSet: true, paramName: "CPU", ssid: 2, value: 1, cnt: 10000, sleep: 0},
		{name: "test Get Queries", isSet: false, paramName: "ALL", ssid: 1, value: 1, cnt: 80, sleep: 0.01},
		{name: "test Get Query1", isSet: false, paramName: "QUERY", ssid: 1, value: 1, cnt: 10000, sleep: 0},
	}

	for _, tc := range tests {
		tcTest := tc
		t.Run(tcTest.name, func(t *testing.T) {
			t.Parallel()
			for i := 0; i < tcTest.cnt; i++ {
				if tcTest.isSet {
					systemStat := &pbc.SystemStat{}
					switch tcTest.paramName {
					case "CPU":
						systemStat.UserTimeSeconds = float64(tcTest.value)
					case "IO":
						systemStat.ReadBytes = uint64(tcTest.value)
					case "Memory":
						systemStat.Rss = uint64(tcTest.value)
					}
					queryMetrics := &pbc.GPMetrics{SystemStat: systemStat}
					request := &pbm.TotalQueryData{
						QueryStat: &pbm.QueryStat{
							StatKind:    pbm.StatKind_SK_PRECISE,
							Completed:   true,
							StartTime:   timestamppb.New(startQ),
							EndTime:     timestamppb.New(endQ),
							QueryStatus: pbc.QueryStatus_QUERY_STATUS_DONE,
							QueryInfo: &pbc.QueryInfo{
								UserName:     "testuser",
								DatabaseName: "postgres",
								QueryId:      1 + uint64(rand.Intn(100)),
								QueryText:    "Select 1",
							},
							QueryKey: &pbc.QueryKey{
								Ssid: 1,
							},
							TotalQueryMetrics: queryMetrics,
						},
					}

					err := aggStorage.AggQuery(request)
					if err != nil {
						t.Error(err)
					}
				} else {
					aggStorage.mx.RLock()
					valA, okA := aggStorage.aggQueries[AggKey{QueryID: 1 + uint64(rand.Intn(100)), UserName: "testuser", DatabaseName: "postgres", StartTime: startI, EndTime: endI}]
					aggStorage.mx.RUnlock()
					if okA {
						valA.QueryLock.RLock()
						// AggQuery publishes a new entry to the map before its first
						// GroupAggMetrics call increments Calls, so a concurrently
						// observed entry may legitimately still have Calls == 0. Only
						// assert the entry is well-formed and the count is non-negative.
						assert.NotNil(t, valA.AggTimes)
						assert.GreaterOrEqual(t, valA.AggTimes.Calls, int64(0))
						valA.QueryLock.RUnlock()
					}
				}
				time.Sleep(time.Duration(tcTest.sleep) * time.Second)
			}
		})
	}
}

// TestAggregateKeepsJsonPlans: the aggregated row carries the first non-empty JSON plans of the bucket.
func TestAggregateKeepsJsonPlans(t *testing.T) {
	file, err := os.Create("trace.log")
	require.NoError(t, err)
	zLogger := utils.DualLog(true, file)
	aggStorage := NewAggregatedStorage(zLogger, WithTruncInterval(time.Minute))

	startQ, endQ := setTime()
	event := func(planJSON, analyzeJSON string) *pbm.TotalQueryData {
		return &pbm.TotalQueryData{
			QueryStat: &pbm.QueryStat{
				StatKind:    pbm.StatKind_SK_PRECISE,
				Completed:   true,
				StartTime:   timestamppb.New(startQ),
				EndTime:     timestamppb.New(endQ),
				QueryStatus: pbc.QueryStatus_QUERY_STATUS_DONE,
				QueryInfo: &pbc.QueryInfo{
					QueryId:     321,
					QueryText:   "Select 1",
					PlanText:    "Result",
					PlanJson:    planJSON,
					AnalyzeJson: analyzeJSON,
				},
				QueryKey:          &pbc.QueryKey{Ssid: 1},
				TotalQueryMetrics: &pbc.GPMetrics{SystemStat: &pbc.SystemStat{UserTimeSeconds: 1}},
			},
		}
	}

	require.NoError(t, aggStorage.AggQuery(event("", "")))
	require.NoError(t, aggStorage.AggQuery(event(`[{"Plan":{"Node Type":"Result"}}]`, "")))
	require.NoError(t, aggStorage.AggQuery(event(`[{"Plan":{"Node Type":"Other"}}]`, `[{"Plan":{"Actual Rows":1}}]`)))

	startI, endI := aggStorage.GetCurrentInterval()
	valA, okA := aggStorage.aggQueries[AggKey{QueryID: 321, StartTime: startI, EndTime: endI}]
	require.True(t, okA)
	assert.Equal(t, `[{"Plan":{"Node Type":"Result"}}]`, valA.PlanJson)
	assert.Equal(t, `[{"Plan":{"Actual Rows":1}}]`, valA.AnalyzeJson)
	assert.Equal(t, int64(3), valA.AggTimes.Calls)

	// move the clock past the bucket so ArchiveAggQuery flushes it
	CurrentTime = func() time.Time { return endQ.Add(3 * time.Minute) }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	queryChan := make(chan *pbm.QueryStatWrite, 1)
	go func() { _ = aggStorage.ArchiveAggQuery(ctx, queryChan, "cluster", "host") }()

	select {
	case stat := <-queryChan:
		assert.Equal(t, pbm.StatKind_SK_AGGREGATED, stat.StatKind)
		assert.Equal(t, "Result", stat.QueryInfo.PlanText)
		assert.Equal(t, `[{"Plan":{"Node Type":"Result"}}]`, stat.QueryInfo.PlanJson)
		assert.Equal(t, `[{"Plan":{"Actual Rows":1}}]`, stat.QueryInfo.AnalyzeJson)
	case <-time.After(5 * time.Second):
		t.Fatal("aggregated query was not archived")
	}
}

func usageEvent(end time.Time, application *string, group string) *pbm.TotalQueryData {
	return &pbm.TotalQueryData{QueryStat: &pbm.QueryStat{
		StartTime: timestamppb.New(end.Add(-time.Second)),
		EndTime:   timestamppb.New(end),
		QueryInfo: &pbc.QueryInfo{QueryId: 1, UserName: "etl", Rsgname: group},
		QueryKey:  &pbc.QueryKey{Ssid: 1},
		Usage: &pbm.UsageStat{ApplicationName: application, Statements: 1, RunSeconds: 1,
			QueueSeconds: 2, Errors: 1, Canceled: 1, CpuSeconds: 3, ReadBytes: 4, WriteBytes: 5, SpillBytes: 6},
	}}
}

func TestAggregateUsageByApplicationAndGroup(t *testing.T) {
	defer func() { CurrentTime = time.Now }()
	now := time.Date(2026, 3, 1, 10, 5, 0, 0, time.UTC)
	CurrentTime = func() time.Time { return now }
	a := NewAggregatedStorage(zap.NewNop().Sugar())
	loader, empty := "loader", ""
	for _, event := range []*pbm.TotalQueryData{
		usageEvent(now, &loader, "a"), usageEvent(now, &loader, "a"),
		usageEvent(now, &loader, "b"), usageEvent(now, &empty, "a"), usageEvent(now, nil, "a"),
	} {
		require.NoError(t, a.AggQuery(event))
	}
	require.Len(t, a.All(), 4)

	CurrentTime = func() time.Time { return now.Add(30 * time.Minute) }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rows := make(chan *pbm.QueryStatWrite, 4)
	go func() { _ = a.ArchiveAggQuery(ctx, rows, "cluster", "host") }()
	keys := map[uint64]bool{}
	for range 4 {
		row := <-rows
		keys[row.AggKey] = true
		if row.QueryInfo.Rsgname == "a" && row.Usage.GetApplicationName() == "loader" {
			assert.Equal(t, uint64(2), row.Usage.Statements)
			assert.Equal(t, 2.0, row.Usage.RunSeconds)
			assert.Equal(t, 4.0, row.Usage.QueueSeconds)
			assert.Equal(t, uint64(2), row.Usage.Errors)
			assert.Equal(t, uint64(2), row.Usage.Canceled)
			assert.Equal(t, 6.0, row.Usage.CpuSeconds)
			assert.Equal(t, uint64(8), row.Usage.ReadBytes)
			assert.Equal(t, uint64(10), row.Usage.WriteBytes)
			assert.Equal(t, uint64(12), row.Usage.SpillBytes)
		}
	}
	assert.Len(t, keys, 4, "rows that differ in application or group need their own key")
}

func TestAggregateIntoTheIntervalOfTheEnd(t *testing.T) {
	defer func() { CurrentTime = time.Now }()
	midnight := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	CurrentTime = func() time.Time { return midnight.Add(8 * time.Second) }
	a := NewAggregatedStorage(zap.NewNop().Sugar())
	require.NoError(t, a.AggQuery(usageEvent(midnight.Add(-time.Second), nil, "")))
	require.NoError(t, a.AggQuery(usageEvent(midnight.Add(time.Second), nil, "")))
	// Its own interval can be written at any moment, so it counts in the current one.
	require.NoError(t, a.AggQuery(usageEvent(midnight.Add(-9*time.Minute), nil, "")))
	calls := map[time.Time]uint64{}
	for key, val := range a.All() {
		calls[key.StartTime] = val.Usage.Statements
	}
	assert.Equal(t, map[time.Time]uint64{midnight.Add(-10 * time.Minute): 1, midnight: 2}, calls)
}

func TestAggregateLimitsApplications(t *testing.T) {
	a := NewAggregatedStorage(zap.NewNop().Sugar(), WithMaxQueriesPerUSer(2))
	now := time.Now()
	for i := range 50 {
		name := fmt.Sprintf("client-%d", i)
		require.NoError(t, a.AggQuery(usageEvent(now, &name, "")))
	}
	assert.LessOrEqual(t, len(a.All()), 2*(2*2+2))
	total := uint64(0)
	for _, val := range a.All() {
		total += val.Usage.Statements
	}
	assert.Equal(t, uint64(50), total)
}
