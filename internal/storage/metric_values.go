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
	"sort"
	"time"
)

// MetricValues maps a metric name to its value. A metric that is not known is
// missing; it is never reported as 0.
type MetricValues map[string]float64

// Metric names used in the trend API. CPU values are fractions from 0 to 1.
const (
	MetricCPUUsage     = "cpuUsage"
	MetricCPUUser      = "cpuUser"
	MetricCPUSystem    = "cpuSystem"
	MetricCPUIowait    = "cpuIowait"
	MetricCPUSteal     = "cpuSteal"
	MetricLoad1        = "load1"
	MetricLoad5        = "load5"
	MetricLoad15       = "load15"
	MetricMemoryUsed   = "memoryUsedBytes"
	MetricMemoryTotal  = "memoryTotalBytes"
	MetricSwapUsed     = "swapUsedBytes"
	MetricSwapTotal    = "swapTotalBytes"
	MetricCommitted    = "committedBytes"
	MetricCommitLimit  = "commitLimitBytes"
	MetricNetRx        = "netRxBytesPerSec"
	MetricNetTx        = "netTxBytesPerSec"
	MetricHostRead     = "hostReadBytesPerSec"
	MetricHostWrite    = "hostWriteBytesPerSec"
	MetricQueryRead    = "queryReadBytesPerSec"
	MetricQueryWrite   = "queryWriteBytesPerSec"
	MetricQueryMemory  = "queryMemoryBytes"
	MetricSpill        = "spillBytes"
	MetricHostQueries  = "activeQueries"
	MetricRunning      = "runningQueries"
	MetricQueued       = "queuedQueries"
	MetricBlocked      = "blockedQueries"
	MetricSessions     = "sessions"
	MetricMaxSessions  = "maxConnections"
	MaxTrendPoints     = 500
	hostMetricCapacity = 23
)

// MetricDef ties a metric to its column in the ClickHouse tables.
type MetricDef struct {
	Name   string
	Column string
	// Sum marks host metrics whose cluster value is the sum over all hosts.
	// The cluster value of the others is the average.
	Sum bool
	// HostOnly metrics have no cluster value.
	HostOnly bool
}

// HostMetrics lists the metrics of one host; the columns are in
// host_metrics_part.
var HostMetrics = []MetricDef{
	{Name: MetricCPUUsage, Column: "cpu_usage"},
	{Name: MetricCPUUser, Column: "cpu_user"},
	{Name: MetricCPUSystem, Column: "cpu_system"},
	{Name: MetricCPUIowait, Column: "cpu_iowait"},
	{Name: MetricCPUSteal, Column: "cpu_steal"},
	{Name: MetricLoad1, Column: "load1"},
	{Name: MetricLoad5, Column: "load5"},
	{Name: MetricLoad15, Column: "load15"},
	{Name: MetricMemoryUsed, Column: "memory_used_bytes", Sum: true},
	{Name: MetricMemoryTotal, Column: "memory_total_bytes", Sum: true},
	{Name: MetricSwapUsed, Column: "swap_used_bytes", Sum: true},
	{Name: MetricSwapTotal, Column: "swap_total_bytes", Sum: true},
	{Name: MetricCommitted, Column: "committed_bytes", Sum: true},
	{Name: MetricCommitLimit, Column: "commit_limit_bytes", Sum: true},
	{Name: MetricNetRx, Column: "net_rx_bytes_per_sec", Sum: true},
	{Name: MetricNetTx, Column: "net_tx_bytes_per_sec", Sum: true},
	{Name: MetricHostRead, Column: "host_read_bytes_per_sec", Sum: true},
	{Name: MetricHostWrite, Column: "host_write_bytes_per_sec", Sum: true},
	{Name: MetricQueryRead, Column: "query_read_bytes_per_sec", Sum: true},
	{Name: MetricQueryWrite, Column: "query_write_bytes_per_sec", Sum: true},
	{Name: MetricQueryMemory, Column: "query_memory_bytes", Sum: true},
	{Name: MetricSpill, Column: "spill_bytes", Sum: true},
	// A query runs on many hosts, so the host counts cannot be added up.
	{Name: MetricHostQueries, Column: "active_queries", HostOnly: true},
}

// ClusterCounts lists the metrics in cluster_metrics_part.
var ClusterCounts = []MetricDef{
	{Name: MetricRunning, Column: "running_queries"},
	{Name: MetricQueued, Column: "queued_queries"},
	{Name: MetricBlocked, Column: "blocked_queries"},
	{Name: MetricSessions, Column: "sessions"},
	{Name: MetricMaxSessions, Column: "max_connections"},
}

// HasSegments reports whether the host runs at least one primary segment.
func (h *HostMetricPoint) HasSegments() bool {
	for _, segindex := range h.Segindex {
		if segindex >= 0 {
			return true
		}
	}
	return false
}

