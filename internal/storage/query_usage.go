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
	"sync"
	"time"

	"github.com/apache/cloudberry-command-center/internal/utils"
)

// clockTicksPerSecond is USER_HZ, the unit of CPU times in /proc. Linux
// reports 100 to user space on every platform that the database supports.
const clockTicksPerSecond = 100

// UsageQuery is a running top-level query whose usage is wanted.
type UsageQuery struct {
	Key QueryKey
	// Start is when the query began.
	Start time.Time
}

// QueryUsage is what the processes of one query used since the query began. A
// nil field is unknown.
type QueryUsage struct {
	CPUSeconds *float64
	// SegmentCPUSeconds is the CPU time per segment on which the session has a
	// process, without the coordinator. It is nil when a host did not report.
	SegmentCPUSeconds map[int32]float64
	DiskIOBytes       *float64
	// MemoryBytes is the private memory now: shared buffers are not included.
	MemoryBytes *float64
	SpillBytes  *float64
}

// QueryUsageTracker turns the counters of processes into numbers per query.
//
// A database process serves many queries of its session, and its counters in
// /proc never go back. The tracker therefore remembers the counters of each
// process at the first sample of the query. What the query used before that
// sample, and after the last one, is not counted: a number can be too low, but
// never contains the work of an earlier query.
type QueryUsageTracker struct {
	procfs *ProcfsStorage

	mu      sync.Mutex
	queries map[QueryKey]map[ProcKey]*procCounters
}

type procCounters struct {
	firstTicks, lastTicks int64
	firstIO, lastIO       int64
	hasTicks, hasIO       bool
}

func NewQueryUsageTracker(procfs *ProcfsStorage) *QueryUsageTracker {
	return &QueryUsageTracker{procfs: procfs, queries: make(map[QueryKey]map[ProcKey]*procCounters)}
}

// Update reads the newest sample for queries, which must be all queries that
// run now: others are forgotten. A sample older than maxAge gives no numbers. A
// query without a process in the sample is not in the result.
func (t *QueryUsageTracker) Update(queries []UsageQuery, now time.Time, maxAge time.Duration) map[QueryKey]QueryUsage {
	t.mu.Lock()
	defer t.mu.Unlock()
	current := make(map[QueryKey]struct{}, len(queries))
	for _, query := range queries {
		current[query.Key] = struct{}{}
	}
	for key := range t.queries {
		if _, ok := current[key]; !ok {
			delete(t.queries, key)
		}
	}
	if t.procfs == nil {
		return nil
	}
	detailed := t.procfs.detailedSnapshots()
	if len(detailed) == 0 || now.Sub(detailed[len(detailed)-1].statTime) > maxAge {
		return nil
	}
	result := make(map[QueryKey]QueryUsage, len(queries))
	for _, query := range queries {
		if usage, ok := t.updateQuery(query, detailed); ok {
			result[query.Key] = usage
		}
	}
	return result
}

