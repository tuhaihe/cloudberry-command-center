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

package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	pbm "github.com/apache/cloudberry-command-center/api/proto/agent_coordinator"
	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/alerts"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

func (app *AgentApp) RunAlerts(ctx context.Context) {
	if app.alertService == nil || !app.Config.Alerts.Enabled {
		return
	}
	gatherer := &alertGatherer{server: app.getCoordinatorServer, maxHostDataAge: max(3*app.Config.ProcfsRefreshInterval, time.Minute)}
	gatherer.probes = app.probeSamples
	gatherer.logErrors = app.logErrorSamples
	gatherer.backups = func(ctx context.Context) ([]alerts.BackupSample, error) {
		service := app.backups.Load()
		if service == nil {
			return nil, errNoBackups
		}
		return service.AlertSamples(ctx)
	}
	gatherer.probe = func(ctx context.Context) error {
		// Rules can change at run time.
		if _, used := app.alertService.ConditionUse("coordinator_unreachable"); !used {
			return nil
		}
		return app.probeCoordinator(ctx)
	}
	go app.alertService.Run(ctx, gatherer.gather)
}

func (app *AgentApp) probeCoordinator(ctx context.Context) error {
	return gp.ProbeCoordinator(ctx, &app.Config.CoordinatorConnection)
}

// maxOutageNoticeWait caps awaitOutageNotice.
const maxOutageNoticeWait = 2 * time.Minute

// awaitOutageNotice delays the exit that follows a lost coordinator until the
// coordinator_unreachable alert has been sent. Background collection gives up
// about 30 seconds after the database goes away and the process then exits,
// which is before the alert is due. It returns at once when the coordinator
// answers or when there is nobody to notify.
func (app *AgentApp) awaitOutageNotice(ctx context.Context, probe func(context.Context) error) {
	cfg := app.Config.Alerts
	if app.alertService == nil || !cfg.Enabled || !app.alertService.HasAlertChannels() {
		return
	}
	outageFor, used := app.alertService.ConditionUse("coordinator_unreachable")
	if !used {
		return
	}
	if probe(ctx) == nil {
		return
	}
	// Two evaluations to see the outage and its duration, then one delivery.
	limit := min(outageFor+2*cfg.EvaluationInterval+30*time.Second, maxOutageNoticeWait)
	app.L().Warnf("the coordinator is unreachable; waiting up to %s to send the alert before exiting", limit)
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	lastProbe := time.Now()
	for !app.alertService.OutageReported() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
		if time.Since(lastProbe) >= 5*time.Second {
			if probe(ctx) == nil {
				return
			}
			lastProbe = time.Now()
		}
	}
}

// databaseRules need data read from the database. They are paused while the
// coordinator is unreachable: their last results say nothing about now.
// data_collection_error is included because the outage has its own alert.
var databaseRules = []string{
	"segment_down", "mirror_not_in_sync", "cluster_unbalanced", "xid_age_high", "replication_lag",
	"query_long_running", "query_spill_large", "blocked_session", "query_queued_long",
	"connections_high", "probe_failed", "probe_slow", "data_collection_error",
}

var backupRules = []string{"backup_failed", "backup_missed", "backup_overdue"}

// errNoBackups means that the UI, which has the backups, is off or not up yet.
var errNoBackups = errors.New("backups are not available")

type alertDataServer interface {
	GetGPQueries(context.Context, *pbm.GetGPQueriesReq) (*pbm.GetGPSessionsResponse, error)
	ListStatActivity(context.Context) ([]*gp.GpStatActivity, error)
	GetLatestMetricsFrame() (*storage.MetricsTrendFrame, error)
	GetHostFilesystemsAt() (time.Time, []*storage.HostFilesystemInfo, error)
}

// alertGatherer collects the input of one alert evaluation.
type alertGatherer struct {
	server alertDataServer
	// probe checks the coordinator; nil skips the check.
	probe func(context.Context) error
	// probes returns the last results of the probe queries; nil without them.
	probes func() []alerts.ProbeSample
	// logErrors returns the recent errors in the server logs; nil without them.
	logErrors func() []alerts.LogErrorSample
	// backups returns the state of the backups; nil without them.
	backups func(context.Context) ([]alerts.BackupSample, error)
	// maxHostDataAge is the age after which host data says nothing about now.
	maxHostDataAge time.Duration
}

