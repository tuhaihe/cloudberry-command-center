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
	"math"
	"sort"
)

// Procfs history is kept in two tiers. The newest snapshots (the detail
// window, 5 minutes by default) keep every per-process row. Older snapshots
// in the retention window are compacted: they keep only
//   - per-host trend points against their previous snapshot,
//   - per-query replay totals,
//   - one marker row per active query (so query counting keeps working),
//   - host CPU/memory/load figures without filesystems, OS config or PXF.
//
// Ring elements are never changed in place. Each registration builds a new
// ring slice, so a snapshot pointer read under the lock stays valid and
// unchanged after the lock is released.

const (
	// compactMarkerSegmentID marks the synthetic rows of a compact snapshot.
	// No real segment uses this id.
	compactMarkerSegmentID = int64(math.MinInt64)
	compactMarkerState     = "active"
)

type queryIdentityKey struct {
	sessID int64
	ccnt   int32
}

// procfsSnapshotSummary is everything a compact snapshot still needs.
type procfsSnapshotSummary struct {
	hostTrend     []*HostRunningQueriesInfo
	queryTotals   map[queryIdentityKey]*compactQueryTotal
	activeQueries []queryIdentityKey
}

type compactQueryTotal struct {
	total    QueryReplayTotal
	sliceIDs []int64
}

// buildSnapshotSummary computes the compact form of stat. previous is the
// snapshot registered just before stat, or nil for the first one.
func (p *ProcfsStorage) buildSnapshotSummary(previous, stat *ProcfsStatType) *procfsSnapshotSummary {
	summary := &procfsSnapshotSummary{
		queryTotals: make(map[queryIdentityKey]*compactQueryTotal),
	}
	base := previous
	if base == nil || base.compact {
		base = stat
	}
	if hosts, err := p.getHostsRunningQueriesBetween(base, stat); err == nil {
		summary.hostTrend = make([]*HostRunningQueriesInfo, 0, len(hosts))
		for _, host := range hosts {
			if host == nil {
				continue
			}
			slim := *host
			// Trends do not read these; drop them to keep the summary small.
			slim.Skew = nil
			slim.DataQuality = nil
			summary.hostTrend = append(summary.hostTrend, &slim)
		}
	}

	active := make(map[queryIdentityKey]struct{})
	cells := make(map[queryIdentityKey]map[QueryCellKey]struct{})
	for key, proc := range stat.pidProcData {
		if proc == nil {
			continue
		}
		id := queryIdentityKey{sessID: key.SessId, ccnt: proc.Ccnt}
		if proc.Ccnt >= 0 && !isIdleProcState(proc.State) {
			active[id] = struct{}{}
		}
		if !procfsMatchesQuery(proc, proc.Ccnt) {
			continue
		}
		entry, ok := summary.queryTotals[id]
		if !ok {
			entry = &compactQueryTotal{}
			summary.queryTotals[id] = entry
			cells[id] = make(map[QueryCellKey]struct{})
		}
		if proc.ProcStat != nil {
			entry.total.CPUTicks += proc.ProcStat.Utime + proc.ProcStat.Stime
		}
		if proc.ProcStatus != nil {
			entry.total.RSSBytes += proc.ProcStatus.VmRss
		}
		if proc.ProcSpill != nil {
			entry.total.SpillBytes += proc.ProcSpill.Size
		}
		if proc.ProcIO != nil {
			entry.total.ReadBytes += proc.ProcIO.ReadBytes
			entry.total.WriteBytes += proc.ProcIO.WriteBytes
		}
		cells[id][procfsCellForProc(int32(key.GpSegmentId), proc.SliceId)] = struct{}{}
	}
	for id, entry := range summary.queryTotals {
		sliceSet := make(map[int64]struct{})
		for cell := range cells[id] {
			sliceSet[cell.SliceID] = struct{}{}
		}
		entry.total.CellCount = len(cells[id])
		entry.sliceIDs = make([]int64, 0, len(sliceSet))
		for sliceID := range sliceSet {
			entry.sliceIDs = append(entry.sliceIDs, sliceID)
		}
		sort.Slice(entry.sliceIDs, func(i, j int) bool { return entry.sliceIDs[i] < entry.sliceIDs[j] })
	}
	summary.activeQueries = make([]queryIdentityKey, 0, len(active))
	for id := range active {
		summary.activeQueries = append(summary.activeQueries, id)
	}
	return summary
}

// nextRingUnlocked returns a new ring with stat appended, trimmed to the
// retention size, with snapshots outside the detail window compacted and
// heavy host fields dropped from all but the newest snapshot. Callers must
// hold the write lock.
func (p *ProcfsStorage) nextRingUnlocked(stat ProcfsStatType) []ProcfsStatType {
	total := len(p.procfsStat) + 1
	start := 0
	if total > p.maximumStoredPoints {
		start = total - p.maximumStoredPoints
	}
	ring := make([]ProcfsStatType, 0, p.maximumStoredPoints)
	if start < len(p.procfsStat) {
		ring = append(ring, p.procfsStat[start:]...)
	}
	ring = append(ring, stat)

	last := len(ring) - 1
	detailStart := len(ring) - p.detailPoints
	for i := 0; i < last; i++ {
		if !ring[i].hostStatSlim {
			ring[i].hostStat = slimHostStatMap(ring[i].hostStat)
			ring[i].hostStatSlim = true
		}
		if i < detailStart && !ring[i].compact && ring[i].summary != nil {
			ring[i] = compactSnapshot(ring[i])
		}
	}
	return ring
}

