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
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/probes"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

// tableConn keeps one batch per INSERT and can fail one table.
type tableConn struct {
	batches   map[string]*fakeBatch
	failTable string
}

func (c *tableConn) PrepareBatch(_ context.Context, query string, _ ...driver.PrepareBatchOption) (driver.Batch, error) {
	if c.failTable != "" && strings.Contains(query, c.failTable) {
		return nil, errors.New("no such table")
	}
	batch := &fakeBatch{}
	c.batches[query] = batch
	return batch, nil
}

// row returns the only row of table as a map from column to value.
func (c *tableConn) rows(t *testing.T, table string) []map[string]any {
	t.Helper()
	for query, batch := range c.batches {
		if !strings.HasPrefix(query, "INSERT INTO db."+table+" (") {
			continue
		}
		assert.True(t, batch.sent)
		columns := strings.Split(strings.TrimSuffix(query[strings.Index(query, "(")+1:], ")"), ", ")
		result := make([]map[string]any, 0, len(batch.appended))
		for _, values := range batch.appended {
			require.Len(t, values, len(columns))
			row := make(map[string]any, len(columns))
			for i, column := range columns {
				row[column] = values[i]
			}
			result = append(result, row)
		}
		return result
	}
	return nil
}

func testMetricsSample() *MetricsSample {
	running, queueing, cpu := int64(3), int64(2), 12.5
	return &MetricsSample{
		ClusterID: "c1",
		Time:      time.Unix(1700000000, 0),
		Frame: &storage.MetricsTrendFrame{
			Cluster: storage.ClusterMetricPoint{Metrics: storage.MetricValues{storage.MetricQueued: 4}},
			Hosts: []storage.HostMetricPoint{{
				HostName: "sdw1", Segindex: []int32{-1, 0, 1},
				Metrics: storage.MetricValues{storage.MetricCPUIowait: 0.25, storage.MetricNetRx: 0},
			}},
		},
		Filesystems: []*storage.HostFilesystemInfo{{Hostname: "sdw1", Filesystems: []storage.HostFilesystem{
			{MountPoint: "/data0", Device: "/dev/sda", FSType: "xfs", TotalBytes: 10, UsedBytes: 4, AvailableBytes: 6},
		}}},
		ResourceGroups: []gp.ResourceGroupSample{
			{GroupName: "etl", NumRunning: &running, NumQueueing: &queueing},
			{GroupName: "etl", Hostname: "sdw1", CPUUsage: &cpu},
		},
	}
}

func TestStoreMetrics(t *testing.T) {
	conn := &tableConn{batches: map[string]*fakeBatch{}}
	writer := NewClickHouseWriters(testLogger(), conn, "db", nil)
	require.NoError(t, writer.StoreMetrics(context.Background(), testMetricsSample()))

	hosts := conn.rows(t, "host_metrics_part")
	require.Len(t, hosts, 1)
	assert.Equal(t, "sdw1", hosts[0]["hostname"])
	assert.Equal(t, uint32(2), hosts[0]["segment_count"])
	assert.Equal(t, 0.25, *hosts[0]["cpu_iowait"].(*float64))
	assert.Equal(t, 0.0, *hosts[0]["net_rx_bytes_per_sec"].(*float64), "a real 0 is stored")
	assert.Nil(t, hosts[0]["net_tx_bytes_per_sec"], "an unknown value is NULL")

	cluster := conn.rows(t, "cluster_metrics_part")
	require.Len(t, cluster, 1)
	assert.Equal(t, 4.0, *cluster[0]["queued_queries"].(*float64))
	assert.Nil(t, cluster[0]["max_connections"])

	filesystems := conn.rows(t, "host_filesystem_part")
	require.Len(t, filesystems, 1)
	assert.Equal(t, uint64(6), filesystems[0]["available_bytes"])

	groups := conn.rows(t, "resgroup_metrics_part")
	require.Len(t, groups, 2)
	assert.Equal(t, "", groups[0]["hostname"])
	assert.Equal(t, int64(2), *groups[0]["num_queueing"].(*int64))
	assert.Equal(t, 12.5, *groups[1]["cpu_usage"].(*float64))
	assert.Nil(t, groups[1]["num_running"])
}

