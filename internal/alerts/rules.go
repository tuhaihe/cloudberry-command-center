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

package alerts

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apache/cloudberry-command-center/internal/config"
)

type ruleMetadata struct {
	Name        string
	Description string
	Unit        string
}

var ruleCatalog = map[string]ruleMetadata{
	"coordinator_unreachable": {
		Name:        "Coordinator unreachable",
		Description: "The coordinator does not accept a connection or does not answer SELECT 1 within 3 seconds. Rules that need the database are paused meanwhile.",
	},
	"segment_down": {
		Name:        "Segment down",
		Description: "A segment instance has status other than up in gp_segment_configuration.",
	},
	"mirror_not_in_sync": {
		Name:        "Mirror not in sync",
		Description: "A primary/mirror pair is not in synchronized mode (mode != s). One alert per content; contents without a mirror or with a down segment are skipped.",
	},
	"xid_age_high": {
		Name:        "Transaction ID age approaching wraparound",
		Description: "The worst database XID or MXID age across the coordinator and segments is at or above the threshold percent of the wraparound limit.",
		Unit:        "percent",
	},
	"replication_lag": {
		Name:        "Mirror replication lag high",
		Description: "A primary/mirror WAL stream has write/flush/replay lag at or above the threshold seconds.",
		Unit:        "seconds",
	},
	"cluster_unbalanced": {
		Name:        "Cluster unbalanced",
		Description: "A primary/mirror pair runs with the mirror acting as primary (role differs from preferred role). One alert per content.",
	},
	"query_long_running": {
		Name:        "Query running too long",
		Description: "An active query has been running longer than the threshold seconds.",
		Unit:        "seconds",
	},
	"query_spill_large": {
		Name:        "Query spill too large",
		Description: "An active query has spilled more than the threshold bytes.",
		Unit:        "bytes",
	},
	"blocked_session": {
		Name:        "Session blocked on lock",
		Description: "A session is blocked by another session for at least the threshold seconds.",
		Unit:        "seconds",
	},
	"host_cpu_high": {
		Name:        "Host CPU high",
		Description: "A host's latest CPU usage is at or above the threshold percent.",
		Unit:        "percent",
	},
	"host_memory_high": {
		Name:        "Host memory high",
		Description: "A host's latest memory usage is at or above the threshold percent.",
		Unit:        "percent",
	},
	"query_queued_long": {
		Name:        "Query queued for a long time",
		Description: "A query has waited for its resource group or resource queue for the threshold seconds or longer.",
		Unit:        "seconds",
	},
	"connections_high": {
		Name:        "Connections near the limit",
		Description: "Client sessions on the coordinator use the threshold percent or more of max_connections minus superuser_reserved_connections.",
		Unit:        "percent",
	},
	"host_disk_high": {
		Name:        "Host disk space low",
		Description: "A filesystem on a host is filled to the threshold percent or more. One alert per host and mount point.",
		Unit:        "percent",
	},
	"host_disk_critical": {
		Name:        "Host disk almost full",
		Description: "A filesystem on a host is filled to the threshold percent or more. Replaces the host_disk_high alert of the same filesystem.",
		Unit:        "percent",
	},
	"probe_failed": {
		Name:        "Probe query failed",
		Description: "The last run of a probe query gave an error or no answer. Paused while the coordinator is unreachable.",
	},
	"probe_slow": {
		Name:        "Probe query slow",
		Description: "The last run of a probe query took the threshold seconds or longer. A probe can have its own limit.",
		Unit:        "seconds",
	},
	"log_panic": {
		Name:        "PANIC in a server log",
		Description: "A server log has a PANIC record from the last 10 minutes. One alert per host and segment. Needs log_errors; paused for a host whose logs cannot be read.",
	},
	"log_error_burst": {
		Name:        "Many errors in the server logs",
		Description: "The server logs of a host have the threshold number of ERROR, FATAL and PANIC records or more in the last 10 minutes. Needs log_errors; paused for a host whose logs cannot be read.",
		Unit:        "records",
	},
	"backup_failed": {
		Name:        "Backup failed",
		Description: "The latest backup of a schedule failed, or the latest backup of a database outside a schedule failed in the last 7 days. The next successful backup ends the alert.",
	},
	"backup_missed": {
		Name:        "Scheduled backup missed",
		Description: "The latest planned backup of a schedule did not start, because Command Center was down or another operation was running for too long. The next backup of the schedule ends the alert.",
	},
	"backup_overdue": {
		Name:        "No recent backup",
		Description: "A database has had no successful backup for the threshold number of days. Only databases with a backup schedule or an earlier backup are checked.",
		Unit:        "days",
	},
	"data_collection_error": {
		Name:        "Alert data collection failed",
		Description: "A data source used by alert evaluation failed; other rules continue on the available sources.",
	},
}

