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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
)

var rateTestStart = time.Unix(1700000000, 0)

func rateTestCounters(at time.Duration) *HostCounters {
	seconds := at.Seconds()
	return &HostCounters{
		BootID:     "boot-a",
		SampleTime: rateTestStart.Add(at), ReceivedAt: rateTestStart.Add(at),
		CPUUserSeconds: 1000 + seconds*0.4, CPUSystemSeconds: 500 + seconds*0.1,
		CPUIowaitSeconds: 100 + seconds*0.2, CPUIdleSeconds: 9000 + seconds*0.25, CPUStealSeconds: 1 + seconds*0.05,
		NetRxBytes: 1_000_000 + uint64(seconds)*100, NetTxBytes: 2_000_000 + uint64(seconds)*200,
		DiskReadBytes: 3_000_000 + uint64(seconds)*300, DiskWriteBytes: 4_000_000 + uint64(seconds)*400,
	}
}

// ratesBetween polls one host twice, 15 seconds apart by default.
func ratesBetween(change func(cur *HostCounters)) MetricValues {
	tracker := NewHostRateTracker(15 * time.Second)
	tracker.Update(HostStatMap{"h1": {Counters: rateTestCounters(0)}})
	cur := &HostStat{Counters: rateTestCounters(15 * time.Second)}
	change(cur.Counters)
	tracker.Update(HostStatMap{"h1": cur})
	return cur.Rates
}

func TestHostRates(t *testing.T) {
	rates := ratesBetween(func(*HostCounters) {})
	assert.InDelta(t, 0.4, rates[MetricCPUUser], 1e-6)
	assert.InDelta(t, 0.1, rates[MetricCPUSystem], 1e-6)
	assert.InDelta(t, 0.2, rates[MetricCPUIowait], 1e-6)
	assert.InDelta(t, 0.05, rates[MetricCPUSteal], 1e-6)
	assert.InDelta(t, 100, rates[MetricNetRx], 1e-6)
	assert.InDelta(t, 200, rates[MetricNetTx], 1e-6)
	assert.InDelta(t, 300, rates[MetricHostRead], 1e-6)
	assert.InDelta(t, 400, rates[MetricHostWrite], 1e-6)
}

func TestHostRatesUnknown(t *testing.T) {
	for name, change := range map[string]func(*HostCounters){
		"reboot":          func(c *HostCounters) { c.BootID = "boot-b" },
		"no boot id":      func(c *HostCounters) { c.BootID = "" },
		"clock set back":  func(c *HostCounters) { c.SampleTime = c.SampleTime.Add(-time.Hour) },
		"clock set ahead": func(c *HostCounters) { c.SampleTime = c.SampleTime.Add(time.Hour) },
		"clock barely moved": func(c *HostCounters) {
			c.SampleTime = rateTestStart.Add(time.Millisecond)
		},
		"gap over three periods": func(c *HostCounters) { *c = *rateTestCounters(61 * time.Second) },
	} {
		t.Run(name, func(t *testing.T) { assert.Empty(t, ratesBetween(change)) })
	}

	t.Run("one counter goes down", func(t *testing.T) {
		rates := ratesBetween(func(c *HostCounters) { c.NetTxBytes = 5 })
		assert.NotContains(t, rates, MetricNetRx)
		assert.NotContains(t, rates, MetricNetTx)
		assert.Contains(t, rates, MetricHostRead)

		rates = ratesBetween(func(c *HostCounters) { c.CPUIowaitSeconds = 0 })
		assert.NotContains(t, rates, MetricCPUUser)
		assert.Contains(t, rates, MetricNetRx)
	})
	t.Run("first sample", func(t *testing.T) {
		stat := &HostStat{Counters: rateTestCounters(0)}
		NewHostRateTracker(15 * time.Second).Update(HostStatMap{"h1": stat})
		assert.Empty(t, stat.Rates)
	})
	t.Run("missed polls within the limit", func(t *testing.T) {
		rates := ratesBetween(func(c *HostCounters) { *c = *rateTestCounters(45 * time.Second) })
		assert.InDelta(t, 100, rates[MetricNetRx], 1e-6)
	})
}

