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
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	pbm "github.com/apache/cloudberry-command-center/api/proto/agent_coordinator"
	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/alerts"
	"github.com/apache/cloudberry-command-center/internal/baseapp"
	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

func TestQueryDurationFallsBackFromZeroQueryStart(t *testing.T) {
	now := time.Unix(1700000000, 0)
	session := &pbc.SessionState{
		SessionInfo:      &pbc.SessionInfo{QueryStart: &timestamppb.Timestamp{}},
		RunningQueryInfo: &pbc.QueryInfo{SubmitTime: timestamppb.New(now.Add(-10 * time.Second))},
	}
	if got := queryDurationSeconds(session, now); got != 10 {
		t.Fatalf("queryDurationSeconds = %v, want 10", got)
	}
}

func TestHostAlertSampleUsesPercentAndMemAvailable(t *testing.T) {
	gib := uint64(1 << 30)
	sample := hostAlertSample(storage.HostMetricPoint{
		HostName:             "sdw1",
		CPUUsage:             0.95,
		MemoryUsage:          int64(3 * 64 * gib), // summed RSS far above RAM
		MemoryTotalBytes:     64 * gib,
		MemoryAvailableBytes: 4 * gib,
	})
	if sample.CPUPercent < 94.99 || sample.CPUPercent > 95.01 {
		t.Fatalf("CPUPercent = %v, want 95", sample.CPUPercent)
	}
	if sample.MemoryPercent != 93.75 {
		t.Fatalf("MemoryPercent = %v, want 93.75 from MemTotal-MemAvailable", sample.MemoryPercent)
	}

	cfg := config.DefaultAlertsConfig()
	findings := alerts.EvaluateSnapshot(alerts.Snapshot{Hosts: []alerts.HostSample{sample}}, cfg)
	rules := map[string]bool{}
	for _, finding := range findings {
		rules[finding.RuleID] = true
	}
	if !rules["host_cpu_high"] || !rules["host_memory_high"] {
		t.Fatalf("expected CPU and memory findings at default thresholds, got %+v", findings)
	}
}

func TestHostAlertSampleIgnoresRSSWithoutMemAvailable(t *testing.T) {
	sample := hostAlertSample(storage.HostMetricPoint{
		HostName:         "old-agent",
		CPUUsage:         0.1,
		MemoryUsage:      1 << 40,
		MemoryTotalBytes: 1 << 30,
	})
	if sample.MemoryPercent != 0 {
		t.Fatalf("MemoryPercent = %v, want 0 when MemAvailable is not reported", sample.MemoryPercent)
	}
}

type fakeAlertGRPC struct {
	queriesCalled int
	frame         *storage.MetricsTrendFrame
	frameCalled   int
	sessions      []*gp.GpStatActivity
	sessionsErr   error
	disksAt       time.Time
	disks         []*storage.HostFilesystemInfo
}

func (f *fakeAlertGRPC) ListStatActivity(context.Context) ([]*gp.GpStatActivity, error) {
	return f.sessions, f.sessionsErr
}

func (f *fakeAlertGRPC) GetHostFilesystemsAt() (time.Time, []*storage.HostFilesystemInfo, error) {
	return f.disksAt, f.disks, nil
}

func (f *fakeAlertGRPC) GetGPQueries(context.Context, *pbm.GetGPQueriesReq) (*pbm.GetGPSessionsResponse, error) {
	f.queriesCalled++
	return &pbm.GetGPSessionsResponse{}, nil
}

func (f *fakeAlertGRPC) GetLatestMetricsFrame() (*storage.MetricsTrendFrame, error) {
	f.frameCalled++
	return f.frame, nil
}