var ruleOrder = []string{
	"coordinator_unreachable", "segment_down", "mirror_not_in_sync", "xid_age_high", "replication_lag", "cluster_unbalanced", "query_long_running",
	"query_spill_large", "blocked_session", "host_cpu_high", "host_memory_high",
	"host_disk_high", "host_disk_critical", "connections_high",
	"query_queued_long", "probe_failed", "probe_slow", "log_panic", "log_error_burst",
	"backup_failed", "backup_missed", "backup_overdue", "data_collection_error",
}

// ruleConfig returns the settings of a built-in rule inside cfg.
func ruleConfig(cfg *config.AlertsConfig, id string) *config.AlertRuleConfig {
	switch id {
	case "segment_down":
		return &cfg.SegmentDown
	case "mirror_not_in_sync":
		return &cfg.MirrorNotInSync
	case "xid_age_high":
		return &cfg.XIDAgeHigh
	case "replication_lag":
		return &cfg.ReplicationLag
	case "cluster_unbalanced":
		return &cfg.ClusterUnbalanced
	case "query_long_running":
		return &cfg.QueryLongRunning
	case "query_spill_large":
		return &cfg.QuerySpillLarge
	case "blocked_session":
		return &cfg.BlockedSession
	case "host_cpu_high":
		return &cfg.HostCPUHigh
	case "host_memory_high":
		return &cfg.HostMemoryHigh
	case "data_collection_error":
		return &cfg.DataCollectionError
	case "query_queued_long":
		return &cfg.QueryQueuedLong
	case "connections_high":
		return &cfg.ConnectionsHigh
	case "host_disk_high":
		return &cfg.HostDiskHigh
	case "host_disk_critical":
		return &cfg.HostDiskCritical
	case "coordinator_unreachable":
		return &cfg.CoordinatorUnreachable
	case "probe_failed":
		return &cfg.ProbeFailed
	case "probe_slow":
		return &cfg.ProbeSlow
	case "log_panic":
		return &cfg.LogPanic
	case "log_error_burst":
		return &cfg.LogErrorBurst
	case "backup_failed":
		return &cfg.BackupFailed
	case "backup_missed":
		return &cfg.BackupMissed
	case "backup_overdue":
		return &cfg.BackupOverdue
	}
	return &config.AlertRuleConfig{}
}

