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
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/apache/cloudberry-command-center/internal/storage"
)

// maxResourceGroupAge hides a resource group sample after three missed ones.
const maxResourceGroupAge = 3*resgroupSampleInterval + resgroupSampleInterval/2

// clusterGauges and hostGauges tie the trend metrics to their Prometheus gauges.
// The network, disk and CPU rates of the trends are missing here: Prometheus
// gets the counters behind them.
var clusterGauges = []gaugeDef{
	{storage.MetricSessions, "cloudberry_cluster_sessions", "Client sessions of the cluster."},
	{storage.MetricMaxSessions, "cloudberry_cluster_max_connections", "Value of max_connections on the coordinator."},
}

var hostGauges = []gaugeDef{
	{storage.MetricCPUUsage, "cloudberry_host_cpu_usage_ratio", "Busy CPU time of the host since the previous collection, from 0 to 1."},
	{storage.MetricLoad1, "cloudberry_host_load1", "Load average of the host over 1 minute."},
	{storage.MetricLoad5, "cloudberry_host_load5", "Load average of the host over 5 minutes."},
	{storage.MetricLoad15, "cloudberry_host_load15", "Load average of the host over 15 minutes."},
	{storage.MetricMemoryUsed, "cloudberry_host_memory_used_bytes", "Memory of the host that is not available for new processes."},
	{storage.MetricMemoryTotal, "cloudberry_host_memory_size_bytes", "Memory size of the host."},
	{storage.MetricSwapUsed, "cloudberry_host_swap_used_bytes", "Used swap space of the host."},
	{storage.MetricSwapTotal, "cloudberry_host_swap_size_bytes", "Swap size of the host."},
	{storage.MetricCommitted, "cloudberry_host_memory_committed_bytes", "Memory the kernel has promised to processes (Committed_AS)."},
	{storage.MetricCommitLimit, "cloudberry_host_memory_commit_limit_bytes", "Limit of committed memory (CommitLimit)."},
	{storage.MetricQueryRead, "cloudberry_host_query_read_bytes_per_second", "Disk reads of database processes since the previous collection."},
	{storage.MetricQueryWrite, "cloudberry_host_query_written_bytes_per_second", "Disk writes of database processes since the previous collection."},
	{storage.MetricQueryMemory, "cloudberry_host_query_memory_bytes", "Resident memory of the database session processes on the host."},
	{storage.MetricSpill, "cloudberry_host_spill_bytes", "Size of the spill files of running queries on the host."},
	{storage.MetricHostQueries, "cloudberry_host_active_queries", "Queries with an active process on the host. One query counts on every host it runs on."},
}

type gaugeDef struct{ metric, name, help string }

type gauge struct {
	metric string
	desc   *prometheus.Desc
}

// ClusterCollector exports the newest in-memory snapshot. A scrape does not
// query the database or the segment hosts. A value that is not known is absent.
type ClusterCollector struct {
	storage *BackgroundStorage

	clusterGauges, hostGauges []gauge

	queries                             *prometheus.Desc
	cpuSeconds                          *prometheus.Desc
	netReceive, netTransmit             *prometheus.Desc
	diskRead, diskWritten               *prometheus.Desc
	fsSize, fsUsed, fsAvailable         *prometheus.Desc
	groupRunning, groupQueued           *prometheus.Desc
	groupCPUUsageRatio, groupMemoryUsed *prometheus.Desc
}

func NewClusterCollector(clusterID string, bs *BackgroundStorage) *ClusterCollector {
	desc := func(name, help string, labels ...string) *prometheus.Desc {
		return prometheus.NewDesc(name, help, labels, prometheus.Labels{"cluster": clusterID})
	}
	gauges := func(defs []gaugeDef, labels ...string) []gauge {
		result := make([]gauge, 0, len(defs))
		for _, def := range defs {
			result = append(result, gauge{def.metric, desc(def.name, def.help, labels...)})
		}
		return result
	}
	return &ClusterCollector{
		storage:       bs,
		clusterGauges: gauges(clusterGauges),
		hostGauges:    gauges(hostGauges, "host"),

		queries:     desc("cloudberry_cluster_queries", "Active queries of client sessions by state: running, queued (waiting for a resource group or queue) or blocked (waiting for a lock).", "state"),
		cpuSeconds:  desc("cloudberry_host_cpu_seconds_total", "CPU time of the host since boot, summed over all CPUs.", "host", "mode"),
		netReceive:  desc("cloudberry_host_network_receive_bytes_total", "Bytes received by the physical network interfaces of the host.", "host"),
		netTransmit: desc("cloudberry_host_network_transmit_bytes_total", "Bytes sent by the physical network interfaces of the host.", "host"),
		diskRead:    desc("cloudberry_host_disk_read_bytes_total", "Bytes read from the disks of the host.", "host"),
		diskWritten: desc("cloudberry_host_disk_written_bytes_total", "Bytes written to the disks of the host.", "host"),
		fsSize:      desc("cloudberry_host_filesystem_size_bytes", "Size of the file system.", "host", "mount_point"),
		fsUsed:      desc("cloudberry_host_filesystem_used_bytes", "Used space of the file system.", "host", "mount_point"),
		fsAvailable: desc("cloudberry_host_filesystem_avail_bytes", "Space of the file system available to normal users.", "host", "mount_point"),

		groupRunning:       desc("cloudberry_resource_group_running_queries", "Running queries of the resource group.", "resource_group"),
		groupQueued:        desc("cloudberry_resource_group_queued_queries", "Queries waiting for a slot of the resource group.", "resource_group"),
		groupCPUUsageRatio: desc("cloudberry_resource_group_cpu_usage_ratio", "Share of the CPUs of the host used by the resource group, from 0 to 1.", "resource_group", "host"),
		groupMemoryUsed:    desc("cloudberry_resource_group_memory_used_bytes", "Memory of the host used by the resource group.", "resource_group", "host"),
	}
}

