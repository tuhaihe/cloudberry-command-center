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
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/config"
)

func TestEvaluateSnapshotBuiltInRules(t *testing.T) {
	cfg := config.DefaultAlertsConfig()
	snapshot := Snapshot{
		Segments: []SegmentSample{
			{DBID: 1, Content: 0, Role: "p", PreferredRole: "p", Status: "u", Mode: "s", Hostname: "sdw1"},
			{DBID: 2, Content: 0, Role: "m", PreferredRole: "m", Status: "d", Mode: "n", Hostname: "sdw2"},
			{DBID: 3, Content: 1, Role: "p", PreferredRole: "p", Status: "u", Mode: "n", Hostname: "sdw1"},
			{DBID: 4, Content: 1, Role: "m", PreferredRole: "m", Status: "u", Mode: "n", Hostname: "sdw2"},
		},
		Queries: []QuerySample{{
			SessID: 10, SSID: 42, CCNT: 1, User: "gpadmin", Database: "postgres",
			QueryText: "select pg_sleep(999999)", DurationSeconds: 7200,
			SpillBytes: 20 * 1024 * 1024 * 1024, Waiting: true, BlockedBySessID: 7, WaitSeconds: 601,
		}},
		Hosts: []HostSample{
			{Hostname: "sdw1", CPUPercent: 95, MemoryPercent: 92},
			{Hostname: "sdw2", CPUPercent: 10, MemoryPercent: 20},
		},
		XIDAge: []XIDAgeSample{{Database: "postgres", XIDAge: 1200000000, WraparoundPercent: 55.9}},
		Replication: []ReplicationSample{{Content: 2, PrimaryHost: "sdw3", MirrorHost: "sdw4",
			State: "streaming", SyncState: "sync", LagSeconds: 90, HasLag: true}},
	}
	snapshot.Statements = snapshot.Queries
	findings := EvaluateSnapshot(snapshot, cfg)
	got := make(map[string]int)
	for _, finding := range findings {
		got[finding.RuleID]++
	}
	for _, ruleID := range []string{
		"segment_down", "mirror_not_in_sync", "xid_age_high", "replication_lag", "query_long_running", "query_spill_large",
		"blocked_session", "host_cpu_high", "host_memory_high",
	} {
		if got[ruleID] == 0 {
			t.Errorf("expected finding for %s, got %v", ruleID, got)
		}
	}
	if len(findings) != 9 {
		t.Errorf("findings = %d, want 9: %+v", len(findings), findings)
	}
}

func TestEvaluateXIDAndReplicationLagThresholds(t *testing.T) {
	cfg := config.DefaultAlertsConfig()
	cfg.XIDAgeHigh.Threshold = 50
	cfg.ReplicationLag.Threshold = 60

	snapshot := Snapshot{
		XIDAge: []XIDAgeSample{
			{Database: "postgres", XIDAge: 1100000000, WraparoundPercent: 51.2},
			{Database: "gpadmin", XIDAge: 100, WraparoundPercent: 0.01},
		},
		Replication: []ReplicationSample{
			{Content: 2, PrimaryHost: "sdw03", MirrorHost: "sdw04", State: "streaming", SyncState: "sync", LagSeconds: 61, HasLag: true},
			{Content: 3, PrimaryHost: "sdw05", MirrorHost: "sdw06", State: "streaming", SyncState: "sync", LagSeconds: 999, HasLag: false},
		},
	}
	findings := EvaluateSnapshot(snapshot, cfg)
	got := make(map[string]int)
	for _, finding := range findings {
		got[finding.RuleID]++
	}
	if got["xid_age_high"] != 1 || got["replication_lag"] != 1 {
		t.Fatalf("unexpected findings: %+v", findings)
	}
}

func TestEvaluateXIDAlertUsesMXIDRisk(t *testing.T) {
	cfg := config.DefaultAlertsConfig()
	cfg.XIDAgeHigh.Threshold = 50
	snapshot := Snapshot{XIDAge: []XIDAgeSample{{
		Database:              "postgres",
		XIDAge:                1,
		MXIDAge:               1200000000,
		XIDWraparoundPercent:  0,
		MXIDWraparoundPercent: 55.88,
		WraparoundPercent:     55.88,
	}}}
	findings := EvaluateSnapshot(snapshot, cfg)
	if len(findings) != 1 || findings[0].RuleID != "xid_age_high" {
		t.Fatalf("expected an xid_age_high finding from MXID risk, got %+v", findings)
	}
	if !strings.Contains(findings[0].Title, "transaction ID age") {
		t.Fatalf("title should not claim XID-only risk: %q", findings[0].Title)
	}
	if !strings.Contains(findings[0].Detail, "mxid_age=1200000000") {
		t.Fatalf("detail should include the MXID age: %q", findings[0].Detail)
	}
}