func EvaluateSnapshot(snapshot Snapshot, cfg config.AlertsConfig) []Finding {
	findings := make([]Finding, 0)
	if rule := cfg.CoordinatorUnreachable; rule.Enabled && snapshot.CoordinatorError != "" {
		findings = append(findings, Finding{
			RuleID:      "coordinator_unreachable",
			Fingerprint: "coordinator_unreachable:",
			Severity:    rule.Severity,
			Title:       "Coordinator database is unreachable",
			Detail:      snapshot.CoordinatorError,
			Target:      "coordinator",
			Value:       1,
			For:         rule.For,
		})
	}
	if rule := cfg.SegmentDown; rule.Enabled && !snapshot.RuleSuppressed("segment_down") {
		for _, segment := range snapshot.Segments {
			if segment.Status == "u" {
				continue
			}
			findings = append(findings, Finding{
				RuleID:      "segment_down",
				Fingerprint: fmt.Sprintf("segment_down:dbid=%d", segment.DBID),
				Severity:    rule.Severity,
				Title:       fmt.Sprintf("Segment %d (%s) is down", segment.Content, segment.Role),
				Detail:      fmt.Sprintf("host=%s port=%d status=%s", segment.Hostname, segment.Port, segment.Status),
				Target:      fmt.Sprintf("content=%d role=%s host=%s", segment.Content, segment.Role, segment.Hostname),
				Value:       1,
				For:         rule.For,
				content:     segment.Content,
			})
		}
	}

	pairs := segmentPairs(snapshot.Segments)
	downContents := make(map[int32]struct{})
	for _, finding := range findings {
		if finding.RuleID == "segment_down" {
			downContents[finding.content] = struct{}{}
		}
	}

	if rule := cfg.MirrorNotInSync; rule.Enabled && !snapshot.RuleSuppressed("mirror_not_in_sync") {
		for _, pair := range pairs {
			if !pair.mirrored() {
				continue
			}
			if _, down := downContents[pair.content]; down {
				continue
			}
			if pair.primary.Mode == "s" && pair.mirror.Mode == "s" {
				continue
			}
			findings = append(findings, Finding{
				RuleID:      "mirror_not_in_sync",
				Fingerprint: fmt.Sprintf("mirror_not_in_sync:content=%d", pair.content),
				Severity:    rule.Severity,
				Title:       fmt.Sprintf("Content %d primary and mirror are not in sync", pair.content),
				Detail:      pairDetail(pair),
				Target:      pairTarget(pair),
				Value:       1,
				For:         rule.For,
				content:     pair.content,
			})
		}
	}

	if rule := cfg.ClusterUnbalanced; rule.Enabled && !snapshot.RuleSuppressed("cluster_unbalanced") {
		for _, pair := range pairs {
			if !pair.mirrored() {
				continue
			}
			if pair.primary.Role == pair.primary.PreferredRole && pair.mirror.Role == pair.mirror.PreferredRole {
				continue
			}
			findings = append(findings, Finding{
				RuleID:      "cluster_unbalanced",
				Fingerprint: fmt.Sprintf("cluster_unbalanced:content=%d", pair.content),
				Severity:    rule.Severity,
				Title: fmt.Sprintf("Content %d primary runs on %s (preferred %s)",
					pair.content, pair.primary.Hostname, preferredPrimaryHost(pair)),
				Detail:  pairDetail(pair),
				Target:  pairTarget(pair),
				Value:   1,
				For:     rule.For,
				content: pair.content,
			})
		}
	}

	if rule := cfg.XIDAgeHigh; rule.Enabled && rule.Threshold > 0 && !snapshot.RuleSuppressed("xid_age_high") {
		for _, db := range snapshot.XIDAge {
			if db.WraparoundPercent < rule.Threshold {
				continue
			}
			findings = append(findings, Finding{
				RuleID:      "xid_age_high",
				Fingerprint: fmt.Sprintf("xid_age_high:database=%s", db.Database),
				Severity:    rule.Severity,
				Title:       fmt.Sprintf("Database %s transaction ID age %.2f%% of wraparound", db.Database, db.WraparoundPercent),
				Detail: fmt.Sprintf(
					"xid_age=%d (%.2f%%), mxid_age=%d (%.2f%%)",
					db.XIDAge, db.XIDWraparoundPercent, db.MXIDAge, db.MXIDWraparoundPercent,
				),
				Target:    fmt.Sprintf("database=%s", db.Database),
				Value:     db.WraparoundPercent,
				Threshold: rule.Threshold,
				Unit:      "percent",
				For:       rule.For,
			})
		}
	}

	if rule := cfg.ReplicationLag; rule.Enabled && rule.Threshold > 0 && !snapshot.RuleSuppressed("replication_lag") {
		for _, stream := range snapshot.Replication {
			if !stream.HasLag || stream.LagSeconds < rule.Threshold {
				continue
			}
			label := fmt.Sprintf("Content %d", stream.Content)
			if stream.Content < 0 {
				label = "Coordinator standby"
			}
			findings = append(findings, Finding{
				RuleID:      "replication_lag",
				Fingerprint: fmt.Sprintf("replication_lag:content=%d", stream.Content),
				Severity:    rule.Severity,
				Title:       fmt.Sprintf("%s replication lag %s", label, formatDuration(stream.LagSeconds)),
				Detail:      fmt.Sprintf("primary=%s mirror=%s state=%s sync_state=%s", stream.PrimaryHost, stream.MirrorHost, stream.State, stream.SyncState),
				Target:      fmt.Sprintf("content=%d primary=%s mirror=%s", stream.Content, stream.PrimaryHost, stream.MirrorHost),
				Value:       stream.LagSeconds,
				Threshold:   rule.Threshold,
				Unit:        "seconds",
				For:         rule.For,
			})
		}
	}

	if rule := cfg.QueryLongRunning; rule.Enabled && rule.Threshold > 0 && !snapshot.RuleSuppressed("query_long_running") {
		for _, query := range snapshot.Statements {
			if query.DurationSeconds < rule.Threshold {
				continue
			}
			title, target := fmt.Sprintf("Query %d/%d", query.SSID, query.CCNT), fmt.Sprintf("ssid=%d ccnt=%d", query.SSID, query.CCNT)
			if query.CCNT == 0 {
				title, target = fmt.Sprintf("Query of session %d", query.SessID), fmt.Sprintf("session=%d", query.SessID)
			}
			findings = append(findings, Finding{
				RuleID: "query_long_running",
				// Not the ccnt: it is unknown after a restart, and the alert must
				// stay the same.
				Fingerprint: fmt.Sprintf("query_long_running:session=%d,start=%d", query.SessID, query.Start.UnixMilli()),
				Severity:    rule.Severity,
				Title:       title + " running for " + formatDuration(query.DurationSeconds),
				Detail:      queryDetail(query),
				QueryText:   shortQueryText(query.QueryText),
				Target:      target,
				Value:       query.DurationSeconds,
				Threshold:   rule.Threshold,
				Unit:        "seconds",
				For:         rule.For,
			})
		}
	}

	if rule := cfg.QuerySpillLarge; rule.Enabled && rule.Threshold > 0 && !snapshot.RuleSuppressed("query_spill_large") {
		for _, query := range snapshot.Queries {
			if float64(query.SpillBytes) < rule.Threshold {
				continue
			}
			findings = append(findings, Finding{
				RuleID:      "query_spill_large",
				Fingerprint: fmt.Sprintf("query_spill_large:ssid=%d,ccnt=%d", query.SSID, query.CCNT),
				Severity:    rule.Severity,
				Title:       fmt.Sprintf("Query %d/%d spilled %s", query.SSID, query.CCNT, formatBytes(query.SpillBytes)),
				Detail:      queryDetail(query),
				QueryText:   shortQueryText(query.QueryText),
				Target:      fmt.Sprintf("ssid=%d ccnt=%d", query.SSID, query.CCNT),
				Value:       float64(query.SpillBytes),
				Threshold:   rule.Threshold,
				Unit:        "bytes",
				For:         rule.For,
			})
		}
	}

	if rule := cfg.BlockedSession; rule.Enabled && rule.Threshold > 0 && !snapshot.RuleSuppressed("blocked_session") {
		for _, query := range snapshot.Statements {
			if !query.Waiting || query.BlockedBySessID == 0 || query.WaitSeconds < rule.Threshold {
				continue
			}
			findings = append(findings, Finding{
				RuleID:      "blocked_session",
				Fingerprint: fmt.Sprintf("blocked_session:sessid=%d", query.SessID),
				Severity:    rule.Severity,
				Title:       fmt.Sprintf("Session %d blocked on lock for %s", query.SessID, formatDuration(query.WaitSeconds)),
				Detail:      fmt.Sprintf("blocked by session %d; %s", query.BlockedBySessID, queryDetail(query)),
				QueryText:   shortQueryText(query.QueryText),
				Target:      fmt.Sprintf("session=%d blockedBy=%d", query.SessID, query.BlockedBySessID),
				Value:       query.WaitSeconds,
				Threshold:   rule.Threshold,
				Unit:        "seconds",
				For:         rule.For,
			})
		}
	}

	if rule := cfg.HostCPUHigh; rule.Enabled && rule.Threshold > 0 && !snapshot.RuleSuppressed("host_cpu_high") {
		for _, host := range snapshot.Hosts {
			if host.CPUPercent < rule.Threshold {
				continue
			}
			findings = append(findings, Finding{
				RuleID:      "host_cpu_high",
				Fingerprint: fmt.Sprintf("host_cpu_high:host=%s", host.Hostname),
				Severity:    rule.Severity,
				Title:       fmt.Sprintf("Host %s CPU %.1f%%", host.Hostname, host.CPUPercent),
				Detail:      fmt.Sprintf("threshold %.2f%%", rule.Threshold),
				Target:      fmt.Sprintf("host=%s", host.Hostname),
				Value:       host.CPUPercent,
				Threshold:   rule.Threshold,
				Unit:        "percent",
				For:         rule.For,
			})
		}
	}

	if rule := cfg.HostMemoryHigh; rule.Enabled && rule.Threshold > 0 && !snapshot.RuleSuppressed("host_memory_high") {
		for _, host := range snapshot.Hosts {
			if host.MemoryPercent < rule.Threshold {
				continue
			}
			findings = append(findings, Finding{
				RuleID:      "host_memory_high",
				Fingerprint: fmt.Sprintf("host_memory_high:host=%s", host.Hostname),
				Severity:    rule.Severity,
				Title:       fmt.Sprintf("Host %s memory %.1f%%", host.Hostname, host.MemoryPercent),
				Detail:      fmt.Sprintf("threshold %.2f%%", rule.Threshold),
				Target:      fmt.Sprintf("host=%s", host.Hostname),
				Value:       host.MemoryPercent,
				Threshold:   rule.Threshold,
				Unit:        "percent",
				For:         rule.For,
			})
		}
	}
	if rule := cfg.QueryQueuedLong; rule.Enabled && rule.Threshold > 0 {
		for _, queued := range snapshot.Queued {
			waited := snapshot.Time.Sub(queued.QueryStart).Seconds()
			if waited < rule.Threshold {
				continue
			}
			resource := "resource group"
			if queued.Reason == "resqueue" {
				resource = "resource queue"
			}
			detail := fmt.Sprintf("user=%s database=%s", queued.User, queued.Database)
			if queued.ResourceGroup != "" {
				detail += " resource_group=" + queued.ResourceGroup
			}
			findings = append(findings, Finding{
				RuleID: "query_queued_long",
				// The start time tells the queries of one session apart.
				Fingerprint: fmt.Sprintf("query_queued_long:session=%d,start=%d", queued.SessID, queued.QueryStart.UnixMilli()),
				Severity:    rule.Severity,
				Title:       fmt.Sprintf("Session %d has waited %s for a %s", queued.SessID, formatDuration(waited), resource),
				Detail:      detail,
				QueryText:   shortQueryText(queued.QueryText),
				Target:      fmt.Sprintf("session=%d", queued.SessID),
				Value:       waited,
				Threshold:   rule.Threshold,
				Unit:        "seconds",
				For:         rule.For,
			})
		}
	}

	if rule, usage := cfg.ConnectionsHigh, snapshot.Connections; rule.Enabled && rule.Threshold > 0 && usage != nil {
		limit := usage.MaxConnections - usage.Reserved
		if limit > 0 && float64(usage.Clients)/float64(limit)*100 >= rule.Threshold {
			percent := float64(usage.Clients) / float64(limit) * 100
			findings = append(findings, Finding{
				RuleID:      "connections_high",
				Fingerprint: "connections_high:",
				Severity:    rule.Severity,
				Title:       fmt.Sprintf("%.0f%% of the coordinator connections are in use", percent),
				Detail:      fmt.Sprintf("%d client sessions, limit %d (max_connections %d minus %d reserved for superusers)", usage.Clients, limit, usage.MaxConnections, usage.Reserved),
				Target:      "coordinator",
				Value:       percent,
				Threshold:   rule.Threshold,
				Unit:        "percent",
				For:         rule.For,
			})
		}
	}
	// The critical rule comes first so that Evaluate raises it before it looks
	// at the lower rule of the same filesystem.
	findings = append(findings, diskFindings(snapshot, "host_disk_critical", cfg.HostDiskCritical)...)
	findings = append(findings, diskFindings(snapshot, "host_disk_high", cfg.HostDiskHigh)...)
	findings = append(findings, probeFindings(snapshot, cfg)...)
	findings = append(findings, logErrorFindings(snapshot, cfg)...)
	findings = append(findings, backupFindings(snapshot, cfg)...)
	if rule := cfg.DataCollectionError; rule.Enabled {
		for _, dataErr := range snapshot.DataErrors {
			findings = append(findings, Finding{
				RuleID:      "data_collection_error",
				Fingerprint: fmt.Sprintf("data_collection_error:source=%s", dataErr.Source),
				Severity:    rule.Severity,
				Title:       fmt.Sprintf("Alert data source %s failed", dataErr.Source),
				Detail:      dataErr.Message,
				Target:      fmt.Sprintf("source=%s", dataErr.Source),
				Value:       1,
				For:         rule.For,
			})
		}
	}
	return findings
}

