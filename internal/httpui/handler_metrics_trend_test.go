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

package httpui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/coordinator"
	ygrpc "github.com/apache/cloudberry-command-center/internal/grpc"
	"github.com/apache/cloudberry-command-center/internal/metricshistory"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

type fakeMetricsHistory struct {
	calls []metricshistory.Params
	err   error
}

func (f *fakeMetricsHistory) GetTrend(_ context.Context, p metricshistory.Params) (*metricshistory.Report, error) {
	f.calls = append(f.calls, p)
	if f.err != nil {
		return nil, f.err
	}
	return &metricshistory.Report{Frames: []*metricshistory.Frame{{Cluster: metricshistory.Point{
		Metrics: storage.MetricValues{storage.MetricLoad1: 2}, Max: storage.MetricValues{storage.MetricLoad1: 9},
	}}}, StepSeconds: 300}, nil
}

func (f *fakeMetricsHistory) GetGroupTrend(_ context.Context, group string, p metricshistory.Params) (*metricshistory.Report, error) {
	p.Host = group
	return f.GetTrend(context.Background(), p)
}

type trendResponse struct {
	Source      string  `json:"source"`
	StepSeconds float64 `json:"stepSeconds"`
	LongRange   struct {
		Available bool   `json:"available"`
		Reason    string `json:"reason"`
	} `json:"longRange"`
	Frames []struct {
		Cluster struct {
			Metrics map[string]float64 `json:"metrics"`
			Max     map[string]float64 `json:"max"`
		} `json:"cluster"`
		Hosts []struct {
			HostName string `json:"hostName"`
		} `json:"hosts"`
	} `json:"frames"`
}

func getTrend(t *testing.T, history metricsHistory, interval time.Duration, snapshots int, query url.Values) (int, trendResponse) {
	t.Helper()
	ps := storage.NewProcfsStorage(storage.WithRetentionWindow(30*time.Minute, interval))
	start := time.Now().Add(-time.Duration(snapshots) * interval)
	for i := 0; i < snapshots; i++ {
		ps.RegisterSnapshot(start.Add(time.Duration(i)*interval), nil, storage.HostStatMap{"sdw1": {CPUUsage: 0.5}, "sdw2": {}},
			storage.MetricValues{storage.MetricRunning: float64(i)}, 2, 2)
	}
	logger := zap.NewNop().Sugar()
	server := newTestServer()
	server.metricsHistory = history
	bs := coordinator.NewBackgroundStorage(logger, nil, nil, nil, ps, nil, nil)
	server.grpcServer = ygrpc.NewGetCoordinatorInfoServer("test", logger, 0, bs, time.Minute, false)
	recorder := httptest.NewRecorder()
	server.handleGetMetricsTrend(recorder, httptest.NewRequest(http.MethodGet, "/api/metrics/trends?"+query.Encode(), nil))
	var response trendResponse
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	return recorder.Code, response
}

func since(d time.Duration) string { return time.Now().Add(-d).Format(time.RFC3339Nano) }

func TestTrendLiveRangeNeverReadsClickHouse(t *testing.T) {
	history := &fakeMetricsHistory{err: errors.New("clickhouse is down")}
	for _, query := range []url.Values{{}, {"from": {since(30 * time.Minute)}}} {
		code, response := getTrend(t, history, 15*time.Second, 4, query)
		assert.Equal(t, http.StatusOK, code)
		assert.Equal(t, "memory", response.Source)
		assert.Equal(t, 15.0, response.StepSeconds)
		assert.True(t, response.LongRange.Available)
		require.Len(t, response.Frames, 4)
		assert.Equal(t, 3.0, response.Frames[3].Cluster.Metrics["runningQueries"])
		assert.Nil(t, response.Frames[3].Cluster.Max)
	}
	assert.Empty(t, history.calls)
}

func TestTrendLongRangeReadsClickHouse(t *testing.T) {
	history := &fakeMetricsHistory{}
	code, response := getTrend(t, history, 15*time.Second, 1, url.Values{
		"from": {since(24 * time.Hour)}, "step": {"600"}, "host": {"sdw1"}, "scope": {"segments"},
	})
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "clickhouse", response.Source)
	assert.Equal(t, 300.0, response.StepSeconds)
	assert.Equal(t, 9.0, response.Frames[0].Cluster.Max["load1"])
	require.Len(t, history.calls, 1)
	assert.Equal(t, "sdw1", history.calls[0].Host)
	assert.True(t, history.calls[0].SegmentsOnly)
	assert.Equal(t, 10*time.Minute, history.calls[0].Step)
	assert.False(t, history.calls[0].To.IsZero())

	code, _ = getTrend(t, history, 15*time.Second, 1, url.Values{"from": {since(32 * 24 * time.Hour)}})
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Len(t, history.calls, 1)

	history.err = errors.New("boom")
	code, _ = getTrend(t, history, 15*time.Second, 1, url.Values{"from": {since(time.Hour)}})
	assert.Equal(t, http.StatusBadGateway, code)
}

func TestTrendWithoutClickHouse(t *testing.T) {
	code, response := getTrend(t, nil, 15*time.Second, 3, url.Values{"from": {since(24 * time.Hour)}})
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "memory", response.Source)
	assert.Len(t, response.Frames, 3)
	assert.False(t, response.LongRange.Available)
	assert.Contains(t, response.LongRange.Reason, "ClickHouse")
}

func TestTrendLiveLimits(t *testing.T) {
	for segindex, host := range []string{"sdw1", "sdw2"} {
		storage.SetHostnameForSegindex(int32(segindex), host)
		t.Cleanup(func() {
			storage.SegmentConfigLock.Lock()
			delete(storage.SegmentMap, storage.SegmentKey{Segindex: int32(segindex)})
			storage.SegmentConfigLock.Unlock()
		})
	}
	_, response := getTrend(t, nil, time.Second, 1500, url.Values{"host": {"sdw1"}})
	assert.LessOrEqual(t, len(response.Frames), storage.MaxTrendPoints)
	assert.Equal(t, 15.0, response.StepSeconds)
	require.Len(t, response.Frames[0].Hosts, 1)
	assert.Equal(t, "sdw1", response.Frames[0].Hosts[0].HostName)
}

func TestTrendBadParameters(t *testing.T) {
	for _, query := range []url.Values{
		{"from": {"yesterday"}}, {"step": {"0"}}, {"step": {"1m"}}, {"scope": {"mirrors"}},
		{"from": {since(time.Minute)}, "to": {since(time.Hour)}},
	} {
		code, _ := getTrend(t, nil, 15*time.Second, 1, query)
		assert.Equal(t, http.StatusBadRequest, code, query.Encode())
	}
}
