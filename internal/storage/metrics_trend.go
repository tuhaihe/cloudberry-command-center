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
	"fmt"
	"sort"
	"time"
)

type ClusterMetricPoint struct {
	CPUUsageAvg      float64 `json:"cpuUsageAvg"`
	CPUUsageMax      float64 `json:"cpuUsageMax"`
	MemoryUsedBytes  uint64  `json:"memoryUsedBytes"`
	MemoryTotalBytes uint64  `json:"memoryTotalBytes"`
	ActiveQueries    int     `json:"activeQueries"`
	SpillBytes       int64   `json:"spillBytes"`
	DiskReadBytes    int64   `json:"diskReadBytes"`
	DiskWriteBytes   int64   `json:"diskWriteBytes"`
	HostCount        int     `json:"hostCount"`
	// Metrics holds the trend series; Max is set when the frame covers
	// several samples.
	Metrics MetricValues `json:"metrics"`
	Max     MetricValues `json:"max,omitempty"`
}

type HostMetricPoint struct {
	HostName         string  `json:"hostName"`
	Segindex         []int32 `json:"segindex"`
	CPUUsage         float64 `json:"cpuUsage"`
	Avg5             float64 `json:"avg5"`
	MemoryUsage      int64   `json:"memoryUsage"`
	MemoryTotalBytes uint64  `json:"memoryTotalBytes"`
	// MemoryAvailableBytes is the host's MemAvailable; 0 when not reported.
	MemoryAvailableBytes uint64 `json:"memoryAvailableBytes"`
	ActiveQueries        int64  `json:"activeQueries"`
	ActiveSlices         int64  `json:"activeSlices"`
	SpillBytes           int64  `json:"spillBytes"`
	DiskReadBytes        int64  `json:"diskReadBytes"`
	DiskWriteBytes       int64  `json:"diskWriteBytes"`

	Metrics MetricValues `json:"metrics"`
	Max     MetricValues `json:"max,omitempty"`
}

type MetricsTrendFrame struct {
	Time    time.Time          `json:"time"`
	Cluster ClusterMetricPoint `json:"cluster"`
	Hosts   []HostMetricPoint  `json:"hosts"`

	counts MetricValues
}

type MetricsTrendReport struct {
	GeneratedAt time.Time            `json:"generatedAt"`
	From        time.Time            `json:"from"`
	To          time.Time            `json:"to"`
	Frames      []*MetricsTrendFrame `json:"frames"`
	HostNames   []string             `json:"hostNames"`
	StepSeconds float64              `json:"stepSeconds"`
}

// GetMetricsTrend builds short-window cluster and per-host series from the
// procfs ring. Disk counters are deltas from the previous retained snapshot.
func (p *ProcfsStorage) GetMetricsTrend(from, to time.Time) (*MetricsTrendReport, error) {
	if !from.IsZero() && !to.IsZero() && from.After(to) {
		return nil, fmt.Errorf("from must not be after to")
	}
	report := &MetricsTrendReport{
		GeneratedAt: time.Now(),
		From:        from,
		To:          to,
		Frames:      make([]*MetricsTrendFrame, 0),
		HostNames:   make([]string, 0),
		StepSeconds: p.retentionInterval.Seconds(),
	}
	hostSet := make(map[string]struct{})

	p.mx.RLock()
	defer p.mx.RUnlock()
	for i := range p.procfsStat {
		current := &p.procfsStat[i]
		if !from.IsZero() && current.statTime.Before(from) {
			continue
		}
		if !to.IsZero() && current.statTime.After(to) {
			continue
		}
		frame, err := p.buildMetricsTrendFrameLocked(i)
		if err != nil {
			return nil, err
		}
		for _, host := range frame.Hosts {
			hostSet[host.HostName] = struct{}{}
		}
		report.Frames = append(report.Frames, frame)
	}
	for hostname := range hostSet {
		report.HostNames = append(report.HostNames, hostname)
	}
	sort.Strings(report.HostNames)
	return report, nil
}

// GetLatestMetricsFrame builds only the newest frame of the procfs ring. It
// returns nil when the ring is empty. Use it instead of GetMetricsTrend when
// only the current host state is needed: it avoids building every frame.
func (p *ProcfsStorage) GetLatestMetricsFrame() (*MetricsTrendFrame, error) {
	p.mx.RLock()
	defer p.mx.RUnlock()
	latest := -1
	for i := range p.procfsStat {
		if latest < 0 || p.procfsStat[i].statTime.After(p.procfsStat[latest].statTime) {
			latest = i
		}
	}
	if latest < 0 {
		return nil, nil
	}
	return p.buildMetricsTrendFrameLocked(latest)
}

// LiveHost is the state of one host in the newest snapshot. It is shared with
// the snapshot; do not change it.
type LiveHost struct {
	HostName string
	Metrics  MetricValues
	Stat     *HostStat
}