func probeFindings(snapshot Snapshot, cfg config.AlertsConfig) []Finding {
	var findings []Finding
	for _, probe := range snapshot.Probes {
		finding := Finding{
			Target: fmt.Sprintf("probe=%s", probe.ID),
			Detail: fmt.Sprintf("probe=%q", probe.Name),
		}
		if probe.Database != "" {
			finding.Detail += " database=" + probe.Database
		}
		limit := cfg.ProbeSlow.Threshold
		if probe.SlowSeconds > 0 {
			limit = probe.SlowSeconds
		}
		switch {
		case probe.Status == "failed" && cfg.ProbeFailed.Enabled && !snapshot.RuleSuppressed("probe_failed"):
			finding.RuleID, finding.Severity, finding.For = "probe_failed", cfg.ProbeFailed.Severity, cfg.ProbeFailed.For
			finding.Title = fmt.Sprintf("Probe %q failed", probe.Name)
			finding.Detail += ": " + probe.Error
			finding.Value = 1
		case probe.Status == "ok" && cfg.ProbeSlow.Enabled && limit > 0 && probe.Seconds >= limit && !snapshot.RuleSuppressed("probe_slow"):
			finding.RuleID, finding.Severity, finding.For = "probe_slow", cfg.ProbeSlow.Severity, cfg.ProbeSlow.For
			finding.Title = fmt.Sprintf("Probe %q took %.1f s", probe.Name, probe.Seconds)
			finding.Value, finding.Threshold, finding.Unit = probe.Seconds, limit, "seconds"
		default:
			continue
		}
		finding.Fingerprint = finding.RuleID + ":" + finding.Target
		findings = append(findings, finding)
	}
	return findings
}

