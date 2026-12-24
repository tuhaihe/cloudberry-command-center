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
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/config"
)

func testAlertsConfig(t *testing.T) config.AlertsConfig {
	cfg := config.DefaultAlertsConfig()
	for _, rule := range []*config.AlertRuleConfig{
		&cfg.SegmentDown, &cfg.MirrorNotInSync, &cfg.ClusterUnbalanced,
		&cfg.QueryLongRunning, &cfg.QuerySpillLarge, &cfg.BlockedSession,
		&cfg.HostCPUHigh, &cfg.HostMemoryHigh,
	} {
		rule.Enabled = false
	}
	cfg.Enabled = true
	cfg.EvaluationInterval = time.Second
	cfg.HistoryLimit = 10
	cfg.ResolveFor = 0
	cfg.DataCollectionError.For = 0
	cfg.StateFile = filepath.Join(t.TempDir(), "alerts_state.json")
	return cfg
}

func TestAlertLifecycleAndPersistence(t *testing.T) {
	cfg := testAlertsConfig(t)
	cfg.SegmentDown.Enabled = true
	service := NewService(cfg, zap.NewNop().Sugar())
	base := time.Unix(1700000000, 0)
	down := Snapshot{Time: base, Segments: []SegmentSample{{DBID: 2, Content: 0, Role: "p", Status: "d", Mode: "s", Hostname: "sdw1"}}}
	if err := service.Evaluate(down); err != nil {
		t.Fatal(err)
	}
	view := service.Snapshot()
	if len(view.Active) != 1 || view.Active[0].RuleID != "segment_down" {
		t.Fatalf("expected one segment_down active alert, got %+v", view.Active)
	}
	id := view.Active[0].ID
	if err := service.Evaluate(down); err != nil {
		t.Fatal(err)
	}
	view = service.Snapshot()
	if len(view.Active) != 1 || view.Active[0].ID != id {
		t.Fatalf("same finding should reuse alert id, got %+v", view.Active)
	}
	if _, err := service.Acknowledge(id, "alice"); err != nil {
		t.Fatal(err)
	}
	view = service.Snapshot()
	if view.Active[0].AcknowledgedBy != "alice" || view.Active[0].AcknowledgedAt == nil {
		t.Fatalf("ack was not recorded: %+v", view.Active[0])
	}
	resolved := Snapshot{Time: base.Add(time.Minute), Segments: []SegmentSample{{DBID: 2, Content: 0, Role: "p", Status: "u", Mode: "s", Hostname: "sdw1"}}}
	if err := service.Evaluate(resolved); err != nil {
		t.Fatal(err)
	}
	view = service.Snapshot()
	if len(view.Active) != 0 || len(view.History) != 1 || view.History[0].ResolvedAt == nil {
		t.Fatalf("expected resolved history, got active=%d history=%d", len(view.Active), len(view.History))
	}
	if view.History[0].AcknowledgedBy != "alice" {
		t.Fatalf("ack should survive resolution: %+v", view.History[0])
	}

	reloaded := NewService(cfg, zap.NewNop().Sugar()).Snapshot()
	if len(reloaded.History) != 1 || reloaded.History[0].ID != id {
		t.Fatalf("state did not survive reload: %+v", reloaded.History)
	}
	if _, err := service.Acknowledge("missing", "alice"); !errors.Is(err, ErrAlertNotFound) {
		t.Fatalf("expected ErrAlertNotFound, got %v", err)
	}
}

func TestAlertDurationRequiresForPeriod(t *testing.T) {
	cfg := testAlertsConfig(t)
	cfg.HostCPUHigh.Enabled = true
	service := NewService(cfg, zap.NewNop().Sugar())
	base := time.Unix(1700000000, 0)
	hot := Snapshot{Time: base, Hosts: []HostSample{{Hostname: "sdw1", CPUPercent: 95}}}
	if err := service.Evaluate(hot); err != nil {
		t.Fatal(err)
	}
	if len(service.Snapshot().Active) != 0 {
		t.Fatal("alert must not fire before its for duration")
	}
	hot.Time = base.Add(59 * time.Second)
	if err := service.Evaluate(hot); err != nil {
		t.Fatal(err)
	}
	if len(service.Snapshot().Active) != 0 {
		t.Fatal("alert fired before 60s for duration")
	}
	hot.Time = base.Add(60 * time.Second)
	if err := service.Evaluate(hot); err != nil {
		t.Fatal(err)
	}
	view := service.Snapshot()
	if len(view.Active) != 1 || !view.Active[0].StartedAt.Equal(base) {
		t.Fatalf("expected alert after for duration with original start, got %+v", view.Active)
	}
}

