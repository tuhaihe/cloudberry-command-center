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

package workload

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/apache/cloudberry-command-center/internal/audit"
	"github.com/apache/cloudberry-command-center/internal/config"
)

var testStart = time.Unix(1700000000, 0)

// fakeExecutor records "rule/session" and answers with err.
type fakeExecutor struct {
	acts []string
	err  error
}

func (f *fakeExecutor) Act(_ context.Context, match RuleMatch) error {
	f.acts = append(f.acts, fmt.Sprintf("%s/%d", match.Rule.ID, match.Session.SessID))
	return f.err
}

func testService(t *testing.T, rules ...config.WorkloadRuleConfig) *RuleService {
	t.Helper()
	cfg := config.DefaultWorkloadRulesConfig()
	cfg.StateFile = filepath.Join(t.TempDir(), "state.json")
	cfg.Rules = rules
	require.NoError(t, cfg.NormalizeAndValidate())
	return NewRuleService(cfg, nil)
}

// restart returns a service that reads what service wrote.
func restart(service *RuleService) *RuleService {
	return NewRuleService(service.cfg, nil)
}

// longQuery is a rule in the form that was there before rules could have
// several conditions.
func longQuery(id string, enforce bool) config.WorkloadRuleConfig {
	return config.WorkloadRuleConfig{
		ID: id, Enabled: true, Condition: "query_duration_seconds", Threshold: 60,
		Action: "terminate_query", Role: "etl", Enforce: enforce,
	}
}

func runningQuery(sessID int64, values map[string]float64) RuleSession {
	return RuleSession{
		SessID: sessID, SSID: int32(sessID), CCNT: 5, User: "etl", Database: "dw", State: "active", Active: true,
		BackendStart: testStart.Add(-time.Hour), QueryStart: testStart, QueryText: "SELECT 1 FROM big", Values: values,
	}
}

func idleSession(sessID int64, seconds float64) RuleSession {
	return RuleSession{
		SessID: sessID, SSID: int32(sessID), User: "etl", Database: "dw", State: "idle",
		BackendStart: testStart.Add(-time.Hour), IdleSince: testStart,
		Values: map[string]float64{config.RuleConditionIdle: seconds},
	}
}

func long(sessID int64) RuleSession {
	return runningQuery(sessID, map[string]float64{config.RuleConditionDuration: 90})
}

func evaluate(t *testing.T, service *RuleService, executor RuleActionExecutor, after time.Duration, sessions ...RuleSession) {
	t.Helper()
	require.NoError(t, service.Evaluate(context.Background(), RuleSnapshot{Time: testStart.Add(after), Sessions: sessions}, executor))
}

// events returns "rule result session", oldest first.
func events(service *RuleService) []string {
	result := []string{}
	for _, event := range service.history {
		result = append(result, fmt.Sprintf("%s %s %d", event.RuleID, event.Result, event.SessID))
	}
	return result
}

