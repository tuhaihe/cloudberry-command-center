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
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

func collectorWithSegments(t *testing.T) (*ClusterCollector, *BackgroundStorage) {
	t.Helper()
	storage.SegmentConfigLock.Lock()
	old := storage.SegmentMap
	storage.SegmentMap = make(map[storage.SegmentKey]*storage.SegmentConfig)
	storage.SegmentConfigLock.Unlock()
	t.Cleanup(func() {
		storage.SegmentConfigLock.Lock()
		storage.SegmentMap = old
		storage.SegmentConfigLock.Unlock()
	})
	storage.SetHostnameForSegindex(0, "sdw1")
	storage.SetHostnameForSegindex(1, "sdw2")
	bs := &BackgroundStorage{
		l:             testLogger(),
		procfsStorage: storage.NewProcfsStorage(storage.WithRetentionWindow(30*time.Minute, 15*time.Second)),
	}
	return NewClusterCollector("c1", bs), bs
}

func expectMetrics(t *testing.T, c *ClusterCollector, expected string, names ...string) {
	t.Helper()
	require.NoError(t, testutil.CollectAndCompare(c, strings.NewReader(expected), names...))
}

func fullHostStat() *storage.HostStat {
	return &storage.HostStat{
		CPUUsage: 0.5, LoadAvg: &storage.HostLoadAvg{Avg1: 1, Avg5: 2, Avg15: 3},
		MemoryTotalBytes: 100, MemoryAvailableBytes: 40, SwapTotalBytes: 10,
		Counters: &storage.HostCounters{
			CPUUserSeconds: 5, CPUIdleSeconds: 20, NetRxBytes: 7, DiskWriteBytes: 9,
			SwapFreeBytes: 10, CommittedBytes: 60, CommitLimitBytes: 90,
		},
		Filesystems: []storage.HostFilesystem{
			{MountPoint: "/data", Device: "/dev/a", TotalBytes: 100, UsedBytes: 30, AvailableBytes: 65},
			{MountPoint: "/data", Device: "/dev/b", TotalBytes: 200},
		},
	}
}

func TestClusterCollector(t *testing.T) {
	c, bs := collectorWithSegments(t)
	assert.Zero(t, testutil.CollectAndCount(c), "nothing is exported before the first snapshot")

	oldAgent := &storage.HostStat{CPUUsage: 0.25}
	bs.procfsStorage.RegisterSnapshot(time.Now(), nil,
		storage.HostStatMap{"sdw1": fullHostStat(), "sdw2": oldAgent},
		storage.MetricValues{storage.MetricQueued: 4, storage.MetricSessions: 6}, 2, 2)
	running, queueing, cpu, memory := int64(3), int64(0), 12.5, 2.0
	bs.resourceGroups.Store(&MetricsSample{Time: time.Now(), ResourceGroups: []gp.ResourceGroupSample{
		{GroupName: "etl", NumRunning: &running, NumQueueing: &queueing},
		{GroupName: "etl", Hostname: "sdw1", CPUUsage: &cpu, MemoryUsageMB: &memory},
	}})

	expectMetrics(t, c, `
# HELP cloudberry_cluster_queries Active queries of client sessions by state: running, queued (waiting for a resource group or queue) or blocked (waiting for a lock).
# TYPE cloudberry_cluster_queries gauge
cloudberry_cluster_queries{cluster="c1",state="queued"} 4
# HELP cloudberry_cluster_sessions Client sessions of the cluster.
# TYPE cloudberry_cluster_sessions gauge
cloudberry_cluster_sessions{cluster="c1"} 6
# HELP cloudberry_host_cpu_usage_ratio Busy CPU time of the host since the previous collection, from 0 to 1.
# TYPE cloudberry_host_cpu_usage_ratio gauge
cloudberry_host_cpu_usage_ratio{cluster="c1",host="sdw1"} 0.5
cloudberry_host_cpu_usage_ratio{cluster="c1",host="sdw2"} 0.25
# HELP cloudberry_host_filesystem_avail_bytes Space of the file system available to normal users.
# TYPE cloudberry_host_filesystem_avail_bytes gauge
cloudberry_host_filesystem_avail_bytes{cluster="c1",host="sdw1",mount_point="/data"} 65
# HELP cloudberry_host_memory_used_bytes Memory of the host that is not available for new processes.
# TYPE cloudberry_host_memory_used_bytes gauge
cloudberry_host_memory_used_bytes{cluster="c1",host="sdw1"} 60
# HELP cloudberry_host_network_receive_bytes_total Bytes received by the physical network interfaces of the host.
# TYPE cloudberry_host_network_receive_bytes_total counter
cloudberry_host_network_receive_bytes_total{cluster="c1",host="sdw1"} 7
# HELP cloudberry_resource_group_cpu_usage_ratio Share of the CPUs of the host used by the resource group, from 0 to 1.
# TYPE cloudberry_resource_group_cpu_usage_ratio gauge
cloudberry_resource_group_cpu_usage_ratio{cluster="c1",host="sdw1",resource_group="etl"} 0.125
# HELP cloudberry_resource_group_memory_used_bytes Memory of the host used by the resource group.
# TYPE cloudberry_resource_group_memory_used_bytes gauge
cloudberry_resource_group_memory_used_bytes{cluster="c1",host="sdw1",resource_group="etl"} 2.097152e+06
# HELP cloudberry_resource_group_queued_queries Queries waiting for a slot of the resource group.
# TYPE cloudberry_resource_group_queued_queries gauge
cloudberry_resource_group_queued_queries{cluster="c1",resource_group="etl"} 0
`, "cloudberry_cluster_queries", "cloudberry_cluster_sessions", "cloudberry_cluster_max_connections",
		"cloudberry_host_cpu_usage_ratio", "cloudberry_host_filesystem_avail_bytes",
		"cloudberry_host_memory_used_bytes", "cloudberry_host_network_receive_bytes_total",
		"cloudberry_resource_group_cpu_usage_ratio", "cloudberry_resource_group_memory_used_bytes",
		"cloudberry_resource_group_queued_queries")

	problems, err := testutil.CollectAndLint(c)
	require.NoError(t, err)
	assert.Empty(t, problems)
}