func TestUnavailableRuleKeepsExistingAlertAndReportsDataError(t *testing.T) {
	cfg := testAlertsConfig(t)
	cfg.SegmentDown.Enabled = true
	service := NewService(cfg, zap.NewNop().Sugar())
	base := time.Unix(1700000000, 0)

	down := Snapshot{Time: base, Segments: []SegmentSample{{
		DBID: 2, Content: 0, Role: "p", Status: "d", Mode: "s", Hostname: "sdw1",
	}}}
	if err := service.Evaluate(down); err != nil {
		t.Fatal(err)
	}

	partial := Snapshot{
		Time:             base.Add(time.Minute),
		DataErrors:       []DataError{{Source: "segments", Message: "segment config query failed"}},
		UnavailableRules: []string{"segment_down"},
	}
	if err := service.Evaluate(partial); err != nil {
		t.Fatal(err)
	}
	view := service.Snapshot()
	activeRules := make(map[string]int)
	for _, alert := range view.Active {
		activeRules[alert.RuleID]++
	}
	if activeRules["segment_down"] != 1 {
		t.Fatalf("unavailable source must not resolve existing segment_down alert: %+v", view.Active)
	}
	if activeRules["data_collection_error"] != 1 {
		t.Fatalf("expected a data_collection_error warning: %+v", view.Active)
	}

	healthy := Snapshot{Time: base.Add(2 * time.Minute), Segments: []SegmentSample{{
		DBID: 2, Content: 0, Role: "p", Status: "u", Mode: "s", Hostname: "sdw1",
	}}}
	if err := service.Evaluate(healthy); err != nil {
		t.Fatal(err)
	}
	if got := len(service.Snapshot().Active); got != 0 {
		t.Fatalf("recovered snapshot should resolve suppressed and data-error alerts, got %d active", got)
	}
}

func TestAlertResolveHysteresisKeepsAlertID(t *testing.T) {
	cfg := testAlertsConfig(t)
	cfg.SegmentDown.Enabled = true
	cfg.ResolveFor = 30 * time.Second
	service := NewService(cfg, zap.NewNop().Sugar())
	base := time.Unix(1700000000, 0)
	down := func(at time.Time) Snapshot {
		return Snapshot{Time: at, Segments: []SegmentSample{{DBID: 2, Content: 0, Role: "p", Status: "d", Mode: "s"}}}
	}
	up := func(at time.Time) Snapshot {
		return Snapshot{Time: at, Segments: []SegmentSample{{DBID: 2, Content: 0, Role: "p", Status: "u", Mode: "s"}}}
	}
	mustEvaluate := func(snapshot Snapshot) {
		t.Helper()
		if err := service.Evaluate(snapshot); err != nil {
			t.Fatal(err)
		}
	}
	mustEvaluate(down(base))
	view := service.Snapshot()
	if len(view.Active) != 1 {
		t.Fatalf("expected one active alert, got %+v", view.Active)
	}
	id := view.Active[0].ID

	// One clean cycle must not resolve; a re-hit keeps the same alert.
	mustEvaluate(up(base.Add(15 * time.Second)))
	if view = service.Snapshot(); len(view.Active) != 1 || len(view.History) != 0 {
		t.Fatalf("alert resolved before resolve_for: active=%+v history=%+v", view.Active, view.History)
	}
	mustEvaluate(down(base.Add(30 * time.Second)))
	if view = service.Snapshot(); len(view.Active) != 1 || view.Active[0].ID != id {
		t.Fatalf("re-hit inside resolve window should keep alert %s, got %+v", id, view.Active)
	}

	// The clear timer restarts after the re-hit.
	mustEvaluate(up(base.Add(45 * time.Second)))
	mustEvaluate(up(base.Add(60 * time.Second)))
	if view = service.Snapshot(); len(view.Active) != 1 {
		t.Fatalf("alert resolved before a full resolve_for of absence: %+v", view.History)
	}
	mustEvaluate(up(base.Add(75 * time.Second)))
	view = service.Snapshot()
	if len(view.Active) != 0 || len(view.History) != 1 || view.History[0].ID != id {
		t.Fatalf("alert should resolve after resolve_for, active=%+v history=%+v", view.Active, view.History)
	}
}