func logErrorFindings(snapshot Snapshot, cfg config.AlertsConfig) []Finding {
	var findings []Finding
	for _, host := range snapshot.LogErrors {
		if rule := cfg.LogPanic; rule.Enabled && !snapshot.RuleSuppressed("log_panic") {
			for _, record := range host.Panics {
				segment := fmt.Sprintf("segment %d", record.Segindex)
				if record.Segindex < 0 {
					segment = "the coordinator"
				}
				findings = append(findings, Finding{
					RuleID:      "log_panic",
					Fingerprint: fmt.Sprintf("log_panic:host=%s,segment=%d", host.Hostname, record.Segindex),
					Severity:    rule.Severity,
					Title:       fmt.Sprintf("PANIC in the log of %s on host %s", segment, host.Hostname),
					Detail:      fmt.Sprintf("sqlstate=%s: %s", record.SQLState, record.Message),
					Target:      fmt.Sprintf("host=%s segment=%d", host.Hostname, record.Segindex),
					Value:       1,
					For:         rule.For,
				})
			}
		}
		rule := cfg.LogErrorBurst
		// Old numbers must not start an alert. An active one stays, see unknown.
		if !host.Reporting || !rule.Enabled || rule.Threshold <= 0 || float64(host.Errors) < rule.Threshold || snapshot.RuleSuppressed("log_error_burst") {
			continue
		}
		findings = append(findings, Finding{
			RuleID:      "log_error_burst",
			Fingerprint: "log_error_burst:host=" + host.Hostname,
			Severity:    rule.Severity,
			Title:       fmt.Sprintf("Host %s logged %d errors in 10 minutes", host.Hostname, host.Errors),
			Detail:      "ERROR, FATAL and PANIC records in the server logs; see the Errors page",
			Target:      "host=" + host.Hostname,
			Value:       float64(host.Errors),
			Threshold:   rule.Threshold,
			Unit:        "records",
			For:         rule.For,
		})
	}
	return findings
}