func TestRuleMatch(t *testing.T) {
	duration := config.WorkloadRuleCondition{Type: config.RuleConditionDuration, Threshold: 60}
	cpu := config.WorkloadRuleCondition{Type: config.RuleConditionCPU, Threshold: 100}
	idle := config.WorkloadRuleCondition{Type: config.RuleConditionIdle, Threshold: 60}
	busy := runningQuery(1, map[string]float64{config.RuleConditionDuration: 60, config.RuleConditionCPU: 100})
	busy.ResourceGroup, busy.ApplicationName = "rg", "loader"
	for _, tc := range []struct {
		name    string
		rule    config.WorkloadRuleConfig
		session func(*RuleSession)
		want    bool
	}{
		{name: "all conditions hold", rule: config.WorkloadRuleConfig{Conditions: []config.WorkloadRuleCondition{duration, cpu}}, want: true},
		{
			name: "one is below", rule: config.WorkloadRuleConfig{Conditions: []config.WorkloadRuleCondition{duration, cpu}},
			session: func(s *RuleSession) { s.Values = map[string]float64{duration.Type: 60, cpu.Type: 99} },
		},
		{
			name: "one is unknown", rule: config.WorkloadRuleConfig{Conditions: []config.WorkloadRuleCondition{duration, cpu}},
			session: func(s *RuleSession) { s.Values = map[string]float64{duration.Type: 60} },
		},
		{name: "all filters", rule: config.WorkloadRuleConfig{
			Conditions: []config.WorkloadRuleCondition{duration},
			Role:       "etl", Database: "dw", ResourceGroup: "rg", ApplicationName: "loader", QueryPattern: `from\s+BIG\b`,
		}, want: true},
		{name: "other role", rule: config.WorkloadRuleConfig{Conditions: []config.WorkloadRuleCondition{duration}, Role: "bob"}},
		{name: "other database", rule: config.WorkloadRuleConfig{Conditions: []config.WorkloadRuleCondition{duration}, Database: "x"}},
		{name: "other group", rule: config.WorkloadRuleConfig{Conditions: []config.WorkloadRuleCondition{duration}, ResourceGroup: "x"}},
		{name: "other application", rule: config.WorkloadRuleConfig{Conditions: []config.WorkloadRuleCondition{duration}, ApplicationName: "x"}},
		{name: "other text", rule: config.WorkloadRuleConfig{Conditions: []config.WorkloadRuleCondition{duration}, QueryPattern: "delete"}},
		{
			name: "superuser", rule: config.WorkloadRuleConfig{Conditions: []config.WorkloadRuleCondition{duration}},
			session: func(s *RuleSession) { s.Superuser = true },
		},
		{
			name: "superuser included", rule: config.WorkloadRuleConfig{Conditions: []config.WorkloadRuleCondition{duration}, IncludeSuperusers: true},
			session: func(s *RuleSession) { s.Superuser = true }, want: true,
		},
		{
			name: "query rule on an idle session", rule: config.WorkloadRuleConfig{Conditions: []config.WorkloadRuleCondition{duration}},
			session: func(s *RuleSession) { s.Active = false },
		},
		{name: "idle rule on a running query", rule: config.WorkloadRuleConfig{Conditions: []config.WorkloadRuleCondition{idle}}},
		{
			name: "idle in transaction", rule: config.WorkloadRuleConfig{Conditions: []config.WorkloadRuleCondition{idle}},
			session: func(s *RuleSession) { *s = idleSession(1, 61); s.State = "idle in transaction" }, want: true,
		},
		{
			name:    "idle in transaction excluded",
			rule:    config.WorkloadRuleConfig{Conditions: []config.WorkloadRuleCondition{idle}, ExcludeIdleInTransaction: true},
			session: func(s *RuleSession) { *s = idleSession(1, 61); s.State = "idle in transaction" },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rule, err := compileRule(tc.rule)
			require.NoError(t, err)
			session := busy
			if tc.session != nil {
				tc.session(&session)
			}
			_, ok := rule.match(&session)
			assert.Equal(t, tc.want, ok && rule.patternMatches(&session))
		})
	}
}

func TestDryRunWaitsForTheTimeAndRecordsOnce(t *testing.T) {
	rule := longQuery("long", false)
	rule.For = 30 * time.Second
	service := testService(t, rule)
	evaluate(t, service, nil, 0, long(1))
	evaluate(t, service, nil, 15*time.Second, long(1))
	assert.Empty(t, events(service))
	evaluate(t, service, nil, 30*time.Second, long(1))
	evaluate(t, service, nil, 45*time.Second, long(1))
	assert.Equal(t, []string{"long dry_run 1"}, events(service))

	// A restart does not lead to a second record.
	service = restart(service)
	evaluate(t, service, nil, 60*time.Second, long(1))
	evaluate(t, service, nil, 90*time.Second, long(1))
	assert.Equal(t, []string{"long dry_run 1"}, events(service))
}

func TestWaitingStartsAgainAfterAGap(t *testing.T) {
	rule := longQuery("long", false)
	rule.For = 30 * time.Second
	service := testService(t, rule)
	evaluate(t, service, nil, 0, long(1))
	evaluate(t, service, nil, 5*time.Minute, long(1))
	assert.Empty(t, events(service), "nobody saw the query during the gap")
}

