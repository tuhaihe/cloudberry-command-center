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
	"time"
)

// HostCounters are the cumulative counters of one host agent sample.
type HostCounters struct {
	BootID string
	// SampleTime is the agent clock, ReceivedAt the coordinator clock.
	SampleTime time.Time
	ReceivedAt time.Time

	CPUUserSeconds   float64
	CPUSystemSeconds float64
	CPUIowaitSeconds float64
	CPUIdleSeconds   float64
	CPUStealSeconds  float64

	NetRxBytes     uint64
	NetTxBytes     uint64
	DiskReadBytes  uint64
	DiskWriteBytes uint64

	SwapFreeBytes    uint64
	CommittedBytes   uint64
	CommitLimitBytes uint64
}

// maxRateGapPeriods is the longest distance, in refresh intervals, between two
// samples that still gives a rate.
const maxRateGapPeriods = 3

// maxSampleGap has some slack to keep a sample that is exactly at the limit but
// arrives late.
func maxSampleGap(refreshInterval time.Duration) time.Duration {
	return maxRateGapPeriods*refreshInterval + refreshInterval/2
}

// HostRateTracker turns cumulative host counters into rates. It is used by one
// goroutine only.
type HostRateTracker struct {
	maxGap time.Duration
	last   map[string]*HostCounters
}

func NewHostRateTracker(refreshInterval time.Duration) *HostRateTracker {
	return &HostRateTracker{
		maxGap: maxSampleGap(refreshInterval),
		last:   make(map[string]*HostCounters),
	}
}

// Update sets Rates on every host that has counters and a usable previous
// sample. Hosts of old agents have no counters and get no rates.
func (t *HostRateTracker) Update(stats HostStatMap) {
	for hostname, stat := range stats {
		if stat == nil || stat.Counters == nil {
			continue
		}
		stat.Rates = hostRates(t.last[hostname], stat.Counters, t.maxGap)
		t.last[hostname] = stat.Counters
	}
}

// hostRates returns the rates between two samples. A rate that is not known is
// missing from the result: after a reboot, when a counter went down, after a
// long gap, or when the agent clock was changed between the samples.
func hostRates(prev, cur *HostCounters, maxGap time.Duration) MetricValues {
	if prev == nil || cur.BootID == "" || prev.BootID != cur.BootID {
		return nil
	}
	elapsed := cur.SampleTime.Sub(prev.SampleTime)
	received := cur.ReceivedAt.Sub(prev.ReceivedAt)
	if elapsed <= 0 || received <= 0 || received > maxGap {
		return nil
	}
	if elapsed > 2*received || received > 2*elapsed {
		return nil
	}

	rates := make(MetricValues, 8)
	addCPURates(rates, prev, cur)
	addByteRates(rates, elapsed, MetricNetRx, MetricNetTx,
		[2]uint64{prev.NetRxBytes, cur.NetRxBytes}, [2]uint64{prev.NetTxBytes, cur.NetTxBytes})
	addByteRates(rates, elapsed, MetricHostRead, MetricHostWrite,
		[2]uint64{prev.DiskReadBytes, cur.DiskReadBytes}, [2]uint64{prev.DiskWriteBytes, cur.DiskWriteBytes})
	return rates
}

func addCPURates(rates MetricValues, prev, cur *HostCounters) {
	user := cur.CPUUserSeconds - prev.CPUUserSeconds
	system := cur.CPUSystemSeconds - prev.CPUSystemSeconds
	iowait := cur.CPUIowaitSeconds - prev.CPUIowaitSeconds
	idle := cur.CPUIdleSeconds - prev.CPUIdleSeconds
	steal := cur.CPUStealSeconds - prev.CPUStealSeconds
	if min(user, system, iowait, idle, steal) < 0 {
		return
	}
	total := user + system + iowait + idle + steal
	if total <= 0 {
		return
	}
	rates[MetricCPUUser] = user / total
	rates[MetricCPUSystem] = system / total
	rates[MetricCPUIowait] = iowait / total
	rates[MetricCPUSteal] = steal / total
}

// addByteRates adds both directions or none. Two zero counters mean that the
// agent found no device to read, for example inside a container.
func addByteRates(rates MetricValues, elapsed time.Duration, inName, outName string, in, out [2]uint64) {
	if in[1] < in[0] || out[1] < out[0] || (in[1] == 0 && out[1] == 0) {
		return
	}
	rates[inName] = float64(in[1]-in[0]) / elapsed.Seconds()
	rates[outName] = float64(out[1]-out[0]) / elapsed.Seconds()
}
