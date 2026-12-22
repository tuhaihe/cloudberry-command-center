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

package grpc

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbm "github.com/apache/cloudberry-command-center/api/proto/agent_coordinator"
	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/coordinator"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

func newTestActionsServer(t *testing.T) *ActionsServer {
	t.Helper()
	z := zap.NewNop().Sugar()
	rq := storage.NewRunningQueriesStorage()
	sessStorage := gp.NewSessionsStorage(z, rq, nil)
	agg := storage.NewAggregatedStorage(z)
	bg := coordinator.NewBackgroundStorage(z, sessStorage, rq, agg, nil, nil, nil)
	return &ActionsServer{
		Logger:            z,
		Timeout:           5 * time.Second,
		BackgroundStorage: bg,
	}
}

func actionsServerNoDB(t *testing.T) *ActionsServer {
	t.Helper()
	return &ActionsServer{
		Logger:  zap.NewNop().Sugar(),
		Timeout: 5 * time.Second,
	}
}

func TestSessionMatchesTerminateSessionsRequest(t *testing.T) {
	t.Parallel()

	req := func(db, user string, qid uint64) *pbm.TerminateSessionsRequest {
		return &pbm.TerminateSessionsRequest{
			Database: db,
			Username: user,
			QueryId:  qid,
		}
	}

	sess := func(db, user string, qid uint64) *pbc.SessionState {
		s := &pbc.SessionState{
			SessionInfo: &pbc.SessionInfo{
				Database: db,
				User:     user,
			},
		}
		if qid != 0 {
			s.RunningQueryInfo = &pbc.QueryInfo{QueryId: qid}
		}
		return s
	}

	tests := []struct {
		name    string
		session *pbc.SessionState
		in      *pbm.TerminateSessionsRequest
		want    bool
	}{
		{
			name:    "nil session",
			session: nil,
			in:      req("db", "", 0),
			want:    false,
		},
		{
			name: "nil SessionInfo",
			session: &pbc.SessionState{
				SessionInfo: nil,
			},
			in:   req("db", "", 0),
			want: false,
		},
		{
			name:    "database match",
			session: sess("appdb", "alice", 0),
			in:      req("appdb", "", 0),
			want:    true,
		},
		{
			name:    "database mismatch",
			session: sess("other", "alice", 0),
			in:      req("appdb", "", 0),
			want:    false,
		},
		{
			name:    "username match",
			session: sess("appdb", "bob", 0),
			in:      req("", "bob", 0),
			want:    true,
		},
		{
			name:    "username mismatch",
			session: sess("appdb", "bob", 0),
			in:      req("", "carol", 0),
			want:    false,
		},
		{
			name:    "database and username both must match",
			session: sess("appdb", "bob", 0),
			in:      req("appdb", "bob", 0),
			want:    true,
		},
		{
			name:    "database ok username wrong",
			session: sess("appdb", "bob", 0),
			in:      req("appdb", "carol", 0),
			want:    false,
		},
		{
			name:    "query_id only matches",
			session: sess("appdb", "bob", 42),
			in:      req("", "", 42),
			want:    true,
		},
		{
			name:    "query_id mismatch",
			session: sess("appdb", "bob", 42),
			in:      req("", "", 99),
			want:    false,
		},
		{
			name:    "query_id filter requires RunningQueryInfo",
			session: sess("appdb", "bob", 0),
			in:      req("", "", 1),
			want:    false,
		},
		{
			name:    "combined database username query_id",
			session: sess("appdb", "bob", 7),
			in:      req("appdb", "bob", 7),
			want:    true,
		},
		{
			name:    "combined fails on wrong query_id",
			session: sess("appdb", "bob", 7),
			in:      req("appdb", "bob", 8),
			want:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := sessionMatchesTerminateSessionsRequest(tt.session, tt.in)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestTerminateSessions_RequiresFilter(t *testing.T) {
	srv := newTestActionsServer(t)
	ctx := context.Background()

	_, err := srv.TerminateSessions(ctx, &pbm.TerminateSessionsRequest{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "should specify")
}

func TestTerminateSessions_NoMatchingSessions_ReturnsNotFound(t *testing.T) {
	srv := newTestActionsServer(t)
	ctx := context.Background()

	resp, err := srv.TerminateSessions(ctx, &pbm.TerminateSessionsRequest{
		Database: "nonexistent_db",
	})
	require.Nil(t, resp)
	require.Equal(t, codes.NotFound, status.Code(err))
	require.Contains(t, err.Error(), "no matching sessions found")
}

func TestTerminateSessions_NilBackgroundStorage_ReturnsError(t *testing.T) {
	srv := actionsServerNoDB(t)
	ctx := context.Background()

	_, err := srv.TerminateSessions(ctx, &pbm.TerminateSessionsRequest{
		Database: "somedb",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not initialized")
}

func TestTerminateSessions_MatchingSessions_ReturnsResponses(t *testing.T) {
	srv := newTestActionsServer(t)

	err := srv.BackgroundStorage.SessionStorage.RefreshSessionList([]*gp.GpStatActivity{
		{SessID: 1, Datname: "appdb", Usename: "alice"},
		{SessID: 2, Datname: "otherdb", Usename: "bob"},
	}, false)
	require.NoError(t, err)

	ctx := context.Background()
	resp, err := srv.TerminateSessions(ctx, &pbm.TerminateSessionsRequest{
		Database: "appdb",
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	// Only the session matching "appdb" should appear in the response.
	require.Len(t, resp.TerminateResponse, 1)
	// CancelQuery fails because the database is not initialized in tests.
	assert.Equal(t, pbm.TerminateResponseStatusCode_TERMINATE_RESPONSE_STATUS_CODE_ERROR, resp.TerminateResponse[0].StatusCode)
}

func TestTerminateSessions_ForbiddenSessId_ReturnsPerSessionError(t *testing.T) {
	srv := newTestActionsServer(t)

	// SessID == 0 is forbidden; non-system username ensures the session passes
	// the NotSystemSession filter and is returned by GetAllSessions.
	err := srv.BackgroundStorage.SessionStorage.RefreshSessionList([]*gp.GpStatActivity{
		{SessID: 0, Datname: "appdb", Usename: "alice"},
	}, false)
	require.NoError(t, err)

	ctx := context.Background()
	resp, err := srv.TerminateSessions(ctx, &pbm.TerminateSessionsRequest{
		Database: "appdb",
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Len(t, resp.TerminateResponse, 1)
	assert.Equal(t, pbm.TerminateResponseStatusCode_TERMINATE_RESPONSE_STATUS_CODE_ERROR, resp.TerminateResponse[0].StatusCode)
	assert.Contains(t, resp.TerminateResponse[0].StatusText, "forbidden")
}

func TestTerminateSessions_NilSessionStorage_ReturnsError(t *testing.T) {
	srv := &ActionsServer{
		Logger:            zap.NewNop().Sugar(),
		Timeout:           5 * time.Second,
		BackgroundStorage: &coordinator.BackgroundStorage{},
	}
	ctx := context.Background()

	_, err := srv.TerminateSessions(ctx, &pbm.TerminateSessionsRequest{Database: "db"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not initialized")
}

func TestTerminateSessions_MixedSessions_ReturnsPerSessionResults(t *testing.T) {
	srv := newTestActionsServer(t)

	// SessID=0 is forbidden; SessID=3 is a regular session that will fail CancelQuery.
	err := srv.BackgroundStorage.SessionStorage.RefreshSessionList([]*gp.GpStatActivity{
		{SessID: 0, Datname: "appdb", Usename: "alice"},
		{SessID: 3, Datname: "appdb", Usename: "alice"},
	}, false)
	require.NoError(t, err)

	ctx := context.Background()
	resp, err := srv.TerminateSessions(ctx, &pbm.TerminateSessionsRequest{Database: "appdb"})
	require.NoError(t, err)
	require.NotNil(t, resp)
	require.Len(t, resp.TerminateResponse, 2)

	var hasForbidden, hasCancelError bool
	for _, r := range resp.TerminateResponse {
		assert.Equal(t, pbm.TerminateResponseStatusCode_TERMINATE_RESPONSE_STATUS_CODE_ERROR, r.StatusCode)
		if strings.Contains(r.StatusText, "forbidden") {
			hasForbidden = true
		}
		if strings.Contains(r.StatusText, "fail to terminate session") {
			hasCancelError = true
		}
	}
	assert.True(t, hasForbidden, "expected a forbidden response for SessID 0")
	assert.True(t, hasCancelError, "expected a cancel-error response for the regular session")
}

func TestMoveQueryToResourceGroup_NilQueryKey(t *testing.T) {
	srv := actionsServerNoDB(t)
	ctx := context.Background()

	_, err := srv.MoveQueryToResourceGroup(ctx, &pbm.MoveQueryToResourceGroupRequest{
		ResourceGroupName: "rg1",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot move empty query")
}

func TestMoveQueryToResourceGroup_EmptyResourceGroupName(t *testing.T) {
	srv := actionsServerNoDB(t)
	ctx := context.Background()

	_, err := srv.MoveQueryToResourceGroup(ctx, &pbm.MoveQueryToResourceGroupRequest{
		QueryKey:          &pbc.QueryKey{Ssid: 1, Ccnt: 1},
		ResourceGroupName: "",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot move query to empty resource group")
}

func TestMoveQueryToResourceGroup_DatabaseNotInitialized(t *testing.T) {
	srv := actionsServerNoDB(t)
	ctx := context.Background()

	_, err := srv.MoveQueryToResourceGroup(ctx, &pbm.MoveQueryToResourceGroupRequest{
		QueryKey:          &pbc.QueryKey{Ssid: 42, Ccnt: 1},
		ResourceGroupName: "default",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fail to move query to resource group")
}

func TestTerminateQuery_NilQueryKey(t *testing.T) {
	srv := actionsServerNoDB(t)
	ctx := context.Background()

	_, err := srv.TerminateQuery(ctx, &pbm.TerminateQueryRequest{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot cancel empty query")
}

// storeQuery saves a query event the way the collector on the coordinator
// reports it.
func storeQuery(t *testing.T, srv *ActionsServer, ssid, ccnt int32, queryStatus pbc.QueryStatus, level int64) {
	t.Helper()
	_, err := srv.BackgroundStorage.RQStorage.StoreInfoInStorage(
		storage.NewQueryKey(&pbc.QueryKey{Ssid: ssid, Ccnt: ccnt}, &pbc.SegmentKey{Dbid: 1, Segindex: -1}, storage.UnsetSliceId),
		int32(queryStatus), storage.MeasuredQueryTimes{}, &pbc.QueryInfo{},
		&pbc.AdditionalQueryInfo{NestedLevel: level, SliceId: storage.UnsetSliceId}, &pbc.GPMetrics{})
	require.NoError(t, err)
}

func TestTerminateQuery_ChecksCcnt(t *testing.T) {
	const (
		start = pbc.QueryStatus_QUERY_STATUS_START
		done  = pbc.QueryStatus_QUERY_STATUS_DONE
	)
	seen := time.Date(2026, 1, 2, 3, 4, 5, 123456000, time.UTC)
	tests := []struct {
		name string
		// onRead runs when the server reads the backend.
		setup, onRead func(t *testing.T, srv *ActionsServer)
		cancelErr     error
		wantSignal    bool
		wantCode      codes.Code
	}{
		{
			name:       "running query is cancelled",
			setup:      func(t *testing.T, srv *ActionsServer) { storeQuery(t, srv, 7, 5, start, 0) },
			wantSignal: true,
		},
		{
			name: "query of a function call is cancelled while a nested query runs",
			setup: func(t *testing.T, srv *ActionsServer) {
				storeQuery(t, srv, 7, 5, start, 0)
				storeQuery(t, srv, 7, 6, start, 1)
			},
			wantSignal: true,
		},
		{
			name: "session runs the next query",
			setup: func(t *testing.T, srv *ActionsServer) {
				storeQuery(t, srv, 7, 5, done, 0)
				storeQuery(t, srv, 7, 6, start, 0)
			},
			wantCode: codes.FailedPrecondition,
		},
		{
			name: "session runs the next query and the done event was lost",
			setup: func(t *testing.T, srv *ActionsServer) {
				storeQuery(t, srv, 7, 5, start, 0)
				storeQuery(t, srv, 7, 6, start, 0)
			},
			wantCode: codes.FailedPrecondition,
		},
		{
			name:     "query has ended and nothing runs",
			setup:    func(t *testing.T, srv *ActionsServer) { storeQuery(t, srv, 7, 5, done, 0) },
			wantCode: codes.FailedPrecondition,
		},
		{
			name:     "query is unknown",
			wantCode: codes.FailedPrecondition,
		},
		{
			name:     "query ends while the backend is read",
			setup:    func(t *testing.T, srv *ActionsServer) { storeQuery(t, srv, 7, 5, start, 0) },
			onRead:   func(t *testing.T, srv *ActionsServer) { storeQuery(t, srv, 7, 5, done, 0) },
			wantCode: codes.FailedPrecondition,
		},
		{
			name:       "database finds another query_start",
			setup:      func(t *testing.T, srv *ActionsServer) { storeQuery(t, srv, 7, 5, start, 0) },
			cancelErr:  gp.ErrQueryChanged,
			wantSignal: true,
			wantCode:   codes.FailedPrecondition,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newTestActionsServer(t)
			if tt.setup != nil {
				tt.setup(t, srv)
			}
			srv.SessionBackend = func(context.Context, int, string) (gp.SessionBackend, error) {
				if tt.onRead != nil {
					tt.onRead(t, srv)
				}
				return gp.SessionBackend{Pid: 100, QueryStart: &seen}, nil
			}
			called := false
			srv.CancelBackend = func(_ context.Context, ssid int, backend gp.SessionBackend, message string) error {
				called = true
				assert.Equal(t, "CC alice: 维护窗口", message)
				assert.Equal(t, 7, ssid)
				assert.Equal(t, gp.SessionBackend{Pid: 100, QueryStart: &seen}, backend)
				return tt.cancelErr
			}

			resp, err := srv.TerminateQuery(context.Background(), &pbm.TerminateQueryRequest{
				QueryKey:    &pbc.QueryKey{Ssid: 7, Ccnt: 5},
				Reason:      "维护窗口",
				RequestedBy: "alice",
			})
			assert.Equal(t, tt.wantSignal, called)
			assert.Equal(t, tt.wantCode, status.Code(err))
			if tt.wantCode == codes.OK {
				assert.Equal(t, pbm.TerminateResponseStatusCode_TERMINATE_RESPONSE_STATUS_CODE_SUCCESS, resp.GetStatusCode())
			} else {
				assert.Contains(t, err.Error(), "query 7/5 has already ended or changed")
			}
		})
	}
}

func TestTerminateSession_IgnoresRunningQuery(t *testing.T) {
	srv := newTestActionsServer(t)
	storeQuery(t, srv, 7, 5, pbc.QueryStatus_QUERY_STATUS_DONE, 0)
	terminated, message := 0, ""
	srv.TerminateBackend = func(_ context.Context, ssid int, text string) error {
		terminated, message = ssid, text
		return nil
	}
	resp, err := srv.TerminateSession(context.Background(), &pbm.TerminateSessionRequest{
		SessionKey:  &pbc.SessionKey{SessId: 7},
		Reason:      "maintenance",
		RequestedBy: "alice",
	})
	require.NoError(t, err)
	assert.Equal(t, pbm.TerminateResponseStatusCode_TERMINATE_RESPONSE_STATUS_CODE_SUCCESS, resp.GetStatusCode())
	assert.Equal(t, 7, terminated)
	assert.Equal(t, "CC alice: maintenance", message)
}

func TestTerminateQuery_NoStorage_ReturnsError(t *testing.T) {
	srv := actionsServerNoDB(t)
	_, err := srv.TerminateQuery(context.Background(), &pbm.TerminateQueryRequest{
		QueryKey: &pbc.QueryKey{Ssid: 7, Ccnt: 1},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not initialized")
}

func TestTerminateQuery_CancelFails_ReturnsErrorStatus(t *testing.T) {
	srv := newTestActionsServer(t)
	ctx := context.Background()

	resp, err := srv.TerminateQuery(ctx, &pbm.TerminateQueryRequest{
		QueryKey: &pbc.QueryKey{Ssid: 7, Ccnt: 1},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, pbm.TerminateResponseStatusCode_TERMINATE_RESPONSE_STATUS_CODE_ERROR, resp.StatusCode)
	assert.Equal(t, "fail to cancel query", resp.StatusText)
}

func TestTerminateSession_NilSessionKey(t *testing.T) {
	srv := actionsServerNoDB(t)
	ctx := context.Background()

	_, err := srv.TerminateSession(ctx, &pbm.TerminateSessionRequest{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot cancel empty session")
}

func TestTerminateSession_TerminateFails_ReturnsErrorStatus(t *testing.T) {
	srv := actionsServerNoDB(t)
	ctx := context.Background()

	resp, err := srv.TerminateSession(ctx, &pbm.TerminateSessionRequest{
		SessionKey: &pbc.SessionKey{SessId: 11},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, pbm.TerminateResponseStatusCode_TERMINATE_RESPONSE_STATUS_CODE_ERROR, resp.StatusCode)
	assert.Equal(t, "fail to terminate session", resp.StatusText)
}

func TestTerminateSessionForbiddenReason(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		session *pbc.SessionState
		want    string
	}{
		{
			name:    "nil session",
			session: nil,
			want:    "session is nil",
		},
		{
			name: "nil session key",
			session: &pbc.SessionState{
				SessionKey:  nil,
				SessionInfo: &pbc.SessionInfo{User: "alice"},
			},
			want: "session has no session key",
		},
		{
			name: "zero sess_id",
			session: &pbc.SessionState{
				SessionKey:  &pbc.SessionKey{SessId: 0},
				SessionInfo: &pbc.SessionInfo{User: "alice"},
			},
			want: "terminating session with sess_id 0 is forbidden",
		},
		{
			name: "gpadmin user",
			session: &pbc.SessionState{
				SessionKey:  &pbc.SessionKey{SessId: 1},
				SessionInfo: &pbc.SessionInfo{User: "gpadmin"},
			},
			want: "terminating gpadmin sessions is forbidden",
		},
		{
			name: "gpadmin case insensitive",
			session: &pbc.SessionState{
				SessionKey:  &pbc.SessionKey{SessId: 2},
				SessionInfo: &pbc.SessionInfo{User: "GpAdmin"},
			},
			want: "terminating gpadmin sessions is forbidden",
		},
		{
			name: "allowed",
			session: &pbc.SessionState{
				SessionKey:  &pbc.SessionKey{SessId: 3},
				SessionInfo: &pbc.SessionInfo{User: "alice"},
			},
			want: "",
		},
		{
			name: "no SessionInfo still allowed on user check",
			session: &pbc.SessionState{
				SessionKey:  &pbc.SessionKey{SessId: 4},
				SessionInfo: nil,
			},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := terminateSessionForbiddenReason(tt.session)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestTerminateSession_ZeroSessID_ReturnsError(t *testing.T) {
	srv := actionsServerNoDB(t)
	ctx := context.Background()

	_, err := srv.TerminateSession(ctx, &pbm.TerminateSessionRequest{
		SessionKey: &pbc.SessionKey{SessId: 0},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sess_id 0")
}

func TestTerminateSession_Gpadmin_ReturnsForbiddenStatus(t *testing.T) {
	srv := newTestActionsServer(t)
	ctx := context.Background()

	const sessID int32 = 77
	qKey := &pbc.QueryKey{Ssid: sessID, Tmid: 1, Ccnt: 1}
	srv.BackgroundStorage.SessionStorage.RegisterNewSessionQuery(nil, false, qKey, nil, 0)
	require.NoError(t, srv.BackgroundStorage.SessionStorage.UpdateSessionQuery(
		qKey,
		&pbc.QueryInfo{UserName: "gpadmin", DatabaseName: "db"},
		0,
		nil,
		false,
	))

	resp, err := srv.TerminateSession(ctx, &pbm.TerminateSessionRequest{
		SessionKey: &pbc.SessionKey{SessId: int64(sessID)},
	})
	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, pbm.TerminateResponseStatusCode_TERMINATE_RESPONSE_STATUS_CODE_ERROR, resp.StatusCode)
	assert.Equal(t, "terminating gpadmin session is forbidden", resp.StatusText)
}

func TestSingleTermination_MissingSession_ReturnsNotFound(t *testing.T) {
	srv := newTestActionsServer(t)
	srv.SessionBackend = func(_ context.Context, ssid int, _ string) (gp.SessionBackend, error) {
		return gp.SessionBackend{}, fmt.Errorf("%w: %d", gp.ErrSessionNotFound, ssid)
	}
	srv.TerminateBackend = func(_ context.Context, ssid int, _ string) error {
		return fmt.Errorf("%w: %d", gp.ErrSessionNotFound, ssid)
	}
	ctx := context.Background()

	queryResp, err := srv.TerminateQuery(ctx, &pbm.TerminateQueryRequest{
		QueryKey: &pbc.QueryKey{Ssid: 999999, Ccnt: 1},
	})
	assert.Nil(t, queryResp)
	assert.Equal(t, codes.NotFound, status.Code(err))

	sessionResp, err := srv.TerminateSession(ctx, &pbm.TerminateSessionRequest{
		SessionKey: &pbc.SessionKey{SessId: 999999},
	})
	assert.Nil(t, sessionResp)
	assert.Equal(t, codes.NotFound, status.Code(err))
}

func TestMoveQueryToResourceGroup_ResourceQueueMode_ReturnsFailedPrecondition(t *testing.T) {
	srv := actionsServerNoDB(t)
	srv.ResourceManager = func(context.Context) (string, error) { return "queue", nil }

	_, err := srv.MoveQueryToResourceGroup(context.Background(), &pbm.MoveQueryToResourceGroupRequest{
		QueryKey:          &pbc.QueryKey{Ssid: 1, Ccnt: 1},
		ResourceGroupName: "rg1",
	})
	require.Error(t, err)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "gp_resource_manager=queue")
}

func TestMoveQueryToResourceGroup_GroupMode_AttemptsMove(t *testing.T) {
	srv := actionsServerNoDB(t)
	srv.ResourceManager = func(context.Context) (string, error) { return "group-v2", nil }

	// The database is not initialized, so the move itself fails.
	_, err := srv.MoveQueryToResourceGroup(context.Background(), &pbm.MoveQueryToResourceGroupRequest{
		QueryKey:          &pbc.QueryKey{Ssid: 1, Ccnt: 1},
		ResourceGroupName: "rg1",
	})
	require.Error(t, err)
	assert.NotEqual(t, codes.FailedPrecondition, status.Code(err))
	assert.Contains(t, err.Error(), "fail to move query to resource group")
}
