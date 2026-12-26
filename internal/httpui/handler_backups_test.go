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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/audit"
	"github.com/apache/cloudberry-command-center/internal/backup"
	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/operations"
)

func TestBackupsRequiresBackend(t *testing.T) {
	_, mux := newTestMux()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/backups", nil))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestBackupsRejectsPOST(t *testing.T) {
	_, mux := newTestMux()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/backups", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

func TestBackupScheduleRoutes(t *testing.T) {
	log := audit.NewLogger("", 10)
	server := &Server{logger: zap.NewNop().Sugar(), auditLog: log}
	runner := operations.NewService(config.ClusterOperationsConfig{Enabled: true, StateDir: t.TempDir()}, config.PGConfig{}, server.logger, log.Append)
	server.SetOperations(runner)
	server.SetBackups(backup.NewService(server.logger, runner, t.TempDir(), true))
	post := func(handler http.HandlerFunc, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		server.withActionAudit("test", handler)(recorder, request)
		return recorder
	}
	const schedule = `{"name":"nightly","enabled":true,"frequency":"daily","time":"02:30","timezone":"UTC","lateMinutes":60,
		"options":{"database":"sales","type":"full","compression":"gzip","jobs":1},"retention":{"enabled":false}`

	saved := post(server.handleSaveBackupSchedule, schedule+"}")
	assert.Equal(t, http.StatusOK, saved.Code, saved.Body)
	var after backup.Schedule
	assert.NoError(t, json.Unmarshal(saved.Body.Bytes(), &after))
	assert.Equal(t, http.StatusBadRequest, post(server.handleSaveBackupSchedule, strings.Replace(schedule, "02:30", "25:00", 1)+"}").Code)
	assert.Equal(t, http.StatusConflict, post(server.handleDeleteBackupSchedule, `{"id":"`+after.ID+`","version":7}`).Code)
	assert.Equal(t, http.StatusNotFound, post(server.handleDeleteBackupSchedule, `{"id":"x","version":1}`).Code)
	assert.Equal(t, http.StatusOK, post(server.handleDeleteBackupSchedule, `{"id":"`+after.ID+`","version":1}`).Code)

	entries := log.List(0)
	if assert.Len(t, entries, 5) {
		assert.Contains(t, entries[0].Target, `old={"id":"`+after.ID)
		assert.Contains(t, entries[4].Target, `old=none new={"id":"`+after.ID)
	}

	// A refused start names what was asked for.
	assert.Equal(t, http.StatusServiceUnavailable, post(server.handleStartBackup, `{"options":{"database":"sales"},"hash":"x"}`).Code)
	assert.Contains(t, log.List(0)[0].Target, `"database":"sales"`)
}