func segmentFindings(findings []Finding) map[string][]string {
	got := make(map[string][]string)
	for _, finding := range findings {
		got[finding.RuleID] = append(got[finding.RuleID], finding.Fingerprint)
	}
	return got
}

func TestSegmentPairRulesOneFindingPerContent(t *testing.T) {
	cfg := config.DefaultAlertsConfig()
	snapshot := Snapshot{Segments: []SegmentSample{
		{DBID: 1, Content: -1, Role: "p", PreferredRole: "p", Status: "u", Mode: "n", Hostname: "cdw"},
		// content 0: in sync, balanced.
		{DBID: 2, Content: 0, Role: "p", PreferredRole: "p", Status: "u", Mode: "s", Hostname: "sdw1"},
		{DBID: 3, Content: 0, Role: "m", PreferredRole: "m", Status: "u", Mode: "s", Hostname: "sdw2"},
		// content 1: failed over and resyncing, both rows up.
		{DBID: 4, Content: 1, Role: "m", PreferredRole: "p", Status: "u", Mode: "n", Hostname: "sdw1"},
		{DBID: 5, Content: 1, Role: "p", PreferredRole: "m", Status: "u", Mode: "n", Hostname: "sdw2"},
		// content 2: mirror down; covered by segment_down.
		{DBID: 6, Content: 2, Role: "p", PreferredRole: "p", Status: "u", Mode: "n", Hostname: "sdw1"},
		{DBID: 7, Content: 2, Role: "m", PreferredRole: "m", Status: "d", Mode: "n", Hostname: "sdw2"},
	}}
	got := segmentFindings(EvaluateSnapshot(snapshot, cfg))
	if want := []string{"segment_down:dbid=7"}; len(got["segment_down"]) != 1 || got["segment_down"][0] != want[0] {
		t.Fatalf("segment_down = %v, want %v", got["segment_down"], want)
	}
	if len(got["mirror_not_in_sync"]) != 1 || got["mirror_not_in_sync"][0] != "mirror_not_in_sync:content=1" {
		t.Fatalf("mirror_not_in_sync = %v, want only content=1", got["mirror_not_in_sync"])
	}
	if len(got["cluster_unbalanced"]) != 1 || got["cluster_unbalanced"][0] != "cluster_unbalanced:content=1" {
		t.Fatalf("cluster_unbalanced = %v, want only content=1", got["cluster_unbalanced"])
	}

	// With segment_down disabled, the down mirror is reported as out of sync.
	cfg.SegmentDown.Enabled = false
	got = segmentFindings(EvaluateSnapshot(snapshot, cfg))
	if len(got["mirror_not_in_sync"]) != 2 {
		t.Fatalf("mirror_not_in_sync = %v, want content=1 and content=2", got["mirror_not_in_sync"])
	}
}

func TestSegmentPairRulesSkipMirrorlessCluster(t *testing.T) {
	cfg := config.DefaultAlertsConfig()
	// A mirrorless cluster reports mode n for every primary.
	snapshot := Snapshot{Segments: []SegmentSample{
		{DBID: 1, Content: -1, Role: "p", PreferredRole: "p", Status: "u", Mode: "n", Hostname: "cdw"},
		{DBID: 2, Content: 0, Role: "p", PreferredRole: "p", Status: "u", Mode: "n", Hostname: "sdw1"},
		{DBID: 3, Content: 1, Role: "p", PreferredRole: "p", Status: "u", Mode: "n", Hostname: "sdw2"},
	}}
	if findings := EvaluateSnapshot(snapshot, cfg); len(findings) != 0 {
		t.Fatalf("mirrorless cluster must not raise pair alerts: %+v", findings)
	}
}

func TestShortQueryTextKeepsUTF8Valid(t *testing.T) {
	text := shortQueryText(strings.Repeat("a", 119) + "数据库")
	if !utf8.ValidString(text) || text != strings.Repeat("a", 119)+"…" {
		t.Fatalf("text is not clean UTF-8: %q", text)
	}
}

