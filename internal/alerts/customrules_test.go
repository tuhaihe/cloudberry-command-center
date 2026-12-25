// Licensed to the Apache Software Foundation (ASF) under one or more
// contributor license agreements. See the NOTICE file distributed
// with this work for additional information regarding copyright
// ownership. The ASF licenses this file to You under the Apache
// License, Version 2.0 (the "License"); you may not use this file
// except in compliance with the License. You may obtain a copy of the
// License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
// implied. See the License for the specific language governing
// permissions and limitations under the License.
package alerts

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/utils"
)

func hotRule(threshold float64, channels ...string) Rule {
	return Rule{Name: "Hot host", Condition: "host_cpu_high", Enabled: true, Severity: "critical", Threshold: threshold, Channels: channels}
}

// newRuleHarness has no enabled built-in rule and one UI rule.
func newRuleHarness(t *testing.T) (*harness, config.AlertsConfig, Rule) {
	t.Helper()
	cfg := notifyConfig(t, webhookChannel("a"), webhookChannel("b"))
	cfg.SegmentDown.Enabled, cfg.HostCPUHigh.Enabled = false, false
	h := newHarness(t, cfg, nil)
	previous, rule, err := h.SaveRule(hotRule(90, "a"), 0, "alice")
	require.NoError(t, err)
	require.Nil(t, previous)
	return h, cfg, rule
}

var hot = clusterState{hotHosts: []string{"sdw1"}} // CPU at 95 percent

func (h *harness) deliverAll(t *testing.T) [][]string {
	t.Helper()
	h.clock.Advance(time.Minute)
	h.deliver()
	assert.Empty(t, h.fakes["b"].take(), "channel b is not in the rule")
	return h.fakes["a"].take()
}

func TestCustomRuleFiresResolvesAndSurvivesRestart(t *testing.T) {
	h, cfg, rule := newRuleHarness(t)
	h.evaluate(t, hot)
	view := h.Snapshot()
	require.Len(t, view.Active, 1)
	assert.Equal(t, rule.ID, view.Active[0].RuleID)
	assert.Equal(t, "Hot host", view.Active[0].RuleName)
	assert.Equal(t, [][]string{{"fired custom-1"}}, h.deliverAll(t))
	id := view.Active[0].ID

	h = newHarness(t, cfg, h.clock)
	h.evaluate(t, hot)
	view = h.Snapshot()
	require.Len(t, view.Active, 1)
	assert.Equal(t, id, view.Active[0].ID, "the alert stays the same after a restart")
	assert.EqualValues(t, 1, view.RulesVersion)

	h.evaluate(t, clusterState{})
	assert.Equal(t, [][]string{{"resolved custom-1"}}, h.deliverAll(t))
}

func TestRuleChangeEndsAlertAsClosed(t *testing.T) {
	for name, test := range map[string]struct {
		change func(h *harness, rule Rule) error
		reason string
	}{
		"delete": {func(h *harness, rule Rule) error { _, err := h.DeleteRule(rule.ID, 1); return err }, "rule deleted"},
		"disable": {func(h *harness, rule Rule) error {
			rule.Enabled = false
			_, _, err := h.SaveRule(rule, 1, "")
			return err
		}, "rule disabled"},
		"higher threshold": {func(h *harness, rule Rule) error {
			rule.Threshold = 99
			_, _, err := h.SaveRule(rule, 1, "")
			return err
		}, "rule changed"},
		"other condition": {func(h *harness, rule Rule) error {
			rule.Condition = "host_memory_high"
			_, _, err := h.SaveRule(rule, 1, "")
			return err
		}, "rule changed"},
	} {
		t.Run(name, func(t *testing.T) {
			h, cfg, rule := newRuleHarness(t)
			h.evaluate(t, hot)
			require.Len(t, h.deliverAll(t), 1)
			require.NoError(t, test.change(h, rule))
			view := h.Snapshot()
			assert.Empty(t, view.Active)
			require.Len(t, view.History, 1)
			assert.Equal(t, test.reason, view.History[0].CloseReason)
			assert.Equal(t, [][]string{{"closed custom-1"}}, h.deliverAll(t))
			h.evaluate(t, hot)
			assert.Empty(t, h.Snapshot().Active)
			assert.Empty(t, h.deliverAll(t))
			assert.Empty(t, readState(t, cfg).Active)
		})
	}
}