// GetLiveMetrics returns the cluster counts and the hosts of the newest
// snapshot. Hosts whose agent did not answer are left out, and the result is
// empty when collection has stopped, so old values are never shown as current.
func (p *ProcfsStorage) GetLiveMetrics(now time.Time) (MetricValues, []LiveHost, error) {
	p.mx.RLock()
	defer p.mx.RUnlock()
	last := len(p.procfsStat) - 1
	if last < 0 {
		return nil, nil, nil
	}
	snapshot := &p.procfsStat[last]
	if p.retentionInterval > 0 && now.Sub(snapshot.statTime) > maxSampleGap(p.retentionInterval) {
		return nil, nil, nil
	}
	frame, err := p.buildMetricsTrendFrameLocked(last)
	if err != nil {
		return nil, nil, err
	}
	hosts := make([]LiveHost, 0, len(frame.Hosts))
	for i := range frame.Hosts {
		name := frame.Hosts[i].HostName
		if stat := snapshot.hostStat[name]; stat != nil {
			hosts = append(hosts, LiveHost{HostName: name, Metrics: frame.Hosts[i].Metrics, Stat: stat})
		}
	}
	return frame.counts, hosts, nil
}

// buildMetricsTrendFrameLocked builds the frame for ring index i. Disk
// counters are deltas from index i-1. The caller holds p.mx.
func (p *ProcfsStorage) buildMetricsTrendFrameLocked(i int) (*MetricsTrendFrame, error) {
	current := &p.procfsStat[i]
	previous := current
	ioSeconds := 0.0
	if i > 0 {
		previous = &p.procfsStat[i-1]
		ioSeconds = current.statTime.Sub(previous.statTime).Seconds()
	}
	hosts, err := p.getHostsRunningQueriesBetween(previous, current)
	if err != nil {
		return nil, fmt.Errorf("build metrics trend frame: %w", err)
	}
	frame := &MetricsTrendFrame{Time: current.statTime, Hosts: make([]HostMetricPoint, 0, len(hosts))}
	memoryTotal := uint64(0)
	cpuSum := 0.0
	cpuMax := 0.0
	for _, host := range hosts {
		hostMemoryTotal := uint64(0)
		hostMemoryAvailable := uint64(0)
		if hostStat := current.hostStat[host.HostName]; hostStat != nil {
			hostMemoryTotal = hostStat.MemoryTotalBytes
			hostMemoryAvailable = hostStat.MemoryAvailableBytes
		}
		memoryTotal += hostMemoryTotal
		cpuSum += host.CPUUsage
		if host.CPUUsage > cpuMax {
			cpuMax = host.CPUUsage
		}
		frame.Cluster.MemoryUsedBytes += uint64(maxInt64(0, host.MemoryUsage))
		frame.Cluster.SpillBytes += host.SpillBytes
		frame.Cluster.DiskReadBytes += host.DiskReads
		frame.Cluster.DiskWriteBytes += host.DiskWrites
		frame.Hosts = append(frame.Hosts, HostMetricPoint{
			HostName:             host.HostName,
			Segindex:             host.Segindex,
			CPUUsage:             host.CPUUsage,
			Avg5:                 host.Avg5,
			MemoryUsage:          host.MemoryUsage,
			MemoryTotalBytes:     hostMemoryTotal,
			MemoryAvailableBytes: hostMemoryAvailable,
			ActiveQueries:        host.ActiveQueries,
			ActiveSlices:         host.ActiveSlices,
			SpillBytes:           host.SpillBytes,
			DiskReadBytes:        host.DiskReads,
			DiskWriteBytes:       host.DiskWrites,
			Metrics:              hostMetricValues(current.hostStat[host.HostName], host, ioSeconds),
		})
	}
	frame.Cluster.MemoryTotalBytes = memoryTotal
	frame.Cluster.HostCount = len(hosts)
	frame.Cluster.CPUUsageMax = cpuMax
	if len(hosts) > 0 {
		frame.Cluster.CPUUsageAvg = cpuSum / float64(len(hosts))
	}
	frame.Cluster.ActiveQueries = countActiveQueries(current)
	frame.counts = current.clusterCounts
	frame.Cluster.Metrics = clusterMetricValues(frame.Hosts, frame.counts, false)
	return frame, nil
}

func maxInt64(left, right int64) int64 {
	if left > right {
		return left
	}
	return right
}

func countActiveQueries(snapshot *ProcfsStatType) int {
	type queryIdentity struct {
		sessID int64
		ccnt   int32
	}
	seen := make(map[queryIdentity]struct{})
	for key, proc := range snapshot.pidProcData {
		if proc == nil || proc.Ccnt < 0 || isIdleProcState(proc.State) {
			continue
		}
		if !procfsMatchesQuery(proc, proc.Ccnt) {
			continue
		}
		seen[queryIdentity{sessID: key.SessId, ccnt: proc.Ccnt}] = struct{}{}
	}
	return len(seen)
}
