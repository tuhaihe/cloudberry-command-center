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
	"github.com/apache/cloudberry-command-center/internal/utils"
)

// usageProc is a process of session 100. ticks are 1/100 s of CPU time.
func usageProc(segment, pid int64, ccnt int32, ticks, readBytes, anon, spill int64) *pbc.GpPidProcInfo {
	return &pbc.GpPidProcInfo{
		GpSegmentId: segment, SessId: 100, Pid: pid, Ccnt: ccnt, SliceId: 1,
		ProcStat:   &pbc.ProcStat{Utime: ticks},
		ProcStatus: &pbc.ProcStatus{RssAnon: anon},
		ProcIo:     &pbc.ProcIO{ReadBytes: readBytes},
		ProcSpill:  &pbc.ProcSpill{Size: spill, Files: 1},
	}
}

func TestQueryUsageCountsOnlyThisQuery(t *testing.T) {
	start := time.Now().Truncate(time.Second)
	storage := NewProcfsStorage()
	// Process 10 did an earlier query. Process 12 still has its number, so the
	// new query does not use it.
	storage.RegisterProcfsStatWithDataQuality(start.Add(-5*time.Second), []*pbc.GpPidProcInfo{
		usageProc(0, 10, 6, 5000, 700, 1, 0), usageProc(0, 12, 6, 9000, 900, 1, 0),
	}, 1, 1)
	storage.RegisterProcfsStatWithDataQuality(start.Add(5*time.Second), []*pbc.GpPidProcInfo{
		usageProc(0, 10, 7, 5100, 1000, 10, 0), usageProc(1, 11, 7, 0, 0, 20, 0), usageProc(0, 12, 6, 9000, 900, 1, 50),
	}, 1, 1)
	storage.RegisterProcfsStatWithDataQuality(start.Add(10*time.Second), []*pbc.GpPidProcInfo{
		usageProc(0, 10, 7, 5600, 1500, 30, 400), usageProc(1, 11, 7, 100, 50, 40, 600), usageProc(0, 12, 6, 9000, 900, 1, 50),
	}, 1, 1)

	tracker := NewQueryUsageTracker(storage)
	key := QueryKey{Ssid: 100, Ccnt: 7}
	query := []UsageQuery{{Key: key, Start: start}, {Key: QueryKey{Ssid: 200, Ccnt: 1}, Start: start}}
	now := start.Add(11 * time.Second)
	usage := tracker.Update(query, now, time.Minute)
	require.Contains(t, usage, key)
	assert.Len(t, usage, 1, "a query without a process has no numbers")
	assert.InDelta(t, 6, *usage[key].CPUSeconds, 0.001)
	assert.Equal(t, map[int32]float64{0: 5, 1: 1}, usage[key].SegmentCPUSeconds)
	assert.InDelta(t, 550, *usage[key].DiskIOBytes, 0)
	assert.InDelta(t, 70, *usage[key].MemoryBytes, 0)
	assert.InDelta(t, 1000, *usage[key].SpillBytes, 0)

	// Process 11 ends, and one host does not answer.
	storage.RegisterProcfsStatWithDataQuality(start.Add(15*time.Second), []*pbc.GpPidProcInfo{
		usageProc(0, 10, 7, 5700, 1500, 30, 0),
	}, 2, 1)
	usage = tracker.Update(query, now, time.Minute)
	assert.InDelta(t, 7, *usage[key].CPUSeconds, 0.001, "the work of an ended process still counts")
	assert.Nil(t, usage[key].SegmentCPUSeconds, "a skew needs every host")

	assert.Empty(t, tracker.Update(query, now.Add(2*time.Minute), time.Minute), "old samples give no numbers")
}

func TestQueryUsageOfASkewedQuery(t *testing.T) {
	start := time.Now()
	storage := NewProcfsStorage()
	const waiting = utils.UnsetCmdLineCommandCount
	storage.RegisterProcfsStat(start, []*pbc.GpPidProcInfo{
		usageProc(0, 10, 7, 1000, 0, 1, 0), usageProc(1, 11, 7, 1000, 0, 1, 0), usageProc(2, 12, waiting, 1000, 0, 1, 0),
	})
	key := QueryKey{Ssid: 100, Ccnt: 7}
	tracker := NewQueryUsageTracker(storage)
	query := []UsageQuery{{Key: key, Start: start}}
	assert.Equal(t, map[int32]float64{0: 0, 1: 0, 2: 0}, tracker.Update(query, start, time.Minute)[key].SegmentCPUSeconds)

	// Segment 1 has finished its part, segment 2 never had one.
	storage.RegisterProcfsStat(start.Add(5*time.Second), []*pbc.GpPidProcInfo{
		usageProc(0, 10, 7, 3000, 0, 1, 0), usageProc(1, 11, waiting, 1100, 0, 1, 0), usageProc(2, 12, waiting, 1000, 0, 1, 0),
	})
	assert.Equal(t, map[int32]float64{0: 20, 1: 1, 2: 0}, tracker.Update(query, start, time.Minute)[key].SegmentCPUSeconds)
}

func TestQueryUsageMissingDataIsUnknown(t *testing.T) {
	now := time.Now()
	storage := NewProcfsStorage()
	storage.RegisterProcfsStat(now, []*pbc.GpPidProcInfo{{GpSegmentId: 0, SessId: 100, Pid: 10, Ccnt: 7, ProcStatus: &pbc.ProcStatus{VmRss: 5}}})
	key := QueryKey{Ssid: 100, Ccnt: 7}
	usage, ok := NewQueryUsageTracker(storage).Update([]UsageQuery{{Key: key, Start: now}}, now, time.Minute)[key]
	require.True(t, ok)
	assert.Nil(t, usage.CPUSeconds)
	assert.Nil(t, usage.DiskIOBytes)
	assert.Nil(t, usage.MemoryBytes)
	assert.Nil(t, NewQueryUsageTracker(nil).Update([]UsageQuery{{Key: key}}, now, time.Minute))
}
