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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
)

func settingsTestConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg, err := config.DefaultConfig()
	require.NoError(t, err)
	cfg.ClusterID = "cluster-a"
	cfg.Role = "coordinator"
	cfg.UIPort = 1441
	cfg.ListenPort = 1432
	cfg.CSVPort = 1440
	cfg.GRPCListenAddress = "0.0.0.0"
	cfg.CSVListenAddress = "0.0.0.0"
	cfg.UIListenAddress = "0.0.0.0"

	cfg.Auth.Enabled = true
	cfg.Auth.SessionSecret = "do-not-leak-session-secret"
	cfg.Auth.SessionTTL = 12 * time.Hour
	cfg.Auth.AdminRoles = []string{"gpadmin"}
	cfg.Auth.OperatorRoles = []string{"cc_operator"}
	cfg.Auth.AuditLogFile = "/secret/audit.log"
	cfg.Auth.AuditLogLimit = 1500

	cfg.UITLS.Enabled = true
	cfg.UITLS.CertFile = "/secret/ui.crt"
	cfg.UITLS.KeyFile = "/secret/ui.key"
	cfg.GRPCTLS.Enabled = true
	cfg.GRPCTLS.RequireClientCert = true
	cfg.GRPCTLS.CAFile = "/secret/ca.crt"
	cfg.CSVTLS.Enabled = true

	cfg.CoordinatorConnection.Password = "do-not-leak-pg-password"
	cfg.Auth.OIDC = []config.OIDCConfig{{Name: "corp", DisplayName: "Corp", ClientSecret: "do-not-leak-client-secret"}}
	cfg.Clickhouse.Password = "do-not-leak-clickhouse-password"

	cfg.Alerts.Enabled = true
	cfg.Alerts.EvaluationInterval = 15 * time.Second
	cfg.WorkloadRules.Enabled = true
	cfg.WorkloadRules.EvaluationInterval = 20 * time.Second
	cfg.WorkloadRules.Rules = []config.WorkloadRuleConfig{
		{ID: "dry-run", Enabled: true, Enforce: false},
		{ID: "enforce", Enabled: true, Enforce: true},
	}
	cfg.SQLEditor.Enabled = true
	cfg.SQLEditor.MaxRows = 321
	cfg.SQLEditor.StatementTimeout = 42 * time.Second
	cfg.SQLEditor.HistoryLimit = 99
	cfg.SQLEditor.WriteRoles = []string{"admin"}
	return cfg
}

