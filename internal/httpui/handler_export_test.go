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
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/audit"
	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/coordinator"
	"github.com/apache/cloudberry-command-center/internal/csvcell"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/gp/stat_activity"
	ygrpc "github.com/apache/cloudberry-command-center/internal/grpc"
	"github.com/apache/cloudberry-command-center/internal/queryhistory"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

const largeID = "18446744073709551615"

func getPath(handler http.Handler, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

// csvRecords returns the rows of a CSV body as maps by column name.
func csvRecords(t *testing.T, body string) []map[string]string {
	t.Helper()
	lines, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	require.NoError(t, err)
	require.NotEmpty(t, lines)
	records := make([]map[string]string, 0, len(lines)-1)
	for _, line := range lines[1:] {
		record := map[string]string{}
		for i, name := range lines[0] {
			record[name] = line[i]
		}
		records = append(records, record)
	}
	return records
}

func fakeHistoryExport(truncated bool, readErr error, rows ...*queryhistory.ExportRow) func(context.Context, queryhistory.SearchParams, int) (*queryhistory.Export, error) {
	return func(context.Context, queryhistory.SearchParams, int) (*queryhistory.Export, error) {
		return &queryhistory.Export{Truncated: truncated, Rows: func(yield func(*queryhistory.ExportRow, error) bool) {
			for _, row := range rows {
				if !yield(row, nil) {
					return
				}
			}
			if readErr != nil {
				yield(nil, readErr)
			}
		}}, nil
	}
}

func historyExportRow() *queryhistory.ExportRow {
	return &queryhistory.ExportRow{QuerySummary: queryhistory.QuerySummary{
		SessID: 7, QueryID: largeID, PlanID: largeID, QueryText: "=1+1,\n\"x\"", UserName: "-alice", Calls: -1, Completed: true,
	}}
}

func TestExportHistoryFormats(t *testing.T) {
	s, mux := newTestMux()
	s.auditLog = audit.NewLogger("", 10)
	s.exportHistory = fakeHistoryExport(true, nil, historyExportRow(), historyExportRow())

	w := getPath(mux, "/api/history/export?user=ali&page=3")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "text/csv; charset=utf-8", w.Header().Get("Content-Type"))
	assert.Regexp(t, `^attachment; filename="history-[0-9-]+\.csv"$`, w.Header().Get("Content-Disposition"))
	assert.Equal(t, "true", w.Header().Get("X-Truncated"))
	records := csvRecords(t, w.Body.String())
	require.Len(t, records, 2)
	assert.Equal(t, "'=1+1,\n\"x\"", records[0]["queryText"])
	assert.Equal(t, "'-alice", records[0]["user"])
	assert.Equal(t, "-1", records[0]["calls"], "numbers are not escaped")
	assert.Equal(t, largeID, records[0]["queryId"])

	w = getPath(mux, "/api/history/export?format=json")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/json; charset=utf-8", w.Header().Get("Content-Type"))
	assert.Regexp(t, `\.json"$`, w.Header().Get("Content-Disposition"))
	assert.Equal(t, "true", w.Header().Get("X-Truncated"))
	var body struct {
		GeneratedAt time.Time
		Truncated   bool
		Rows        []map[string]any
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.WithinDuration(t, time.Now(), body.GeneratedAt, time.Minute)
	assert.True(t, body.Truncated)
	require.Len(t, body.Rows, 2)
	assert.Equal(t, "=1+1,\n\"x\"", body.Rows[0]["queryText"], "JSON values are unmodified")
	assert.Equal(t, "-alice", body.Rows[0]["user"])
	assert.Equal(t, -1.0, body.Rows[0]["calls"])
	assert.Equal(t, true, body.Rows[0]["completed"])
	assert.Equal(t, largeID, body.Rows[0]["queryId"])
	assert.Equal(t, largeID, body.Rows[0]["planId"])

	entries := map[string]string{}
	for _, entry := range s.auditLog.List(0) {
		assert.Equal(t, "export.history", entry.Action)
		entries[entry.Target] = entry.Outcome
	}
	assert.Equal(t, map[string]string{
		`format=csv rows=2 truncated=true filters="user=ali"`: "success",
		`format=json rows=2 truncated=true filters=""`:        "success",
	}, entries)
}

// Every CSV column of the history export is also a JSON field.
func TestHistoryExportColumnsMatchJSON(t *testing.T) {
	data, err := json.Marshal(historyExportRow())
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(data, &fields))
	assert.Len(t, historyExportColumns, len(fields))
	for _, column := range historyExportColumns {
		assert.Contains(t, fields, column.name)
	}
}