func TestAlertLoadDropsPendingTimers(t *testing.T) {
	cfg := testAlertsConfig(t)
	cfg.HostCPUHigh.Enabled = true
	service := NewService(cfg, zap.NewNop().Sugar())
	base := time.Unix(1700000000, 0)
	hot := Snapshot{Time: base, Hosts: []HostSample{{Hostname: "sdw1", CPUPercent: 95}}}
	if err := service.Evaluate(hot); err != nil {
		t.Fatal(err)
	}
	// Write a state file with a pending entry, as older versions did.
	service.mu.Lock()
	service.dirty = true
	err := service.saveLocked()
	service.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(cfg.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	var state persistedState
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	state.Pending = map[string]time.Time{"host_cpu_high:host=sdw1": base}
	data, _ = json.Marshal(state)
	if err := os.WriteFile(cfg.StateFile, data, 0o600); err != nil {
		t.Fatal(err)
	}

	reloaded := NewService(cfg, zap.NewNop().Sugar())
	if len(reloaded.pending) != 0 {
		t.Fatalf("pending timers must be dropped on load, got %+v", reloaded.pending)
	}
	// Ten minutes of downtime later the rule must wait its full For again.
	hot.Time = base.Add(10 * time.Minute)
	if err := reloaded.Evaluate(hot); err != nil {
		t.Fatal(err)
	}
	if got := len(reloaded.Snapshot().Active); got != 0 {
		t.Fatalf("downtime counted toward For: %d active", got)
	}
}

func TestAlertStateFileWrittenOnlyOnChange(t *testing.T) {
	cfg := testAlertsConfig(t)
	cfg.SegmentDown.Enabled = true
	service := NewService(cfg, zap.NewNop().Sugar())
	base := time.Unix(1700000000, 0)
	healthy := Snapshot{Time: base, Segments: []SegmentSample{{DBID: 2, Content: 0, Role: "p", Status: "u", Mode: "s"}}}
	if err := service.Evaluate(healthy); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg.StateFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state file must not be written when nothing changed, stat err=%v", err)
	}
	down := Snapshot{Time: base.Add(time.Second), Segments: []SegmentSample{{DBID: 2, Content: 0, Role: "p", Status: "d", Mode: "s"}}}
	if err := service.Evaluate(down); err != nil {
		t.Fatal(err)
	}
	first, err := os.Stat(cfg.StateFile)
	if err != nil {
		t.Fatalf("state file should be written when an alert fires: %v", err)
	}
	if err := os.Remove(cfg.StateFile); err != nil {
		t.Fatal(err)
	}
	down.Time = base.Add(2 * time.Second)
	if err := service.Evaluate(down); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg.StateFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unchanged active alert must not rewrite the state file (first size %d), err=%v", first.Size(), err)
	}
	down.Time = base.Add(2*time.Second + stateFlushInterval)
	if err := service.Evaluate(down); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg.StateFile); err != nil {
		t.Fatalf("live fields should be flushed after stateFlushInterval: %v", err)
	}
}

func TestDataCollectionErrorRespectsConfig(t *testing.T) {
	cfg := testAlertsConfig(t)
	cfg.DataCollectionError.For = time.Minute
	service := NewService(cfg, zap.NewNop().Sugar())
	base := time.Unix(1700000000, 0)
	failing := Snapshot{Time: base, DataErrors: []DataError{{Source: "xid_age", Message: "boom"}}}
	if err := service.Evaluate(failing); err != nil {
		t.Fatal(err)
	}
	if got := len(service.Snapshot().Active); got != 0 {
		t.Fatalf("data_collection_error fired before its For: %d", got)
	}
	failing.Time = base.Add(time.Minute)
	if err := service.Evaluate(failing); err != nil {
		t.Fatal(err)
	}
	view := service.Snapshot()
	if len(view.Active) != 1 || view.Active[0].RuleID != "data_collection_error" {
		t.Fatalf("expected data_collection_error after For, got %+v", view.Active)
	}

	cfg.DataCollectionError.Enabled = false
	if findings := EvaluateSnapshot(failing, cfg); len(findings) != 0 {
		t.Fatalf("disabled data_collection_error must not produce findings: %+v", findings)
	}
	found := false
	for _, rule := range NewService(cfg, nil).Snapshot().Rules {
		if rule.ID == "data_collection_error" {
			found = true
			if rule.Enabled || rule.Name == "" {
				t.Fatalf("unexpected rule view: %+v", rule)
			}
		}
	}
	if !found {
		t.Fatal("data_collection_error missing from the rules")
	}
}

func TestCoordinatorOutageRaisesOneAlertAndKeepsOthers(t *testing.T) {
	h := newHarness(t, notifyConfig(t, webhookChannel("a")), nil)
	h.cfg.CoordinatorUnreachable = config.AlertRuleConfig{Enabled: true, Severity: "critical", For: 30 * time.Second}
	h.evaluate(t, clusterState{segmentsDown: []int32{1}})
	h.deliver()
	h.fakes["a"].take()

	for range 5 {
		h.clock.Advance(15 * time.Second)
		if err := h.Evaluate(Snapshot{
			Time: h.clock.Now(), CoordinatorError: "connection refused",
			UnavailableRules: []string{"segment_down", "data_collection_error"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	h.deliver()
	if got := h.fakes["a"].take(); len(got) != 1 || len(got[0]) != 1 || got[0][0] != "fired coordinator_unreachable" {
		t.Fatalf("expected only the outage alert, got %v", got)
	}
	if view := h.Snapshot(); len(view.Active) != 2 {
		t.Fatalf("segment_down must stay active: %+v", view.Active)
	}

	h.clock.Advance(15 * time.Second)
	h.evaluate(t, clusterState{segmentsDown: []int32{1}})
	h.clock.Advance(time.Minute)
	h.deliver()
	if got := h.fakes["a"].take(); len(got) != 1 || len(got[0]) != 1 || got[0][0] != "resolved coordinator_unreachable" {
		t.Fatalf("expected the outage to resolve, got %v", got)
	}
}