func TestGetSettingsReturnsSafeSnapshot(t *testing.T) {
	cfg := settingsTestConfig(t)
	server := newTestServer()
	server.SetSettingsConfig(cfg)
	server.startedAt = time.Now().Add(-3 * time.Minute)

	req := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
	rec := httptest.NewRecorder()
	server.handleGetSettings(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var got settingsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.True(t, got.ReadOnly)
	assert.False(t, got.GeneratedAt.IsZero())
	assert.Equal(t, "cluster-a", got.Instance.ClusterID)
	assert.Equal(t, "coordinator", got.Instance.Role)
	assert.Equal(t, uint32(1441), got.Instance.UIPort)
	assert.Equal(t, uint32(1432), got.Instance.GRPCPort)
	assert.Equal(t, uint32(1440), got.Instance.CSVPort)
	assert.Equal(t, "0.0.0.0", got.Instance.GRPCListenAddress)
	assert.Equal(t, "0.0.0.0", got.Instance.CSVListenAddress)
	assert.Equal(t, "0.0.0.0", got.Instance.UIListenAddress)
	assert.GreaterOrEqual(t, got.Instance.UptimeSeconds, int64(179))
	assert.NotEmpty(t, got.Instance.Build.Version)
	assert.NotEmpty(t, got.Instance.Build.GoVersion)

	assert.True(t, got.Security.AuthEnabled)
	assert.Equal(t, []string{"Database role", "Corp"}, got.Security.SignInMethods)
	assert.Equal(t, 12*time.Hour.Seconds(), got.Security.SessionTTLSeconds)
	assert.Equal(t, []string{"gpadmin"}, got.Security.AdminRoles)
	assert.Equal(t, []string{"cc_operator"}, got.Security.OperatorRoles)
	assert.Equal(t, "basic", got.Security.DefaultRole)
	assert.Empty(t, got.Security.BasicRoles)
	assert.Equal(t, 1500, got.Security.AuditLogLimit)
	assert.True(t, got.Security.UITLSEnabled)
	assert.True(t, got.Security.GRPCTLSEnabled)
	assert.True(t, got.Security.GRPCClientCertRequired)
	assert.True(t, got.Security.CSVTLSEnabled)

	assert.True(t, got.Monitoring.ProcfsEnabled)
	assert.False(t, got.Monitoring.PlanNodeProgressEnabled, "off by default")
	assert.Equal(t, 15*time.Second.Seconds(), got.Monitoring.ProcfsRefreshSeconds)
	assert.Equal(t, (30 * time.Minute).Seconds(), got.Monitoring.ProcfsRetentionSeconds)
	assert.True(t, got.Monitoring.AlertsEnabled)
	assert.Equal(t, len(cfg.Alerts.RulesByID()), got.Monitoring.AlertRuleCount)
	assert.Equal(t, len(cfg.Alerts.RulesByID()), got.Monitoring.EnabledAlertRuleCount)
	assert.True(t, got.Monitoring.WorkloadRulesEnabled)
	assert.Equal(t, 20*time.Second.Seconds(), got.Monitoring.WorkloadRuleEvaluationSeconds)
	assert.Equal(t, 2, got.Monitoring.WorkloadRuleCount)
	assert.Equal(t, 2, got.Monitoring.WorkloadRuleEnabledCount)
	assert.Equal(t, 1, got.Monitoring.WorkloadRuleDryRunCount)
	assert.Equal(t, 1, got.Monitoring.WorkloadRuleEnforceCount)

	assert.True(t, got.SQLEditor.Enabled)
	assert.Equal(t, 321, got.SQLEditor.MaxRows)
	assert.Equal(t, 42*time.Second.Seconds(), got.SQLEditor.StatementTimeoutSeconds)
	assert.Equal(t, 99, got.SQLEditor.HistoryLimit)
	assert.Equal(t, []string{"admin"}, got.SQLEditor.AllowedRoles)
	assert.Equal(t, []string{"admin"}, got.SQLEditor.WriteRoles)

	raw := rec.Body.String()
	for _, secret := range []string{
		"do-not-leak-session-secret",
		"do-not-leak-pg-password",
		"do-not-leak-client-secret",
		"do-not-leak-clickhouse-password",
		"/secret/audit.log",
		"/secret/ui.crt",
		"/secret/ui.key",
		"/secret/ca.crt",
		"sessionSecret",
		"password",
	} {
		assert.NotContains(t, raw, secret)
	}
}

func TestGetSettingsUsesEmptyArraysForUnsetRoleLists(t *testing.T) {
	cfg := settingsTestConfig(t)
	cfg.Auth.OperatorRoles = nil
	cfg.SQLEditor.WriteRoles = nil
	server := newTestServer()
	server.SetSettingsConfig(cfg)

	req := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
	rec := httptest.NewRecorder()
	server.handleGetSettings(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	var got settingsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	assert.NotNil(t, got.Security.OperatorRoles)
	assert.Empty(t, got.Security.OperatorRoles)
	assert.NotNil(t, got.SQLEditor.WriteRoles)
	assert.Empty(t, got.SQLEditor.WriteRoles)
	assert.Contains(t, rec.Body.String(), `"operatorRoles":[]`)
	assert.Contains(t, rec.Body.String(), `"writeRoles":[]`)
}

func TestSettingsRequiresAdmin(t *testing.T) {
	cfg := settingsTestConfig(t)
	cfg.Auth.AuditLogFile = t.TempDir() + "/audit.log"
	server := newTestServer()
	server.ConfigureAuth(cfg.Auth, cfg.CoordinatorConnection)
	server.SetSettingsConfig(cfg)
	handler := server.authMiddleware(server.guard("/api/settings", server.handleGetSettings))

	withoutCookie := httptest.NewRecorder()
	handler.ServeHTTP(withoutCookie, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	assert.Equal(t, http.StatusUnauthorized, withoutCookie.Code)

	for _, test := range []struct {
		role authn.Role
		want int
	}{
		{authn.RoleBasic, http.StatusForbidden},
		{authn.RoleOperator, http.StatusForbidden},
		{authn.RoleAdmin, http.StatusOK},
	} {
		token, err := server.authManager.Issue("test-user", test.role)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
		req.AddCookie(&http.Cookie{Name: cfg.Auth.CookieName, Value: token})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		assert.Equal(t, test.want, rec.Code, "role %s", test.role)
		if test.want == http.StatusForbidden {
			assert.True(t, strings.Contains(rec.Body.String(), "admin role required"))
		}
	}
}

func TestSettingsMethodAndAvailability(t *testing.T) {
	server := newTestServer()
	require.Greater(t, server.startedAt.Unix(), int64(0))

	rec := httptest.NewRecorder()
	server.handleGetSettings(rec, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Contains(t, rec.Body.String(), "settings snapshot is not available")

	server.SetSettingsConfig(settingsTestConfig(t))
	rec = httptest.NewRecorder()
	server.handleGetSettings(rec, httptest.NewRequest(http.MethodPost, "/api/settings", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}