func useTestSegments(t *testing.T, hosts map[int32]string) {
	t.Helper()
	SegmentConfigLock.Lock()
	old := SegmentMap
	SegmentMap = make(map[SegmentKey]*SegmentConfig)
	SegmentConfigLock.Unlock()
	t.Cleanup(func() {
		SegmentConfigLock.Lock()
		SegmentMap = old
		SegmentConfigLock.Unlock()
	})
	for segindex, host := range hosts {
		SetHostnameForSegindex(segindex, host)
	}
}

func TestTrendMetricsOldAgentIsUnknown(t *testing.T) {
	useTestSegments(t, map[int32]string{-1: "cdw", 0: "sdw1", 1: "sdw2"})
	ps := NewProcfsStorage(WithRetentionWindow(30*time.Minute, 15*time.Second))
	tracker := NewHostRateTracker(15 * time.Second)
	for i := 0; i < 3; i++ {
		at := time.Duration(i) * 15 * time.Second
		stats := HostStatMap{
			"cdw":  {Counters: rateTestCounters(at), CPUUsage: 0.1},
			"sdw1": {Counters: rateTestCounters(at), CPUUsage: 0.5, MemoryTotalBytes: 100, SwapTotalBytes: 100},
			"sdw2": {CPUUsage: 0.7},
		}
		tracker.Update(stats)
		ps.RegisterSnapshot(rateTestStart.Add(at), nil, stats, MetricValues{MetricQueued: 4}, 3, 3)
	}
	report, err := ps.GetMetricsTrend(time.Time{}, time.Time{})
	require.NoError(t, err)
	require.Len(t, report.Frames, 3)
	assert.Equal(t, 15.0, report.StepSeconds)
	frame := report.Frames[1] // slimmed: no longer the newest snapshot
	require.Len(t, frame.Hosts, 3)

	assert.InDelta(t, 100, frame.Hosts[1].Metrics[MetricNetRx], 1e-6)
	assert.Equal(t, 100.0, frame.Hosts[1].Metrics[MetricSwapUsed])
	oldAgent := frame.Hosts[2].Metrics
	assert.Equal(t, 0.7, oldAgent[MetricCPUUsage])
	for _, name := range []string{MetricNetRx, MetricHostRead, MetricCPUIowait, MetricSwapUsed, MetricCommitted} {
		assert.NotContains(t, oldAgent, name)
		if name != MetricCPUIowait {
			assert.NotContains(t, frame.Cluster.Metrics, name, "a partial sum is not shown")
		}
	}
	assert.InDelta(t, 0.2, frame.Cluster.Metrics[MetricCPUIowait], 1e-6)
	assert.Equal(t, 4.0, frame.Cluster.Metrics[MetricQueued])

	report.SelectScope(true, "sdw1")
	assert.InDelta(t, 0.6, frame.Cluster.Metrics[MetricCPUUsage], 1e-6)
	require.Len(t, frame.Hosts, 1)
	assert.Equal(t, "sdw1", frame.Hosts[0].HostName)
}

func TestQueryIORateNeedsPreviousSnapshotOfHost(t *testing.T) {
	useTestSegments(t, map[int32]string{0: "sdw1", 1: "sdw2"})
	ps := NewProcfsStorage()
	proc := func(segment, read int64) *pbc.GpPidProcInfo { return trendTestProc(segment, 10, 0, 1, read, 0, 0) }
	ps.RegisterProcfsStat(rateTestStart, []*pbc.GpPidProcInfo{proc(0, 1000)})
	ps.RegisterProcfsStat(rateTestStart.Add(10*time.Second), []*pbc.GpPidProcInfo{proc(0, 2000), proc(1, 5_000_000)})
	frame, err := ps.GetLatestMetricsFrame()
	require.NoError(t, err)
	assert.Equal(t, 100.0, frame.Hosts[0].Metrics[MetricQueryRead])
	assert.NotContains(t, frame.Hosts[1].Metrics, MetricQueryRead, "the total since process start is not a rate")
}

