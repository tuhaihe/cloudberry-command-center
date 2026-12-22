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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/alerts"
	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
)

func notificationTestServer(t *testing.T, webhookURL string) (*Server, func(role authn.Role, method, path, contentType, origin, body string) *httptest.ResponseRecorder) {
	t.Helper()
	cfg := settingsTestConfig(t)
	cfg.Auth.AuditLogFile = ""
	cfg.Alerts.StateFile = ""
	cfg.Alerts.Notifications.Channels = []config.NotificationChannelConfig{{Name: "oncall", Type: "webhook", URLEnv: "HOOK_URL", TokenEnv: "HOOK_TOKEN"}}
	require.NoError(t, cfg.Alerts.Notifications.NormalizeAndValidate(cfg.Alerts.RulesByID()))
	service := alerts.NewService(cfg.Alerts, zap.NewNop().Sugar())
	require.NoError(t, service.ConfigureNotifications("prod", func(name string) (string, bool) {
		return map[string]string{"HOOK_URL": webhookURL, "HOOK_TOKEN": "SECRET-token"}[name], true
	}))
	server := newTestServer()
	server.ConfigureAuth(cfg.Auth, config.PGConfig{})
	server.SetAlertsService(service)
	server.SetSettingsConfig(cfg)
	handler := NewHTTPServer("", server).Handler
	return server, func(role authn.Role, method, path, contentType, origin, body string) *httptest.ResponseRecorder {
		token, err := server.authManager.Issue("user-"+string(role), role)
		require.NoError(t, err)
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Content-Type", contentType)
		if origin != "" {
			request.Header.Set("Origin", origin)
		}
		request.AddCookie(&http.Cookie{Name: cfg.Auth.CookieName, Value: token})
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
}

func TestTestNotificationEndpoint(t *testing.T) {
	const path = "/api/alerts/test-notification"
	calls := 0
	status := http.StatusOK
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(status)
	}))
	defer hook.Close()
	server, do := notificationTestServer(t, hook.URL+"/SECRET-path")
	const good = `{"channel":"oncall"}`

	for _, test := range []struct {
		name                      string
		role                      authn.Role
		contentType, origin, body string
		want                      int
		target                    string
	}{
		{"basic", authn.RoleBasic, "application/json", "", good, http.StatusForbidden, "channel=oncall"},
		{"operator", authn.RoleOperator, "application/json", "", good, http.StatusForbidden, "channel=oncall"},
		{"form content type", authn.RoleAdmin, "text/plain", "", good, http.StatusUnsupportedMediaType, "channel=oncall"},
		{"cross origin", authn.RoleAdmin, "application/json", "https://evil.example.com", good, http.StatusForbidden, "channel=oncall"},
		{"address given", authn.RoleAdmin, "application/json", "", `{"channel":"oncall","url":"http://127.0.0.1/SECRET"}`, http.StatusBadRequest, "channel=oncall"},
		{"address as channel", authn.RoleAdmin, "application/json", "", `{"channel":"http://127.0.0.1/SECRET"}`, http.StatusNotFound, "channel=(invalid)"},
		{"no channel", authn.RoleAdmin, "application/json", "", `{}`, http.StatusBadRequest, "channel=(invalid)"},
		{"unknown channel", authn.RoleAdmin, "application/json", "", `{"channel":"other"}`, http.StatusNotFound, "channel=other"},
	} {
		response := do(test.role, http.MethodPost, path, test.contentType, test.origin, test.body)
		assert.Equal(t, test.want, response.Code, test.name)
		assert.NotContains(t, response.Body.String(), "SECRET", test.name)
		entry := server.auditLog.List(1)[0]
		assert.Equal(t, "action.test-notification", entry.Action, test.name)
		assert.Equal(t, test.target, entry.Target, test.name)
		assert.Equal(t, test.want, entry.Status, test.name)
	}
	assert.Zero(t, calls)
	assert.Equal(t, http.StatusMethodNotAllowed, do(authn.RoleAdmin, http.MethodGet, path, "", "", "").Code)

	response := do(authn.RoleAdmin, http.MethodPost, path, "application/json", "", good)
	assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Equal(t, 1, calls)
	assert.Equal(t, "success", server.auditLog.List(1)[0].Outcome)

	status = http.StatusInternalServerError
	response = do(authn.RoleAdmin, http.MethodPost, path, "application/json", "", good)
	assert.Equal(t, http.StatusBadGateway, response.Code)
	assert.Contains(t, response.Body.String(), "webhook: HTTP 500")
	assert.Equal(t, "failure", server.auditLog.List(1)[0].Outcome)
}

func TestAlertsAndSettingsHideNotificationSecrets(t *testing.T) {
	hook := httptest.NewServer(http.NotFoundHandler())
	hook.Close() // connection refused
	server, do := notificationTestServer(t, hook.URL+"/SECRET-path")
	_ = server.alerts.TestNotification(t.Context(), "oncall")

	response := do(authn.RoleBasic, http.MethodGet, "/api/alerts", "", "", "")
	require.Equal(t, http.StatusOK, response.Code)
	assert.Contains(t, response.Body.String(), `"lastError":"webhook: connection refused"`)
	settings := do(authn.RoleAdmin, http.MethodGet, "/api/settings", "", "", "")
	require.Equal(t, http.StatusOK, settings.Code)
	for _, body := range []string{response.Body.String(), settings.Body.String()} {
		assert.NotContains(t, body, "SECRET")
		assert.NotContains(t, body, "HOOK_URL")
		assert.NotContains(t, body, strings.TrimPrefix(hook.URL, "http://"))
	}
	assert.WithinDuration(t, time.Now(), *server.alerts.Snapshot().Notifications[0].LastErrorAt, time.Minute)
}