// Describe sends nothing because the exported series depend on the snapshot.
func (c *ClusterCollector) Describe(chan<- *prometheus.Desc) {}

func (c *ClusterCollector) Collect(ch chan<- prometheus.Metric) {
	now := time.Now()
	counts, hosts, err := c.storage.procfsStorage.GetLiveMetrics(now)
	if err != nil {
		c.storage.l.Warnf("cannot export cluster metrics: %v", err)
	}
	sendGauges(ch, c.clusterGauges, counts)
	for _, state := range []struct{ metric, label string }{
		{storage.MetricRunning, "running"}, {storage.MetricQueued, "queued"}, {storage.MetricBlocked, "blocked"},
	} {
		if value, ok := counts[state.metric]; ok {
			sendGauge(ch, c.queries, value, state.label)
		}
	}
	for i := range hosts {
		host := &hosts[i]
		sendGauges(ch, c.hostGauges, host.Metrics, host.HostName)
		c.collectCounters(ch, host)
		c.collectFilesystems(ch, host)
	}
	c.collectResourceGroups(ch, now)
}

// collectCounters sends the counters since boot. Counters that are all 0 could
// not be read by the agent.
func (c *ClusterCollector) collectCounters(ch chan<- prometheus.Metric, host *storage.LiveHost) {
	counters := host.Stat.Counters
	if counters == nil {
		return
	}
	if counters.CPUIdleSeconds > 0 {
		sendCounter(ch, c.cpuSeconds, counters.CPUUserSeconds, host.HostName, "user")
		sendCounter(ch, c.cpuSeconds, counters.CPUSystemSeconds, host.HostName, "system")
		sendCounter(ch, c.cpuSeconds, counters.CPUIowaitSeconds, host.HostName, "iowait")
		sendCounter(ch, c.cpuSeconds, counters.CPUIdleSeconds, host.HostName, "idle")
		sendCounter(ch, c.cpuSeconds, counters.CPUStealSeconds, host.HostName, "steal")
	}
	if counters.NetRxBytes > 0 || counters.NetTxBytes > 0 {
		sendCounter(ch, c.netReceive, float64(counters.NetRxBytes), host.HostName)
		sendCounter(ch, c.netTransmit, float64(counters.NetTxBytes), host.HostName)
	}
	if counters.DiskReadBytes > 0 || counters.DiskWriteBytes > 0 {
		sendCounter(ch, c.diskRead, float64(counters.DiskReadBytes), host.HostName)
		sendCounter(ch, c.diskWritten, float64(counters.DiskWriteBytes), host.HostName)
	}
}

func (c *ClusterCollector) collectFilesystems(ch chan<- prometheus.Metric, host *storage.LiveHost) {
	// Two mounts on one mount point would be a duplicate series, which makes
	// the whole scrape fail.
	seen := make(map[string]bool, len(host.Stat.Filesystems))
	for i := range host.Stat.Filesystems {
		fs := &host.Stat.Filesystems[i]
		if seen[fs.MountPoint] {
			continue
		}
		seen[fs.MountPoint] = true
		sendGauge(ch, c.fsSize, float64(fs.TotalBytes), host.HostName, fs.MountPoint)
		sendGauge(ch, c.fsUsed, float64(fs.UsedBytes), host.HostName, fs.MountPoint)
		sendGauge(ch, c.fsAvailable, float64(fs.AvailableBytes), host.HostName, fs.MountPoint)
	}
}

func (c *ClusterCollector) collectResourceGroups(ch chan<- prometheus.Metric, now time.Time) {
	sample := c.storage.resourceGroups.Load()
	if sample == nil || now.Sub(sample.Time) > maxResourceGroupAge {
		return
	}
	for _, group := range sample.ResourceGroups {
		if group.NumRunning != nil {
			sendGauge(ch, c.groupRunning, float64(*group.NumRunning), group.GroupName)
		}
		if group.NumQueueing != nil {
			sendGauge(ch, c.groupQueued, float64(*group.NumQueueing), group.GroupName)
		}
		if group.CPUUsage != nil {
			sendGauge(ch, c.groupCPUUsageRatio, *group.CPUUsage/100, group.GroupName, group.Hostname)
		}
		if group.MemoryUsageMB != nil {
			sendGauge(ch, c.groupMemoryUsed, *group.MemoryUsageMB*(1<<20), group.GroupName, group.Hostname)
		}
	}
}

func sendGauges(ch chan<- prometheus.Metric, gauges []gauge, values storage.MetricValues, labels ...string) {
	for _, g := range gauges {
		if value, ok := values[g.metric]; ok {
			sendGauge(ch, g.desc, value, labels...)
		}
	}
}

func sendGauge(ch chan<- prometheus.Metric, desc *prometheus.Desc, value float64, labels ...string) {
	ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, value, labels...)
}

func sendCounter(ch chan<- prometheus.Metric, desc *prometheus.Desc, value float64, labels ...string) {
	ch <- prometheus.MustNewConstMetric(desc, prometheus.CounterValue, value, labels...)
}