func backupFindings(snapshot Snapshot, cfg config.AlertsConfig) []Finding {
	var findings []Finding
	add := func(ruleID, target, title, detail string, value float64) {
		rule := ruleConfig(&cfg, ruleID)
		if !rule.Enabled || snapshot.RuleSuppressed(ruleID) {
			return
		}
		finding := Finding{
			RuleID: ruleID, Fingerprint: ruleID + ":" + target, Severity: rule.Severity,
			Title: title, Detail: detail, Target: target, Value: value, For: rule.For,
		}
		if ruleCatalog[ruleID].Unit != "" {
			finding.Threshold, finding.Unit = rule.Threshold, ruleCatalog[ruleID].Unit
		}
		findings = append(findings, finding)
	}
	for _, backup := range snapshot.Backups {
		target, of := "database="+backup.Database, fmt.Sprintf("of database %q", backup.Database)
		if backup.ScheduleID != "" {
			target, of = "schedule="+backup.ScheduleID, fmt.Sprintf("%q of database %q", backup.Schedule, backup.Database)
		}
		if backup.Failed != "" {
			add("backup_failed", target, "Backup "+of+" failed", backup.Failed, 1)
		}
		if backup.Missed != "" {
			add("backup_missed", target, "Scheduled backup "+of+" was missed", backup.Missed, 1)
		}
		limit := cfg.BackupOverdue.Threshold
		if backup.Since == nil || limit <= 0 {
			continue
		}
		days := snapshot.Time.Sub(*backup.Since).Hours() / 24
		if days < limit {
			continue
		}
		title, detail := fmt.Sprintf("Database %q has had no successful backup for %.0f days", backup.Database, days), "last successful backup: "+backup.Since.Format("2006-01-02 15:04 MST")
		if backup.Never {
			title, detail = fmt.Sprintf("Database %q has no successful backup", backup.Database), "backups are planned since "+backup.Since.Format("2006-01-02 15:04 MST")
		}
		add("backup_overdue", target, title, detail, days)
	}
	return findings
}

