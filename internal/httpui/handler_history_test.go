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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHistoryQueriesWithoutArchive(t *testing.T) {
	_, mux := newTestMux()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/history/queries", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	var body historySearchResponse
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&body))
	assert.False(t, body.Available)
	assert.Contains(t, body.Message, "ClickHouse archive target")
	assert.Empty(t, body.Queries)
}

func TestHistoryQueryDetailWithoutArchive(t *testing.T) {
	_, mux := newTestMux()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/history/query", nil))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestParseHistorySearchParams(t *testing.T) {
	query := url.Values{}
	query.Set("from", "2026-12-17T00:00:00Z")
	query.Set("to", "2026-12-17T06:00:00Z")
	query.Set("user", "ccdemo")
	query.Set("database", "ccdemo")
	query.Set("status", "QUERY_STATUS_DONE")
	query.Set("stat_kind", "SK_PRECISE")
	query.Set("q", "pg_sleep")
	query.Set("q_regex", "^select ")
	query.Set("application", "psql")
	query.Set("error", "denied")
	query.Set("min_duration_sec", "1.5")
	query.Set("max_duration_sec", "60")
	query.Set("show_system", "true")
	query.Set("rsgname", "etl")
	query.Set("min_cpu_sec", "0.5")
	query.Set("min_plan_cost", "1000")
	query.Set("min_peak_memory_kb", "1")
	query.Set("min_spill_bytes", "2")
	query.Set("min_disk_read_bytes", "3")
	query.Set("min_disk_write_bytes", "4")
	query.Set("page", "2")
	query.Set("page_size", "25")
	req := httptest.NewRequest(http.MethodGet, "/api/history/queries?"+query.Encode(), nil)

	params, err := parseHistorySearchParams(req)
	require.NoError(t, err)
	assert.Equal(t, "ccdemo", params.User)
	assert.Equal(t, "ccdemo", params.Database)
	assert.Equal(t, "QUERY_STATUS_DONE", params.Status)
	assert.Equal(t, "SK_PRECISE", params.StatKind)
	assert.Equal(t, "pg_sleep", params.QueryText)
	assert.Equal(t, "^select ", params.QueryPattern)
	assert.Equal(t, "psql", params.Application)
	assert.Equal(t, "denied", params.ErrorText)
	require.NotNil(t, params.MinDurationSeconds)
	assert.Equal(t, 1.5, *params.MinDurationSeconds)
	require.NotNil(t, params.MaxDurationSeconds)
	assert.Equal(t, 60.0, *params.MaxDurationSeconds)
	assert.True(t, params.ShowSystem)
	assert.Equal(t, 2, params.Page)
	assert.Equal(t, 25, params.PageSize)
	assert.Equal(t, "etl", params.ResourceGroup)
	assert.Equal(t, 0.5, *params.MinCPUSeconds)
	assert.Equal(t, 1000.0, *params.MinPlanCost)
	assert.EqualValues(t, 1, *params.MinPeakMemoryKB)
	assert.EqualValues(t, 2, *params.MinSpillBytes)
	assert.EqualValues(t, 3, *params.MinDiskReadBytes)
	assert.EqualValues(t, 4, *params.MinDiskWriteBytes)
	assert.Equal(t, 2026, params.From.Year())
	assert.Equal(t, time.December, params.From.Month())
}

func TestParseHistorySearchParamsRejectsInvalidValues(t *testing.T) {
	tests := []string{
		"from=not-a-time",
		"to=not-a-time",
		"from=2026-12-17T02:00:00Z&to=2026-12-17T01:00:00Z",
		"min_duration_sec=-1",
		"max_duration_sec=abc",
		"min_duration_sec=10&max_duration_sec=1",
		"min_cpu_sec=NaN",
		"min_plan_cost=Inf",
		"min_spill_bytes=1.5",
		"min_disk_read_bytes=-1",
		"show_system=maybe",
		"page=0",
		"page_size=nope",
		"q_regex=(a",
	}
	for _, query := range tests {
		t.Run(query, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/history/queries?"+query, nil)
			_, err := parseHistorySearchParams(req)
			assert.Error(t, err)
		})
	}
}

func TestParseHistoryDetailParams(t *testing.T) {
	query := url.Values{}
	query.Set("ssid", "6237")
	query.Set("tm_id", "1797563153")
	query.Set("ccnt", "2")
	query.Set("collect_time", "2026-12-18T03:42:25Z")
	query.Set("query_id", "17004124556005180274")
	query.Set("plan_id", "364750464")
	query.Set("stat_kind", "SK_PRECISE")
	req := httptest.NewRequest(http.MethodGet, "/api/history/query?"+query.Encode(), nil)

	params, err := parseHistoryDetailParams(req)
	require.NoError(t, err)
	assert.Equal(t, uint64(6237), params.SessID)
	assert.Equal(t, uint64(1797563153), params.TmID)
	assert.Equal(t, uint64(2), params.Ccnt)
	assert.Equal(t, "17004124556005180274", params.QueryID)
	assert.Equal(t, "364750464", params.PlanID)
	assert.Equal(t, "SK_PRECISE", params.StatKind)
	assert.Equal(t, time.Date(2026, 12, 18, 3, 42, 25, 0, time.UTC), params.CollectTime)
}