func (g *alertGatherer) gather(ctx context.Context) (alerts.Snapshot, error) {
	snapshot := alerts.Snapshot{Time: time.Now()}
	if g.probe != nil {
		if err := g.probe(ctx); err != nil {
			snapshot.CoordinatorError = err.Error()
		}
	}
	if snapshot.CoordinatorError == "" {
		g.gatherDatabase(ctx, &snapshot)
		g.gatherBackups(ctx, &snapshot)
	} else {
		snapshot.UnavailableRules = append(snapshot.UnavailableRules, databaseRules...)
		snapshot.UnavailableRules = append(snapshot.UnavailableRules, backupRules...)
	}
	if g.probes != nil {
		snapshot.Probes = g.probes()
	}
	if g.logErrors != nil {
		snapshot.LogErrors = g.logErrors()
	}
	if len(snapshot.LogErrors) == 0 {
		// Not collected, or no host was asked yet.
		snapshot.UnavailableRules = append(snapshot.UnavailableRules, "log_panic", "log_error_burst")
	}
	g.gatherHosts(&snapshot)
	return snapshot, nil
}

func addDataError(snapshot *alerts.Snapshot, source string, err error, ruleIDs ...string) {
	snapshot.DataErrors = append(snapshot.DataErrors, alerts.DataError{Source: source, Message: err.Error()})
	snapshot.UnavailableRules = append(snapshot.UnavailableRules, ruleIDs...)
}

func (g *alertGatherer) gatherBackups(ctx context.Context, snapshot *alerts.Snapshot) {
	if g.backups == nil {
		return
	}
	samples, err := g.backups(ctx)
	switch {
	case errors.Is(err, errNoBackups):
		snapshot.UnavailableRules = append(snapshot.UnavailableRules, backupRules...)
	case err != nil:
		addDataError(snapshot, "backups", err, backupRules...)
	}
	snapshot.Backups = samples
}

// gatherHosts reads what the host agents reported; it needs no database.
func (g *alertGatherer) gatherHosts(snapshot *alerts.Snapshot) {
	latest, err := g.server.GetLatestMetricsFrame()
	if err != nil {
		addDataError(snapshot, "metrics_trend", fmt.Errorf("get latest metrics frame: %w", err),
			"host_cpu_high", "host_memory_high")
	} else if latest != nil {
		for _, host := range latest.Hosts {
			snapshot.Hosts = append(snapshot.Hosts, hostAlertSample(host))
		}
	}
	g.gatherDisks(snapshot)
}

func (g *alertGatherer) gatherDisks(snapshot *alerts.Snapshot) {
	collectedAt, hosts, err := g.server.GetHostFilesystemsAt()
	if err == nil && !collectedAt.IsZero() {
		if age := snapshot.Time.Sub(collectedAt); age > g.maxHostDataAge {
			err = fmt.Errorf("the latest host data is %s old", age.Round(time.Second))
		}
	}
	if err != nil {
		if snapshot.CoordinatorError != "" {
			// Collection stops with the database; the outage has its own alert.
			snapshot.UnavailableRules = append(snapshot.UnavailableRules, "host_disk_high", "host_disk_critical")
			return
		}
		addDataError(snapshot, "host_filesystems", fmt.Errorf("get host filesystems: %w", err), "host_disk_high", "host_disk_critical")
		return
	}
	for _, host := range hosts {
		for _, filesystem := range host.Filesystems {
			snapshot.Disks = append(snapshot.Disks, alerts.DiskSample{
				Hostname:       host.Hostname,
				MountPoint:     filesystem.MountPoint,
				UsedBytes:      filesystem.UsedBytes,
				AvailableBytes: filesystem.AvailableBytes,
			})
		}
	}
}

