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

	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/workload"
)

func TestWorkloadRuleRoutes(t *testing.T) {
	dir := t.TempDir()
	cfg := settingsTestConfig(t)
	cfg.Auth.AuditLogFile = filepath.Join(dir, "audit.jsonl")
	rules := config.DefaultWorkloadRulesConfig()
	rules.StateFile = filepath.Join(dir, "rules_state.json")
	server := newTestServer()
	server.ConfigureAuth(cfg.Auth, config.PGConfig{})
	server.SetWorkloadRuleService(workload.NewRuleService(rules, nil))
	handler := NewHTTPServer("", server).Handler
	post := func(role authn.Role, route, body string) *httptest.ResponseRecorder {
		t.Helper()
		token, err := server.authManager.Issue("user-"+string(role), role)
		require.NoError(t, err)
		request := httptest.NewRequest(http.MethodPost, "/api/workload/rules/"+route, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.AddCookie(&http.Cookie{Name: cfg.Auth.CookieName, Value: token})
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	const rule = `"name":"a","enabled":true,"conditions":[{"type":"query_duration_seconds","threshold":60}],"forSeconds":0,"role":"etl","action":"terminate_query"`

	assert.Equal(t, http.StatusForbidden, post(authn.RoleOperator, "save", `{"version":0,"rule":{`+rule+`,"enforce":false}}`).Code)
	response := post(authn.RoleAdmin, "save", `{"version":0,"rule":{`+rule+`,"enforce":false}}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body)
	var state workload.RuleStateView
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &state))
	require.Len(t, state.Rules, 1)
	assert.EqualValues(t, 1, state.Version)
	assert.Equal(t, "user-admin", state.Rules[0].UpdatedBy)

	for _, tc := range []struct {
		route, body string
		want        int
	}{
		{"save", `{"version":0,"rule":{` + rule + `,"enforce":false}}`, http.StatusConflict},
		{"save", `{"version":1,"rule":{"name":"b","enabled":true,"conditions":[],"forSeconds":0,"action":"log","enforce":false}}`, http.StatusBadRequest},
		{"save", `{"version":1,"rule":{"id":"custom-9",` + strings.Replace(rule, `"a"`, `"z"`, 1) + `,"enforce":false}}`, http.StatusNotFound},
		{"save", `{"version":1,"rule":{"updatedBy":"x"}}`, http.StatusBadRequest},
		{"save", `{"version":1,"rule":{"id":"custom-1",` + rule + `,"enforce":true}}`, http.StatusOK},
		{"import", `{"version":2,"rules":[{` + rule + `,"enforce":true}]}`, http.StatusOK},
		{"reorder", `{"version":3,"ids":["custom-2","custom-1"]}`, http.StatusOK},
		{"delete", `{"version":4,"id":"custom-2"}`, http.StatusOK},
		{"test", `{"rule":{` + rule + `,"enforce":false}}`, http.StatusInternalServerError}, // no session list in this test
	} {
		response := post(authn.RoleAdmin, tc.route, tc.body)
		assert.Equal(t, tc.want, response.Code, "%s %s: %s", tc.route, tc.body, response.Body)
	}

	targets := make(map[string]string)
	for _, entry := range server.auditLog.List(100) {
		if entry.Outcome == "success" && targets[entry.Action] == "" { // newest first
			targets[entry.Action] = entry.Target
		}
	}
	require.Len(t, targets, 4)
	assert.Regexp(t, `^rule=custom-1 old=\{.*"enforce":false\} new=\{.*"enforce":true\}$`, targets["action.save-workload-rule"])
	assert.Regexp(t, `^rule=custom-2 old=none new=\{.*"enforce":false\}$`, targets["action.import-workload-rules"])
	assert.Equal(t, "order old=custom-1,custom-2 new=custom-2,custom-1", targets["action.reorder-workload-rules"])
	assert.Regexp(t, `^rule=custom-2 old=\{.*\} new=none$`, targets["action.delete-workload-rule"])
}
