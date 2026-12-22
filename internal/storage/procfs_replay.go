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

	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
)

// QueryRuntimeReplay is the per-snapshot procfs history for one query. It is
// built on demand from the same in-memory ring used by the live runtime matrix.
type QueryRuntimeReplay struct {
	Frames      []*QueryRuntimeReplayFrame
	SliceIDs    []int64
	Segindexes  []int32
	FirstSample time.Time
	LastSample  time.Time
}

// QueryRuntimeReplayFrame is one procfs snapshot for a query. Metrics are raw
// cumulative process metrics at that snapshot, not deltas from an earlier
// frame, so the UI can show the selected moment without hiding growth.
//
// Detailed frames come from snapshots inside the detail window and carry
// per-cell metrics. Older frames only carry Total; their Cells are nil.
type QueryRuntimeReplayFrame struct {
	Time        time.Time
	Cells       []*ProcfsCellMetric
	DataQuality *pbc.DataQuality
	Total       QueryReplayTotal
	Detailed    bool
}

// QueryReplayTotal is the sum over all cells of one replay frame.
type QueryReplayTotal struct {
	CPUTicks   int64
	RSSBytes   int64
	SpillBytes int64
	ReadBytes  int64
	WriteBytes int64
	CellCount  int
}

func replayTotalFromCells(cells []*ProcfsCellMetric) QueryReplayTotal {
	total := QueryReplayTotal{CellCount: len(cells)}
	for _, cell := range cells {
		if cell == nil || cell.RuntimeMetrics == nil {
			continue
		}
		metrics := cell.RuntimeMetrics
		total.CPUTicks += metrics.GetUtime() + metrics.GetStime()
		total.RSSBytes += metrics.GetVmRss()
		total.SpillBytes += metrics.GetProcSpill().GetSize()
		total.ReadBytes += metrics.GetProcIo().GetReadBytes()
		total.WriteBytes += metrics.GetProcIo().GetWriteBytes()
	}
	return total
}

// GetQueryRuntimeReplay returns all retained procfs snapshots containing
// runtime metrics for the query. Frames are ordered oldest to newest.
func (p *ProcfsStorage) GetQueryRuntimeReplay(queryKey *pbc.QueryKey) (*QueryRuntimeReplay, error) {
	return p.GetQueryRuntimeReplaySince(queryKey, time.Time{})
}

// GetQueryRuntimeReplaySince is GetQueryRuntimeReplay without the snapshots
// taken before since. Session and command numbers start again when the database
// restarts, so older snapshots can be of another session with the same number.
func (p *ProcfsStorage) GetQueryRuntimeReplaySince(queryKey *pbc.QueryKey, since time.Time) (*QueryRuntimeReplay, error) {
	if queryKey == nil {
		return nil, fmt.Errorf("query key cannot be nil")
	}

	// Ring elements are never changed in place (see nextRingUnlocked), so the
	// slice can be read after the lock is released.
	p.mx.RLock()
	ring := p.procfsStat
	p.mx.RUnlock()

	replay := &QueryRuntimeReplay{
		Frames:     make([]*QueryRuntimeReplayFrame, 0),
		SliceIDs:   make([]int64, 0),
		Segindexes: make([]int32, 0),
	}
	sliceSet := make(map[int64]struct{})
	segindexSet := make(map[int32]struct{})
	emptyFirst := &ProcfsStatType{}

	for i := range ring {
		snapshot := &ring[i]
		if snapshot.statTime.Before(since) {
			continue
		}
		if snapshot.compact {
			total, sliceIDs, ok := compactQueryReplayTotal(snapshot, int64(queryKey.Ssid), queryKey.Ccnt)
			if !ok {
				continue
			}
			replay.Frames = append(replay.Frames, &QueryRuntimeReplayFrame{
				Time:        snapshot.statTime,
				DataQuality: procfsDataQuality(snapshot),
				Total:       total,
			})
			for _, sliceID := range sliceIDs {
				sliceSet[sliceID] = struct{}{}
			}
			continue
		}
		cells, err := p.getProcfsQueryRuntimeMetrics(emptyFirst, snapshot, queryKey)
		if err != nil {
			return nil, fmt.Errorf("build query replay frame: %w", err)
		}
		if len(cells) == 0 {
			continue
		}
		replay.Frames = append(replay.Frames, &QueryRuntimeReplayFrame{
			Time:        snapshot.statTime,
			Cells:       cells,
			DataQuality: procfsDataQuality(snapshot),
			Total:       replayTotalFromCells(cells),
			Detailed:    true,
		})
		for _, cell := range cells {
			sliceSet[cell.SliceID] = struct{}{}
			segindexSet[cell.Segindex] = struct{}{}
		}
	}

	for sliceID := range sliceSet {
		replay.SliceIDs = append(replay.SliceIDs, sliceID)
	}
	for segindex := range segindexSet {
		replay.Segindexes = append(replay.Segindexes, segindex)
	}
	sort.Slice(replay.SliceIDs, func(i, j int) bool { return replay.SliceIDs[i] < replay.SliceIDs[j] })
	sort.Slice(replay.Segindexes, func(i, j int) bool { return replay.Segindexes[i] < replay.Segindexes[j] })
	if len(replay.Frames) > 0 {
		replay.FirstSample = replay.Frames[0].Time
		replay.LastSample = replay.Frames[len(replay.Frames)-1].Time
	}
	return replay, nil
}