func diskFindings(snapshot Snapshot, ruleID string, rule config.AlertRuleConfig) []Finding {
	if !rule.Enabled || rule.Threshold <= 0 || snapshot.RuleSuppressed(ruleID) {
		return nil
	}
	var findings []Finding
	for _, disk := range snapshot.Disks {
		percent := disk.UsedPercent()
		if percent < rule.Threshold {
			continue
		}
		findings = append(findings, Finding{
			RuleID:      ruleID,
			Fingerprint: diskFingerprint(ruleID, disk.Hostname, disk.MountPoint),
			Severity:    rule.Severity,
			Title:       fmt.Sprintf("Host %s disk %s is %.1f%% full", disk.Hostname, disk.MountPoint, percent),
			Detail:      fmt.Sprintf("used %s, available %s", formatBytes(int64(disk.UsedBytes)), formatBytes(int64(disk.AvailableBytes))),
			Target:      fmt.Sprintf("host=%s mount=%s", disk.Hostname, disk.MountPoint),
			Value:       percent,
			Threshold:   rule.Threshold,
			Unit:        "percent",
			For:         rule.For,
		})
	}
	return findings
}

func diskFingerprint(ruleID, hostname, mountPoint string) string {
	return fmt.Sprintf("%s:host=%s,mount=%s", ruleID, hostname, mountPoint)
}

// lowerRules maps a rule to the milder rule for the same condition. Of the two,
// at most one alert is active per object.
var lowerRules = map[string]string{"host_disk_critical": "host_disk_high"}

// lowerFingerprint returns the fingerprint of the milder rule's alert, or "".
func lowerFingerprint(fingerprint string) string {
	ruleID, object, _ := strings.Cut(fingerprint, ":")
	if lower, ok := lowerRules[ruleID]; ok {
		return lower + ":" + object
	}
	return ""
}

// higherFingerprint is the reverse of lowerFingerprint.
func higherFingerprint(fingerprint string) string {
	ruleID, object, _ := strings.Cut(fingerprint, ":")
	for higher, lower := range lowerRules {
		if lower == ruleID {
			return higher + ":" + object
		}
	}
	return ""
}

// missingMountGrace is how long a filesystem may be absent from the report of
// its host before it counts as unmounted. The agent skips a filesystem that
// does not answer, which is no sign of recovery.
const missingMountGrace = 10 * time.Minute

// unknown reports whether the snapshot cannot tell if the condition behind
// fingerprint still holds, because the host sent no recent data. lastSeen is
// when the condition was last seen.
func (s Snapshot) unknown(fingerprint string, cfg config.AlertsConfig, lastSeen, now time.Time) bool {
	customID, fingerprint := splitFingerprint(fingerprint)
	ruleID, object, _ := strings.Cut(fingerprint, ":")
	if s.RuleSuppressed(ruleID) {
		return true
	}
	if customID == "" && !ruleConfig(&cfg, ruleID).Enabled {
		return false
	}
	switch ruleID {
	case "log_panic", "log_error_burst":
		hostname, _, _ := strings.Cut(strings.TrimPrefix(object, "host="), ",segment=")
		return slices.ContainsFunc(s.LogErrors, func(host LogErrorSample) bool {
			return host.Hostname == hostname && !host.Reporting
		})
	case "host_disk_high", "host_disk_critical":
	default:
		return false
	}
	hostname, mountPoint, _ := strings.Cut(strings.TrimPrefix(object, "host="), ",mount=")
	reporting := false
	for _, disk := range s.Disks {
		if disk.Hostname != hostname {
			continue
		}
		if disk.MountPoint == mountPoint {
			return false
		}
		reporting = true
	}
	if reporting {
		return now.Sub(lastSeen) < missingMountGrace
	}
	// The host does not report. Keep the alert unless the host left the cluster.
	return len(s.Segments) == 0 ||
		slices.ContainsFunc(s.Segments, func(segment SegmentSample) bool { return segment.Hostname == hostname })
}

