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

func TestGetQueryRuntimeReplayReturnsRawFrames(t *testing.T) {
	ps := NewProcfsStorage()
	base := time.Now().Add(-2 * time.Minute).Truncate(time.Second)
	utimes := []int64{100, 250, 450}
	for i, utime := range utimes {
		ps.RegisterProcfsStatWithDataQuality(base.Add(time.Duration(i)*time.Minute), []*pbc.GpPidProcInfo{
			{
				GpSegmentId: 0, SessId: 100, Pid: 10, Ccnt: 7, SliceId: 1,
				Cmdline:    "postgres: con100 cmd7 SELECT",
				ProcStat:   &pbc.ProcStat{Utime: utime, Stime: 5},
				ProcStatus: &pbc.ProcStatus{VmRss: utime * 10},
				ProcIo:     &pbc.ProcIO{ReadBytes: utime * 100},
				ProcSpill:  &pbc.ProcSpill{Size: utime * 1000, Files: int64(i + 1)},
			},
			{
				GpSegmentId: -1, SessId: 100, Pid: 9, Ccnt: 7, SliceId: 0,
				Cmdline:    "postgres: con100 cmd7 SELECT",
				ProcStat:   &pbc.ProcStat{Utime: utime / 2, Stime: 1},
				ProcStatus: &pbc.ProcStatus{VmRss: 50},
			},
		}, 3, 3)
	}

	replay, err := ps.GetQueryRuntimeReplay(&pbc.QueryKey{Ssid: 100, Ccnt: 7})
	require.NoError(t, err)
	require.Len(t, replay.Frames, 3)
	assert.Equal(t, []int64{0, 1}, replay.SliceIDs)
	assert.Equal(t, []int32{-1, 0}, replay.Segindexes)
	assert.Equal(t, base, replay.FirstSample)
	assert.Equal(t, base.Add(2*time.Minute), replay.LastSample)

	// The frame metric is the process value at that moment, not a delta.
	assert.Equal(t, int64(100), replay.Frames[0].Cells[1].RuntimeMetrics.Utime)
	assert.Equal(t, int64(250), replay.Frames[1].Cells[1].RuntimeMetrics.Utime)
	assert.Equal(t, int64(450), replay.Frames[2].Cells[1].RuntimeMetrics.Utime)
	assert.Equal(t, int64(450000), replay.Frames[2].Cells[1].RuntimeMetrics.ProcSpill.Size)
	assert.NotNil(t, replay.Frames[0].DataQuality)

	replay, err = ps.GetQueryRuntimeReplaySince(&pbc.QueryKey{Ssid: 100, Ccnt: 7}, base.Add(time.Minute))
	require.NoError(t, err)
	require.Len(t, replay.Frames, 2)
	assert.Equal(t, base.Add(time.Minute), replay.FirstSample)
}

func TestGetQueryRuntimeReplayEmptyAndNilKey(t *testing.T) {
	ps := NewProcfsStorage()
	replay, err := ps.GetQueryRuntimeReplay(&pbc.QueryKey{Ssid: 999, Ccnt: 1})
	require.NoError(t, err)
	assert.NotNil(t, replay)
	assert.Empty(t, replay.Frames)

	_, err = ps.GetQueryRuntimeReplay(nil)
	assert.Error(t, err)
}
