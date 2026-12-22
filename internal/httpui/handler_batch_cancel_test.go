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

package httpui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/audit"
	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/coordinator"
	"github.com/apache/cloudberry-command-center/internal/gp"
	ygrpc "github.com/apache/cloudberry-command-center/internal/grpc"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

// storeRunningQuery makes the coordinator report ssid/ccnt as running.
func storeRunningQuery(t *testing.T, rq *storage.RunningQueriesStorage, ssid, ccnt int32) {
	t.Helper()
	_, err := rq.StoreInfoInStorage(
		storage.NewQueryKey(&pbc.QueryKey{Ssid: ssid, Ccnt: ccnt}, &pbc.SegmentKey{Dbid: 1, Segindex: -1}, storage.UnsetSliceId),
		int32(pbc.QueryStatus_QUERY_STATUS_START), storage.MeasuredQueryTimes{}, &pbc.QueryInfo{QueryText: "select 1"},
		&pbc.AdditionalQueryInfo{SliceId: storage.UnsetSliceId}, &pbc.GPMetrics{})
	require.NoError(t, err)
}

func postAction(handler http.Handler, path, body string, header map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	for name, value := range header {
		r.Header.Set(name, value)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func TestTerminateQueriesReportsAndAuditsEveryItem(t *testing.T) {
	rq := storage.NewRunningQueriesStorage()
	for _, ssid := range []int32{1, 3, 4} {
		storeRunningQuery(t, rq, ssid, 7)
	}
	var mu sync.Mutex
	signalled := map[int]string{}
	s, mux := newTestMux()
	s.auditLog = audit.NewLogger("", 10)
	s.actionServer = &ygrpc.ActionsServer{
		Logger: zap.NewNop().Sugar(), Timeout: time.Second,
		BackgroundStorage: &coordinator.BackgroundStorage{RQStorage: rq},
		SessionBackend: func(_ context.Context, ssid int, _ string) (gp.SessionBackend, error) {
			if ssid == 3 {
				return gp.SessionBackend{}, fmt.Errorf("%w: %d", gp.ErrSessionNotFound, ssid)
			}
			return gp.SessionBackend{Pid: ssid}, nil
		},
		CancelBackend: func(_ context.Context, ssid int, _ gp.SessionBackend, message string) error {
			mu.Lock()
			defer mu.Unlock()
			signalled[ssid] = message
			if ssid == 4 {
				return errors.New("permission denied")
			}
			return nil
		},
	}
	w := postAction(mux, "/api/action/terminate-queries",
		`{"queries":[{"ssid":1,"ccnt":7},{"ssid":2,"ccnt":7},{"ssid":3,"ccnt":7},{"ssid":4,"ccnt":7},{"ssid":1,"ccnt":7}],"reason":"维护\n窗口"}`, nil)
	require.Equal(t, http.StatusOK, w.Code)
	var response struct{ Results []batchCancelResult }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	statuses := map[int32]string{}
	for i, result := range response.Results {
		assert.EqualValues(t, i+1, result.SSID, "results keep the request order")
		assert.EqualValues(t, 7, result.CCNT)
		statuses[result.SSID] = result.Status
	}
	assert.Equal(t, map[int32]string{1: "cancelled", 2: "changed", 3: "not_found", 4: "failed"}, statuses)
	assert.Equal(t, map[int]string{1: "CC: 维护 窗口", 4: "CC: 维护 窗口"}, signalled, "no signal without a match")

	audited, ids := map[string]int{}, map[string]bool{}
	for _, entry := range s.auditLog.List(0) {
		assert.Equal(t, "action.terminate-queries", entry.Action)
		audited[entry.Target+" "+entry.Outcome] = entry.Status
		ids[entry.ID] = true
	}
	assert.Equal(t, map[string]int{
		`ssid=1 ccnt=7 reason="维护 窗口" success`: http.StatusOK,
		`ssid=2 ccnt=7 reason="维护 窗口" failure`: http.StatusConflict,
		`ssid=3 ccnt=7 reason="维护 窗口" failure`: http.StatusNotFound,
		`ssid=4 ccnt=7 reason="维护 窗口" failure`: http.StatusInternalServerError,
	}, audited)
	assert.Len(t, ids, 4, "audit IDs are unique")
}

func TestTerminateQueriesLimitsConcurrency(t *testing.T) {
	rq := storage.NewRunningQueriesStorage()
	var body []string
	for ssid := int32(1); ssid <= maxBatchCancelQueries; ssid++ {
		storeRunningQuery(t, rq, ssid, 1)
		body = append(body, fmt.Sprintf(`{"ssid":%d,"ccnt":1}`, ssid))
	}
	var mu sync.Mutex
	active, most, total := 0, 0, 0
	s, mux := newTestMux()
	s.actionServer = &ygrpc.ActionsServer{
		Logger: zap.NewNop().Sugar(), Timeout: time.Second,
		BackgroundStorage: &coordinator.BackgroundStorage{RQStorage: rq},
		SessionBackend:    func(context.Context, int, string) (gp.SessionBackend, error) { return gp.SessionBackend{}, nil },
		CancelBackend: func(context.Context, int, gp.SessionBackend, string) error {
			mu.Lock()
			active++
			total++
			most = max(most, active)
			mu.Unlock()
			time.Sleep(time.Millisecond)
			mu.Lock()
			active--
			mu.Unlock()
			return nil
		},
	}
	w := postAction(mux, "/api/action/terminate-queries", `{"queries":[`+strings.Join(body, ",")+`]}`, nil)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, maxBatchCancelQueries, total)
	assert.Equal(t, batchCancelConcurrency, most)
}

func TestTerminateQueriesRejectsBadRequests(t *testing.T) {
	s, mux := newTestMux()
	s.actionServer = &ygrpc.ActionsServer{Logger: zap.NewNop().Sugar(), Timeout: time.Second}
	tooMany := `{"queries":[` + strings.TrimSuffix(strings.Repeat(`{"ssid":1,"ccnt":1},`, maxBatchCancelQueries+1), ",") + `]}`
	for name, tc := range map[string]struct {
		body   string
		header map[string]string
		want   int
	}{
		"empty":        {`{"queries":[]}`, nil, http.StatusBadRequest},
		"missing ssid": {`{"queries":[{"ccnt":1}]}`, nil, http.StatusBadRequest},
		"too many":     {tooMany, nil, http.StatusBadRequest},
		"content type": {`{"queries":[{"ssid":1}]}`, map[string]string{"Content-Type": "text/plain"}, http.StatusUnsupportedMediaType},
		"origin":       {`{"queries":[{"ssid":1}]}`, map[string]string{"Origin": "https://evil.example"}, http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, postAction(mux, "/api/action/terminate-queries", tc.body, tc.header).Code)
		})
	}
}