func (g *alertGatherer) gatherDatabase(ctx context.Context, snapshot *alerts.Snapshot) {
	now := snapshot.Time
	segmentConfig, err := gp.GetSegmentConfig(ctx, time.Minute)
	if err != nil {
		addDataError(snapshot, "segments", fmt.Errorf("get segment config: %w", err),
			"segment_down", "mirror_not_in_sync", "cluster_unbalanced")
	} else {
		for _, segment := range segmentConfig {
			snapshot.Segments = append(snapshot.Segments, alerts.SegmentSample{
				DBID:          int32(segment.DBID),
				Content:       int32(segment.Content),
				Role:          segment.Role,
				PreferredRole: segment.PreferredRole,
				Status:        segment.Status,
				Mode:          segment.Mode,
				Hostname:      segment.Hostname,
				Port:          int32(segment.Port),
			})
		}
	}

	querySamples := make([]alerts.QuerySample, 0)
	queriesAvailable := true
	pageToken := ""
	for page := 0; page < 1000; page++ {
		response, queryErr := g.server.GetGPQueries(ctx, &pbm.GetGPQueriesReq{
			PageSize:  500,
			PageToken: pageToken,
		})
		if queryErr != nil {
			addDataError(snapshot, "queries", fmt.Errorf("get running queries: %w", queryErr),
				"query_spill_large")
			queriesAvailable = false
			break
		}
		for _, session := range response.SessionsState {
			if session == nil || session.RunningQuery == nil || !alertableQueryStatus(session.RunningQueryStatus) {
				continue
			}
			duration := queryDurationSeconds(session, now)
			query := alerts.QuerySample{
				SessID:          session.SessionKey.GetSessId(),
				SSID:            session.RunningQuery.GetSsid(),
				CCNT:            session.RunningQuery.GetCcnt(),
				Start:           queryStart(session),
				DurationSeconds: duration,
				SpillBytes:      session.GetQueryMetrics().GetSpill().GetTotalBytes(),
				Status:          session.RunningQueryStatus.String(),
			}
			if info := session.SessionInfo; info != nil {
				query.User = info.GetUser()
				query.Database = info.GetDatabase()
				query.Waiting = info.GetWaiting()
				query.BlockedBySessID = info.GetBlockedBySessId()
				if info.GetWaiting() && info.GetBlockedBySessId() > 0 {
					query.WaitSeconds = waitingDurationSeconds(info, now)
				}
			}
			if info := session.RunningQueryInfo; info != nil {
				query.QueryText = info.GetQueryText()
			}
			querySamples = append(querySamples, query)
		}
		if response.NextPageToken == "" {
			break
		}
		if response.NextPageToken == pageToken {
			addDataError(snapshot, "queries", fmt.Errorf("get running queries: pagination did not advance"),
				"query_spill_large")
			queriesAvailable = false
			break
		}
		pageToken = response.NextPageToken
	}
	if queriesAvailable {
		snapshot.Queries = querySamples
	}

	// These rules read the session list. The collector does not report a query
	// that still waits for a lock or its resource group, and what it reported
	// before a restart is lost.
	sessions, sessionErr := g.server.ListStatActivity(ctx)
	if sessionErr != nil {
		addDataError(snapshot, "sessions", fmt.Errorf("get sessions: %w", sessionErr),
			"query_long_running", "blocked_session", "query_queued_long")
	} else {
		snapshot.Queued = queuedSamples(sessions)
		snapshot.Statements = statementSamples(sessions, querySamples, now)
	}

	usage, usageErr := gp.GetConnectionUsage(ctx)
	if usageErr != nil {
		addDataError(snapshot, "connections", fmt.Errorf("get connection usage: %w", usageErr), "connections_high")
	} else {
		snapshot.Connections = &alerts.ConnectionSample{
			Clients: usage.Clients, MaxConnections: usage.MaxConnections, Reserved: usage.Reserved,
		}
	}

	xidReport, xidErr := gp.GetClusterXIDAge(ctx, 30*time.Second)
	if xidErr != nil {
		addDataError(snapshot, "xid_age", fmt.Errorf("get cluster XID age: %w", xidErr), "xid_age_high")
	} else {
		for _, database := range xidReport.Databases {
			snapshot.XIDAge = append(snapshot.XIDAge, alerts.XIDAgeSample{
				Database:              database.Database,
				XIDAge:                database.XIDAge,
				MXIDAge:               database.MXIDAge,
				XIDWraparoundPercent:  database.XIDWraparoundPct,
				MXIDWraparoundPercent: database.MXIDWraparoundPct,
				WraparoundPercent:     database.WraparoundPct,
			})
		}
	}

	replication, replErr := gp.GetClusterReplication(ctx, 10*time.Second)
	if replErr != nil {
		addDataError(snapshot, "replication", fmt.Errorf("get cluster replication: %w", replErr), "replication_lag")
	} else {
		for _, stream := range replication.Streams {
			lag := 0.0
			hasLag := false
			for _, candidate := range []*float64{stream.WriteLagSeconds, stream.FlushLagSeconds, stream.ReplayLagSeconds} {
				if candidate != nil && (!hasLag || *candidate > lag) {
					lag = *candidate
					hasLag = true
				}
			}
			snapshot.Replication = append(snapshot.Replication, alerts.ReplicationSample{
				Content:     stream.Content,
				PrimaryHost: stream.PrimaryHost,
				MirrorHost:  stream.MirrorHost,
				State:       stream.State,
				SyncState:   stream.SyncState,
				LagSeconds:  lag,
				HasLag:      hasLag,
			})
		}
	}
}

