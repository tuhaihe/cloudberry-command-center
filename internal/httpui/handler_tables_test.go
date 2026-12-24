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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/audit"
	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/metricshistory"
	"github.com/apache/cloudberry-command-center/internal/recommendations"
)

const scanState = `{"format": 1, "databases": [{"database": "shop", "scannedAt": "2026-05-01T01:00:00Z",
  "activity": {"source": "gp_relaccess_stats", "relaccess": "active", "observedSince": "2026-01-01T00:00:00Z"},
  "tables": [
    {"schema": "public", "table": "old", "oid": 1, "tableBytes": 500, "observedSince": "2026-01-01T00:00:00Z"},
    {"schema": "public", "table": "new", "oid": 2, "tableBytes": 900, "observedSince": "2026-04-30T00:00:00Z"}],
  "recommendations": [{"id": "1", "kind": "REINDEX", "database": "shop", "table": "old"}]}]}`

// scanServer has the result of one scan, and a scan loop that does not run.
func scanServer(t *testing.T) *Server {
	t.Helper()
	cfg := config.DefaultRecommendationsConfig()
	cfg.StateFile = filepath.Join(t.TempDir(), "scan.json")
	require.NoError(t, os.WriteFile(cfg.StateFile, []byte(scanState), 0o600))
	service, err := recommendations.NewService(cfg, nil, zap.NewNop().Sugar())
	require.NoError(t, err)
	server := authTestServer(t, "")
	server.auditLog = audit.NewLogger("", 10)
	server.SetRecommendationsService(service)
	return server
}

func callAs(t *testing.T, server *Server, role authn.Role, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	server.RegisterRoutes(mux)
	token, err := server.authManager.Issue("alice", role)
	require.NoError(t, err)
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "cc_session", Value: token})
	rec := httptest.NewRecorder()
	server.authMiddleware(mux).ServeHTTP(rec, req)
	return rec
}

func TestTableActivityEndpoint(t *testing.T) {
	server := scanServer(t)
	rec := callAs(t, server, authn.RoleBasic, http.MethodGet, "/api/tables/activity?days=90&use=cold", "")
	require.Equal(t, http.StatusOK, rec.Code)
	var page recommendations.ActivityPage
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &page))
	require.Len(t, page.Items, 1)
	assert.Equal(t, "old", page.Items[0].Table)
	assert.Equal(t, int64(500), page.Cold.Bytes)
	assert.Equal(t, 1, page.Unclear.Tables, "observed for one day only")

	for _, query := range []string{"days=0", "days=x", "use=warm", "sort=owner", "minBytes=-1", "page=0", "pageSize=100000"} {
		rec = callAs(t, server, authn.RoleBasic, http.MethodGet, "/api/tables/activity?"+query, "")
		assert.Equal(t, http.StatusBadRequest, rec.Code, query)
	}
}

func TestScanScheduleEndpoint(t *testing.T) {
	server := scanServer(t)
	const path = "/api/recommendations/schedule"
	save := func(role authn.Role, body string) int {
		return callAs(t, server, role, http.MethodPost, path, body).Code
	}
	valid := `{"enabled": true, "start": "22:00", "end": "02:00", "version": 0}`
	assert.Equal(t, http.StatusForbidden, save(authn.RoleOperator, valid))
	assert.Equal(t, http.StatusBadRequest, save(authn.RoleAdmin, `{"enabled": true, "start": "24:00", "end": "02:00", "version": 0}`))
	assert.Equal(t, http.StatusOK, save(authn.RoleAdmin, valid))
	entry := server.auditLog.List(1)[0]
	assert.Contains(t, entry.Target, "old=01:00-05:00 new=22:00-02:00")
	assert.Equal(t, "alice", entry.User)
	assert.Equal(t, http.StatusConflict, save(authn.RoleAdmin, valid), "version 0 is outdated now")
	assert.Equal(t, "failure", server.auditLog.List(1)[0].Outcome)
}

func TestRunScanEndpoint(t *testing.T) {
	server := scanServer(t)
	assert.Equal(t, http.StatusForbidden, callAs(t, server, authn.RoleBasic, http.MethodPost, "/api/recommendations/run", "{}").Code)
	assert.Equal(t, http.StatusServiceUnavailable,
		callAs(t, server, authn.RoleOperator, http.MethodPost, "/api/recommendations/run", "{}").Code, "the scan loop does not run")
}

func TestRecommendationsEndpoint(t *testing.T) {
	rec := callAs(t, scanServer(t), authn.RoleBasic, http.MethodGet, "/api/recommendations", "")
	require.Equal(t, http.StatusOK, rec.Code)
	var response recommendationsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
	assert.Equal(t, map[string]int{"REINDEX": 1}, response.Counts)
	require.Len(t, response.Databases, 1)
	assert.Equal(t, 2, response.Databases[0].Tables)
}

type stubTableHistory struct{ err error }

func (s stubTableHistory) TableGrowth(context.Context, metricshistory.GrowthQuery) (*metricshistory.GrowthReport, error) {
	return nil, s.err
}

func (s stubTableHistory) TableHistory(context.Context, string, string, string, time.Time) ([]metricshistory.SizePoint, error) {
	return nil, s.err
}

func (s stubTableHistory) DiskForecasts(context.Context) ([]metricshistory.DiskForecast, error) {
	return nil, s.err
}

func TestSizeHistoryStates(t *testing.T) {
	for name, tc := range map[string]struct {
		history tableHistory
		status  int
		reason  string
	}{
		"without ClickHouse": {nil, http.StatusOK, sizeHistoryUnavailable},
		"old schema":         {stubTableHistory{&clickhouse.Exception{Code: 60}}, http.StatusOK, sizeHistoryOutdated},
		"no answer":          {stubTableHistory{errors.New("timeout")}, http.StatusBadGateway, ""},
	} {
		t.Run(name, func(t *testing.T) {
			server := scanServer(t)
			server.tableHistory = tc.history
			for _, path := range []string{"/api/tables/growth", "/api/tables/history?database=shop&schema=public&table=old"} {
				rec := callAs(t, server, authn.RoleBasic, http.MethodGet, path, "")
				require.Equal(t, tc.status, rec.Code, path)
				if tc.status != http.StatusOK {
					assert.NotContains(t, rec.Body.String(), "timeout", "details stay in the log")
					continue
				}
				var response struct {
					Use     *recommendations.TableUse `json:"use"`
					History historyState              `json:"history"`
				}
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
				assert.False(t, response.History.Available)
				assert.Equal(t, tc.reason, response.History.Reason)
				assert.Equal(t, strings.Contains(path, "history?"), response.Use != nil)
			}
		})
	}
	rec := callAs(t, scanServer(t), authn.RoleBasic, http.MethodGet, "/api/tables/history?database=shop", "")
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}