func TestFirstEnforcingRuleActsOnce(t *testing.T) {
	waiting := longQuery("waiting", true)
	waiting.For = time.Hour
	service := testService(t, longQuery("watch", false), waiting, longQuery("first", true), longQuery("second", true))
	executor := &fakeExecutor{}
	evaluate(t, service, executor, 0, long(1), long(2))
	evaluate(t, service, executor, 15*time.Second, long(1), long(2))
	assert.Equal(t, []string{"first/1", "first/2"}, executor.acts)
	assert.Equal(t, []string{"watch dry_run 1", "watch dry_run 2", "first success 1", "first success 2"}, events(service))

	// Neither a restart nor a short gap leads to a second action.
	service = restart(service)
	evaluate(t, service, executor, 30*time.Second)
	evaluate(t, service, executor, 45*time.Second, long(1))
	assert.Len(t, executor.acts, 2)

	next := long(1)
	next.CCNT = 6
	evaluate(t, service, executor, time.Minute, next)
	assert.Equal(t, "first/1", executor.acts[len(executor.acts)-1], "the next query of the session is another target")
	assert.Len(t, executor.acts, 3)
}

func TestFailedActionIsRetriedAFewTimes(t *testing.T) {
	service := testService(t, longQuery("cancel", true), longQuery("next", true))
	executor := &fakeExecutor{err: errors.New("boom")}
	evaluate(t, service, executor, 0, long(1))
	evaluate(t, service, executor, 5*time.Second, long(1))
	assert.Len(t, executor.acts, 1, "too early for the second attempt")
	for i := 1; i < 9; i++ {
		evaluate(t, service, executor, time.Duration(i)*retryDelay, long(1))
	}
	assert.Equal(t, []string{"cancel/1", "cancel/1", "cancel/1", "next/1", "next/1", "next/1"}, executor.acts)
}

func TestSkippedActionIsNotRetried(t *testing.T) {
	service := testService(t, longQuery("cancel", true), longQuery("next", true))
	executor := &fakeExecutor{err: SkippedError("the query has already ended")}
	evaluate(t, service, executor, 0, long(1))
	executor.err = nil
	evaluate(t, service, executor, time.Minute, long(1))
	assert.Equal(t, []string{"cancel/1", "next/1"}, executor.acts, "another rule can still act")
	assert.Equal(t, []string{"cancel skipped 1", "next success 1"}, events(service))
	assert.Equal(t, "the query has already ended", service.history[0].Error)
}

func TestAttemptsCountPerRule(t *testing.T) {
	first := longQuery("first", true)
	first.Condition, first.Threshold = config.RuleConditionMemory, 1
	service := testService(t, first, longQuery("second", true))
	executor := &fakeExecutor{err: errors.New("boom")}
	big := long(1)
	big.Values = map[string]float64{config.RuleConditionDuration: 90, config.RuleConditionMemory: 5}
	evaluate(t, service, executor, 0, big)
	evaluate(t, service, executor, retryDelay, big)
	for i := 2; i < 7; i++ {
		evaluate(t, service, executor, time.Duration(i)*retryDelay, long(1))
	}
	assert.Equal(t, []string{"first/1", "first/1", "second/1", "second/1", "second/1"}, executor.acts)
}

func TestQueryKeepsItsStateWhenItStopsWaiting(t *testing.T) {
	waiting := long(1)
	waiting.CCNT, waiting.ListedStart = 0, testStart
	running := long(1)
	running.ListedStart = testStart
	rule := longQuery("later", false)
	rule.For = 20 * time.Second
	service := testService(t, longQuery("now", false), rule)
	evaluate(t, service, nil, 0, waiting)
	evaluate(t, service, nil, 15*time.Second, running)
	evaluate(t, service, nil, 30*time.Second, running)
	assert.Equal(t, []string{"now dry_run 1", "later dry_run 1"}, events(service))
}