func TestGatherAlertSnapshotUsesLatestFrame(t *testing.T) {
	gib := uint64(1 << 30)
	server := &fakeAlertGRPC{frame: &storage.MetricsTrendFrame{Hosts: []storage.HostMetricPoint{{
		HostName: "sdw1", CPUUsage: 0.5, MemoryTotalBytes: 8 * gib, MemoryAvailableBytes: 2 * gib,
	}}}}
	snapshot, err := (&alertGatherer{server: server}).gather(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if server.frameCalled != 1 {
		t.Fatalf("GetLatestMetricsFrame calls = %d, want 1", server.frameCalled)
	}
	if len(snapshot.Hosts) != 1 || snapshot.Hosts[0].CPUPercent != 50 || snapshot.Hosts[0].MemoryPercent != 75 {
		t.Fatalf("unexpected host samples: %+v", snapshot.Hosts)
	}

	server.frame = nil
	snapshot, err = (&alertGatherer{server: server}).gather(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Hosts) != 0 || snapshot.RuleSuppressed("host_cpu_high") {
		t.Fatalf("empty ring should give no hosts and no data error: %+v", snapshot)
	}
}

var errProbe = errors.New("cdw:5432: connection refused")

func TestGatherSkipsDatabaseWhenCoordinatorIsUnreachable(t *testing.T) {
	server := &fakeAlertGRPC{frame: &storage.MetricsTrendFrame{Hosts: []storage.HostMetricPoint{{HostName: "sdw1", CPUUsage: 0.5}}}}
	gatherer := &alertGatherer{server: server, probe: func(context.Context) error { return errProbe }}
	snapshot, err := gatherer.gather(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if server.queriesCalled != 0 || len(snapshot.DataErrors) != 0 {
		t.Fatalf("database must not be read: calls=%d errors=%+v", server.queriesCalled, snapshot.DataErrors)
	}
	if snapshot.CoordinatorError != errProbe.Error() || len(snapshot.Hosts) != 1 {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
	// Everything except the rules fed by host agents must be paused.
	for id := range config.DefaultAlertsConfig().RulesByID() {
		want := id != "coordinator_unreachable" && !strings.HasPrefix(id, "host_")
		if got := snapshot.RuleSuppressed(id); got != want {
			t.Errorf("RuleSuppressed(%s) = %v, want %v", id, got, want)
		}
	}
}

func outageTestApp(t *testing.T, webhookURL string) *AgentApp {
	t.Helper()
	base, err := baseapp.New()
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Alerts: config.DefaultAlertsConfig()}
	cfg.Alerts.EvaluationInterval = 20 * time.Millisecond
	cfg.Alerts.CoordinatorUnreachable.For = 50 * time.Millisecond
	if webhookURL != "" {
		cfg.Alerts.Notifications.Channels = []config.NotificationChannelConfig{{Name: "oncall", Type: "webhook", URLEnv: "HOOK"}}
	}
	if err := cfg.Alerts.Notifications.NormalizeAndValidate(cfg.Alerts.RulesByID()); err != nil {
		t.Fatal(err)
	}
	service := alerts.NewService(cfg.Alerts, base.L())
	if err := service.ConfigureNotifications("prod", func(string) (string, bool) { return webhookURL, true }); err != nil {
		t.Fatal(err)
	}
	return &AgentApp{App: base, Config: cfg, alertService: service}
}

func TestAwaitOutageNoticeWaitsForDelivery(t *testing.T) {
	var delivered atomic.Bool
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "coordinator_unreachable") {
			delivered.Store(true)
		}
	}))
	defer hook.Close()
	app := outageTestApp(t, hook.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	probe := func(context.Context) error { return errProbe }
	gatherer := &alertGatherer{server: &fakeAlertGRPC{}, probe: probe}
	go app.alertService.Run(ctx, gatherer.gather)
	app.awaitOutageNotice(ctx, probe)
	if !delivered.Load() {
		t.Fatal("returned before the outage alert was delivered")
	}
}

func TestAwaitOutageNoticeReturnsAtOnceWhenPointless(t *testing.T) {
	start := time.Now()
	outageTestApp(t, "").awaitOutageNotice(context.Background(), func(context.Context) error {
		t.Error("no channel: the probe is not needed")
		return errProbe
	})
	outageTestApp(t, "http://127.0.0.1:1").awaitOutageNotice(context.Background(), func(context.Context) error { return nil })
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("waited %s", took)
	}
}

func TestGatherDisks(t *testing.T) {
	disks := []*storage.HostFilesystemInfo{{Hostname: "sdw1", Filesystems: []storage.HostFilesystem{
		{MountPoint: "/data", TotalBytes: 100, UsedBytes: 80, FreeBytes: 20, AvailableBytes: 15},
	}}}
	gather := func(server *fakeAlertGRPC, probeErr error) alerts.Snapshot {
		gatherer := &alertGatherer{server: server, maxHostDataAge: time.Minute}
		snapshot := alerts.Snapshot{Time: time.Now()}
		if probeErr != nil {
			snapshot.CoordinatorError = probeErr.Error()
		}
		gatherer.gatherDisks(&snapshot)
		return snapshot
	}

	fresh := gather(&fakeAlertGRPC{disksAt: time.Now(), disks: disks}, nil)
	if len(fresh.Disks) != 1 || fresh.Disks[0].UsedBytes != 80 || fresh.Disks[0].AvailableBytes != 15 || len(fresh.DataErrors) != 0 {
		t.Fatalf("unexpected snapshot: %+v", fresh)
	}
	stale := gather(&fakeAlertGRPC{disksAt: time.Now().Add(-time.Hour), disks: disks}, nil)
	if len(stale.Disks) != 0 || len(stale.DataErrors) != 1 || !stale.RuleSuppressed("host_disk_critical") {
		t.Fatalf("stale data must not be used: %+v", stale)
	}
	outage := gather(&fakeAlertGRPC{disksAt: time.Now().Add(-time.Hour), disks: disks}, errProbe)
	if len(outage.DataErrors) != 0 || !outage.RuleSuppressed("host_disk_high") {
		t.Fatalf("no extra data error during an outage: %+v", outage)
	}
	if none := gather(&fakeAlertGRPC{}, nil); len(none.Disks) != 0 || len(none.DataErrors) != 0 {
		t.Fatalf("no data yet is not an error: %+v", none)
	}
}

