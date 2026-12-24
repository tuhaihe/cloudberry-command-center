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
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/alerts"
	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/usage"
)

type fakeUsage struct {
	params usage.Params
	rows   int
	filter usage.Filter
}

func (f *fakeUsage) Settle() time.Duration { return time.Minute }

func (f *fakeUsage) Report(_ context.Context, p usage.Params) (*usage.Report, error) {
	f.params = p
	if !p.GroupBy.Valid() {
		return nil, fmt.Errorf("%w: unknown grouping", usage.ErrInvalid)
	}
	report := &usage.Report{From: p.From, To: p.To, Timezone: p.Location.String(), GroupBy: p.GroupBy, Total: usage.Metrics{CPUSeconds: 100}}
	for i := range f.rows {
		report.Rows = append(report.Rows, usage.Row{Name: fmt.Sprintf("=role%03d", i), Current: usage.Metrics{Queries: uint64(i), CPUSeconds: 1}})
	}
	return report, nil
}

func (f *fakeUsage) HistoryScope(_ context.Context, _, _ time.Time, filter usage.Filter) (string, []any, error) {
	f.filter = filter
	return "user_name = ?", []any{"x"}, nil
}

const usagePeriod = "from=2026-05-01T00:00:00%2B02:00&to=2026-06-01T00:00:00%2B02:00"

func getUsagePath(t *testing.T, handler http.HandlerFunc, query string) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	handler(recorder, httptest.NewRequest(http.MethodGet, "/api/usage?"+query, nil))
	return recorder
}

func TestUsageWithoutArchive(t *testing.T) {
	server := newTestServer()
	recorder := getUsagePath(t, server.handleGetUsage, usagePeriod)
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Body.String(), `"available":false`)
	assert.Contains(t, recorder.Body.String(), "ClickHouse")
	assert.Equal(t, http.StatusServiceUnavailable, getUsagePath(t, server.handleExportUsage, usagePeriod).Code)
}