func TestChangedRuleWaitsAgain(t *testing.T) {
	service := testService(t)
	view := ruleView("a")
	view.ForSeconds = 30
	_, saved, err := service.SaveRule(view, 0, "admin")
	require.NoError(t, err)
	evaluate(t, service, nil, 0, long(1))
	saved.Conditions = []config.WorkloadRuleCondition{{Type: config.RuleConditionDuration, Threshold: 80}}
	_, _, err = service.SaveRule(saved, 1, "admin")
	require.NoError(t, err)
	_, _, err = service.SaveRule(ruleView("b"), 2, "admin") // changes nothing for "a"
	require.NoError(t, err)
	evaluate(t, service, nil, 20*time.Second, long(1))
	evaluate(t, service, nil, 40*time.Second, long(1))
	assert.Equal(t, []string{"custom-2 dry_run 1"}, events(service))
	evaluate(t, service, nil, 50*time.Second, long(1))
	assert.Equal(t, []string{"custom-2 dry_run 1", "custom-1 dry_run 1"}, events(service))
}

func TestActionLimitPerCycle(t *testing.T) {
	service := testService(t, longQuery("cancel", true))
	service.cfg.MaxActionsPerCycle = 2
	executor := &fakeExecutor{}
	evaluate(t, service, executor, 0, long(1), long(2), long(3))
	assert.Equal(t, []string{"cancel/1", "cancel/2"}, executor.acts)
	assert.Equal(t, 1, service.StateView().LastCheck.Deferred)
	evaluate(t, service, executor, 15*time.Second, long(1), long(2), long(3))
	assert.Equal(t, []string{"cancel/1", "cancel/2", "cancel/3"}, executor.acts)
}

func TestOwnSessionsAreNeverTouched(t *testing.T) {
	rule := longQuery("all", true)
	rule.IncludeSuperusers = true
	service := testService(t, rule)
	own := long(1)
	own.ApplicationName = "cloudberry-command-center-sql-editor"
	executor := &fakeExecutor{}
	evaluate(t, service, executor, 0, own)
	assert.Empty(t, executor.acts)
}

func TestEachIdleTimeIsATarget(t *testing.T) {
	service := testService(t, config.WorkloadRuleConfig{
		ID: "idle", Enabled: true, Condition: "idle_seconds", Threshold: 60, Action: "log", Enforce: true,
	})
	first := idleSession(1, 61)
	evaluate(t, service, nil, 0, first)
	evaluate(t, service, nil, 15*time.Second, first)
	second := first
	second.IdleSince = testStart.Add(time.Minute)
	evaluate(t, service, nil, 2*time.Minute, second)
	assert.Equal(t, []string{"idle logged 1", "idle logged 1"}, events(service))
	assert.Zero(t, service.history[0].CCNT)
}

func TestActionsAreAudited(t *testing.T) {
	service := testService(t, longQuery("cancel", true), longQuery("watch", false))
	logger := audit.NewLogger(filepath.Join(t.TempDir(), "audit.jsonl"), 10)
	service.SetAuditLogger(logger)
	evaluate(t, service, &fakeExecutor{err: errors.New("boom")}, 0, long(42))
	entries := logger.List(10)
	require.Len(t, entries, 1)
	assert.Equal(t, "workload-rule:cancel", entries[0].User)
	assert.Equal(t, "workload_rule.terminate_query", entries[0].Action)
	assert.Equal(t, "failure", entries[0].Outcome)
	assert.Equal(t, "ssid=42 ccnt=5 user=etl database=dw error=boom", entries[0].Target)
}

func TestOldStateFileIsRead(t *testing.T) {
	service := testService(t)
	require.NoError(t, os.WriteFile(service.cfg.StateFile, []byte(`{"version":1,"active":{"x":true},"nextId":7,"history":[
		{"id":"workload-000007","ruleId":"long","ruleName":"Long","condition":"query_duration_seconds","value":90,"threshold":60,
		 "ssid":4,"ccnt":2,"action":"terminate_query","dryRun":true,"result":"dry_run"}]}`), 0o600))
	view := restart(service).StateView()
	require.Len(t, view.History, 1)
	assert.Equal(t, []RuleConditionValue{{Type: "query_duration_seconds", Value: 90, Threshold: 60}}, view.History[0].Conditions)
	assert.EqualValues(t, 4, view.History[0].SSID)
}

func TestHistoryKeepsActionsApartFromDryRuns(t *testing.T) {
	history := []RuleEvent{{ID: "old", Result: "success"}, {Result: "dry_run"}, {Result: "dry_run"}, {ID: "new", Result: "dry_run"}}
	trimmed := trimHistory(history, 1)
	require.Len(t, trimmed, 2)
	assert.Equal(t, "old", trimmed[0].ID)
	assert.Equal(t, "new", trimmed[1].ID)
}