func TestGatherQueuedSessions(t *testing.T) {
	ptr := func(s string) *string { return &s }
	start := time.Now().Add(-20 * time.Minute)
	// No query was reported by the collector (GetGPQueries is empty).
	server := &fakeAlertGRPC{sessions: []*gp.GpStatActivity{
		{SessID: 7, Usename: "etl", Datname: "dw", WaitingReason: ptr("resgroup"), Rsgname: ptr("batch"), QueryStart: &start, Query: ptr("select secret")},
		{SessID: 8, WaitingReason: ptr("lock"), QueryStart: &start},
		{SessID: 9, WaitingReason: ptr("resqueue")},
		{SessID: 10, QueryStart: &start},
		{SessID: 11, WaitingReason: ptr("resqueue"), QueryStart: &start},
	}}
	snapshot, err := (&alertGatherer{server: server}).gather(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Queued) != 2 || snapshot.Queued[0].SessID != 7 || snapshot.Queued[0].ResourceGroup != "batch" || snapshot.Queued[1].Reason != "resqueue" {
		t.Fatalf("unexpected queued sessions: %+v", snapshot.Queued)
	}

	server.sessionsErr = errors.New("cached value is stale")
	if snapshot, err = (&alertGatherer{server: server}).gather(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Queued) != 0 {
		t.Fatalf("unexpected queued sessions: %+v", snapshot.Queued)
	}
	for _, rule := range []string{"query_queued_long", "query_long_running", "blocked_session"} {
		if !snapshot.RuleSuppressed(rule) {
			t.Errorf("stale sessions must pause %s", rule)
		}
	}
}

func TestStatementSamples(t *testing.T) {
	ptr := func(s string) *string { return &s }
	now := time.Now()
	start, connected, later := now.Add(-20*time.Minute), now.Add(-time.Hour), now.Add(-30*time.Minute)
	active, waiting, blocker := ptr("active"), true, 1
	sessions := []*gp.GpStatActivity{
		nil,
		{SessID: 1, BackendType: "client backend", State: active, QueryStart: &start, BackendStart: &later, Query: ptr("reader")},
		{SessID: 1, BackendType: "client backend", State: active, QueryStart: &start, BackendStart: &connected, Query: ptr("select 1;"), Usename: "etl"},
		// Waits for a lock: the collector has not reported it.
		{SessID: 2, State: active, QueryStart: &start, StateChange: &start, Query: ptr("select 2"), Waiting: &waiting, BlockedBySessID: &blocker},
		{SessID: 3, State: ptr("idle in transaction"), QueryStart: &start, Query: ptr("select 3")},
		{SessID: 4, BackendType: "walsender", State: active, QueryStart: &start},
		{SessID: -1, BackendType: "", State: active, QueryStart: &start},
		// Hidden from the agent's role.
		{SessID: 5},
	}
	reported := []alerts.QuerySample{
		{SSID: 1, CCNT: 2, QueryText: "select 1"},
		{SSID: 1, CCNT: 4, QueryText: "select 1"},
		{SSID: 1, CCNT: 5, QueryText: "nested"},
		{SSID: 5, SessID: 5, CCNT: 9, QueryText: "select 5"},
		{SSID: 6, CCNT: 1, QueryText: "the session is gone"},
	}
	got := statementSamples(sessions, reported, now)
	if len(got) != 3 {
		t.Fatalf("statements = %+v, want sessions 1, 2 and 5", got)
	}
	if got[0].SessID != 1 || got[0].CCNT != 4 || got[0].User != "etl" || !got[0].Start.Equal(start) || got[0].DurationSeconds != 1200 {
		t.Errorf("unexpected statement of session 1: %+v", got[0])
	}
	if got[1].SessID != 2 || got[1].CCNT != 0 || got[1].BlockedBySessID != 1 || got[1].WaitSeconds != 1200 {
		t.Errorf("unexpected statement of session 2: %+v", got[1])
	}
	if got[2].CCNT != 9 {
		t.Errorf("unexpected statement of session 5: %+v", got[2])
	}
	// Without collector data, as after a restart, the statement is the same.
	restarted := statementSamples(sessions, nil, now)
	if len(restarted) != 2 || restarted[0].SessID != 1 || restarted[0].CCNT != 0 || !restarted[0].Start.Equal(got[0].Start) {
		t.Errorf("unexpected statements after a restart: %+v", restarted)
	}
}

func TestGatherBackups(t *testing.T) {
	for name, tc := range map[string]struct {
		err        error
		dataErrors int
		suppressed bool
	}{
		"known":       {},
		"not started": {err: errNoBackups, suppressed: true},
		"unreadable":  {err: errProbe, dataErrors: 1, suppressed: true},
	} {
		t.Run(name, func(t *testing.T) {
			snapshot := alerts.Snapshot{}
			gatherer := &alertGatherer{backups: func(context.Context) ([]alerts.BackupSample, error) {
				return []alerts.BackupSample{{Database: "sales"}}, tc.err
			}}
			gatherer.gatherBackups(context.Background(), &snapshot)
			if len(snapshot.DataErrors) != tc.dataErrors || snapshot.RuleSuppressed("backup_failed") != tc.suppressed || len(snapshot.Backups) != 1 {
				t.Fatalf("unexpected snapshot: %+v", snapshot)
			}
		})
	}
}