func TestDownsampleKeepsAverageAndMax(t *testing.T) {
	report := &MetricsTrendReport{}
	base := time.Unix(1700000040, 0) // start of a minute
	for i, value := range []float64{1, 3, 10} {
		report.Frames = append(report.Frames, &MetricsTrendFrame{
			Time:    base.Add(time.Duration(i) * 30 * time.Second),
			Cluster: ClusterMetricPoint{Metrics: MetricValues{MetricLoad1: value}},
			Hosts:   []HostMetricPoint{{HostName: "h", Metrics: MetricValues{MetricLoad5: value}}},
		})
	}
	report.Downsample(time.Minute)
	require.Len(t, report.Frames, 2)
	assert.Equal(t, MetricValues{MetricLoad1: 2}, report.Frames[0].Cluster.Metrics)
	assert.Equal(t, MetricValues{MetricLoad1: 3}, report.Frames[0].Cluster.Max)
	assert.Equal(t, MetricValues{MetricLoad5: 2}, report.Frames[0].Hosts[0].Metrics)
	assert.Equal(t, MetricValues{MetricLoad5: 10}, report.Frames[1].Hosts[0].Max)
	assert.Equal(t, 60.0, report.StepSeconds)
}

func TestQueryValuesUnknown(t *testing.T) {
	useTestSegments(t, map[int32]string{0: "sdw1", 1: "sdw2"})
	latest := func(responded int64, stats HostStatMap) []HostMetricPoint {
		ps := NewProcfsStorage()
		procs := []*pbc.GpPidProcInfo{trendTestProc(0, 10, 0, 1, 0, 0, 0)}
		ps.RegisterSnapshot(rateTestStart, procs, stats, nil, 2, responded)
		frame, err := ps.GetLatestMetricsFrame()
		require.NoError(t, err)
		return frame.Hosts
	}

	hosts := latest(1, HostStatMap{"sdw1": {SpillUnknown: true}, "sdw2": {}})
	assert.Contains(t, hosts[0].Metrics, MetricQueryMemory)
	assert.NotContains(t, hosts[0].Metrics, MetricSpill, "spill files could not be read")
	for _, name := range []string{MetricQueryMemory, MetricSpill, MetricHostQueries} {
		assert.NotContains(t, hosts[1].Metrics, name, "sdw2 did not send its processes")
	}

	hosts = latest(2, HostStatMap{"sdw1": {}, "sdw2": {}})
	assert.Contains(t, hosts[0].Metrics, MetricSpill)
	assert.Equal(t, 0.0, hosts[1].Metrics[MetricHostQueries], "an idle host has 0 queries")
}

func TestHostQueryValuesPerProcess(t *testing.T) {
	useTestSegments(t, map[int32]string{0: "sdw1"})
	latest := func(change func(*pbc.GpPidProcInfo)) MetricValues {
		ps := NewProcfsStorage()
		for i := int64(0); i < 2; i++ {
			// The first query of two sessions: the same ccnt, but two queries.
			first, second := trendTestProc(0, 10, 0, 1, i*100, 0, 0), trendTestProc(0, 11, 0, 1, 0, 0, 0)
			second.SessId = 101
			change(first)
			change(second)
			stats := HostStatMap{"sdw1": {Counters: &HostCounters{}}}
			ps.RegisterSnapshot(rateTestStart.Add(time.Duration(i)*10*time.Second), []*pbc.GpPidProcInfo{first, second}, stats, nil, 1, 1)
		}
		frame, err := ps.GetLatestMetricsFrame()
		require.NoError(t, err)
		return frame.Hosts[0].Metrics
	}

	values := latest(func(*pbc.GpPidProcInfo) {})
	assert.Equal(t, 2.0, values[MetricHostQueries])
	assert.Equal(t, 10.0, values[MetricQueryRead])
	assert.NotContains(t, values, MetricSwapTotal, "the memory of the host could not be read")

	values = latest(func(p *pbc.GpPidProcInfo) { p.ProcIo = nil })
	assert.Contains(t, values, MetricQueryMemory)
	assert.NotContains(t, values, MetricQueryRead, "the agent may not read the I/O of processes")
}