func TestQueryTextStaysOutOfOtherFields(t *testing.T) {
	const secret = "select 'card-4111'"
	queries := []QuerySample{{
		SessID: 10, SSID: 42, CCNT: 1, User: "alice", Database: "sales", QueryText: secret,
		DurationSeconds: 7200, SpillBytes: 20 << 30, Waiting: true, BlockedBySessID: 7, WaitSeconds: 601,
	}}
	findings := EvaluateSnapshot(Snapshot{Queries: queries, Statements: queries}, config.DefaultAlertsConfig())
	if len(findings) != 3 {
		t.Fatalf("findings = %d, want 3 query findings: %+v", len(findings), findings)
	}
	for _, finding := range findings {
		if finding.QueryText != secret {
			t.Errorf("%s: QueryText = %q", finding.RuleID, finding.QueryText)
		}
		for _, field := range []string{finding.Title, finding.Detail, finding.Target, finding.Fingerprint} {
			if strings.Contains(field, "card-4111") {
				t.Errorf("%s: SQL text leaked into %q", finding.RuleID, field)
			}
		}
		if !strings.Contains(finding.Detail, "user=alice database=sales") {
			t.Errorf("%s: detail must name user and database: %q", finding.RuleID, finding.Detail)
		}
	}
}

func TestConnectionsHigh(t *testing.T) {
	cfg := config.DefaultAlertsConfig()
	for _, tc := range []struct {
		sample *ConnectionSample
		want   int
	}{
		{nil, 0},
		{&ConnectionSample{Clients: 79, MaxConnections: 110, Reserved: 10}, 0},
		{&ConnectionSample{Clients: 80, MaxConnections: 110, Reserved: 10}, 1}, // 73% of max_connections
		{&ConnectionSample{Clients: 5, MaxConnections: 3, Reserved: 3}, 0},
	} {
		findings := EvaluateSnapshot(Snapshot{Connections: tc.sample}, cfg)
		if len(findings) != tc.want {
			t.Fatalf("%+v: got %+v", tc.sample, findings)
		}
		if tc.want == 1 && (findings[0].RuleID != "connections_high" || findings[0].Value != 80 || findings[0].For != time.Minute) {
			t.Fatalf("unexpected finding: %+v", findings[0])
		}
	}
}

func TestQueryQueuedLong(t *testing.T) {
	now := time.Unix(1700000000, 0)
	queued := func(session int64, waited time.Duration, reason string) QueuedSample {
		return QueuedSample{SessID: session, User: "etl", Database: "dw", ResourceGroup: "batch", Reason: reason, QueryStart: now.Add(-waited), QueryText: "select secret"}
	}
	findings := EvaluateSnapshot(Snapshot{Time: now, Queued: []QueuedSample{
		queued(1, 599*time.Second, "resgroup"),
		queued(2, 600*time.Second, "resgroup"),
		queued(2, 700*time.Second, "resgroup"),
		queued(3, time.Hour, "resqueue"),
	}}, config.DefaultAlertsConfig())
	if len(findings) != 3 {
		t.Fatalf("unexpected findings: %+v", findings)
	}
	if findings[0].Fingerprint == findings[1].Fingerprint {
		t.Fatal("two queries of one session must be two alerts")
	}
	if !strings.Contains(findings[0].Title, "resource group") || !strings.Contains(findings[2].Title, "resource queue") {
		t.Fatalf("unexpected titles: %+v", findings)
	}
	for _, finding := range findings {
		if strings.Contains(finding.Title+finding.Detail+finding.Target+finding.Fingerprint, "secret") || finding.QueryText != "select secret" {
			t.Fatalf("SQL text must stay in QueryText: %+v", finding)
		}
	}
}

func TestLongQueryAlertKeepsItsIdentityWithoutCcnt(t *testing.T) {
	query := QuerySample{SessID: 42, SSID: 42, CCNT: 3, Start: time.Unix(1700000000, 0), DurationSeconds: 7200}
	evaluate := func(query QuerySample) Finding {
		findings := EvaluateSnapshot(Snapshot{Statements: []QuerySample{query}}, config.DefaultAlertsConfig())
		if len(findings) != 1 {
			t.Fatalf("findings = %+v, want one", findings)
		}
		return findings[0]
	}
	before := evaluate(query)
	query.CCNT = 0 // the collector's data is lost in a restart
	after := evaluate(query)
	if before.Fingerprint != after.Fingerprint {
		t.Errorf("a restart changes the alert: %q, %q", before.Fingerprint, after.Fingerprint)
	}
	if before.Target != "ssid=42 ccnt=3" || after.Target != "session=42" {
		t.Errorf("targets = %q, %q", before.Target, after.Target)
	}
	query.Start = query.Start.Add(time.Minute)
	if next := evaluate(query); next.Fingerprint == after.Fingerprint {
		t.Error("the next statement of the session needs its own alert")
	}
}

