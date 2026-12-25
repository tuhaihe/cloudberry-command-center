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
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

type settingsBuildResponse struct {
	Version     string `json:"version"`
	Revision    string `json:"revision,omitempty"`
	BuildTime   string `json:"buildTime,omitempty"`
	GoVersion   string `json:"goVersion"`
	VCSModified bool   `json:"vcsModified"`
}

type settingsInstanceResponse struct {
	ClusterID         string                `json:"clusterId"`
	Role              string                `json:"role"`
	UptimeSeconds     int64                 `json:"uptimeSeconds"`
	UIPort            uint32                `json:"uiPort"`
	GRPCPort          uint32                `json:"grpcPort"`
	CSVPort           uint32                `json:"csvPort"`
	GRPCListenAddress string                `json:"grpcListenAddress"`
	CSVListenAddress  string                `json:"csvListenAddress"`
	UIListenAddress   string                `json:"uiListenAddress"`
	Build             settingsBuildResponse `json:"build"`
}

type settingsSecurityResponse struct {
	AuthEnabled            bool     `json:"authEnabled"`
	SignInMethods          []string `json:"signInMethods"`
	SessionTTLSeconds      float64  `json:"sessionTtlSeconds"`
	AdminRoles             []string `json:"adminRoles"`
	OperatorRoles          []string `json:"operatorRoles"`
	DefaultRole            string   `json:"defaultRole"`
	BasicRoles             []string `json:"basicRoles"`
	AuditLogLimit          int      `json:"auditLogLimit"`
	UITLSEnabled           bool     `json:"uiTlsEnabled"`
	GRPCTLSEnabled         bool     `json:"grpcTlsEnabled"`
	GRPCClientCertRequired bool     `json:"grpcClientCertRequired"`
	CSVTLSEnabled          bool     `json:"csvTlsEnabled"`
}

type settingsMonitoringResponse struct {
	ProcfsEnabled                 bool    `json:"procfsEnabled"`
	PlanNodeProgressEnabled       bool    `json:"planNodeProgressEnabled"`
	ProcfsRefreshSeconds          float64 `json:"procfsRefreshSeconds"`
	ProcfsRetentionSeconds        float64 `json:"procfsRetentionSeconds"`
	SessionRefreshSeconds         float64 `json:"sessionRefreshSeconds"`
	QueriesRefreshSeconds         float64 `json:"queriesRefreshSeconds"`
	AlertsEnabled                 bool    `json:"alertsEnabled"`
	AlertEvaluationSeconds        float64 `json:"alertEvaluationSeconds"`
	AlertHistoryLimit             int     `json:"alertHistoryLimit"`
	AlertRuleCount                int     `json:"alertRuleCount"`
	EnabledAlertRuleCount         int     `json:"enabledAlertRuleCount"`
	ProbesEnabled                 bool    `json:"probesEnabled"`
	ProbeIntervalSeconds          float64 `json:"probeIntervalSeconds"`
	ProbeCustomSQL                bool    `json:"probeCustomSql"`
	WorkloadRulesEnabled          bool    `json:"workloadRulesEnabled"`
	WorkloadRuleEvaluationSeconds float64 `json:"workloadRuleEvaluationSeconds"`
	WorkloadRuleHistoryLimit      int     `json:"workloadRuleHistoryLimit"`
	WorkloadRuleCount             int     `json:"workloadRuleCount"`
	WorkloadRuleEnabledCount      int     `json:"workloadRuleEnabledCount"`
	WorkloadRuleDryRunCount       int     `json:"workloadRuleDryRunCount"`
	WorkloadRuleEnforceCount      int     `json:"workloadRuleEnforceCount"`
}

type settingsSQLEditorResponse struct {
	Enabled                 bool     `json:"enabled"`
	MaxRows                 int      `json:"maxRows"`
	StatementTimeoutSeconds float64  `json:"statementTimeoutSeconds"`
	HistoryLimit            int      `json:"historyLimit"`
	AllowedRoles            []string `json:"allowedRoles"`
	WriteRoles              []string `json:"writeRoles"`
}

