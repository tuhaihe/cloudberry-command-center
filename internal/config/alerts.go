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

package config

import (
	"fmt"
	"time"
)

// AlertRuleConfig holds the shared knobs for one built-in alert rule.
// Threshold units are rule-specific: seconds for query/blocked rules, bytes
// for query spill, and percent (0-100) for CPU/memory rules.
type AlertRuleConfig struct {
	Enabled   bool          `config:"enabled" yaml:"enabled" json:"enabled"`
	Severity  string        `config:"severity" yaml:"severity" json:"severity"`
	Threshold float64       `config:"threshold" yaml:"threshold" json:"threshold"`
	For       time.Duration `config:"for" yaml:"for" json:"for"`
}

type AlertsConfig struct {
	Enabled            bool          `config:"enabled" yaml:"enabled" json:"enabled"`
	EvaluationInterval time.Duration `config:"evaluation_interval" yaml:"evaluation_interval" json:"evaluationInterval"`
	HistoryLimit       int           `config:"history_limit" yaml:"history_limit" json:"historyLimit"`
	StateFile          string        `config:"state_file" yaml:"state_file" json:"stateFile"`
	// ResolveFor is how long a condition must stay absent before an active
	// alert resolves. A re-hit inside this window keeps the same alert.
	ResolveFor        time.Duration   `config:"resolve_for" yaml:"resolve_for" json:"resolveFor"`
	SegmentDown       AlertRuleConfig `config:"segment_down" yaml:"segment_down" json:"segmentDown"`
	MirrorNotInSync   AlertRuleConfig `config:"mirror_not_in_sync" yaml:"mirror_not_in_sync" json:"mirrorNotInSync"`
	XIDAgeHigh        AlertRuleConfig `config:"xid_age_high" yaml:"xid_age_high" json:"xidAgeHigh"`
	ReplicationLag    AlertRuleConfig `config:"replication_lag" yaml:"replication_lag" json:"replicationLag"`
	ClusterUnbalanced AlertRuleConfig `config:"cluster_unbalanced" yaml:"cluster_unbalanced" json:"clusterUnbalanced"`
	QueryLongRunning  AlertRuleConfig `config:"query_long_running" yaml:"query_long_running" json:"queryLongRunning"`
	QuerySpillLarge   AlertRuleConfig `config:"query_spill_large" yaml:"query_spill_large" json:"querySpillLarge"`
	BlockedSession    AlertRuleConfig `config:"blocked_session" yaml:"blocked_session" json:"blockedSession"`
	HostCPUHigh       AlertRuleConfig `config:"host_cpu_high" yaml:"host_cpu_high" json:"hostCpuHigh"`
	HostMemoryHigh    AlertRuleConfig `config:"host_memory_high" yaml:"host_memory_high" json:"hostMemoryHigh"`
	// DataCollectionError fires when a data source used by alert evaluation
	// fails. It has no threshold.
	DataCollectionError AlertRuleConfig `config:"data_collection_error" yaml:"data_collection_error" json:"dataCollectionError"`
	// QueryQueuedLong watches queries that wait for a resource group or queue.
	QueryQueuedLong AlertRuleConfig `config:"query_queued_long" yaml:"query_queued_long" json:"queryQueuedLong"`
	// ConnectionsHigh compares client sessions with the connection slots open to
	// normal users.
	ConnectionsHigh AlertRuleConfig `config:"connections_high" yaml:"connections_high" json:"connectionsHigh"`
	// HostDiskHigh and HostDiskCritical watch the same filesystems. A
	// filesystem has at most one alert, which rises from the first rule to the
	// second.
	HostDiskHigh     AlertRuleConfig `config:"host_disk_high" yaml:"host_disk_high" json:"hostDiskHigh"`
	HostDiskCritical AlertRuleConfig `config:"host_disk_critical" yaml:"host_disk_critical" json:"hostDiskCritical"`
	// CoordinatorUnreachable fires when a separate SELECT 1 gets no answer.
	CoordinatorUnreachable AlertRuleConfig `config:"coordinator_unreachable" yaml:"coordinator_unreachable" json:"coordinatorUnreachable"`
	// ProbeFailed and ProbeSlow watch the last run of each probe query. A probe
	// can have its own limit, which replaces the threshold of ProbeSlow.
	ProbeFailed AlertRuleConfig `config:"probe_failed" yaml:"probe_failed" json:"probeFailed"`
	ProbeSlow   AlertRuleConfig `config:"probe_slow" yaml:"probe_slow" json:"probeSlow"`
	// LogPanic and LogErrorBurst watch the last 10 minutes of the server logs.
	// They need log_errors.enabled. The threshold of LogErrorBurst counts the
	// ERROR, FATAL and PANIC records of one host.
	LogPanic      AlertRuleConfig `config:"log_panic" yaml:"log_panic" json:"logPanic"`
	LogErrorBurst AlertRuleConfig `config:"log_error_burst" yaml:"log_error_burst" json:"logErrorBurst"`
	// BackupFailed, BackupMissed and BackupOverdue watch the history of gpbackup
	// and the backup schedules. The threshold of BackupOverdue is in days.
	BackupFailed  AlertRuleConfig `config:"backup_failed" yaml:"backup_failed" json:"backupFailed"`
	BackupMissed  AlertRuleConfig `config:"backup_missed" yaml:"backup_missed" json:"backupMissed"`
	BackupOverdue AlertRuleConfig `config:"backup_overdue" yaml:"backup_overdue" json:"backupOverdue"`
	// Notifications delivers alert events by webhook and email.
	Notifications NotificationsConfig `config:"notifications" yaml:"notifications" json:"notifications"`
}