// statementSamples returns the statements that client sessions run now. The
// collector's queries add the ccnt and the full SQL text where they match.
func statementSamples(sessions []*gp.GpStatActivity, reported []alerts.QuerySample, now time.Time) []alerts.QuerySample {
	bySession := make(map[int64][]alerts.QuerySample, len(reported))
	for _, query := range reported {
		bySession[int64(query.SSID)] = append(bySession[int64(query.SSID)], query)
	}
	// A session can own more backends than its dispatcher, such as a reader on
	// the coordinator. The dispatcher is the oldest one.
	dispatchers := make(map[int]*gp.GpStatActivity, len(sessions))
	for _, session := range sessions {
		if session == nil {
			continue
		}
		if known, ok := dispatchers[session.SessID]; !ok || session.BackendStart != nil && known.BackendStart != nil && session.BackendStart.Before(*known.BackendStart) {
			dispatchers[session.SessID] = session
		}
	}
	var statements []alerts.QuerySample
	for _, session := range sessions {
		if session == nil || dispatchers[session.SessID] != session || session.SessID <= 0 || (session.BackendType != "" && session.BackendType != "client backend") {
			continue
		}
		if session.State == nil && session.QueryStart == nil {
			// The agent's role may not see what this session runs.
			statements = append(statements, bySession[int64(session.SessID)]...)
			continue
		}
		// On GP6 "idle" may also have a suffix, as in "idle in transaction".
		if session.QueryStart == nil || session.State == nil || strings.HasPrefix(*session.State, "idle") || *session.State == "disabled" {
			continue
		}
		statement := alerts.QuerySample{
			SessID:          int64(session.SessID),
			SSID:            int32(session.SessID),
			User:            session.Usename,
			Database:        session.Datname,
			Start:           *session.QueryStart,
			DurationSeconds: max(now.Sub(*session.QueryStart).Seconds(), 0),
			Waiting:         session.Waiting != nil && *session.Waiting,
		}
		if session.Query != nil {
			statement.QueryText = *session.Query
		}
		if statement.Waiting && session.BlockedBySessID != nil && *session.BlockedBySessID > 0 {
			statement.BlockedBySessID = int64(*session.BlockedBySessID)
			waitStart := session.QueryStart
			if session.StateChange != nil {
				waitStart = session.StateChange
			}
			statement.WaitSeconds = max(now.Sub(*waitStart).Seconds(), 0)
		}
		for _, query := range bySession[statement.SessID] {
			// A finished query can still be listed, so take the newest match.
			if query.CCNT > statement.CCNT && sameStatement(query.QueryText, *cmp.Or(session.Query, new(string))) {
				statement.CCNT = query.CCNT
				statement.QueryText = query.QueryText
			}
		}
		statements = append(statements, statement)
	}
	return statements
}

