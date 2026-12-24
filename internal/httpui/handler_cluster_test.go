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
	"testing"

	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClusterInfoEndpoint(t *testing.T) {
	raw := "PostgreSQL 14.10 (Apache Cloudberry 2.2.0-incubating build 13d3c58eaa0) on x86_64-pc-linux-gnu, compiled by gcc"
	setGPCacheForTest(t, gp.VersionConfig, gp.VersionConfiguration{Version: raw})
	s := newTestServer()
	rec := httptest.NewRecorder()

	s.handleGetClusterInfo(rec, httptest.NewRequest(http.MethodGet, "/api/cluster/info", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	var got gp.DatabaseInfo
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.Equal(t, "Apache Cloudberry", got.System)
	assert.Equal(t, "2.2.0-incubating", got.Version)
	assert.Equal(t, "14.10", got.PostgresVersion)
	assert.Equal(t, "13d3c58eaa0", got.Build)
	assert.Equal(t, raw, got.Raw)
}

func TestFailoverHistoryRejectsBadRequests(t *testing.T) {
	s := newTestServer()
	for _, query := range []string{
		"from=yesterday",
		"to=1",
		"page=0",
		"page=99999999999",
		"page_size=-1",
		"from=2026-01-02T00:00:00Z&to=2026-01-01T00:00:00Z",
	} {
		rec := httptest.NewRecorder()
		s.handleGetFailoverHistory(rec, httptest.NewRequest(http.MethodGet, "/api/cluster/failover-history?"+query, nil))
		assert.Equal(t, http.StatusBadRequest, rec.Code, query)
	}

	rec := httptest.NewRecorder()
	s.handleGetFailoverHistory(rec, httptest.NewRequest(http.MethodPost, "/api/cluster/failover-history", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}
