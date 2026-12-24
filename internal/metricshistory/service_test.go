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

package metricshistory

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

type fakeConn struct {
	queries []string
	args    [][]any
	answer  func(query string) ([]bucketRow, error)
}

func (c *fakeConn) Select(_ context.Context, dest any, query string, args ...any) error {
	c.queries = append(c.queries, query)
	c.args = append(c.args, args)
	rows, err := c.answer(query)
	if err == nil {
		*dest.(*[]bucketRow) = rows
	}
	return err
}

func TestNewServiceNeedsClickHouseTarget(t *testing.T) {
	assert.Nil(t, NewService(nil))
	cfg := &config.Config{Writers: &config.WriterConfig{Targets: []config.WriterTarget{
		{Type: "file", Enabled: true}, {Type: "clickhouse"},
	}}}
	assert.Nil(t, NewService(cfg))
	cfg.Writers.Targets[1].Enabled = true
	cfg.ProcfsRefreshInterval = 15 * time.Second
	service := NewService(cfg)
	require.NotNil(t, service)
	assert.Equal(t, 30*time.Second, service.minStep)
}

func TestPickStep(t *testing.T) {
	for _, tc := range []struct{ length, minimum, requested, want time.Duration }{
		{time.Hour, 30 * time.Second, 0, 30 * time.Second},
		{6 * time.Hour, 30 * time.Second, 0, time.Minute},
		{24 * time.Hour, 30 * time.Second, 0, 5 * time.Minute},
		{7 * 24 * time.Hour, 30 * time.Second, 0, 30 * time.Minute},
		{30 * 24 * time.Hour, 30 * time.Second, 0, 2 * time.Hour},
		{time.Hour, 30 * time.Second, 10 * time.Minute, 10 * time.Minute},
		{30 * 24 * time.Hour, 30 * time.Second, 15 * time.Second, 2 * time.Hour},
		{MaxRange, 5 * time.Hour, 0, 5 * time.Hour},
	} {
		got := PickStep(tc.length, tc.minimum, tc.requested)
		assert.Equal(t, tc.want, got, "%+v", tc)
		assert.LessOrEqual(t, int(tc.length/got)+1, storage.MaxTrendPoints)
	}
}

func TestQueryTrend(t *testing.T) {
	value := func(v float64) *float64 { return &v }
	row := func(bucket int64, n int, average, maximum *float64) bucketRow {
		r := bucketRow{Bucket: bucket, Average: make([]*float64, n), Maximum: make([]*float64, n)}
		r.Average[0], r.Maximum[0] = average, maximum
		return r
	}
	from := time.Unix(1700000010, 0)
	c := &fakeConn{answer: func(query string) ([]bucketRow, error) {
		switch {
		case strings.Contains(query, "cluster_metrics_part"):
			return []bucketRow{row(1699999980, len(storage.ClusterCounts), value(2), value(7))}, nil
		case strings.Contains(query, "hostname = ?"):
			return []bucketRow{row(1700000100, len(storage.HostMetrics), value(0.4), value(0.9))}, nil
		default:
			return []bucketRow{
				row(1699999980, len(clusterDefs()), value(0.5), value(0.8)),
				row(1700000100, len(clusterDefs()), nil, nil),
			}, nil
		}
	}}
	report, err := queryTrend(context.Background(), c, "db", "_part", "c1", Params{
		From: from, To: from.Add(5 * time.Minute), Step: time.Minute, Host: "sdw1", SegmentsOnly: true,
	})
	require.NoError(t, err)
	require.Len(t, report.Frames, 2, "a step without samples has no frame")
	assert.Equal(t, 60.0, report.StepSeconds)

	first := report.Frames[0]
	assert.Equal(t, time.Unix(1699999980, 0).UTC(), first.Time)
	assert.Equal(t, storage.MetricValues{storage.MetricCPUUsage: 0.5, storage.MetricRunning: 2}, first.Cluster.Metrics)
	assert.Equal(t, storage.MetricValues{storage.MetricCPUUsage: 0.8, storage.MetricRunning: 7}, first.Cluster.Max)
	assert.Empty(t, first.Hosts)
	second := report.Frames[1]
	assert.Empty(t, second.Cluster.Metrics, "NULL is not reported as 0")
	require.Len(t, second.Hosts, 1)
	assert.Equal(t, 0.4, second.Hosts[0].Metrics[storage.MetricCPUUsage])

	require.Len(t, c.queries, 3)
	assert.Contains(t, c.queries[0], "segment_count > 0")
	assert.Contains(t, c.queries[0], "if(count(net_rx_bytes_per_sec) = count(), sum(net_rx_bytes_per_sec), NULL)")
	assert.NotContains(t, c.queries[0], "active_queries")
	assert.Equal(t, []any{"c1", from, from.Add(5 * time.Minute), "sdw1"}, c.args[2])
}

func TestQueryGroupTrend(t *testing.T) {
	value := func(v float64) *float64 { return &v }
	c := &fakeConn{answer: func(query string) ([]bucketRow, error) {
		if strings.Contains(query, "hostname = ''") {
			return []bucketRow{{Bucket: 1699999980, Average: []*float64{value(2), value(3)}, Maximum: []*float64{value(2), value(5)}}}, nil
		}
		return []bucketRow{{Bucket: 1699999980, Average: []*float64{value(0.4), nil}, Maximum: []*float64{value(0.7), nil}}}, nil
	}}
	from := time.Unix(1700000010, 0)
	report, err := queryGroupTrend(context.Background(), c, "db.resgroup_metrics_part", "c1", "etl", Params{
		From: from, To: from.Add(5 * time.Minute), Step: time.Minute,
	})
	require.NoError(t, err)
	require.Len(t, report.Frames, 1)
	point := report.Frames[0].Cluster
	assert.Equal(t, storage.MetricValues{storage.MetricRunning: 2, storage.MetricQueued: 3, storage.MetricCPUUsage: 0.4}, point.Metrics)
	assert.Equal(t, storage.MetricValues{storage.MetricRunning: 2, storage.MetricQueued: 5, storage.MetricCPUUsage: 0.7}, point.Max)
	require.Len(t, c.queries, 2)
	for i, query := range c.queries {
		assert.Contains(t, query, "db.resgroup_metrics_part")
		assert.Equal(t, []any{"c1", from, from.Add(5 * time.Minute), "etl"}, c.args[i])
	}
}

func TestQueryTrendError(t *testing.T) {
	down := errors.New("connection refused")
	c := &fakeConn{answer: func(string) ([]bucketRow, error) { return nil, down }}
	_, err := queryTrend(context.Background(), c, "db", "_part", "c1", Params{Step: time.Minute})
	assert.ErrorIs(t, err, down)
}
