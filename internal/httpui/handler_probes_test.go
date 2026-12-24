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
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/probes"
)

func postProbe(handler http.HandlerFunc, body string) (*httptest.ResponseRecorder, []actionItem) {
	request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	recorder := &statusRecorder{ResponseWriter: response}
	handler(recorder, request)
	return response, recorder.items
}

func TestProbeChangesAreAudited(t *testing.T) {
	server, _ := newTestMux()
	cfg := config.DefaultProbesConfig()
	cfg.CustomSQL, cfg.StateFile = true, filepath.Join(t.TempDir(), "probes.json")
	server.SetProbes(probes.NewService(cfg, config.PGConfig{}, zap.NewNop().Sugar()))

	const probe = `{"name":"Orders","database":"sales","sql":"SELECT 1","intervalSeconds":60,"timeoutSeconds":5,"slowSeconds":0,"enabled":true`
	response, items := postProbe(server.handleSaveProbe, `{"version":0,"probe":`+probe+`}}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body)
	assert.Contains(t, items[0].target, `probe="probe-1" old=none new={"name":"Orders"`)

	response, _ = postProbe(server.handleSaveProbe, `{"version":0,"probe":`+probe+`,"id":"probe-1"}}`)
	assert.Equal(t, http.StatusConflict, response.Code)
	response, _ = postProbe(server.handleSaveProbe, `{"version":1,"probe":{"name":"x","database":"sales","sql":"DROP TABLE a"}}`)
	assert.Equal(t, http.StatusBadRequest, response.Code)
	response, _ = postProbe(server.handleSaveProbe, `{"version":1,"user":"root","probe":`+probe+`}}`)
	assert.Equal(t, http.StatusBadRequest, response.Code)

	response, items = postProbe(server.handleDeleteProbe, `{"version":1,"id":"probe-1"}`)
	require.Equal(t, http.StatusOK, response.Code)
	assert.Contains(t, items[0].target, `old={"name":"Orders"`)
	assert.True(t, strings.HasSuffix(items[0].target, "new=none"))
	response, _ = postProbe(server.handleDeleteProbe, `{"version":2,"id":"connect"}`)
	assert.Equal(t, http.StatusNotFound, response.Code)
}

func TestProbeHistoryWithoutClickHouse(t *testing.T) {
	server, mux := newTestMux()
	server.SetProbes(probes.NewService(config.DefaultProbesConfig(), config.PGConfig{}, zap.NewNop().Sugar()))
	get := func(query string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/probes/history?"+query, nil))
		return response
	}
	response := get("id=connect")
	require.Equal(t, http.StatusOK, response.Code, response.Body)
	var body struct {
		Source, Note string
		Points       []any
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
	assert.Equal(t, "memory", body.Source)
	assert.NotEmpty(t, body.Note)
	assert.NotNil(t, body.Points)
	assert.Equal(t, http.StatusNotFound, get("id=probe-9").Code)
	assert.Equal(t, http.StatusBadRequest, get("id=connect&from=2026-01-01T00:00:00Z&to=2026-06-01T00:00:00Z").Code)
}