func TestClusterCollectorDropsOldValues(t *testing.T) {
	c, bs := collectorWithSegments(t)
	register := func(at time.Time, stats storage.HostStatMap) {
		bs.procfsStorage.RegisterSnapshot(at, nil, stats, storage.MetricValues{storage.MetricSessions: 6}, 2, 2)
	}
	hosts := func() int { return testutil.CollectAndCount(c, "cloudberry_host_cpu_usage_ratio") }

	register(time.Now().Add(-time.Minute), storage.HostStatMap{"sdw1": fullHostStat(), "sdw2": fullHostStat()})
	assert.Zero(t, testutil.CollectAndCount(c), "collection has stopped")
	register(time.Now().Add(-time.Second), storage.HostStatMap{"sdw1": fullHostStat(), "sdw2": fullHostStat()})
	assert.Equal(t, 2, hosts())
	register(time.Now(), storage.HostStatMap{"sdw1": fullHostStat()})
	assert.Equal(t, 1, hosts(), "the agent on sdw2 did not answer")
	assert.Equal(t, 1, testutil.CollectAndCount(c, "cloudberry_host_spill_bytes"))

	running := int64(1)
	bs.resourceGroups.Store(&MetricsSample{Time: time.Now().Add(-2 * time.Minute),
		ResourceGroups: []gp.ResourceGroupSample{{GroupName: "etl", NumRunning: &running}}})
	assert.Zero(t, testutil.CollectAndCount(c, "cloudberry_resource_group_running_queries"))
}

func TestClusterCollectorQueryValuesUnknown(t *testing.T) {
	c, bs := collectorWithSegments(t)
	noSpill := fullHostStat()
	noSpill.SpillUnknown = true
	bs.procfsStorage.RegisterSnapshot(time.Now(), []*pbc.GpPidProcInfo{{GpSegmentId: 0, SessId: 1, Pid: 1}},
		storage.HostStatMap{"sdw1": noSpill, "sdw2": fullHostStat()}, nil, 2, 1)
	expectMetrics(t, c, `
# HELP cloudberry_host_active_queries Queries with an active process on the host. One query counts on every host it runs on.
# TYPE cloudberry_host_active_queries gauge
cloudberry_host_active_queries{cluster="c1",host="sdw1"} 1
`, "cloudberry_host_active_queries", "cloudberry_host_spill_bytes")
}
