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
	"context"
	"database/sql/driver"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/storage"
)

func TestClientSessionsHasEverySessionOfAUser(t *testing.T) {
	s := NewSessionsStorage(zap.NewNop().Sugar(), storage.NewRunningQueriesStorage(), nil)
	start := time.Unix(1700000000, 0)
	query, state := "SELECT 1", "active"
	require.NoError(t, s.RefreshSessionList([]*GpStatActivity{
		{SessID: 1, UsesysID: 16400, Usename: "bob", Query: &query, State: &state, QueryStart: &start},
		{SessID: 2, UsesysID: 16400, Usename: "bob"}, // never ran a query
		{SessID: 3, Usename: "system"},
	}, true))
	sessions, err := s.ClientSessions()
	require.NoError(t, err)
	found := make(map[int64]ClientSession)
	for _, session := range sessions {
		found[session.State.GetSessionKey().GetSessId()] = session
	}
	require.Len(t, found, 2)
	assert.Equal(t, "bob", found[1].LoginUser)
	assert.Equal(t, query, found[1].ListedQuery)
	assert.Equal(t, start, found[1].ListedQueryStart)
	assert.Contains(t, found, int64(2))
}

func TestActionsNeedTheSameStatement(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 123456000, time.UTC)
	session := LiveSession{SessID: 7, Pid: 100, State: "active", BackendStart: &start, QueryStart: &start, StateChange: &start}
	for function, act := range map[string]func(context.Context, LiveSession, string) error{
		"pg_cancel_backend(pid, ": CancelIfSame, "pg_terminate_backend(pid, ": TerminateIfSame,
		"pg_catalog.pg_resgroup_move_query(pid, ": MoveIfSame,
	} {
		fake := &fakeCoordinator{columns: []string{"Result"}, rows: [][]driver.Value{{true}}}
		useFakeCoordinator(t, fake)
		require.NoError(t, act(context.Background(), session, "x"))
		assert.Contains(t, fake.query, function)
		for _, column := range []string{"pid = ", "backend_start IS NOT DISTINCT", "query_start IS NOT DISTINCT", "state_change IS NOT DISTINCT", "COALESCE(state, '') = ", "NOT CAST(", "'resource queue'"} {
			assert.Contains(t, fake.query, column)
		}

		fake.rows = nil
		require.ErrorIs(t, act(context.Background(), session, "x"), ErrStatementChanged)
		fake.rows = [][]driver.Value{{false}}
		require.EqualError(t, act(context.Background(), session, "x"), "the database refused the action")
	}

	useFakeCoordinator(t, &fakeCoordinator{columns: []string{"SessID"}})
	_, err := GetLiveSession(context.Background(), 7)
	require.ErrorIs(t, err, ErrSessionNotFound)
}