func TestRuleChangeKeepsAlertThatStillHolds(t *testing.T) {
	h, _, rule := newRuleHarness(t)
	h.evaluate(t, hot)
	id := h.Snapshot().Active[0].ID
	h.deliverAll(t)
	rule.Threshold, rule.Name = 80, "Warm host"
	_, _, err := h.SaveRule(rule, 1, "")
	require.NoError(t, err)
	h.evaluate(t, hot)
	view := h.Snapshot()
	require.Len(t, view.Active, 1)
	assert.Equal(t, id, view.Active[0].ID)
	assert.Equal(t, "Warm host", view.Active[0].RuleName)
	assert.Empty(t, h.deliverAll(t))
}

// A crash after the rules file and before the state file was written leaves an
// alert without a rule.
func TestAlertOfMissingRuleIsClosedAfterRestart(t *testing.T) {
	h, cfg, rule := newRuleHarness(t)
	h.evaluate(t, hot)
	h.deliverAll(t)
	state, err := os.ReadFile(cfg.StateFile)
	require.NoError(t, err)
	_, err = h.DeleteRule(rule.ID, 1)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cfg.StateFile, state, 0o600))

	h = newHarness(t, cfg, h.clock)
	h.evaluate(t, hot)
	assert.Equal(t, [][]string{{"closed custom-1"}}, h.deliverAll(t))
}

func TestMuteHoldsNotificationsBack(t *testing.T) {
	h, _, rule := newRuleHarness(t)
	_, mute, err := h.MuteRule(rule.ID, 10, 1, "alice")
	require.NoError(t, err)
	require.NotNil(t, mute)
	h.evaluate(t, hot)
	view := h.Snapshot()
	require.Len(t, view.Active, 1, "a muted rule still shows its alert")
	assert.NotNil(t, view.Rules[len(view.Rules)-1].MutedUntil)
	assert.Empty(t, h.deliverAll(t))

	// It recovers during the mute: nobody was told, so nothing is sent.
	h.evaluate(t, clusterState{})
	assert.Empty(t, h.deliverAll(t))

	// It is still active when the mute ends.
	h.evaluate(t, hot)
	h.clock.Advance(10 * time.Minute)
	h.evaluate(t, hot)
	assert.Equal(t, [][]string{{"fired custom-1"}}, h.deliverAll(t))
	h.evaluate(t, hot)
	assert.Empty(t, h.deliverAll(t))

	// The end of an alert that was sent is reported during a mute.
	_, _, err = h.MuteRule(rule.ID, 10, 2, "alice")
	require.NoError(t, err)
	h.evaluate(t, clusterState{})
	assert.Equal(t, [][]string{{"resolved custom-1"}}, h.deliverAll(t))
}

func TestMuteStopsRemindersOfBuiltInRule(t *testing.T) {
	h := newHarness(t, notifyConfig(t, webhookChannel("a"), webhookChannel("b")), nil)
	h.evaluate(t, clusterState{segmentsDown: []int32{1}})
	h.deliver()
	require.Len(t, h.fakes["a"].take(), 1)
	_, _, err := h.MuteRule("segment_down", MaxMuteMinutes, 0, "alice")
	require.NoError(t, err)
	h.clock.Advance(5 * time.Hour)
	h.evaluate(t, clusterState{segmentsDown: []int32{1}})
	h.deliver()
	assert.Empty(t, h.fakes["a"].take())
	previous, current, err := h.MuteRule("segment_down", 0, 1, "alice")
	require.NoError(t, err)
	assert.NotNil(t, previous)
	assert.Nil(t, current)
	h.evaluate(t, clusterState{segmentsDown: []int32{1}})
	h.clock.Advance(time.Minute)
	h.deliver()
	assert.Equal(t, [][]string{{"repeat segment_down"}}, h.fakes["a"].take())
}