func (t *QueryUsageTracker) updateQuery(query UsageQuery, detailed []ProcfsStatType) (QueryUsage, bool) {
	last := &detailed[len(detailed)-1]
	counters := t.queries[query.Key]
	if counters == nil {
		counters = make(map[ProcKey]*procCounters)
		t.queries[query.Key] = counters
	}
	var memory, spill float64
	memoryKnown, found := false, false
	bySegment := make(map[int32]float64)
	for _, id := range last.pidProcIndex[ProcIndexKey{SessId: int64(query.Key.Ssid)}] {
		key := ProcKey{SessId: int64(query.Key.Ssid), GpSegmentId: id.GpSegmentId, Pid: id.Pid}
		proc := last.pidProcData[key]
		if key.GpSegmentId >= 0 {
			// A segment without rows for the query is part of the skew. Its
			// process is idle.
			bySegment[int32(key.GpSegmentId)] += 0
		}
		counter := counters[key]
		finished := counter != nil && proc != nil && proc.Ccnt == utils.UnsetCmdLineCommandCount
		if !finished && !servesQuery(proc, query.Key.Ccnt) {
			continue
		}
		found = true
		if counter == nil {
			counter = &procCounters{}
			counters[key] = counter
		}
		if ticks, ok := cpuTicks(proc); ok {
			if !counter.hasTicks {
				counter.firstTicks, counter.hasTicks = firstReading(key, query, detailed, cpuTicks), true
			}
			counter.lastTicks = ticks
		}
		if bytes, ok := diskBytes(proc); ok {
			if !counter.hasIO {
				counter.firstIO, counter.hasIO = firstReading(key, query, detailed, diskBytes), true
			}
			counter.lastIO = bytes
		}
		if !finished && proc.ProcStatus != nil && proc.ProcStatus.RssAnon > 0 {
			memory += float64(proc.ProcStatus.RssAnon)
			memoryKnown = true
		}
		if proc.ProcSpill != nil {
			spill += float64(proc.ProcSpill.Size)
		}
	}
	if !found {
		return QueryUsage{}, false
	}

	usage := QueryUsage{SpillBytes: &spill}
	if memoryKnown {
		usage.MemoryBytes = &memory
	}
	var cpu, diskIO float64
	// Processes that ended while the query ran still count.
	for key, counter := range counters {
		if counter.hasTicks {
			seconds := float64(nonNegativeDiff(counter.firstTicks, counter.lastTicks)) / clockTicksPerSecond
			cpu += seconds
			usage.CPUSeconds = &cpu
			if key.GpSegmentId >= 0 {
				bySegment[int32(key.GpSegmentId)] += seconds
			}
		}
		if counter.hasIO {
			diskIO += float64(nonNegativeDiff(counter.firstIO, counter.lastIO))
			usage.DiskIOBytes = &diskIO
		}
	}
	if last.hostsResponded >= last.hostsExpected {
		usage.SegmentCPUSeconds = bySegment
	}
	return usage, true
}

// servesQuery reports whether proc works for the top-level query ccnt. A
// command number above it belongs to a statement nested in the query. A process
// that waits for work has no number.
func servesQuery(proc *ProcStat, ccnt int32) bool {
	return proc != nil && proc.Ccnt != utils.UnsetCmdLineCommandCount && proc.Ccnt >= ccnt
}

func cpuTicks(proc *ProcStat) (int64, bool) {
	if proc.ProcStat == nil {
		return 0, false
	}
	return proc.ProcStat.Utime + proc.ProcStat.Stime, true
}

func diskBytes(proc *ProcStat) (int64, bool) {
	if proc.ProcIO == nil {
		return 0, false
	}
	return proc.ProcIO.ReadBytes + proc.ProcIO.WriteBytes, true
}

// firstReading returns the counter from the oldest sample that shows the
// process at work for the query. The newest sample must have the counter.
func firstReading(key ProcKey, query UsageQuery, detailed []ProcfsStatType, read func(*ProcStat) (int64, bool)) int64 {
	var first int64
	for i := len(detailed) - 1; i >= 0; i-- {
		proc := detailed[i].pidProcData[key]
		// The newest sample always counts: the clocks of the hosts can differ.
		if !servesQuery(proc, query.Key.Ccnt) || (i < len(detailed)-1 && detailed[i].statTime.Before(query.Start)) {
			break
		}
		if value, ok := read(proc); ok {
			first = value
		}
	}
	return first
}

// detailedSnapshots returns the samples that still have process rows, oldest
// first. The maps in them do not change after registration.
func (p *ProcfsStorage) detailedSnapshots() []ProcfsStatType {
	p.mx.RLock()
	defer p.mx.RUnlock()
	first := len(p.procfsStat)
	for first > 0 && !p.procfsStat[first-1].compact {
		first--
	}
	return append([]ProcfsStatType(nil), p.procfsStat[first:]...)
}