func ruleView(name string) RuleView {
	return RuleView{
		Name: name, Enabled: true, Role: "etl", Action: "terminate_query",
		Conditions: []config.WorkloadRuleCondition{{Type: config.RuleConditionDuration, Threshold: 60}},
	}
}

func names(service *RuleService) []string {
	result := []string{}
	for _, rule := range service.StateView().Rules {
		result = append(result, rule.Source+":"+rule.Name)
	}
	return result
}

func TestRulesOfTheUI(t *testing.T) {
	service := testService(t, longQuery("from-file", false))

	enforced := ruleView("a")
	enforced.Enforce = true
	_, _, err := service.SaveRule(enforced, 0, "admin")
	require.ErrorAs(t, err, new(RuleError), "a new rule must not act")

	previous, a, err := service.SaveRule(ruleView("a"), 0, "admin")
	require.NoError(t, err)
	assert.Nil(t, previous)
	assert.Equal(t, "admin", a.UpdatedBy)
	_, b, err := service.SaveRule(ruleView("b"), 1, "admin")
	require.NoError(t, err)

	_, _, err = service.SaveRule(ruleView("c"), 1, "admin")
	require.ErrorIs(t, err, ErrRuleConflict)
	_, _, err = service.SaveRule(ruleView("B"), 2, "admin")
	require.ErrorContains(t, err, "has this name")

	enforced.ID = a.ID
	previous, _, err = service.SaveRule(enforced, 2, "other")
	require.NoError(t, err)
	assert.False(t, previous.Enforce)

	old, err := service.ReorderRules([]string{b.ID, a.ID}, 3)
	require.NoError(t, err)
	assert.Equal(t, []string{a.ID, b.ID}, old)
	_, err = service.ReorderRules([]string{b.ID, b.ID}, 4)
	require.ErrorAs(t, err, new(RuleError))

	service = restart(service)
	assert.Equal(t, []string{"file:from-file", "ui:b", "ui:a"}, names(service), "the config file comes first")
	executor := &fakeExecutor{}
	evaluate(t, service, executor, 0, long(1))
	assert.Equal(t, []string{a.ID + "/1"}, executor.acts)

	_, err = service.DeleteRule("from-file", 4)
	require.ErrorIs(t, err, ErrRuleNotFound, "rules of the config file are read only")
	_, err = service.DeleteRule(b.ID, 4)
	require.NoError(t, err)
	_, c, err := service.SaveRule(ruleView("c"), 5, "admin")
	require.NoError(t, err)
	assert.NotEqual(t, b.ID, c.ID, "an id is never used again, the history refers to it")
}

func TestImportAddsDryRunsOrNothing(t *testing.T) {
	service := testService(t)
	enforced := ruleView("a")
	enforced.Enforce = true
	added, err := service.ImportRules([]RuleView{enforced, ruleView("a")}, 0, "admin")
	require.NoError(t, err)
	require.Len(t, added, 2)
	assert.False(t, added[0].Enforce)
	assert.Equal(t, []string{"ui:a", "ui:a (2)"}, names(service))

	longName := ruleView(strings.Repeat("é", 200))
	_, err = service.ImportRules([]RuleView{longName, longName}, 1, "admin")
	require.NoError(t, err)
	assert.Empty(t, restart(service).StateView().ReadOnlyReason, "the file must be readable after a restart")

	bad := ruleView("bad")
	bad.Action = "explode"
	_, err = service.ImportRules([]RuleView{ruleView("c"), bad}, 2, "admin")
	require.ErrorContains(t, err, `rule 2 ("bad")`)
	assert.Len(t, names(service), 4)
}

func TestRulesAreReadOnlyWhenTheFileIsBroken(t *testing.T) {
	service := testService(t)
	require.NoError(t, os.WriteFile(service.rulesPath, []byte(`{"version":3,"rules":[{"id":"custom-1","name":"x"}]}`), 0o600))
	service = restart(service)
	_, _, err := service.SaveRule(ruleView("a"), service.StateView().Version, "admin")
	require.ErrorIs(t, err, ErrRulesReadOnly)
	assert.NotEmpty(t, service.StateView().ReadOnlyReason)
	data, err := os.ReadFile(service.rulesPath)
	require.NoError(t, err)
	assert.Contains(t, string(data), "custom-1", "the file must stay for the repair")
}

