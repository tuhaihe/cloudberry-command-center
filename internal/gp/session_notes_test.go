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

package gp

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

type noteFixture struct {
	t  *testing.T
	rq *storage.RunningQueriesStorage
	s  *SessionsStorage
}

func newNoteFixture(t *testing.T) *noteFixture {
	rq := storage.NewRunningQueriesStorage()
	return &noteFixture{t: t, rq: rq, s: NewSessionsStorage(zap.NewNop().Sugar(), rq, nil)}
}

func (f *noteFixture) event(ccnt, level int32, status pbc.QueryStatus) *storage.RunningQuery {
	f.t.Helper()
	key := &pbc.QueryKey{Ssid: 7, Ccnt: ccnt}
	add := &pbc.AdditionalQueryInfo{NestedLevel: int64(level)}
	info := &pbc.QueryInfo{UserName: "etl"}
	isNew, err := f.rq.StoreInfoInStorage(storage.NewQueryKey(key, &pbc.SegmentKey{Segindex: -1}, 0),
		int32(status), storage.MeasuredQueryTimes{}, info, add, &pbc.GPMetrics{})
	require.NoError(f.t, err)
	require.NoError(f.t, f.s.UpdateSessionQuery(key, info, int32(status), add, isNew))
	query, ok := f.rq.GetQuery(storage.QueryKey{Ssid: 7, Ccnt: ccnt})
	require.True(f.t, ok)
	return query
}

func (f *noteFixture) list(at time.Time, application string, queryStart time.Time, waiting bool) {
	row := &GpStatActivity{SessID: 7, ApplicationName: &application, QueryStart: &queryStart, ListedAt: at}
	if waiting {
		seconds := at.Sub(queryStart).Seconds()
		row.QueuedSeconds = &seconds
	}
	f.s.NoteSessions([]*GpStatActivity{row})
}

const (
	statusStart = pbc.QueryStatus_QUERY_STATUS_START
	statusDone  = pbc.QueryStatus_QUERY_STATUS_DONE
)

func TestQueryTakesApplicationAndQueueWait(t *testing.T) {
	f := newNoteFixture(t)
	started := time.Now().Add(-time.Minute)
	f.list(started.Add(5*time.Second), "loader", started, true)
	f.list(started.Add(20*time.Second), "loader", started, false)

	first := f.event(1, 0, statusStart)
	assert.Equal(t, "loader", *first.ApplicationName)
	assert.Equal(t, 20*time.Second, first.Queued)

	// A listing that is older than the start must not count the wait again.
	f.list(started.Add(21*time.Second), "loader", started, true)
	assert.Equal(t, 20*time.Second, f.event(1, 0, statusDone).Queued)
	assert.Zero(t, f.event(2, 0, statusStart).Queued)
}

func TestQueueWaitEndsWhenTheQueryStarts(t *testing.T) {
	f := newNoteFixture(t)
	started := time.Now().Add(-time.Minute)
	f.list(started.Add(5*time.Second), "", started, true)
	query := f.event(1, 0, statusStart)
	assert.InDelta(t, 60, query.Queued.Seconds(), 5)
	assert.Equal(t, "", *query.ApplicationName, "an empty name is known")
}

func TestApplicationIsUnknownUntilTheSessionIsListed(t *testing.T) {
	f := newNoteFixture(t)
	assert.Nil(t, f.event(1, 0, statusStart).ApplicationName)
	assert.Nil(t, f.s.ApplicationName(7))
	f.list(time.Now(), "psql", time.Now(), false)
	assert.Equal(t, "psql", *f.s.ApplicationName(7))

	other := &GpStatActivity{SessID: 8, ListedAt: time.Now().Add(noteTTL + time.Minute)}
	f.s.NoteSessions([]*GpStatActivity{other})
	assert.Nil(t, f.s.ApplicationName(7), "the note of a closed session expires")
}

func TestHasCallerOnlyInsideAReportedQuery(t *testing.T) {
	f := newNoteFixture(t)
	assert.False(t, f.event(1, 0, statusStart).HasCaller)
	assert.True(t, f.event(2, 1, statusStart).HasCaller)
	f.event(2, 1, statusDone)
	f.event(1, 0, statusDone)
	// A DO block is not reported, only the queries in it.
	assert.False(t, f.event(4, 1, statusStart).HasCaller)
	assert.True(t, f.event(5, 2, statusStart).HasCaller)
}