type settingsResponse struct {
	GeneratedAt time.Time                  `json:"generatedAt"`
	ReadOnly    bool                       `json:"readOnly"`
	Instance    settingsInstanceResponse   `json:"instance"`
	Security    settingsSecurityResponse   `json:"security"`
	Monitoring  settingsMonitoringResponse `json:"monitoring"`
	SQLEditor   settingsSQLEditorResponse  `json:"sqlEditor"`
}

type settingsSnapshot struct {
	clusterID         string
	role              string
	uiPort            uint32
	grpcPort          uint32
	csvPort           uint32
	grpcListenAddress string
	csvListenAddress  string
	uiListenAddress   string
	security          settingsSecurityResponse
	monitoring        settingsMonitoringResponse
	sqlEditor         settingsSQLEditorResponse
}

func copyStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return append([]string{}, values...)
}

func alertRuleCounts(cfg config.AlertsConfig) (total int, enabled int) {
	for _, rule := range cfg.RulesByID() {
		total++
		if rule.Enabled {
			enabled++
		}
	}
	return total, enabled
}

func signInMethods(cfg config.AuthConfig) []string {
	methods := []string{}
	if !cfg.Enabled {
		return methods
	}
	if !cfg.DisableDatabaseLogin {
		methods = append(methods, "Database role")
	}
	for _, provider := range cfg.OIDC {
		methods = append(methods, provider.DisplayName)
	}
	return methods
}

func buildSettingsSnapshot(cfg *config.Config) *settingsSnapshot {
	monitoring := cfg.WorkloadRules
	alertTotal, alertEnabled := alertRuleCounts(cfg.Alerts)
	workloadRuleCount := len(monitoring.Rules)
	workloadRuleEnabledCount := 0
	workloadRuleDryRunCount := 0
	workloadRuleEnforceCount := 0
	for _, rule := range monitoring.Rules {
		if rule.Enabled {
			workloadRuleEnabledCount++
		}
		if rule.Enforce {
			workloadRuleEnforceCount++
		} else {
			workloadRuleDryRunCount++
		}
	}

	return &settingsSnapshot{
		clusterID:         cfg.ClusterID,
		role:              cfg.Role,
		uiPort:            cfg.UIPort,
		grpcPort:          cfg.ListenPort,
		csvPort:           cfg.CSVPort,
		grpcListenAddress: cfg.GRPCListenAddress,
		csvListenAddress:  cfg.CSVListenAddress,
		uiListenAddress:   cfg.UIListenAddress,
		security: settingsSecurityResponse{
			AuthEnabled:            cfg.Auth.Enabled,
			SignInMethods:          signInMethods(cfg.Auth),
			SessionTTLSeconds:      cfg.Auth.SessionTTL.Seconds(),
			AdminRoles:             copyStrings(cfg.Auth.AdminRoles),
			OperatorRoles:          copyStrings(cfg.Auth.OperatorRoles),
			DefaultRole:            cfg.Auth.DefaultRole,
			BasicRoles:             copyStrings(cfg.Auth.BasicRoles),
			AuditLogLimit:          cfg.Auth.AuditLogLimit,
			UITLSEnabled:           cfg.UITLS.Enabled,
			GRPCTLSEnabled:         cfg.GRPCTLS.Enabled,
			GRPCClientCertRequired: cfg.GRPCTLS.RequireClientCert,
			CSVTLSEnabled:          cfg.CSVTLS.Enabled,
		},
		monitoring: settingsMonitoringResponse{
			ProcfsEnabled:                 cfg.ProcfsEnabled,
			PlanNodeProgressEnabled:       cfg.PlanNodeProgressEnabled,
			ProcfsRefreshSeconds:          cfg.ProcfsRefreshInterval.Seconds(),
			ProcfsRetentionSeconds:        storage.DefaultProcfsRetention.Seconds(),
			SessionRefreshSeconds:         cfg.SessionRefreshInterval.Seconds(),
			QueriesRefreshSeconds:         cfg.QueriesRefreshInterval.Seconds(),
			AlertsEnabled:                 cfg.Alerts.Enabled,
			AlertEvaluationSeconds:        cfg.Alerts.EvaluationInterval.Seconds(),
			AlertHistoryLimit:             cfg.Alerts.HistoryLimit,
			AlertRuleCount:                alertTotal,
			EnabledAlertRuleCount:         alertEnabled,
			ProbesEnabled:                 cfg.Probes.Enabled,
			ProbeIntervalSeconds:          cfg.Probes.Interval.Seconds(),
			ProbeCustomSQL:                cfg.Probes.CustomSQL,
			WorkloadRulesEnabled:          monitoring.Enabled,
			WorkloadRuleEvaluationSeconds: monitoring.EvaluationInterval.Seconds(),
			WorkloadRuleHistoryLimit:      monitoring.HistoryLimit,
			WorkloadRuleCount:             workloadRuleCount,
			WorkloadRuleEnabledCount:      workloadRuleEnabledCount,
			WorkloadRuleDryRunCount:       workloadRuleDryRunCount,
			WorkloadRuleEnforceCount:      workloadRuleEnforceCount,
		},
		sqlEditor: settingsSQLEditorResponse{
			Enabled:                 cfg.SQLEditor.Enabled,
			MaxRows:                 cfg.SQLEditor.MaxRows,
			StatementTimeoutSeconds: cfg.SQLEditor.StatementTimeout.Seconds(),
			HistoryLimit:            cfg.SQLEditor.HistoryLimit,
			AllowedRoles:            copyStrings(cfg.SQLEditor.AllowedRoles),
			WriteRoles:              copyStrings(cfg.SQLEditor.WriteRoles),
		},
	}
}