func TestChangedPatternIsCheckedAgain(t *testing.T) {
	service := testService(t)
	rule := ruleView("a")
	rule.QueryPattern = "nothing"
	_, saved, err := service.SaveRule(rule, 0, "admin")
	require.NoError(t, err)
	evaluate(t, service, nil, 0, long(1))
	saved.QueryPattern = `FROM\s+big`
	_, _, err = service.SaveRule(saved, 1, "admin")
	require.NoError(t, err)
	evaluate(t, service, nil, 15*time.Second, long(1))
	assert.Equal(t, []string{saved.ID + " dry_run 1"}, events(service))
}

func TestPreview(t *testing.T) {
	service := testService(t)
	view := ruleView("")
	view.Conditions = append(view.Conditions, config.WorkloadRuleCondition{Type: config.RuleConditionCPU, Threshold: 10})
	_, err := service.TestRule(context.Background(), view)
	require.Error(t, err, "no session list yet")

	both := map[string]float64{config.RuleConditionDuration: 90, config.RuleConditionCPU: 20}
	super := runningQuery(3, both)
	super.Superuser = true
	other := runningQuery(4, both)
	other.User = "bob"
	unseen := RuleSession{SessID: 5, State: "active"}
	service.gather = func(context.Context) (RuleSnapshot, error) {
		return RuleSnapshot{Time: testStart, Sessions: []RuleSession{runningQuery(1, both), long(2), super, other, unseen}}, nil
	}
	preview, err := service.TestRule(context.Background(), view)
	require.NoError(t, err)
	assert.Equal(t, 2, preview.InScope)
	assert.Equal(t, 1, preview.Protected)
	assert.Equal(t, 1, preview.Unseen)
	assert.Equal(t, map[string]int{config.RuleConditionCPU: 1}, preview.Unknown)
	require.Equal(t, 1, preview.Total)
	assert.EqualValues(t, 1, preview.Matches[0].SessID)
	assert.Empty(t, events(service))
}

func TestFailedCheckIsShown(t *testing.T) {
	service := testService(t, longQuery("long", true))
	executor := &fakeExecutor{}
	service.runOnce(context.Background(), func(context.Context) (RuleSnapshot, error) {
		return RuleSnapshot{}, errors.New("host db1 is down")
	}, executor)
	check := service.StateView().LastCheck
	require.NotNil(t, check)
	assert.NotEmpty(t, check.Error)
	assert.NotContains(t, check.Error, "db1")
	assert.Empty(t, executor.acts)
}

func TestLongTextIsCut(t *testing.T) {
	assert.Equal(t, "a", cutText("aé", 2))
	data, err := json.Marshal(cutText("aé", 3))
	require.NoError(t, err)
	assert.Equal(t, `"aé"`, string(data))
}

// BenchmarkEvaluate has 500 sessions with 8 kB of SQL text and ten rules. The
// first evaluation is the expensive one.
func BenchmarkEvaluate(b *testing.B) {
	cfg := config.DefaultWorkloadRulesConfig()
	for i := range 10 {
		rule := longQuery(fmt.Sprintf("r%d", i), false)
		rule.QueryPattern = `insert\s+into\s+(\w+\.)?target_table\b`
		cfg.Rules = append(cfg.Rules, rule)
	}
	if err := cfg.NormalizeAndValidate(); err != nil {
		b.Fatal(err)
	}
	service := NewRuleService(cfg, nil)
	text := make([]byte, maxPatternText)
	for i := range text {
		text[i] = "insert "[i%7]
	}
	sessions := make([]RuleSession, 500)
	for i := range sessions {
		sessions[i] = long(int64(i + 1))
		sessions[i].QueryText = string(text)
	}
	for b.Loop() {
		service.patterns = nil
		_ = service.Evaluate(context.Background(), RuleSnapshot{Time: testStart, Sessions: sessions}, nil)
	}
}
