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

package grpc_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"

	pbm "github.com/apache/cloudberry-command-center/api/proto/agent_coordinator"
	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/grpc"
)

func TestHideOwnSessions(t *testing.T) {
	const (
		own = iota + 501
		otherRoleSameName
		sameRoleOtherName
		sqlEditor
		notListedYet
	)
	ctx := context.Background()
	lister := NewMockStatActivityLister(gomock.NewController(t))
	clientSet, cleanup := setupGRPCClientSet(t, lister)
	defer cleanup()

	activity := func(sessID int, user, app string) *gp.GpStatActivity {
		return &gp.GpStatActivity{SessID: sessID, Pid: sessID, Usename: user, Datname: "db", ApplicationName: &app}
	}
	listed := []*gp.GpStatActivity{
		activity(own, "cc", config.OwnApplicationName),
		activity(otherRoleSameName, "alice", config.OwnApplicationName),
		activity(sameRoleOtherName, "cc", "psql"),
		activity(sqlEditor, "cc", config.OwnApplicationName+"-sql-editor"),
	}
	for sessID := own; sessID <= notListedYet; sessID++ {
		_, err := clientSet.SetQueryInfoClient().SetMetricQuery(ctx, &pb.SetQueryReq{
			QueryStatus: pbc.QueryStatus_QUERY_STATUS_START,
			QueryKey:    &pbc.QueryKey{Ssid: int32(sessID), Ccnt: 1},
			SegmentKey:  &pbc.SegmentKey{Segindex: -1},
			QueryInfo:   &pbc.QueryInfo{UserName: "cc", DatabaseName: "db", QueryText: "select 1"},
		})
		require.NoError(t, err)
	}
	server := grpc.NewGetCoordinatorInfoServer("test", zap.NewNop().Sugar(), 0, clientSet.backgroundStorage, time.Minute, false)
	server.SetServiceRole("cc")

	ids := func(response *pbm.GetGPSessionsResponse) []int64 {
		result := make([]int64, 0)
		for _, state := range response.SessionsState {
			result = append(result, state.SessionKey.SessId)
		}
		return result
	}
	// Four rows fit on one page only if the own row is left out before paging.
	hide := &pbm.GetGPQueriesReq{RunningOnly: true, PageSize: 4, HideOwn: true}
	everything := []int64{own, otherRoleSameName, sameRoleOtherName, sqlEditor, notListedYet}

	t.Run("nothing is hidden when pg_stat_activity cannot be read", func(t *testing.T) {
		lister.EXPECT().List(gomock.Any()).Return(nil, errors.New("no connection"))
		response, err := server.GetGPQueries(ctx, &pbm.GetGPQueriesReq{RunningOnly: true, HideOwn: true})
		require.NoError(t, err)
		assert.ElementsMatch(t, everything, ids(response))
		assert.Zero(t, response.HiddenOwnCount)
	})

	lister.EXPECT().List(gomock.Any()).AnyTimes().Return(listed, nil)

	t.Run("queries", func(t *testing.T) {
		response, err := server.GetGPQueries(ctx, hide)
		require.NoError(t, err)
		assert.ElementsMatch(t, everything[1:], ids(response))
		assert.Empty(t, response.NextPageToken)
		assert.Equal(t, int64(1), response.HiddenOwnCount)
	})

	t.Run("rows of other filters are not counted as hidden", func(t *testing.T) {
		response, err := server.GetGPQueries(ctx, &pbm.GetGPQueriesReq{
			HideOwn: true,
			Filter:  []*pbm.SessionFilter{{FieldName: pbm.SessionFilterEnum_SESSION_FILTER_USER, Value: "bob"}},
		})
		require.NoError(t, err)
		assert.Empty(t, response.SessionsState)
		assert.Zero(t, response.HiddenOwnCount)
	})

	t.Run("internal callers see everything by default", func(t *testing.T) {
		response, err := server.GetGPQueries(ctx, &pbm.GetGPQueriesReq{})
		require.NoError(t, err)
		assert.ElementsMatch(t, everything, ids(response))
		assert.Zero(t, response.HiddenOwnCount)
	})

	t.Run("sessions and totals agree", func(t *testing.T) {
		response, err := server.GetGPSessions(ctx, &pbm.GetGPSessionsReq{ShowSystem: true, HideOwn: true})
		require.NoError(t, err)
		assert.ElementsMatch(t, []int64{otherRoleSameName, sameRoleOtherName, sqlEditor}, ids(response))
		assert.Equal(t, int64(1), response.HiddenOwnCount)

		totals, err := server.GetTotalSessionsStat(ctx, &pbm.GetTotalSessionsReq{HideOwn: true})
		require.NoError(t, err)
		count := 0.0
		for _, stat := range totals.SessionsStat {
			count += stat.Count
		}
		assert.Equal(t, float64(len(response.SessionsState)), count)
		assert.Equal(t, int64(1), totals.HiddenOwnCount)
	})

	t.Run("hide_empty_queries keeps the option", func(t *testing.T) {
		response, err := server.GetGPSessions(ctx, &pbm.GetGPSessionsReq{HideEmptyQueries: true, HideOwn: true})
		require.NoError(t, err)
		assert.NotContains(t, ids(response), int64(own))
		assert.Equal(t, int64(1), response.HiddenOwnCount)
	})

	t.Run("without a service role nothing is hidden", func(t *testing.T) {
		server.SetServiceRole("")
		response, err := server.GetGPQueries(ctx, &pbm.GetGPQueriesReq{HideOwn: true})
		require.NoError(t, err)
		assert.Contains(t, ids(response), int64(own))
	})
}