// hostMetricValues collects the trend metrics of one host. ioSeconds is the
// time covered by the query I/O deltas, or 0 when they are not usable.
func hostMetricValues(stat *HostStat, info *HostRunningQueriesInfo, ioSeconds float64) MetricValues {
	values := make(MetricValues, hostMetricCapacity)
	if !info.ProcessesUnknown {
		values[MetricQueryMemory] = float64(maxInt64(0, info.MemoryUsage))
		values[MetricHostQueries] = float64(info.ActiveQueries)
		if stat == nil || !stat.SpillUnknown {
			values[MetricSpill] = float64(info.SpillBytes)
		}
		if ioSeconds > 0 && !info.IOUnknown && !info.IOBaselineMissing {
			values[MetricQueryRead] = float64(maxInt64(0, info.DiskReads)) / ioSeconds
			values[MetricQueryWrite] = float64(maxInt64(0, info.DiskWrites)) / ioSeconds
		}
	}
	if stat == nil {
		return values
	}
	values[MetricCPUUsage] = stat.CPUUsage
	if stat.LoadAvg != nil {
		values[MetricLoad1] = stat.LoadAvg.Avg1
		values[MetricLoad5] = stat.LoadAvg.Avg5
		values[MetricLoad15] = stat.LoadAvg.Avg15
	}
	if stat.MemoryTotalBytes > 0 {
		values[MetricMemoryTotal] = float64(stat.MemoryTotalBytes)
		if stat.MemoryAvailableBytes > 0 && stat.MemoryAvailableBytes <= stat.MemoryTotalBytes {
			values[MetricMemoryUsed] = float64(stat.MemoryTotalBytes - stat.MemoryAvailableBytes)
		}
	}
	if counters := stat.Counters; counters != nil {
		// A host without swap reports 0 of 0, which is a known value.
		if stat.MemoryTotalBytes > 0 && counters.SwapFreeBytes <= stat.SwapTotalBytes {
			values[MetricSwapTotal] = float64(stat.SwapTotalBytes)
			values[MetricSwapUsed] = float64(stat.SwapTotalBytes - counters.SwapFreeBytes)
		}
		if counters.CommitLimitBytes > 0 {
			values[MetricCommitted] = float64(counters.CommittedBytes)
			values[MetricCommitLimit] = float64(counters.CommitLimitBytes)
		}
	}
	for name, value := range stat.Rates {
		values[name] = value
	}
	return values
}

// clusterMetricValues combines the hosts of one frame with the cluster counts.
// A sum is missing when one host has no value: adding up the others would look
// like a drop in usage.
func clusterMetricValues(hosts []HostMetricPoint, counts MetricValues, segmentsOnly bool) MetricValues {
	result := make(MetricValues, len(HostMetrics)+len(counts))
	for _, def := range HostMetrics {
		if def.HostOnly {
			continue
		}
		sum, known, total := 0.0, 0, 0
		for i := range hosts {
			if segmentsOnly && !hosts[i].HasSegments() {
				continue
			}
			total++
			if value, ok := hosts[i].Metrics[def.Name]; ok {
				sum += value
				known++
			}
		}
		switch {
		case known == 0 || (def.Sum && known < total):
		case def.Sum:
			result[def.Name] = sum
		default:
			result[def.Name] = sum / float64(known)
		}
	}
	for name, value := range counts {
		result[name] = value
	}
	return result
}

// SelectScope narrows the cluster metrics to segment hosts and, when host is
// set, the host list to that host.
func (r *MetricsTrendReport) SelectScope(segmentsOnly bool, host string) {
	for _, frame := range r.Frames {
		if segmentsOnly {
			frame.Cluster.Metrics = clusterMetricValues(frame.Hosts, frame.counts, true)
		}
		if host == "" {
			continue
		}
		selected := make([]HostMetricPoint, 0, 1)
		for _, point := range frame.Hosts {
			if point.HostName == host {
				selected = append(selected, point)
			}
		}
		frame.Hosts = selected
	}
}

// Downsample merges the frames of each step into one frame with the average
// and the maximum of every metric. The other fields come from the last frame.
func (r *MetricsTrendReport) Downsample(step time.Duration) {
	if step <= 0 || len(r.Frames) == 0 {
		return
	}
	buckets := make(map[int64][]*MetricsTrendFrame)
	for _, frame := range r.Frames {
		start := frame.Time.Truncate(step).UnixNano()
		buckets[start] = append(buckets[start], frame)
	}
	frames := make([]*MetricsTrendFrame, 0, len(buckets))
	for start, bucket := range buckets {
		merged := *bucket[len(bucket)-1]
		merged.Time = time.Unix(0, start).UTC()
		cluster := make([]MetricValues, 0, len(bucket))
		byHost := make(map[string][]MetricValues)
		for _, frame := range bucket {
			cluster = append(cluster, frame.Cluster.Metrics)
			for i := range frame.Hosts {
				name := frame.Hosts[i].HostName
				byHost[name] = append(byHost[name], frame.Hosts[i].Metrics)
			}
		}
		merged.Cluster.Metrics, merged.Cluster.Max = averageAndMax(cluster)
		merged.Hosts = append([]HostMetricPoint(nil), merged.Hosts...)
		for i := range merged.Hosts {
			merged.Hosts[i].Metrics, merged.Hosts[i].Max = averageAndMax(byHost[merged.Hosts[i].HostName])
		}
		frames = append(frames, &merged)
	}
	sort.Slice(frames, func(i, j int) bool { return frames[i].Time.Before(frames[j].Time) })
	r.Frames = frames
	r.StepSeconds = step.Seconds()
}

func averageAndMax(samples []MetricValues) (average, maximum MetricValues) {
	average, maximum = make(MetricValues), make(MetricValues)
	counts := make(map[string]int)
	for _, sample := range samples {
		for name, value := range sample {
			average[name] += value
			if counts[name] == 0 || value > maximum[name] {
				maximum[name] = value
			}
			counts[name]++
		}
	}
	for name, count := range counts {
		average[name] /= float64(count)
	}
	return average, maximum
}