func TestCancelNeedsOperatorAndNamesTheUser(t *testing.T) {
	rq := storage.NewRunningQueriesStorage()
	storeRunningQuery(t, rq, 1, 7)
	var messages []string
	s := authTestServer(t, "")
	s.actionServer = &ygrpc.ActionsServer{
		Logger: zap.NewNop().Sugar(), Timeout: time.Second,
		BackgroundStorage: &coordinator.BackgroundStorage{RQStorage: rq},
		SessionBackend:    func(context.Context, int, string) (gp.SessionBackend, error) { return gp.SessionBackend{}, nil },
		CancelBackend: func(_ context.Context, _ int, _ gp.SessionBackend, message string) error {
			messages = append(messages, message)
			return nil
		},
		TerminateBackend: func(_ context.Context, _ int, message string) error {
			messages = append(messages, message)
			return nil
		},
	}
	mux := http.NewServeMux()
	s.RegisterRoutes(mux)
	call := func(role authn.Role, path, body string) int {
		token, err := s.authManager.Issue("alice", role)
		require.NoError(t, err)
		return postAction(s.authMiddleware(mux), path, body, map[string]string{"Cookie": "cc_session=" + token}).Code
	}
	requests := map[string]string{
		"/api/action/terminate-queries": `{"queries":[{"ssid":1,"ccnt":7}],"reason":"why"}`,
		"/api/action/terminate-query":   `{"ssid":1,"ccnt":7,"reason":"why"}`,
		"/api/action/terminate-session": `{"sess_id":1,"reason":"why"}`,
	}
	// What basic may cancel is in TestCancelIsLimitedToOwnQueries.
	assert.Equal(t, http.StatusForbidden, call(authn.RoleBasic, "/api/action/terminate-session", requests["/api/action/terminate-session"]))
	assert.Empty(t, messages)
	for path, body := range requests {
		assert.Equal(t, http.StatusOK, call(authn.RoleOperator, path, body), path)
	}
	assert.Equal(t, []string{"CC alice: why", "CC alice: why", "CC alice: why"}, messages)
	for _, entry := range s.auditLog.List(0) {
		assert.Contains(t, entry.Target, `reason="why"`)
	}
}