func TestUsagePagesAndParameters(t *testing.T) {
	server := newTestServer()
	source := &fakeUsage{rows: 120}
	server.usage = source

	recorder := getUsagePath(t, server.handleGetUsage, usagePeriod+"&timezone=Europe/Berlin&group_by=database&role=al%26ice&application=&sort=queries&page=3")
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var response struct {
		Rows           []usage.Row
		RowCount, Page int
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	assert.Equal(t, 120, response.RowCount)
	require.Len(t, response.Rows, 20)
	assert.Equal(t, "=role019", response.Rows[0].Name)
	assert.Equal(t, usage.ByDatabase, source.params.GroupBy)
	assert.Equal(t, "Europe/Berlin", source.params.Location.String())
	assert.Equal(t, "al&ice", *source.params.Filter.Role)
	assert.Empty(t, *source.params.Filter.Application)
	assert.Nil(t, source.params.Filter.Database)

	assert.Contains(t, getUsagePath(t, server.handleGetUsage, usagePeriod+"&page=99").Body.String(), `"page":3`)
	for _, query := range []string{"", "from=yesterday&to=today", usagePeriod + "&timezone=Mars", usagePeriod + "&group_by=sql", usagePeriod + "&page=0"} {
		assert.Equal(t, http.StatusBadRequest, getUsagePath(t, server.handleGetUsage, query).Code, query)
	}
}

func TestExportUsage(t *testing.T) {
	server := newTestServer()
	server.usage = &fakeUsage{rows: 60}
	recorder := getUsagePath(t, server.handleExportUsage, usagePeriod+"&sort=name&order=asc")
	lines := strings.Split(strings.TrimSpace(recorder.Body.String()), "\n")
	require.Len(t, lines, 61, "an export has all rows")
	assert.True(t, strings.HasPrefix(lines[0], "periodStart,periodEnd,groupBy,name,kind,cpuSeconds,queries,"), lines[0])
	assert.True(t, strings.HasPrefix(lines[1], "2026-04-30T22:00:00Z,2026-05-31T22:00:00Z,role,'=role000,,1,0,"), lines[1])

	assert.True(t, strings.HasSuffix(lines[1], ",,,,,,,,,"), "no previous numbers that are not known: %s", lines[1])

	recorder = getUsagePath(t, server.handleExportUsage, usagePeriod+"&format=json")
	assert.Contains(t, recorder.Body.String(), `"cpuSharePercent":1,"previous":null`)
}

func TestHistoryLinkFromUsage(t *testing.T) {
	server := newTestServer()
	source := &fakeUsage{}
	server.usage = source
	request := httptest.NewRequest(http.MethodGet, "/api/history/queries?usage=true&"+usagePeriod+"&usage_role=alice&usage_application=&user=x", nil)
	params, err := server.historySearchParams(request)
	require.NoError(t, err)
	assert.Equal(t, "user_name = ?", params.Scope)
	assert.True(t, params.ShowSystem)
	assert.True(t, params.From.IsZero(), "the scope has its own time range")
	assert.Equal(t, "alice", *source.filter.Role)
	assert.Empty(t, *source.filter.Application)
	assert.Equal(t, "x", params.User)

	self := request.WithContext(context.WithValue(request.Context(), ownerContextKey{}, "bob"))
	_, err = server.historySearchParams(self)
	assert.ErrorIs(t, err, errBadRequest)

	plain, err := server.historySearchParams(httptest.NewRequest(http.MethodGet, "/api/history/queries?"+usagePeriod, nil))
	require.NoError(t, err)
	assert.Empty(t, plain.Scope)
	assert.False(t, plain.From.IsZero())
}

type fakeReportMailer struct {
	sent int
	err  error
}

func (f *fakeReportMailer) ReportChannels() []alerts.ReportChannel {
	return []alerts.ReportChannel{{Name: "mail", Recipients: []string{"boss@example.com"}}}
}

func (f *fakeReportMailer) SendReport(context.Context, string, alerts.ReportMail) error {
	f.sent++
	return f.err
}

func TestScheduledUsageReports(t *testing.T) {
	server := authTestServer(t, "")
	mailer := &fakeReportMailer{}
	scheduler, err := usage.NewScheduler(zap.NewNop().Sugar(), "prod", filepath.Join(t.TempDir(), "usage.json"), &fakeUsage{rows: 1}, mailer, nil)
	require.NoError(t, err)
	server.SetUsageScheduler(scheduler, "")
	mux := http.NewServeMux()
	server.RegisterRoutes(mux)
	handler := server.authMiddleware(mux)
	token, err := server.authManager.Issue("root", authn.RoleAdmin)
	require.NoError(t, err)
	post := func(path, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/usage/reports/"+path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.AddCookie(&http.Cookie{Name: "cc_session", Value: token})
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	const report = `"name":"Costs","enabled":true,"groupBy":"role","sortBy":"queries","frequency":"daily","time":"07:00","timezone":"UTC","channel":"mail"`

	recorder := post("save", `{`+report+`,"recipients":["stranger@example.org"]}`)
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.NotContains(t, recorder.Body.String(), "stranger")
	recorder = post("save", `{`+report+`,"recipients":["boss@example.com"]}`)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var saved usage.Definition
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &saved))

	change := strings.Replace(fmt.Sprintf(`{"id":%q,"version":1,%s,"recipients":["boss@example.com"]}`, saved.ID, report), "07:00", "09:30", 1)
	require.Equal(t, http.StatusOK, post("save", change).Code)
	entry := server.auditLog.List(1)[0]
	assert.Equal(t, "action.save-usage-report", entry.Action)
	assert.Equal(t, "root", entry.User)
	before, after, _ := strings.Cut(entry.Target, " new=")
	assert.Contains(t, before, `"time":"07:00"`)
	assert.Contains(t, after, `"time":"09:30"`)
	assert.Equal(t, http.StatusConflict, post("save", change).Code)

	assert.Equal(t, http.StatusOK, post("preview", change).Code)
	assert.Zero(t, mailer.sent)
	assert.Equal(t, http.StatusOK, post("send", fmt.Sprintf(`{"id":%q}`, saved.ID)).Code)
	assert.Equal(t, 1, mailer.sent)
	mailer.err = &alerts.DeliveryError{Uncertain: true}
	recorder = post("send", fmt.Sprintf(`{"id":%q}`, saved.ID))
	assert.Equal(t, http.StatusBadGateway, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "not known")
	assert.Equal(t, "failure", server.auditLog.List(1)[0].Outcome)

	assert.Equal(t, http.StatusNotFound, post("delete", `{"id":"nope","version":1}`).Code)
	assert.Equal(t, http.StatusOK, post("delete", fmt.Sprintf(`{"id":%q,"version":2}`, saved.ID)).Code)
	assert.Empty(t, scheduler.List())
}