// compactSnapshot drops per-process rows and keeps the summary.
func compactSnapshot(stat ProcfsStatType) ProcfsStatType {
	markers := make(ProcMap, len(stat.summary.activeQueries))
	for _, id := range stat.summary.activeQueries {
		markers[ProcKey{GpSegmentId: compactMarkerSegmentID, SessId: id.sessID, Pid: int64(id.ccnt)}] = &ProcStat{
			State:   compactMarkerState,
			Ccnt:    id.ccnt,
			SliceId: UnsetSliceId,
		}
	}
	stat.pidProcData = markers
	stat.pidProcIndex = nil
	stat.compact = true
	return stat
}

// slimHostStatMap keeps only the fields trends read. Filesystems, OS config
// and PXF status are only served from the newest snapshot.
func slimHostStatMap(hostStat HostStatMap) HostStatMap {
	if len(hostStat) == 0 {
		return hostStat
	}
	result := make(HostStatMap, len(hostStat))
	for hostname, value := range hostStat {
		if value == nil {
			result[hostname] = nil
			continue
		}
		if value.Filesystems == nil && value.OSConfig == nil && value.PXF == nil {
			result[hostname] = value
			continue
		}
		result[hostname] = &HostStat{
			LoadAvg:              value.LoadAvg,
			CPUUsage:             value.CPUUsage,
			MemoryTotalBytes:     value.MemoryTotalBytes,
			MemoryAvailableBytes: value.MemoryAvailableBytes,
			SwapTotalBytes:       value.SwapTotalBytes,
			Counters:             value.Counters,
			Rates:                value.Rates,
			SpillUnknown:         value.SpillUnknown,
		}
	}
	return result
}

func cloneHostTrend(hosts []*HostRunningQueriesInfo) []*HostRunningQueriesInfo {
	result := make([]*HostRunningQueriesInfo, 0, len(hosts))
	for _, host := range hosts {
		copied := *host
		copied.Segindex = append([]int32(nil), host.Segindex...)
		result = append(result, &copied)
	}
	return result
}

// compactQueryReplayTotal sums the stored totals that match queryKey in a
// compact snapshot. A zero ccnt matches every ccnt of the session, like the
// detailed path does.
func compactQueryReplayTotal(stat *ProcfsStatType, sessID int64, ccnt int32) (QueryReplayTotal, []int64, bool) {
	var total QueryReplayTotal
	if stat.summary == nil {
		return total, nil, false
	}
	if ccnt != 0 {
		entry, ok := stat.summary.queryTotals[queryIdentityKey{sessID: sessID, ccnt: ccnt}]
		if !ok {
			return total, nil, false
		}
		return entry.total, entry.sliceIDs, true
	}
	found := false
	var sliceIDs []int64
	for id, entry := range stat.summary.queryTotals {
		if id.sessID != sessID {
			continue
		}
		found = true
		total.CPUTicks += entry.total.CPUTicks
		total.RSSBytes += entry.total.RSSBytes
		total.SpillBytes += entry.total.SpillBytes
		total.ReadBytes += entry.total.ReadBytes
		total.WriteBytes += entry.total.WriteBytes
		// Cells of different ccnts can overlap; this is an upper bound.
		total.CellCount += entry.total.CellCount
		sliceIDs = append(sliceIDs, entry.sliceIDs...)
	}
	return total, sliceIDs, found
}

// procfsRetainedCounts reports how many entries the history holds. It is
// used by tests to bound memory.
type procfsRetainedCounts struct {
	snapshots         int
	detailedSnapshots int
	procRows          int
	hostEntries       int
	heavyHostEntries  int
	hostTrendEntries  int
	queryTotals       int
}

func (p *ProcfsStorage) retainedCounts() procfsRetainedCounts {
	p.mx.RLock()
	defer p.mx.RUnlock()
	var counts procfsRetainedCounts
	counts.snapshots = len(p.procfsStat)
	for i := range p.procfsStat {
		stat := &p.procfsStat[i]
		if !stat.compact {
			counts.detailedSnapshots++
		}
		counts.procRows += len(stat.pidProcData)
		counts.hostEntries += len(stat.hostStat)
		for _, host := range stat.hostStat {
			if host != nil && (host.Filesystems != nil || host.OSConfig != nil || host.PXF != nil) {
				counts.heavyHostEntries++
			}
		}
		if stat.summary != nil {
			counts.hostTrendEntries += len(stat.summary.hostTrend)
			counts.queryTotals += len(stat.summary.queryTotals)
		}
	}
	return counts
}