func TestProbeRules(t *testing.T) {
	cfg := config.DefaultAlertsConfig()
	snapshot := Snapshot{Probes: []ProbeSample{
		{ID: "connect", Name: "Connect", Status: "ok", Seconds: 4.9},
		{ID: "segments", Name: "All segments", Status: "skipped", Error: "Not run"},
		{ID: "probe-1", Name: "Orders", Database: "sales", Status: "failed", Error: "division by zero"},
		{ID: "probe-2", Name: "Own limit", Status: "ok", Seconds: 2, SlowSeconds: 2},
		{ID: "probe-3", Name: "Higher limit", Status: "ok", Seconds: 6, SlowSeconds: 10},
		{ID: "probe-4", Name: "Limit of the rule", Status: "ok", Seconds: 5},
	}}
	findings := EvaluateSnapshot(snapshot, cfg)
	require.Len(t, findings, 3)
	assert.Equal(t, "probe_failed:probe=probe-1", findings[0].Fingerprint)
	assert.Contains(t, findings[0].Detail, "database=sales: division by zero")
	assert.Equal(t, "probe_slow:probe=probe-2", findings[1].Fingerprint)
	assert.Equal(t, 2.0, findings[1].Threshold)
	assert.Equal(t, "probe_slow:probe=probe-4", findings[2].Fingerprint)

	snapshot.UnavailableRules = []string{"probe_failed", "probe_slow"}
	assert.Empty(t, EvaluateSnapshot(snapshot, cfg))
}

func TestLogErrorRules(t *testing.T) {
	cfg := config.DefaultAlertsConfig()
	snapshot := Snapshot{LogErrors: []LogErrorSample{
		{Hostname: "cdw", Reporting: true, Errors: 99, Panics: []PanicSample{{Segindex: -1, SQLState: "XX000", Message: "corrupted page"}}},
		{Hostname: "sdw1", Reporting: true, Errors: 100, Panics: []PanicSample{{Segindex: 0}, {Segindex: 1}}},
	}}
	findings := EvaluateSnapshot(snapshot, cfg)
	var fingerprints []string
	for _, finding := range findings {
		fingerprints = append(fingerprints, finding.Fingerprint)
	}
	assert.Equal(t, []string{
		"log_panic:host=cdw,segment=-1", "log_panic:host=sdw1,segment=0", "log_panic:host=sdw1,segment=1", "log_error_burst:host=sdw1",
	}, fingerprints)
	assert.Equal(t, "critical", findings[0].Severity)
	assert.Equal(t, "sqlstate=XX000: corrupted page", findings[0].Detail)
	assert.Contains(t, findings[0].Title, "coordinator")
	assert.Equal(t, 100.0, findings[3].Value)

	snapshot.UnavailableRules = []string{"log_panic", "log_error_burst"}
	assert.Empty(t, EvaluateSnapshot(snapshot, cfg))
}

func TestLogErrorAlertsArePausedWithoutData(t *testing.T) {
	noisy := func(host string) LogErrorSample {
		return LogErrorSample{Hostname: host, Reporting: true, Errors: 500, Panics: []PanicSample{{Segindex: 0}}}
	}
	for _, test := range []struct {
		name   string
		next   Snapshot
		active int
	}{
		{"the host reports no more errors", Snapshot{LogErrors: []LogErrorSample{{Hostname: "sdw1", Reporting: true}}}, 0},
		{"the host does not report", Snapshot{LogErrors: []LogErrorSample{{Hostname: "sdw1"}}}, 2},
		{"another host does not report", Snapshot{LogErrors: []LogErrorSample{{Hostname: "sdw1", Reporting: true}, {Hostname: "sdw10"}}}, 0},
		{"log_errors is off", Snapshot{UnavailableRules: []string{"log_panic", "log_error_burst"}}, 2},
		{"the host left the cluster", Snapshot{LogErrors: []LogErrorSample{{Hostname: "sdw2", Reporting: true}}}, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := config.DefaultAlertsConfig()
			cfg.ResolveFor = 0
			service := NewService(cfg, zap.NewNop().Sugar())
			at := time.Unix(1700000000, 0)
			require.NoError(t, service.Evaluate(Snapshot{Time: at, LogErrors: []LogErrorSample{noisy("sdw1")}}))
			require.Len(t, service.Snapshot().Active, 2)
			test.next.Time = at.Add(time.Hour)
			require.NoError(t, service.Evaluate(test.next))
			assert.Len(t, service.Snapshot().Active, test.active)
		})
	}
}

func TestLogErrorBurstDoesNotStartWithOldNumbers(t *testing.T) {
	cfg := config.AlertsConfig{LogErrorBurst: config.AlertRuleConfig{Enabled: true, Severity: "warning", Threshold: 100}}
	host := LogErrorSample{Hostname: "sdw1", Errors: 500}
	assert.Empty(t, EvaluateSnapshot(Snapshot{LogErrors: []LogErrorSample{host}}, cfg))
	host.Reporting = true
	assert.Len(t, EvaluateSnapshot(Snapshot{LogErrors: []LogErrorSample{host}}, cfg), 1)
}