func (s *Server) SetSettingsConfig(cfg *config.Config) {
	if cfg == nil {
		s.settings = nil
		return
	}
	s.settings = buildSettingsSnapshot(cfg)
}

func settingsBuildInfo() settingsBuildResponse {
	out := settingsBuildResponse{Version: "development", GoVersion: runtime.Version()}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return out
	}
	if info.GoVersion != "" {
		out.GoVersion = info.GoVersion
	}
	if info.Main.Version != "" && info.Main.Version != "(devel)" {
		out.Version = info.Main.Version
	}
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			out.Revision = setting.Value
		case "vcs.time":
			out.BuildTime = setting.Value
		case "vcs.modified":
			out.VCSModified = strings.EqualFold(setting.Value, "true")
		}
	}
	return out
}

// handleGetSettings returns a read-only snapshot of the effective Command
// Center instance configuration. Secrets and filesystem paths are intentionally
// not part of the response.
func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.settings == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "settings snapshot is not available")
		return
	}
	uptime := int64(0)
	if !s.startedAt.IsZero() {
		uptime = int64(time.Since(s.startedAt).Seconds())
	}
	monitoring := s.settings.monitoring
	if s.alerts != nil {
		// Rules created in the UI count too.
		monitoring.AlertRuleCount, monitoring.EnabledAlertRuleCount = 0, 0
		for _, rule := range s.alerts.Snapshot().Rules {
			monitoring.AlertRuleCount++
			if rule.Enabled {
				monitoring.EnabledAlertRuleCount++
			}
		}
	}
	if s.workloadRules != nil {
		// The snapshot has only the rules of the config file.
		rules := s.workloadRules.StateView().Summary
		monitoring.WorkloadRuleCount, monitoring.WorkloadRuleEnabledCount = rules.Total, rules.Enabled
		monitoring.WorkloadRuleDryRunCount, monitoring.WorkloadRuleEnforceCount = rules.DryRun, rules.Enforce
	}
	writeJSON(w, http.StatusOK, settingsResponse{
		GeneratedAt: time.Now().UTC(),
		ReadOnly:    true,
		Instance: settingsInstanceResponse{
			ClusterID:         s.settings.clusterID,
			Role:              s.settings.role,
			UptimeSeconds:     uptime,
			UIPort:            s.settings.uiPort,
			GRPCPort:          s.settings.grpcPort,
			CSVPort:           s.settings.csvPort,
			GRPCListenAddress: s.settings.grpcListenAddress,
			CSVListenAddress:  s.settings.csvListenAddress,
			UIListenAddress:   s.settings.uiListenAddress,
			Build:             settingsBuildInfo(),
		},
		Security:   s.settings.security,
		Monitoring: monitoring,
		SQLEditor:  s.settings.sqlEditor,
	})
}