func DefaultAlertsConfig() AlertsConfig {
	return AlertsConfig{
		Enabled:                true,
		EvaluationInterval:     15 * time.Second,
		HistoryLimit:           500,
		ResolveFor:             30 * time.Second,
		SegmentDown:            AlertRuleConfig{Enabled: true, Severity: "critical"},
		MirrorNotInSync:        AlertRuleConfig{Enabled: true, Severity: "warning"},
		XIDAgeHigh:             AlertRuleConfig{Enabled: true, Severity: "warning", Threshold: 50},
		ReplicationLag:         AlertRuleConfig{Enabled: true, Severity: "warning", Threshold: 60},
		ClusterUnbalanced:      AlertRuleConfig{Enabled: true, Severity: "warning"},
		QueryLongRunning:       AlertRuleConfig{Enabled: true, Severity: "warning", Threshold: 3600},
		QuerySpillLarge:        AlertRuleConfig{Enabled: true, Severity: "warning", Threshold: 10 * 1024 * 1024 * 1024},
		BlockedSession:         AlertRuleConfig{Enabled: true, Severity: "warning", Threshold: 300},
		HostCPUHigh:            AlertRuleConfig{Enabled: true, Severity: "warning", Threshold: 90, For: time.Minute},
		HostMemoryHigh:         AlertRuleConfig{Enabled: true, Severity: "warning", Threshold: 90, For: time.Minute},
		DataCollectionError:    AlertRuleConfig{Enabled: true, Severity: "warning", For: time.Minute},
		QueryQueuedLong:        AlertRuleConfig{Enabled: true, Severity: "warning", Threshold: 600},
		ConnectionsHigh:        AlertRuleConfig{Enabled: true, Severity: "warning", Threshold: 80, For: time.Minute},
		HostDiskHigh:           AlertRuleConfig{Enabled: true, Severity: "warning", Threshold: 85, For: 5 * time.Minute},
		HostDiskCritical:       AlertRuleConfig{Enabled: true, Severity: "critical", Threshold: 95, For: time.Minute},
		CoordinatorUnreachable: AlertRuleConfig{Enabled: true, Severity: "critical", For: 30 * time.Second},
		ProbeFailed:            AlertRuleConfig{Enabled: true, Severity: "warning", For: 90 * time.Second},
		ProbeSlow:              AlertRuleConfig{Enabled: true, Severity: "warning", Threshold: 5, For: 90 * time.Second},
		LogPanic:               AlertRuleConfig{Enabled: true, Severity: "critical"},
		LogErrorBurst:          AlertRuleConfig{Enabled: true, Severity: "warning", Threshold: 100},
		BackupFailed:           AlertRuleConfig{Enabled: true, Severity: "critical"},
		BackupMissed:           AlertRuleConfig{Enabled: true, Severity: "warning"},
		BackupOverdue:          AlertRuleConfig{Enabled: true, Severity: "warning", Threshold: 7},
		Notifications:          DefaultNotificationsConfig(),
	}
}

// RulesByID returns the configuration of every built-in rule.
func (cfg AlertsConfig) RulesByID() map[string]AlertRuleConfig {
	return map[string]AlertRuleConfig{
		"segment_down":            cfg.SegmentDown,
		"mirror_not_in_sync":      cfg.MirrorNotInSync,
		"xid_age_high":            cfg.XIDAgeHigh,
		"replication_lag":         cfg.ReplicationLag,
		"cluster_unbalanced":      cfg.ClusterUnbalanced,
		"query_long_running":      cfg.QueryLongRunning,
		"query_spill_large":       cfg.QuerySpillLarge,
		"blocked_session":         cfg.BlockedSession,
		"host_cpu_high":           cfg.HostCPUHigh,
		"host_memory_high":        cfg.HostMemoryHigh,
		"query_queued_long":       cfg.QueryQueuedLong,
		"connections_high":        cfg.ConnectionsHigh,
		"host_disk_high":          cfg.HostDiskHigh,
		"host_disk_critical":      cfg.HostDiskCritical,
		"data_collection_error":   cfg.DataCollectionError,
		"coordinator_unreachable": cfg.CoordinatorUnreachable,
		"probe_failed":            cfg.ProbeFailed,
		"probe_slow":              cfg.ProbeSlow,
		"log_panic":               cfg.LogPanic,
		"log_error_burst":         cfg.LogErrorBurst,
		"backup_failed":           cfg.BackupFailed,
		"backup_missed":           cfg.BackupMissed,
		"backup_overdue":          cfg.BackupOverdue,
	}
}

func (cfg AlertsConfig) Validate() error {
	if cfg.Enabled && cfg.EvaluationInterval <= 0 {
		return fmt.Errorf("alerts.evaluation_interval must be > 0")
	}
	if cfg.HistoryLimit <= 0 {
		return fmt.Errorf("alerts.history_limit must be > 0")
	}
	if cfg.ResolveFor < 0 {
		return fmt.Errorf("alerts.resolve_for must be >= 0")
	}
	for name, rule := range cfg.RulesByID() {
		if rule.Severity != "warning" && rule.Severity != "critical" {
			return fmt.Errorf("alerts.%s.severity must be warning or critical", name)
		}
		if rule.Threshold < 0 || rule.For < 0 {
			return fmt.Errorf("alerts.%s threshold and for must be >= 0", name)
		}
	}
	return nil
}