// segmentPair is the acting primary and (optional) mirror of one content id.
type segmentPair struct {
	content int32
	primary SegmentSample
	mirror  *SegmentSample
}

// segmentPairs groups segment rows by content id (coordinator rows with
// content < 0 are skipped). The acting primary is the row with role p. A
// content with no row in role m has no mirror.
func segmentPairs(segments []SegmentSample) []segmentPair {
	byContent := make(map[int32]*segmentPair)
	contents := make([]int32, 0)
	for i := range segments {
		segment := segments[i]
		if segment.Content < 0 {
			continue
		}
		pair, ok := byContent[segment.Content]
		if !ok {
			pair = &segmentPair{content: segment.Content}
			byContent[segment.Content] = pair
			contents = append(contents, segment.Content)
		}
		if segment.Role == "m" {
			mirror := segment
			pair.mirror = &mirror
		} else {
			pair.primary = segment
		}
	}
	sort.Slice(contents, func(i, j int) bool { return contents[i] < contents[j] })
	pairs := make([]segmentPair, 0, len(contents))
	for _, content := range contents {
		pairs = append(pairs, *byContent[content])
	}
	return pairs
}

// mirrored reports whether the content has both an acting primary and a
// mirror row. Mirrorless contents never raise pair rules.
func (pair segmentPair) mirrored() bool {
	return pair.mirror != nil && pair.primary.DBID != 0
}

func pairDetail(pair segmentPair) string {
	detail := fmt.Sprintf("primary dbid=%d host=%s port=%d mode=%s status=%s preferred=%s",
		pair.primary.DBID, pair.primary.Hostname, pair.primary.Port, pair.primary.Mode, pair.primary.Status, pair.primary.PreferredRole)
	if pair.mirror != nil {
		detail += fmt.Sprintf("; mirror dbid=%d host=%s port=%d mode=%s status=%s preferred=%s",
			pair.mirror.DBID, pair.mirror.Hostname, pair.mirror.Port, pair.mirror.Mode, pair.mirror.Status, pair.mirror.PreferredRole)
	}
	return detail
}

func pairTarget(pair segmentPair) string {
	target := fmt.Sprintf("content=%d primary=%s", pair.content, pair.primary.Hostname)
	if pair.mirror != nil {
		target += " mirror=" + pair.mirror.Hostname
	}
	return target
}

func preferredPrimaryHost(pair segmentPair) string {
	if pair.mirror != nil && pair.mirror.PreferredRole == "p" {
		return pair.mirror.Hostname
	}
	return pair.primary.Hostname
}

// queryDetail identifies the query's owner. The SQL text is kept apart in
// Finding.QueryText.
func queryDetail(query QuerySample) string {
	return fmt.Sprintf("user=%s database=%s", query.User, query.Database)
}

func shortQueryText(text string) string {
	if len(text) <= 120 {
		return text
	}
	// Cut on a character boundary so the text stays valid UTF-8.
	end := 120
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "…"
}

func formatDuration(seconds float64) string {
	if seconds < 60 {
		return fmt.Sprintf("%.0fs", seconds)
	}
	if seconds < 3600 {
		return fmt.Sprintf("%.0fm", seconds/60)
	}
	return fmt.Sprintf("%.1fh", seconds/3600)
}

func formatBytes(bytes int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	value := float64(bytes)
	index := 0
	for value >= 1024 && index < len(units)-1 {
		value /= 1024
		index++
	}
	return fmt.Sprintf("%.1f %s", value, units[index])
}

// Ensure duration comparisons stay easy to reason about when config supplies
// sub-second values in tests.
func hasElapsed(since, now time.Time, forDuration time.Duration) bool {
	return now.Sub(since) >= forDuration
}