func TestExportWithoutRowsIsComplete(t *testing.T) {
	s, mux := newTestMux()
	s.exportHistory = fakeHistoryExport(false, nil)
	w := getPath(mux, "/api/history/export?format=json")
	assert.Empty(t, w.Header().Get("X-Truncated"))
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, false, body["truncated"])
	assert.Equal(t, []any{}, body["rows"])
	assert.Empty(t, csvRecords(t, getPath(mux, "/api/history/export").Body.String()))
}

func TestExportAbortsWhenRowsFail(t *testing.T) {
	s, mux := newTestMux()
	s.auditLog = audit.NewLogger("", 10)
	s.exportHistory = fakeHistoryExport(false, errors.New("connection reset"), historyExportRow())
	server := httptest.NewServer(mux)
	defer server.Close()
	for _, format := range []string{"csv", "json"} {
		resp, err := http.Get(server.URL + "/api/history/export?format=" + format)
		if err == nil {
			_, err = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
		}
		assert.Error(t, err, format)
	}
	entries := s.auditLog.List(0)
	require.Len(t, entries, 2)
	for _, entry := range entries {
		assert.Equal(t, "failure", entry.Outcome)
	}
}

func TestExportRejectsBadRequests(t *testing.T) {
	s, mux := newTestMux()
	for _, path := range []string{"/api/history/export", "/api/queries/export", "/api/sessions/export"} {
		assert.Equal(t, http.StatusBadRequest, getPath(mux, path+"?format=xml").Code, path)
		assert.Equal(t, http.StatusServiceUnavailable, getPath(mux, path).Code, path)
		assert.Equal(t, http.StatusMethodNotAllowed, postAction(mux, path, "{}", nil).Code, path)
	}
	s.exportHistory = func(context.Context, queryhistory.SearchParams, int) (*queryhistory.Export, error) {
		return nil, errors.New("no archive")
	}
	assert.Equal(t, http.StatusBadRequest, getPath(mux, "/api/history/export?min_cpu_sec=x").Code)
	assert.Equal(t, http.StatusInternalServerError, getPath(mux, "/api/history/export").Code)

	secured := authTestServer(t, "")
	securedMux := http.NewServeMux()
	secured.RegisterRoutes(securedMux)
	for _, path := range []string{"/api/history/export", "/api/queries/export", "/api/sessions/export"} {
		assert.Equal(t, http.StatusUnauthorized, getPath(secured.authMiddleware(securedMux), path).Code, path)
	}
	token, err := secured.authManager.Issue("bob", authn.RoleBasic)
	require.NoError(t, err)
	r := httptest.NewRequest(http.MethodGet, "/api/history/export", nil)
	r.AddCookie(&http.Cookie{Name: "cc_session", Value: token})
	secured.exportHistory = fakeHistoryExport(false, nil)
	w := httptest.NewRecorder()
	secured.authMiddleware(securedMux).ServeHTTP(w, r)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "bob", secured.auditLog.List(1)[0].User)
}

type fakeActivityLister struct{ sessions []*gp.GpStatActivity }

func (f *fakeActivityLister) Start(context.Context) error { return nil }
func (f *fakeActivityLister) Stop()                       {}
func (f *fakeActivityLister) List(context.Context) ([]*gp.GpStatActivity, error) {
	return f.sessions, nil
}
func (f *fakeActivityLister) ListAllSessions(context.Context) ([]stat_activity.SessionPid, error) {
	return nil, nil
}

