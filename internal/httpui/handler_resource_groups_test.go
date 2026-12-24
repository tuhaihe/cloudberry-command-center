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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/apache/cloudberry-command-center/internal/audit"
	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/workload"
)

type fakeResourceGroups struct {
	canManage bool
	result    *workload.GroupResult
	err       error
	applied   []workload.GroupChange
}

func (f *fakeResourceGroups) State(context.Context) (*workload.GroupState, error) {
	return &workload.GroupState{
		Groups: []*workload.ResourceGroup{{Name: "etl", Concurrency: 2}}, MaxConnections: 100, CanManage: f.canManage,
	}, f.err
}

func (f *fakeResourceGroups) IOStats(context.Context) ([]workload.GroupIORow, error) {
	return nil, workload.ErrNoIOStatistics
}

func (f *fakeResourceGroups) Preview(_ context.Context, change workload.GroupChange) (*workload.GroupPlan, error) {
	return &workload.GroupPlan{Statements: []string{string(change.Action) + " " + change.Group}}, f.err
}

func (f *fakeResourceGroups) Apply(_ context.Context, change workload.GroupChange) (*workload.GroupResult, error) {
	f.applied = append(f.applied, change)
	return f.result, f.err
}

// resourceGroupRequest sends a request of an administrator.
func resourceGroupRequest(t *testing.T, service *fakeResourceGroups, enabled bool, mode, method, path, body string) (*Server, *httptest.ResponseRecorder) {
	t.Helper()
	s := authTestServer(t, "")
	s.auditLog = audit.NewLogger("", 10)
	s.resourceManager = func(context.Context) (string, error) { return mode, nil }
	s.SetResourceGroupService(service, enabled)
	return s, serveResourceGroups(t, s, method, path, body)
}