func TestSaveRuleRefusesBadInput(t *testing.T) {
	h, cfg, _ := newRuleHarness(t)
	for name, change := range map[string]func(*Rule){
		"no name":          func(r *Rule) { r.Name = " " },
		"line break":       func(r *Rule) { r.Name = "a\nb" },
		"same name":        func(r *Rule) { r.Name = "hot HOST" },
		"condition":        func(r *Rule) { r.Condition = "nope" },
		"severity":         func(r *Rule) { r.Severity = "info" },
		"zero threshold":   func(r *Rule) { r.Threshold = 0 },
		"above 100":        func(r *Rule) { r.Threshold = 101 },
		"negative for":     func(r *Rule) { r.ForSeconds = -1 },
		"unknown channel":  func(r *Rule) { r.Channels = []string{"nope"} },
		"config file rule": func(r *Rule) { r.ID = "host_cpu_high" },
	} {
		rule := hotRule(50, "a")
		rule.Name = "Other"
		change(&rule)
		_, _, err := h.SaveRule(rule, 1, "")
		var invalid RuleError
		assert.ErrorAs(t, err, &invalid, name)
	}
	other := hotRule(50)
	other.Name = "Other"
	_, _, err := h.SaveRule(other, 0, "")
	assert.ErrorIs(t, err, ErrRuleConflict)
	other.ID = "custom-9"
	_, _, err = h.SaveRule(other, 1, "")
	assert.ErrorIs(t, err, ErrRuleNotFound)
	assert.EqualValues(t, 1, h.Snapshot().RulesVersion)

	info, err := os.Stat(rulesFile(cfg.StateFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestBrokenRulesFileIsKept(t *testing.T) {
	h, cfg, _ := newRuleHarness(t)
	h.evaluate(t, hot)
	h.deliverAll(t)
	path := rulesFile(cfg.StateFile)
	require.NoError(t, os.WriteFile(path, []byte("{broken"), 0o600))
	h = newHarness(t, cfg, h.clock)
	_, _, err := h.SaveRule(hotRule(50), 0, "")
	assert.ErrorIs(t, err, ErrRulesReadOnly)
	assert.NotEmpty(t, h.Snapshot().RulesReadOnly)
	h.evaluate(t, clusterState{})
	assert.Len(t, h.Snapshot().Active, 1, "a rule that is not evaluated says nothing about its alert")
	assert.Empty(t, h.deliverAll(t))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "{broken", string(data))
}

func TestRulesNeedStateFile(t *testing.T) {
	cfg := testAlertsConfig(t)
	cfg.StateFile = ""
	_, _, err := NewService(cfg, zap.NewNop().Sugar()).SaveRule(hotRule(50), 0, "")
	assert.ErrorIs(t, err, ErrRulesReadOnly)
}

func TestCustomMirrorRuleSkipsDownSegment(t *testing.T) {
	snapshot := Snapshot{Segments: []SegmentSample{
		{DBID: 2, Content: 0, Role: "p", Status: "u", Mode: "n"}, {DBID: 3, Content: 0, Role: "m", Status: "d", Mode: "n"},
		{DBID: 4, Content: 1, Role: "p", Status: "u", Mode: "n"}, {DBID: 5, Content: 1, Role: "m", Status: "u", Mode: "n"},
	}}
	findings := Rule{ID: "custom-1", Condition: "mirror_not_in_sync", Enabled: true}.findings(snapshot)
	require.Len(t, findings, 1)
	assert.Equal(t, "custom-1|mirror_not_in_sync:content=1", findings[0].Fingerprint)
}

func TestPreviewRule(t *testing.T) {
	h, _, _ := newRuleHarness(t)
	preview, err := h.PreviewRule("host_cpu_high", 90)
	require.NoError(t, err)
	assert.NotEmpty(t, preview.Unavailable, "nothing was evaluated yet")

	h.evaluate(t, clusterState{hotHosts: []string{"sdw1"}, diskPercent: map[string]uint64{"sdw1": 40, "sdw2": 70}})
	preview, err = h.PreviewRule("host_disk_high", 60)
	require.NoError(t, err)
	assert.Equal(t, 1, preview.Total)
	assert.InDelta(t, 70, preview.Highest.Value, 0.01)
	preview, err = h.PreviewRule("host_disk_high", 80)
	require.NoError(t, err)
	assert.Zero(t, preview.Total)
	assert.InDelta(t, 70, preview.Highest.Value, 0.01)

	preview, err = h.PreviewRule("connections_high", 80)
	require.NoError(t, err)
	assert.NotEmpty(t, preview.Unavailable)
	_, err = h.PreviewRule("nope", 80)
	assert.Error(t, err)

	// A probe with its own limit fires no matter how high the rule's limit is.
	h.last.Probes = []ProbeSample{
		{ID: "own", Status: "ok", Seconds: 5, SlowSeconds: 2},
		{ID: "high", Status: "ok", Seconds: 5, SlowSeconds: 8},
		{ID: "default", Status: "ok", Seconds: 6},
	}
	preview, err = h.PreviewRule("probe_slow", 10)
	require.NoError(t, err)
	require.Len(t, preview.Matches, 1)
	assert.Equal(t, "probe=own", preview.Matches[0].Target)
	_, err = h.PreviewRule("nope", 80)
	assert.Error(t, err)
}

func TestConditionUse(t *testing.T) {
	h, _, rule := newRuleHarness(t)
	_, used := h.ConditionUse("coordinator_unreachable")
	assert.True(t, used, "enabled by default in the config")
	h.cfg.CoordinatorUnreachable.Enabled = false
	_, used = h.ConditionUse("coordinator_unreachable")
	assert.False(t, used)
	rule.Condition, rule.ForSeconds = "coordinator_unreachable", 45
	_, _, err := h.SaveRule(rule, 1, "")
	require.NoError(t, err)
	longest, used := h.ConditionUse("coordinator_unreachable")
	assert.True(t, used)
	assert.Equal(t, 45*time.Second, longest)
}

func TestClosedEmailSaysWhy(t *testing.T) {
	at := time.Unix(1700000000, 0)
	msg := newMessage("prod", config.NotificationsConfig{}, []outboxEvent{{Type: eventClosed, Alert: Alert{
		RuleID: "custom-1", RuleName: "Hot host", Severity: "critical", Title: "Host sdw1 CPU 95%",
		FiredAt: at, ResolvedAt: &at, CloseReason: "rule deleted",
	}}})
	body := emailBody(msg)
	assert.Contains(t, body, "Rule: Hot host (custom-1)")
	assert.Contains(t, body, "rule deleted; the condition may still hold")
	assert.NotContains(t, body, "Resolved")
}

func TestThresholdChangeIsClosedAfterCrash(t *testing.T) {
	h, cfg, _ := newRuleHarness(t)
	h.evaluate(t, hot)
	require.Len(t, h.deliverAll(t), 1)
	// The rules were saved, the alert state was not.
	next := h.rules.clone()
	next.Rules[0].Threshold = 99
	require.NoError(t, utils.WriteJSONFile(h.rulesPath, next))
	h = newHarness(t, cfg, h.clock)
	h.evaluate(t, hot)
	assert.Equal(t, [][]string{{"closed custom-1"}}, h.deliverAll(t))
}

func TestHigherThresholdRestartsWaiting(t *testing.T) {
	h, _, rule := newRuleHarness(t)
	rule.Threshold, rule.ForSeconds = 80, 600
	_, rule, err := h.SaveRule(rule, 1, "")
	require.NoError(t, err)
	h.evaluate(t, hot)
	h.clock.Advance(9 * time.Minute)
	rule.Threshold = 94
	_, _, err = h.SaveRule(rule, 2, "")
	require.NoError(t, err)
	h.evaluate(t, hot)
	h.clock.Advance(2 * time.Minute)
	h.evaluate(t, hot)
	assert.Empty(t, h.Snapshot().Active)
}

func TestMuteTakesBackQueuedNotification(t *testing.T) {
	h, _, rule := newRuleHarness(t)
	h.evaluate(t, hot)
	_, _, err := h.MuteRule(rule.ID, 10, 1, "")
	require.NoError(t, err)
	assert.Empty(t, h.deliverAll(t))
	h.clock.Advance(10 * time.Minute)
	h.evaluate(t, hot)
	assert.Equal(t, [][]string{{"fired custom-1"}}, h.deliverAll(t))
}

func TestBrokenRulesFileKeepsMute(t *testing.T) {
	h, cfg, rule := newRuleHarness(t)
	_, _, err := h.MuteRule(rule.ID, 10, 1, "")
	require.NoError(t, err)
	h.evaluate(t, hot)
	require.NoError(t, os.WriteFile(h.rulesPath, []byte("{broken"), 0o600))
	h = newHarness(t, cfg, h.clock)
	h.evaluate(t, hot)
	assert.Empty(t, h.deliverAll(t))
}

func TestOutageReportedWaitsForEveryRule(t *testing.T) {
	cfg := notifyConfig(t, webhookChannel("a"))
	cfg.CoordinatorUnreachable.Enabled, cfg.CoordinatorUnreachable.For = true, 0
	h := newHarness(t, cfg, nil)
	rule := hotRule(0, "a")
	rule.Condition, rule.ForSeconds = "coordinator_unreachable", 60
	_, _, err := h.SaveRule(rule, 0, "")
	require.NoError(t, err)
	down := func() { require.NoError(t, h.Evaluate(Snapshot{Time: h.clock.Now(), CoordinatorError: "refused"})) }
	down()
	h.clock.Advance(30 * time.Second)
	h.deliver()
	assert.False(t, h.OutageReported())
	h.clock.Advance(31 * time.Second)
	down()
	h.clock.Advance(time.Minute)
	h.deliver()
	assert.True(t, h.OutageReported())
}