func TestExportRunningQueriesAndSessions(t *testing.T) {
	logger := zap.NewNop().Sugar()
	rq := storage.NewRunningQueriesStorage()
	lister := &fakeActivityLister{}
	queued, application := 12.5, "@app"
	for ssid := 1; ssid <= 150; ssid++ {
		session := &gp.GpStatActivity{SessID: ssid, Pid: ssid, Usename: "alice", ApplicationName: &application}
		if ssid == 2 {
			session.Usename, session.QueuedSeconds = "bob", &queued
		}
		lister.sessions = append(lister.sessions, session)
		_, err := rq.StoreInfoInStorage(
			storage.NewQueryKey(&pbc.QueryKey{Ssid: int32(ssid), Ccnt: 1}, &pbc.SegmentKey{Dbid: 1, Segindex: -1}, storage.UnsetSliceId),
			int32(pbc.QueryStatus_QUERY_STATUS_START), storage.MeasuredQueryTimes{},
			&pbc.QueryInfo{QueryText: "=cmd()", QueryId: 18446744073709551615, PlanId: 9007199254740993},
			&pbc.AdditionalQueryInfo{SliceId: storage.UnsetSliceId}, &pbc.GPMetrics{})
		require.NoError(t, err)
	}
	sessions := gp.NewSessionsStorage(logger, rq, nil)
	require.NoError(t, sessions.RefreshSessionList(lister.sessions, true))
	bg := coordinator.NewBackgroundStorage(logger, sessions, rq, storage.NewAggregatedStorage(logger), nil, lister, nil)
	s, mux := newTestMux()
	// The message size limit is for gRPC and must not cut an export short.
	s.grpcServer = ygrpc.NewGetCoordinatorInfoServer("test", logger, 1000, bg, time.Minute, false)

	jsonRows := func(path string) []map[string]any {
		w := getPath(mux, path)
		require.Equal(t, http.StatusOK, w.Code)
		assert.Empty(t, w.Header().Get("X-Truncated"))
		var body struct{ Rows []map[string]any }
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		return body.Rows
	}

	rows := jsonRows("/api/queries/export?format=json&page_size=2&page_token=5")
	require.Len(t, rows, 150, "page fields are ignored")
	assert.Equal(t, "=cmd()", rows[0]["queryText"])
	value, present := rows[0]["queuedSeconds"]
	assert.True(t, present)
	assert.Nil(t, value, "not queued is null, not 0")
	assert.Equal(t, 12.5, rows[1]["queuedSeconds"])
	require.Len(t, jsonRows("/api/queries/export?format=json&activity=queued"), 1)
	require.Len(t, jsonRows("/api/queries/export?format=json&filter_user=bob"), 1)

	records := csvRecords(t, getPath(mux, "/api/queries/export").Body.String())
	require.Len(t, records, 150)
	assert.Equal(t, "'=cmd()", records[0]["queryText"])
	assert.Equal(t, "", records[0]["queuedSeconds"])
	assert.Equal(t, "12.5", records[1]["queuedSeconds"])
	assert.Equal(t, "1", records[0]["queryKey.ssid"])

	rows = jsonRows("/api/sessions/export?format=json")
	require.Len(t, rows, 150)
	rows = jsonRows("/api/sessions/export?format=json&filter_user=bob&show_query_type=RQT_LAST")
	require.Len(t, rows, 1)
	assert.Equal(t, "@app", rows[0]["applicationName"])
	assert.Equal(t, 12.5, rows[0]["queuedSeconds"])
	records = csvRecords(t, getPath(mux, "/api/sessions/export?filter_user=bob").Body.String())
	require.Len(t, records, 1)
	assert.Equal(t, "'@app", records[0]["applicationName"])
	assert.Equal(t, "2", records[0]["sessionKey.sessId"])
}

func TestExportSessionKeepsLargeIDs(t *testing.T) {
	data, err := json.Marshal(exportSession(&pbc.SessionState{
		SessionInfo:      &pbc.SessionInfo{},
		RunningQueryInfo: &pbc.QueryInfo{QueryId: 18446744073709551615, PlanId: 9007199254740993},
	}))
	require.NoError(t, err)
	assert.Contains(t, string(data), `"queryId":"18446744073709551615"`)
	assert.Contains(t, string(data), `"planId":"9007199254740993"`)
}

func TestCSVCell(t *testing.T) {
	number := -2.5
	for _, tc := range []struct {
		value any
		want  string
	}{
		{"=a", "'=a"}, {"+a", "'+a"}, {"-a", "'-a"}, {"@a", "'@a"}, {"\ta", "'\ta"}, {"\ra", "'\ra"},
		{"a=b", "a=b"}, {"", ""}, {"维护", "维护"},
		{-2.5, "-2.5"}, {&number, "-2.5"}, {(*float64)(nil), ""}, {int64(-3), "-3"}, {1e21, "1000000000000000000000"},
		{nil, ""}, {true, "true"},
	} {
		assert.Equal(t, tc.want, csvcell.Format(tc.value))
	}
}