// sameStatement compares the collector's text with the one of pg_stat_activity,
// which the server cuts to track_activity_query_size.
func sameStatement(reported, activity string) bool {
	reported, activity = strings.TrimSpace(reported), strings.TrimSpace(activity)
	return activity != "" && strings.HasPrefix(reported, strings.TrimSuffix(activity, ";"))
}

func queuedSamples(sessions []*gp.GpStatActivity) []alerts.QueuedSample {
	var queued []alerts.QueuedSample
	for _, session := range sessions {
		if session == nil || session.WaitingReason == nil || session.QueryStart == nil {
			continue
		}
		reason := *session.WaitingReason
		if reason != "resgroup" && reason != "resqueue" {
			continue
		}
		sample := alerts.QueuedSample{
			SessID:     int64(session.SessID),
			User:       session.Usename,
			Database:   session.Datname,
			Reason:     reason,
			QueryStart: *session.QueryStart,
		}
		if session.Rsgname != nil {
			sample.ResourceGroup = *session.Rsgname
		}
		if session.Query != nil {
			sample.QueryText = *session.Query
		}
		queued = append(queued, sample)
	}
	return queued
}

func alertableQueryStatus(status pbc.QueryStatus) bool {
	switch status {
	case pbc.QueryStatus_QUERY_STATUS_SUBMIT,
		pbc.QueryStatus_QUERY_STATUS_START,
		pbc.QueryStatus_QUERY_STATUS_CANCELLING:
		return true
	default:
		return false
	}
}

// queryStart is zero when the start is unknown.
func queryStart(session *pbc.SessionState) time.Time {
	if start := session.GetSessionInfo().GetQueryStart(); start.GetSeconds() > 0 {
		return start.AsTime()
	}
	if submit := session.GetRunningQueryInfo().GetSubmitTime(); submit.GetSeconds() > 0 {
		return submit.AsTime()
	}
	return time.Time{}
}

func queryDurationSeconds(session *pbc.SessionState, now time.Time) float64 {
	started := queryStart(session)
	if started.IsZero() {
		return 0
	}
	seconds := now.Sub(started).Seconds()
	if seconds < 0 {
		return 0
	}
	return seconds
}

func waitingDurationSeconds(info *pbc.SessionInfo, now time.Time) float64 {
	var started time.Time
	if info.StateChange != nil && info.StateChange.Seconds > 0 {
		started = info.StateChange.AsTime()
	} else if info.QueryStart != nil && info.QueryStart.Seconds > 0 {
		started = info.QueryStart.AsTime()
	}
	if started.IsZero() {
		return 0
	}
	seconds := now.Sub(started).Seconds()
	if seconds < 0 {
		return 0
	}
	return seconds
}

// hostAlertSample converts a trend host point into alert inputs in percent.
//
// CPUUsage is a 0..1 busy fraction from the agent, so it is scaled to percent
// to match the host_cpu_high threshold. Memory uses MemTotal-MemAvailable from
// the host rather than the summed RSS of query processes: RSS counts shared
// buffers once per backend and routinely exceeds physical memory. Hosts whose
// agent does not report MemAvailable get 0 so they never raise a false alert.
func hostAlertSample(host storage.HostMetricPoint) alerts.HostSample {
	memoryPercent := 0.0
	if host.MemoryTotalBytes > 0 && host.MemoryAvailableBytes > 0 && host.MemoryAvailableBytes <= host.MemoryTotalBytes {
		used := host.MemoryTotalBytes - host.MemoryAvailableBytes
		memoryPercent = float64(used) / float64(host.MemoryTotalBytes) * 100
	}
	return alerts.HostSample{
		Hostname:      host.HostName,
		CPUPercent:    host.CPUUsage * 100,
		MemoryPercent: memoryPercent,
	}
}