func serveResourceGroups(t *testing.T, s *Server, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	s.RegisterRoutes(mux)
	token, err := s.authManager.Issue("alice", authn.RoleAdmin)
	require.NoError(t, err)
	r := httptest.NewRequest(method, "/api/workload/groups"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(&http.Cookie{Name: "cc_session", Value: token})
	w := httptest.NewRecorder()
	s.authMiddleware(mux).ServeHTTP(w, r)
	return w
}

func TestResourceGroupChangesNeedLogin(t *testing.T) {
	s, mux := newTestMux()
	service := &fakeResourceGroups{canManage: true}
	s.resourceManager = func(context.Context) (string, error) { return "group-v2", nil }
	s.SetResourceGroupService(service, true)
	r := httptest.NewRequest(http.MethodPost, "/api/workload/groups/drop", strings.NewReader(`{"group":"etl"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "auth.enabled")
	assert.Empty(t, service.applied)
}

func TestGetResourceGroups(t *testing.T) {
	for name, tc := range map[string]struct {
		enabled, canManage bool
		reason             string
	}{
		"off":       {false, true, groupEditDisabled},
		"no rights": {true, false, groupEditNoRights},
		"on":        {true, true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, w := resourceGroupRequest(t, &fakeResourceGroups{canManage: tc.canManage}, tc.enabled, "group-v2", http.MethodGet, "", "")
			require.Equal(t, http.StatusOK, w.Code)
			var response resourceGroupsResponse
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
			assert.Equal(t, resourceGroupEditStatus{Available: tc.reason == "", Reason: tc.reason}, response.Edit)
			require.Len(t, response.Groups, 1)
			assert.Equal(t, "etl", response.Groups[0].Name)
			// The settings are shown although there is no database for the usage.
			assert.NotEmpty(t, response.UsageError)
			assert.Nil(t, response.Groups[0].Running)
		})
	}
}

func TestResourceGroupsInQueueMode(t *testing.T) {
	service := &fakeResourceGroups{err: errors.New("must not be read")}
	_, w := resourceGroupRequest(t, service, true, "queue", http.MethodGet, "", "")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"supported":false`)
	_, w = resourceGroupRequest(t, service, true, "queue", http.MethodPost, "/drop", `{"group":"etl"}`)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Empty(t, service.applied)
}

func TestResourceGroupViews(t *testing.T) {
	number := func(v float64) *float64 { return &v }
	count := func(v int64) *int64 { return &v }
	views := resourceGroupViews([]*workload.ResourceGroup{{Name: "etl"}, {Name: "new"}}, []gp.ResourceGroupSample{
		{GroupName: "etl", NumRunning: count(2), NumQueueing: count(3)},
		{GroupName: "etl", Hostname: "sdw1", CPUUsage: number(40), MemoryUsageMB: number(201)},
		{GroupName: "dropped", NumRunning: count(1)},
	})
	require.Len(t, views, 2)
	assert.Equal(t, int64(2), *views[0].Running)
	assert.Equal(t, int64(3), *views[0].Queueing)
	assert.Equal(t, []resourceGroupHostUsage{{Hostname: "sdw1", CPUPercent: number(40), MemoryMB: number(201)}}, views[0].Hosts)
	assert.Nil(t, views[1].Running, "a group that was not measured yet has no counts")
}

func TestResourceGroupChangesAreOffByDefault(t *testing.T) {
	for _, path := range []string{"/preview", "/create", "/alter", "/drop", "/assign-role"} {
		service := &fakeResourceGroups{canManage: true}
		_, w := resourceGroupRequest(t, service, false, "group-v2", http.MethodPost, path, `{"group":"etl"}`)
		assert.Equal(t, http.StatusForbidden, w.Code, path)
		assert.Contains(t, w.Body.String(), "workload.group_edit_enabled", path)
		assert.Empty(t, service.applied, path)
	}
}

func TestResourceGroupChangeIsAuditedPerStatement(t *testing.T) {
	service := &fakeResourceGroups{result: &workload.GroupResult{Outcome: workload.OutcomePartial, Results: []workload.StatementResult{
		{SQL: "A", Status: workload.StatementApplied},
		{SQL: "B", Status: workload.StatementFailed, Error: "no"},
		{SQL: "C", Status: workload.StatementNotRun},
	}}}
	// The path decides about the action, not the body.
	s, w := resourceGroupRequest(t, service, true, "group-v2", http.MethodPost, "/alter", `{"action":"drop","group":"etl","settings":{"concurrency":5}}`)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"outcome":"partial"`)
	require.Len(t, service.applied, 1)
	assert.Equal(t, workload.GroupAlter, service.applied[0].Action)

	audited := map[string]string{}
	for _, entry := range s.auditLog.List(0) {
		assert.Equal(t, "action.resource-group-alter", entry.Action)
		audited[entry.Target] = entry.Outcome
	}
	assert.Equal(t, map[string]string{"A": "success", "B (failed)": "failure", "C (not_run)": "failure"}, audited)
}

func TestResourceGroupChangeErrors(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{workload.ErrGroupChangeInvalid, http.StatusBadRequest},
		{workload.ErrGroupChangeConflict, http.StatusConflict},
		{workload.ErrGroupNotFound, http.StatusNotFound},
		{errors.New("password=secret"), http.StatusBadGateway},
	} {
		s, w := resourceGroupRequest(t, &fakeResourceGroups{err: tc.err}, true, "group", http.MethodPost, "/assign-role", `{"group":"etl","role":"joe"}`)
		assert.Equal(t, tc.status, w.Code)
		assert.NotContains(t, w.Body.String(), "secret")
		assert.Equal(t, `group="etl" role="joe"`, s.auditLog.List(1)[0].Target)
	}
	_, w := resourceGroupRequest(t, &fakeResourceGroups{}, true, "group", http.MethodPost, "/alter", `{"group":"etl","settings":{"concurrency":"1; DROP"}}`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestResourceGroupHistory(t *testing.T) {
	const path = "/history?group=etl&from=2026-06-01T00:00:00Z&to=2026-06-02T00:00:00Z"
	_, w := resourceGroupRequest(t, &fakeResourceGroups{}, false, "group", http.MethodGet, path, "")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"available":false`)

	for query, status := range map[string]int{
		"?group=etl&from=2026-06-01T00:00:00Z&to=2026-06-02T00:00:00Z": http.StatusOK,
		"?from=2026-06-01T00:00:00Z":                                   http.StatusBadRequest,
		"?group=etl":                                                   http.StatusBadRequest,
		"?group=etl&from=2020-06-01T00:00:00Z&to=2026-06-02T00:00:00Z": http.StatusBadRequest,
	} {
		s, mux := newTestMux()
		history := &fakeMetricsHistory{}
		s.metricsHistory = history
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/workload/groups/history"+query, nil))
		assert.Equal(t, status, w.Code, query)
		if status == http.StatusOK {
			assert.Contains(t, w.Body.String(), `"available":true`)
			assert.Equal(t, "etl", history.calls[0].Host)
		}
	}
}
