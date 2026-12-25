// Licensed to the Apache Software Foundation (ASF) under one or more
// contributor license agreements. See the NOTICE file distributed
// with this work for additional information regarding copyright
// ownership. The ASF licenses this file to You under the Apache
// License, Version 2.0 (the "License"); you may not use this file
// except in compliance with the License. You may obtain a copy of the
// License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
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
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/alerts"
	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
)

func TestAlertRuleEndpoints(t *testing.T) {
	server, do := notificationTestServer(t, "http://127.0.0.1:1/hook")
	cfg := config.DefaultAlertsConfig()
	cfg.StateFile = filepath.Join(t.TempDir(), "alerts_state.json")
	server.SetAlertsService(alerts.NewService(cfg, zap.NewNop().Sugar()))
	post := func(role authn.Role, path, body string, want int) string {
		t.Helper()
		response := do(role, http.MethodPost, "/api/alerts/rules/"+path, "application/json", "", body)
		require.Equal(t, want, response.Code, response.Body.String())
		return server.auditLog.List(1)[0].Target
	}
	const rule = `"name":"Hot","condition":"host_cpu_high","enabled":true,"severity":"warning","threshold":80,"forSeconds":60,"channels":[]`

	post(authn.RoleOperator, "save", `{"version":0,"rule":{`+rule+`}}`, http.StatusForbidden)
	target := post(authn.RoleAdmin, "save", `{"version":0,"rule":{`+rule+`}}`, http.StatusOK)
	assert.Contains(t, target, `rule="custom-1" old=none new={"name":"Hot"`)
	post(authn.RoleAdmin, "save", `{"version":0,"rule":{`+rule+`}}`, http.StatusConflict)
	post(authn.RoleAdmin, "save", `{"version":1,"rule":{`+rule+`}}`, http.StatusBadRequest)
	post(authn.RoleAdmin, "save", `{"version":1,"rule":{`+rule+`,"url":"http://127.0.0.1"}}`, http.StatusBadRequest)
	target = post(authn.RoleAdmin, "mute", `{"version":1,"id":"custom-1","minutes":5}`, http.StatusOK)
	assert.Contains(t, target, "old=none new=\"muted until ")

	var settings settingsResponse
	response := do(authn.RoleAdmin, http.MethodGet, "/api/settings", "", "", "")
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &settings))
	assert.Equal(t, 21, settings.Monitoring.AlertRuleCount)

	target = post(authn.RoleAdmin, "delete", `{"version":2,"id":"custom-1"}`, http.StatusOK)
	assert.Contains(t, target, `"threshold":80`)
	assert.Contains(t, target, "new=none")
	post(authn.RoleAdmin, "delete", `{"version":3,"id":"custom-1"}`, http.StatusNotFound)

	const preview = "/api/alerts/rules/preview?condition="
	assert.Equal(t, http.StatusOK, do(authn.RoleAdmin, http.MethodGet, preview+"host_cpu_high&threshold=80", "", "", "").Code)
	assert.Equal(t, http.StatusBadRequest, do(authn.RoleAdmin, http.MethodGet, preview+"nope", "", "", "").Code)
	assert.Equal(t, http.StatusBadRequest, do(authn.RoleAdmin, http.MethodGet, preview+"host_cpu_high&threshold=x", "", "", "").Code)
}