func TestStoreProbeResults(t *testing.T) {
	conn := &tableConn{batches: map[string]*fakeBatch{}}
	writer := NewClickHouseWriters(testLogger(), conn, "db", nil)
	at := time.Unix(1700000000, 0)
	require.NoError(t, writer.StoreMetrics(context.Background(), &MetricsSample{ClusterID: "c1", Time: at, Probes: []probes.Result{
		{ProbeID: "probe-1", ProbeName: "Orders", Time: at, Status: probes.StatusFailed, Error: "No answer"},
	}}))
	rows := conn.rows(t, "probe_results_part")
	require.Len(t, rows, 1)
	assert.Equal(t, "probe-1", rows[0]["probe_id"])
	assert.Equal(t, at.UTC(), rows[0]["collect_time"])
	assert.Nil(t, rows[0]["elapsed_ms"], "no answer is not 0 ms")
	assert.Equal(t, "No answer", rows[0]["error"])
}

func TestStoreMetricsOneTableFails(t *testing.T) {
	conn := &tableConn{batches: map[string]*fakeBatch{}, failTable: "host_metrics_part"}
	writer := NewClickHouseWriters(testLogger(), conn, "db", nil)
	require.Error(t, writer.StoreMetrics(context.Background(), testMetricsSample()))
	assert.Len(t, conn.rows(t, "cluster_metrics_part"), 1)
}

// stuckMetricsWriter behaves like a ClickHouse server that never answers.
type stuckMetricsWriter struct{ calls atomic.Int32 }

func (w *stuckMetricsWriter) StoreMetrics(ctx context.Context, _ *MetricsSample) error {
	w.calls.Add(1)
	<-ctx.Done()
	return ctx.Err()
}

func TestMetricsArchiverNeverBlocksCollection(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	writer := &stuckMetricsWriter{}
	archiver := newMetricsArchiver(testLogger(), "clickhouse", writer, time.Hour)
	go archiver.run(ctx)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 10*metricsQueueSize; i++ {
			archiver.enqueue(&MetricsSample{})
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("enqueue blocked on a stuck writer")
	}
	// The writer may take one sample after the last enqueue.
	assert.GreaterOrEqual(t, len(archiver.queue), metricsQueueSize-1)
}

func TestMetricsArchiverContinuesAfterTimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	writer := &stuckMetricsWriter{}
	archiver := newMetricsArchiver(testLogger(), "clickhouse", writer, 5*time.Millisecond)
	go archiver.run(ctx)
	archiver.enqueue(&MetricsSample{})
	archiver.enqueue(&MetricsSample{})
	require.Eventually(t, func() bool { return writer.calls.Load() == 2 }, 5*time.Second, 5*time.Millisecond)
}

func TestArchiveSnapshotFilesystemInterval(t *testing.T) {
	ps := storage.NewProcfsStorage()
	bs := NewBackgroundStorage(testLogger(), nil, nil, nil, ps, nil, nil)
	start := time.Now()
	ps.RegisterProcfsStatWithHostStat(start, nil, storage.HostStatMap{
		"sdw1": {Filesystems: []storage.HostFilesystem{{MountPoint: "/"}}},
	}, 1, 1)
	assert.Zero(t, bs.archiveSnapshot(start, time.Time{}), "nothing to do without a metrics writer")

	archiver := newMetricsArchiver(testLogger(), "clickhouse", &stuckMetricsWriter{}, time.Second)
	bs.metricsArchivers = []*metricsArchiver{archiver}
	last := bs.archiveSnapshot(start, time.Time{})
	assert.Equal(t, start, last)
	assert.Len(t, (<-archiver.queue).Filesystems, 1)

	last = bs.archiveSnapshot(start.Add(time.Minute), last)
	assert.Equal(t, start, last)
	assert.Empty(t, (<-archiver.queue).Filesystems)

	last = bs.archiveSnapshot(start.Add(5*time.Minute), last)
	assert.Equal(t, start.Add(5*time.Minute), last)
	assert.Len(t, (<-archiver.queue).Filesystems, 1)
}

func TestFileWritersKeepNoMetrics(t *testing.T) {
	bs := NewBackgroundStorage(testLogger(), nil, nil, nil, nil, nil, nil)
	bs.launchMetricsArchivers(context.Background(), []namedWriter{{name: "file", writer: &FileWriters{}}}, time.Second)
	assert.Empty(t, bs.metricsArchivers)
}
