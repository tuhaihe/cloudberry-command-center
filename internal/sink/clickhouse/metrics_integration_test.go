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

//go:build integration

package clickhouse_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/coordinator"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/metricshistory"
	"github.com/apache/cloudberry-command-center/internal/sink/clickhouse"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

// TestClickHouseIntegrationMetrics writes samples with the coordinator writer
// and reads them back with the trend reader.
func TestClickHouseIntegrationMetrics(t *testing.T) {
	addr := os.Getenv("CLOUDBERRY_COMMAND_CENTER_CH_ADDR")
	if addr == "" {
		t.Skip("set CLOUDBERRY_COMMAND_CENTER_CH_ADDR (host:port) to run the ClickHouse integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	conn, err := clickhouse.NewClient(ctx, &config.ClickhouseConfig{
		Addrs: []string{addr}, Database: "default", User: "default",
		DialTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second,
	})
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	require.NoError(t, conn.Exec(ctx, "DROP DATABASE IF EXISTS cloudberry_command_center"))
	require.NoError(t, clickhouse.ApplyMigrations(ctx, conn, clickhouse.MigrateOptions{AgentVersion: "integration"}))

	writer := coordinator.NewClickHouseWriters(zap.NewNop().Sugar(), conn, "cloudberry_command_center", nil)
	start := time.Now().Add(-2 * time.Hour).Truncate(time.Minute)
	running, cpu := int64(2), 12.5
	for i := 0; i < 4; i++ {
		network := storage.MetricValues{storage.MetricNetRx: float64(100 * (i + 1)), storage.MetricCPUIowait: 0.2}
		partial := storage.MetricValues{storage.MetricNetRx: 50, storage.MetricCPUIowait: 0.4}
		if i == 3 {
			delete(partial, storage.MetricNetRx)
		}
		require.NoError(t, writer.StoreMetrics(ctx, &coordinator.MetricsSample{
			ClusterID: "c1", Time: start.Add(time.Duration(i) * 30 * time.Second),
			Frame: &storage.MetricsTrendFrame{
				Cluster: storage.ClusterMetricPoint{Metrics: storage.MetricValues{storage.MetricQueued: float64(i)}},
				Hosts: []storage.HostMetricPoint{
					{HostName: "cdw", Segindex: []int32{-1}, Metrics: network},
					{HostName: "sdw1", Segindex: []int32{0, 1}, Metrics: partial},
				},
			},
			Filesystems: []*storage.HostFilesystemInfo{{Hostname: "sdw1", Filesystems: []storage.HostFilesystem{
				{MountPoint: "/data0", Device: "/dev/sda", FSType: "xfs", TotalBytes: 10, UsedBytes: 4, AvailableBytes: 6},
			}}},
			ResourceGroups: []gp.ResourceGroupSample{
				{GroupName: "etl", NumRunning: &running, NumQueueing: &running},
				{GroupName: "etl", Hostname: "sdw1", CPUUsage: &cpu, MemoryUsageMB: &cpu},
			},
		}))
	}
	for table, want := range map[string]uint64{
		"host_metrics_part": 8, "cluster_metrics_part": 4, "host_filesystem_part": 4, "resgroup_metrics_part": 8,
	} {
		var got uint64
		require.NoError(t, conn.QueryRow(ctx, "SELECT count() FROM cloudberry_command_center."+table).Scan(&got))
		assert.Equal(t, want, got, table)
	}

	reader := metricshistory.NewService(&config.Config{
		ClusterID: "c1", ProcfsRefreshInterval: 15 * time.Second,
		Writers: &config.WriterConfig{Targets: []config.WriterTarget{{
			Type: "clickhouse", Enabled: true, Addrs: []string{addr}, User: "default",
			Database: "cloudberry_command_center",
		}}},
	})
	defer func() { _ = reader.Close() }()
	params := metricshistory.Params{From: start, To: start.Add(10 * time.Minute), Step: time.Minute, Host: "sdw1"}
	report, err := reader.GetTrend(ctx, params)
	require.NoError(t, err)
	require.Len(t, report.Frames, 2)
	first, second := report.Frames[0], report.Frames[1]
	assert.Equal(t, start.Unix(), first.Time.Unix())
	assert.InDelta(t, 200, first.Cluster.Metrics[storage.MetricNetRx], 1e-6)
	assert.InDelta(t, 250, first.Cluster.Max[storage.MetricNetRx], 1e-6)
	assert.InDelta(t, 0.3, first.Cluster.Metrics[storage.MetricCPUIowait], 1e-6)
	assert.InDelta(t, 0.5, first.Cluster.Metrics[storage.MetricQueued], 1e-6)
	assert.InDelta(t, 350, second.Cluster.Max[storage.MetricNetRx], 1e-6, "the sample with an unknown host is left out")
	assert.NotContains(t, first.Cluster.Metrics, storage.MetricNetTx, "NULL stays unknown")
	require.Len(t, first.Hosts, 1)
	assert.InDelta(t, 50, first.Hosts[0].Metrics[storage.MetricNetRx], 1e-6)

	params.SegmentsOnly = true
	report, err = reader.GetTrend(ctx, params)
	require.NoError(t, err)
	assert.InDelta(t, 50, report.Frames[0].Cluster.Metrics[storage.MetricNetRx], 1e-6)
}
