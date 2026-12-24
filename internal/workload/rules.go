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
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/audit"
	"github.com/apache/cloudberry-command-center/internal/config"
)

// OwnApplicationNamePrefix marks connections opened by Command Center itself
// (collector, SQL editor, ...). Workload rules never act on them.
const OwnApplicationNamePrefix = config.ApplicationName

const (
	// maxAttempts and retryDelay: a failed action is tried again, for example
	// when the target resource group had no room.
	maxAttempts   = 3
	retryDelay    = 15 * time.Second
	actionTimeout = 10 * time.Second

	// maxPatternText is how much of a SQL text the query pattern looks at.
	maxPatternText = 8 << 10
	// maxHistoryText is how much of a SQL text the history keeps.
	maxHistoryText = 2000

	// targetMemory is how long a query that is gone is remembered, so that a
	// gap in the session list does not lead to a second action.
	targetMemory = 10 * time.Minute
)

// SkippedError is the result of an action that was not done, because the
// session or query is not the one that the rule matched, or is protected.
type SkippedError string

func (e SkippedError) Error() string { return string(e) }

// RuleSession is one client session, with its top-level query when Active.
type RuleSession struct {
	SessID       int64
	SSID         int32
	CCNT         int32
	BackendStart time.Time
	QueryStart   time.Time
	// ListedStart is the start of the query in pg_stat_activity.
	ListedStart     time.Time
	IdleSince       time.Time
	User            string
	Database        string
	ResourceGroup   string
	ApplicationName string
	// Superuser is true when User is a superuser role.
	Superuser bool
	State     string
	QueryText string
	// Active is true while a query runs or waits in a queue.
	Active bool
	// Values has the known value of each condition. An unknown value is not in
	// it, and never matches.
	Values map[string]float64
}

// target identifies what a rule can act on: the query of an active session, or
// the present idle time of a session. Session IDs start again after a database
// restart, so the start of the backend is part of it.
func (s *RuleSession) target() string {
	session := fmt.Sprintf("%d-%d", s.SessID, s.BackendStart.Unix())
	switch {
	case !s.Active:
		return fmt.Sprintf("%s/idle-%d", session, s.IdleSince.UnixMicro())
	case s.CCNT > 0:
		return fmt.Sprintf("%s/%d", session, s.CCNT)
	default:
		return s.waitingTarget()
	}
}

// waitingTarget is the target of a query that has no command number yet,
// because it waits for its resource group.
func (s *RuleSession) waitingTarget() string {
	return fmt.Sprintf("%d-%d/start-%d", s.SessID, s.BackendStart.Unix(), s.ListedStart.UnixMicro())
}

type RuleSnapshot struct {
	Time     time.Time
	Sessions []RuleSession
}

// RuleConditionValue is a condition that held, with the value that was seen.
type RuleConditionValue struct {
	Type      string  `json:"type"`
	Value     float64 `json:"value"`
	Threshold float64 `json:"threshold"`
}

type RuleMatch struct {
	Rule    config.WorkloadRuleConfig
	Session RuleSession
	Values  []RuleConditionValue
}

type RuleEvent struct {
	ID            string               `json:"id"`
	Time          time.Time            `json:"time"`
	RuleID        string               `json:"ruleId"`
	RuleName      string               `json:"ruleName"`
	Conditions    []RuleConditionValue `json:"conditions"`
	SessID        int64                `json:"sessId,omitempty"`
	SSID          int32                `json:"ssid,omitempty"`
	CCNT          int32                `json:"ccnt,omitempty"`
	User          string               `json:"user,omitempty"`
	Database      string               `json:"database,omitempty"`
	ResourceGroup string               `json:"resourceGroup,omitempty"`
	QueryText     string               `json:"queryText,omitempty"`
	Action        string               `json:"action"`
	// TargetResourceGroup is set for a move.
	TargetResourceGroup string `json:"targetResourceGroup,omitempty"`
	DryRun              bool   `json:"dryRun"`
	// Result is dry_run, logged, success, skipped or error.
	Result string `json:"result"`
	Error  string `json:"error,omitempty"`
}

// UnmarshalJSON also reads events of older versions, which had one condition.
func (e *RuleEvent) UnmarshalJSON(data []byte) error {
	type plain RuleEvent
	stored := struct {
		*plain
		Condition string  `json:"condition"`
		Value     float64 `json:"value"`
		Threshold float64 `json:"threshold"`
	}{plain: (*plain)(e)}
	if err := json.Unmarshal(data, &stored); err != nil {
		return err
	}
	if len(e.Conditions) == 0 && stored.Condition != "" {
		e.Conditions = []RuleConditionValue{{Type: stored.Condition, Value: stored.Value, Threshold: stored.Threshold}}
	}
	return nil
}

type RuleSummary struct {
	Total   int `json:"total"`
	Enabled int `json:"enabled"`
	DryRun  int `json:"dryRun"`
	Enforce int `json:"enforce"`
	Events  int `json:"events"`
	Errors  int `json:"errors"`
}

// RuleCheck describes the last evaluation.
type RuleCheck struct {
	Time       time.Time `json:"time"`
	DurationMs int64     `json:"durationMs"`
	Sessions   int       `json:"sessions"`
	// Deferred counts actions that wait for the next evaluation because of
	// max_actions_per_cycle.
	Deferred int    `json:"deferred"`
	Error    string `json:"error,omitempty"`
}

type RuleStateView struct {
	GeneratedAt               time.Time `json:"generatedAt"`
	Enabled                   bool      `json:"enabled"`
	EvaluationIntervalSeconds float64   `json:"evaluationIntervalSeconds"`
	MaxActionsPerCycle        int       `json:"maxActionsPerCycle"`
	// Version is the version of the rules that were made in the UI.
	Version int64 `json:"version"`
	// ReadOnlyReason says why no rule can be edited.
	ReadOnlyReason string      `json:"readOnlyReason,omitempty"`
	LastCheck      *RuleCheck  `json:"lastCheck,omitempty"`
	Rules          []RuleView  `json:"rules"`
	History        []RuleEvent `json:"history"`
	Summary        RuleSummary `json:"summary"`
}

// RuleActionExecutor does what an enforcing rule asks for. It has to check that
// the session still runs what the rule matched, and returns a SkippedError when
// it does not.
type RuleActionExecutor interface {
	Act(ctx context.Context, match RuleMatch) error
}

type RuleGatherer func(context.Context) (RuleSnapshot, error)

// activeRule is a rule with its compiled query pattern.
type activeRule struct {
	config.WorkloadRuleConfig
	pattern *regexp.Regexp
}

// targetState is what the rules already did to one query or idle session.
type targetState struct {
	// Done is true after an action.
	Done bool `json:"done,omitempty"`
	// Attempts counts per rule. A rule that reached maxAttempts gave up, but
	// the other rules can still act.
	Attempts map[string]int `json:"attempts,omitempty"`
	LastTry  time.Time      `json:"lastTry,omitzero"`
	Recorded []string       `json:"recorded,omitempty"`
	LastSeen time.Time      `json:"lastSeen"`
}

type RuleService struct {
	mu        sync.Mutex
	cfg       config.WorkloadRulesConfig
	logger    *zap.SugaredLogger
	audit     *audit.Logger
	gather    RuleGatherer
	set       ruleSet
	rulesPath string
	rulesErr  error
	rules     []activeRule
	pending   map[string]time.Time
	// patterns remembers, per rule and target, whether the query pattern
	// matched: the text of a query does not change.
	patterns  map[string]bool
	lastTime  time.Time
	targets   map[string]*targetState
	history   []RuleEvent
	nextID    uint64
	lastCheck *RuleCheck
	now       func() time.Time
}

type workloadRulesState struct {
	Version int                     `json:"version"`
	Targets map[string]*targetState `json:"targets,omitempty"`
	History []RuleEvent             `json:"history"`
	NextID  uint64                  `json:"nextId"`
}

func NewRuleService(cfg config.WorkloadRulesConfig, logger *zap.SugaredLogger) *RuleService {
	if logger == nil {
		logger = zap.NewNop().Sugar()
	}
	service := &RuleService{
		cfg:       cfg,
		logger:    logger,
		rulesPath: rulesFile(cfg.StateFile),
		pending:   make(map[string]time.Time),
		targets:   make(map[string]*targetState),
		history:   make([]RuleEvent, 0),
		now:       time.Now,
	}
	if err := service.load(); err != nil {
		logger.Warnf("workload rules: could not load state file %s: %v", cfg.StateFile, err)
	}
	service.set, service.rulesErr = loadRuleSet(service.rulesPath, cfg.Rules)
	if service.rulesErr != nil {
		logger.Errorf("workload rules: the rules made in the UI are off, because %s could not be read: %v", service.rulesPath, service.rulesErr)
	}
	service.compileLocked()
	return service
}

// SetAuditLogger makes the service record every enforced action, including
// failures, in the admin audit log.
func (s *RuleService) SetAuditLogger(logger *audit.Logger) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audit = logger
}

// compileLocked puts the rules in the order in which they are evaluated: those
// of the config file come first.
func (s *RuleService) compileLocked() {
	s.patterns = nil
	previous := s.rules
	rules := slices.Clone(s.cfg.Rules)
	for _, view := range s.set.Rules {
		rules = append(rules, view.config())
	}
	s.rules = make([]activeRule, 0, len(rules))
	for _, rule := range rules {
		compiled, err := compileRule(rule)
		if err != nil {
			s.logger.Errorf("workload rule %s is off: %v", rule.ID, err)
			continue
		}
		s.rules = append(s.rules, compiled)
	}
	// The time in "for" starts again for a rule that is not the same any more.
	maps.DeleteFunc(s.pending, func(key string, _ time.Time) bool {
		id, _, _ := strings.Cut(key, "|")
		same := func(rule activeRule) bool { return rule.ID == id }
		before, after := slices.IndexFunc(previous, same), slices.IndexFunc(s.rules, same)
		return before < 0 || after < 0 || !reflect.DeepEqual(previous[before].WorkloadRuleConfig, s.rules[after].WorkloadRuleConfig)
	})
}

func compileRule(rule config.WorkloadRuleConfig) (activeRule, error) {
	compiled := activeRule{WorkloadRuleConfig: rule}
	if rule.QueryPattern != "" {
		pattern, err := config.CompileQueryPattern(rule.QueryPattern)
		if err != nil {
			return activeRule{}, err
		}
		compiled.pattern = pattern
	}
	return compiled, nil
}

func (s *RuleService) load() error {
	if s.cfg.StateFile == "" {
		return nil
	}
	data, err := os.ReadFile(s.cfg.StateFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var state workloadRulesState
	if err := json.Unmarshal(data, &state); err != nil {
		return err
	}
	for key, target := range state.Targets {
		if target != nil {
			s.targets[key] = target
		}
	}
	s.history = append(s.history, state.History...)
	s.nextID = state.NextID
	return nil
}

func (s *RuleService) saveLocked() error {
	if s.cfg.StateFile == "" {
		return nil
	}
	return writeJSONFile(s.cfg.StateFile, workloadRulesState{
		Version: 2, Targets: s.targets, History: s.history, NextID: s.nextID,
	})
}

func writeJSONFile(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// CreateTemp uses mode 0600.
	tmp, err := os.CreateTemp(dir, ".workload-rules-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func (s *RuleService) StateView() RuleStateView {
	s.mu.Lock()
	defer s.mu.Unlock()
	history := slices.Clone(s.history)
	slices.Reverse(history)
	views := s.ruleViewsLocked()
	summary := RuleSummary{Total: len(views), Events: len(history)}
	for _, rule := range views {
		if rule.Enabled {
			summary.Enabled++
			if rule.Enforce {
				summary.Enforce++
			} else {
				summary.DryRun++
			}
		}
	}
	for _, event := range history {
		if event.Result == "error" {
			summary.Errors++
		}
	}
	return RuleStateView{
		GeneratedAt:               s.now(),
		Enabled:                   s.cfg.Enabled,
		EvaluationIntervalSeconds: s.cfg.EvaluationInterval.Seconds(),
		MaxActionsPerCycle:        s.cfg.MaxActionsPerCycle,
		Version:                   s.set.Version,
		ReadOnlyReason:            s.readOnlyReasonLocked(),
		LastCheck:                 s.lastCheck,
		Rules:                     views,
		History:                   history,
		Summary:                   summary,
	}
}

func isIdleState(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "idle", "idle in transaction", "idle in transaction (aborted)":
		return true
	default:
		return false
	}
}

// inScope checks everything that says which sessions a rule is for, but not the
// query pattern, which costs more than the rest.
func (rule *activeRule) inScope(session *RuleSession) bool {
	idle := rule.HasCondition(config.RuleConditionIdle)
	switch {
	case idle && (session.Active || !isIdleState(session.State)),
		idle && rule.ExcludeIdleInTransaction && !strings.EqualFold(strings.TrimSpace(session.State), "idle"),
		!idle && !session.Active,
		rule.Role != "" && session.User != rule.Role,
		rule.Database != "" && session.Database != rule.Database,
		rule.ResourceGroup != "" && session.ResourceGroup != rule.ResourceGroup,
		rule.ApplicationName != "" && session.ApplicationName != rule.ApplicationName:
		return false
	}
	return true
}

func (rule *activeRule) patternMatches(session *RuleSession) bool {
	return rule.pattern == nil || rule.pattern.MatchString(cutText(session.QueryText, maxPatternText))
}

// protected reports whether the rule must leave the session alone.
func (rule *activeRule) protected(session *RuleSession) bool {
	return session.Superuser && !rule.IncludeSuperusers
}

func isOwnSession(applicationName string) bool {
	return strings.HasPrefix(applicationName, OwnApplicationNamePrefix)
}

// values returns the value of every condition. ok is false when one of them
// does not hold or is unknown.
func (rule *activeRule) values(session *RuleSession) (values []RuleConditionValue, ok bool) {
	values = make([]RuleConditionValue, 0, len(rule.Conditions))
	for _, condition := range rule.Conditions {
		value, known := session.Values[condition.Type]
		if !known || value < condition.Threshold {
			return nil, false
		}
		values = append(values, RuleConditionValue{Type: condition.Type, Value: value, Threshold: condition.Threshold})
	}
	return values, true
}

// match checks everything but the query pattern.
func (rule *activeRule) match(session *RuleSession) ([]RuleConditionValue, bool) {
	if !rule.inScope(session) || rule.protected(session) {
		return nil, false
	}
	return rule.values(session)
}

func cutText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

// Evaluate checks every session against the rules, from the first rule to the
// last. Rules that only record do so once per query and stop nothing. The first
// enforcing rule that holds acts, and a query gets at most one action.
func (s *RuleService) Evaluate(ctx context.Context, snapshot RuleSnapshot, executor RuleActionExecutor) error {
	now := snapshot.Time
	if now.IsZero() {
		now = s.now()
	}
	s.mu.Lock()
	records, plans := s.decideLocked(snapshot, now)
	version := s.set.Version
	changed := len(records) > 0
	for _, match := range records {
		result := "dry_run"
		if match.Rule.Action == config.RuleActionLog {
			result = "logged"
		}
		s.addEventLocked(match, now, result, "")
	}
	s.mu.Unlock()

	deferred, tried := 0, 0
	for _, match := range plans {
		s.mu.Lock()
		target := s.targets[match.Session.target()]
		if now.Sub(target.LastTry) < retryDelay {
			s.mu.Unlock()
			continue
		}
		// After a change of the rules, the next evaluation decides again.
		if tried >= s.cfg.MaxActionsPerCycle || s.set.Version != version || ctx.Err() != nil {
			deferred++
			s.mu.Unlock()
			continue
		}
		tried++
		if target.Attempts == nil {
			target.Attempts = make(map[string]int)
		}
		target.Attempts[match.Rule.ID]++
		target.LastTry = now
		s.mu.Unlock()

		result, detail := s.act(ctx, match, executor)

		s.mu.Lock()
		target.Done = result == "success"
		if result == "skipped" {
			target.Attempts[match.Rule.ID] = maxAttempts
		}
		event := s.addEventLocked(match, s.now(), result, detail)
		s.mu.Unlock()
		s.recordAudit(match, event)
		changed = true
	}
	if deferred > 0 {
		s.logger.Warnf("workload rules: %d actions wait for the next evaluation (max_actions_per_cycle is %d)", deferred, s.cfg.MaxActionsPerCycle)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastCheck = &RuleCheck{Time: now, DurationMs: s.now().Sub(now).Milliseconds(), Sessions: len(snapshot.Sessions), Deferred: deferred}
	if !changed {
		return nil
	}
	return s.saveLocked()
}

// decideLocked returns the matches to record and those to act on.
func (s *RuleService) decideLocked(snapshot RuleSnapshot, now time.Time) (records, plans []RuleMatch) {
	// After a gap nobody knows whether a condition held all the time.
	if now.Sub(s.lastTime) > 3*max(s.cfg.EvaluationInterval, 15*time.Second) {
		clear(s.pending)
	}
	s.lastTime = now
	pending := make(map[string]time.Time, len(s.pending))
	patterns := make(map[string]bool, len(s.patterns))
	sessions := slices.Clone(snapshot.Sessions)
	slices.SortFunc(sessions, func(a, b RuleSession) int { return cmp.Compare(a.SessID, b.SessID) })
	for i := range sessions {
		session := &sessions[i]
		if isOwnSession(session.ApplicationName) {
			continue
		}
		key := session.target()
		if session.CCNT > 0 {
			// The query may have been seen while it waited.
			if waiting := session.waitingTarget(); s.targets[waiting] != nil && s.targets[key] == nil {
				s.targets[key] = s.targets[waiting]
				delete(s.targets, waiting)
			}
		}
		if target := s.targets[key]; target != nil {
			target.LastSeen = now
		}
		claimed := false
		for r := range s.rules {
			rule := &s.rules[r]
			if !rule.Enabled {
				continue
			}
			values, ok := rule.match(session)
			if !ok {
				continue
			}
			pendingKey := rule.ID + "|" + key
			if rule.pattern != nil {
				matched, known := s.patterns[pendingKey]
				if !known {
					matched = rule.patternMatches(session)
				}
				patterns[pendingKey] = matched
				if !matched {
					continue
				}
			}
			since, waiting := s.pending[pendingKey]
			if !waiting && session.CCNT > 0 {
				since, waiting = s.pending[rule.ID+"|"+session.waitingTarget()]
			}
			if !waiting {
				since = now
			}
			pending[pendingKey] = since
			if now.Sub(since) < rule.For {
				continue
			}
			target := s.targets[key]
			if target == nil {
				target = &targetState{LastSeen: now}
				s.targets[key] = target
			}
			match := RuleMatch{Rule: rule.WorkloadRuleConfig, Session: *session, Values: values}
			switch {
			case !rule.Enforce:
				if !slices.Contains(target.Recorded, rule.ID) {
					target.Recorded = append(target.Recorded, rule.ID)
					records = append(records, match)
				}
			case !claimed && !target.Done && target.Attempts[rule.ID] < maxAttempts:
				claimed = true
				plans = append(plans, match)
			}
		}
	}
	s.pending, s.patterns = pending, patterns
	for key, target := range s.targets {
		if now.Sub(target.LastSeen) > targetMemory {
			delete(s.targets, key)
		}
	}
	return records, plans
}

func (s *RuleService) act(ctx context.Context, match RuleMatch, executor RuleActionExecutor) (result, detail string) {
	if executor == nil {
		return "error", "action executor is not configured"
	}
	ctx, cancel := context.WithTimeout(ctx, actionTimeout)
	defer cancel()
	err := executor.Act(ctx, match)
	var skipped SkippedError
	switch {
	case err == nil:
		return "success", ""
	case errors.As(err, &skipped):
		return "skipped", err.Error()
	default:
		s.logger.Warnf("workload rule %s action %s failed: %v", match.Rule.ID, match.Rule.Action, err)
		return "error", err.Error()
	}
}

func (s *RuleService) addEventLocked(match RuleMatch, at time.Time, result, detail string) RuleEvent {
	s.nextID++
	event := RuleEvent{
		ID: fmt.Sprintf("workload-%06d", s.nextID), Time: at,
		RuleID: match.Rule.ID, RuleName: match.Rule.Name, Conditions: match.Values,
		SessID: match.Session.SessID, User: match.Session.User, Database: match.Session.Database,
		ResourceGroup: match.Session.ResourceGroup,
		Action:        match.Rule.Action, TargetResourceGroup: match.Rule.TargetResourceGroup,
		DryRun: result == "dry_run", Result: result, Error: detail,
	}
	if match.Session.Active {
		event.SSID, event.CCNT = match.Session.SSID, match.Session.CCNT
		event.QueryText = cutText(match.Session.QueryText, maxHistoryText)
	}
	s.history = trimHistory(append(s.history, event), s.cfg.HistoryLimit)
	return event
}

// trimHistory keeps the newest events. Events that only record have their own
// limit, so that a busy dry run does not push out what rules really did.
func trimHistory(history []RuleEvent, limit int) []RuleEvent {
	if limit <= 0 || len(history) <= limit {
		return history
	}
	acted, recorded := 0, 0
	kept := make([]RuleEvent, 0, len(history))
	for _, event := range slices.Backward(history) {
		count := &acted
		if event.Result == "dry_run" || event.Result == "logged" {
			count = &recorded
		}
		if *count < limit {
			*count++
			kept = append(kept, event)
		}
	}
	slices.Reverse(kept)
	return kept
}

func (s *RuleService) recordAudit(match RuleMatch, event RuleEvent) {
	s.mu.Lock()
	logger := s.audit
	s.mu.Unlock()
	if logger == nil {
		return
	}
	outcome := "success"
	if event.Result != "success" {
		outcome = "failure"
	}
	entry := audit.Entry{
		Time:    event.Time,
		User:    "workload-rule:" + match.Rule.ID,
		Role:    "system",
		Action:  "workload_rule." + match.Rule.Action,
		Target:  ruleActionTarget(match),
		Outcome: outcome,
	}
	if event.Error != "" {
		entry.Target += " error=" + event.Error
	}
	if err := logger.Append(entry); err != nil {
		s.logger.Warnf("workload rule %s: audit log append failed: %v", match.Rule.ID, err)
	}
}

func ruleActionTarget(match RuleMatch) string {
	session := match.Session
	target := fmt.Sprintf("sess_id=%d", session.SessID)
	if session.Active {
		target = fmt.Sprintf("ssid=%d ccnt=%d", session.SSID, session.CCNT)
	}
	if match.Rule.TargetResourceGroup != "" {
		target += " resource_group=" + match.Rule.TargetResourceGroup
	}
	return fmt.Sprintf("%s user=%s database=%s", target, session.User, session.Database)
}

// Run evaluates the rules until ctx ends. gather is also used by TestRule.
func (s *RuleService) Run(ctx context.Context, gather RuleGatherer, executor RuleActionExecutor) {
	s.mu.Lock()
	s.gather = gather
	s.mu.Unlock()
	if !s.cfg.Enabled {
		return
	}
	interval := s.cfg.EvaluationInterval
	if interval <= 0 {
		interval = 15 * time.Second
	}
	wait := time.NewTimer(interval + 2*time.Second)
	defer wait.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wait.C:
		}
		if s.hasEnabledRule() {
			s.runOnce(ctx, gather, executor)
		}
		wait.Reset(interval)
	}
}

func (s *RuleService) hasEnabledRule() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.rules, func(rule activeRule) bool { return rule.Enabled })
}

func (s *RuleService) runOnce(ctx context.Context, gather RuleGatherer, executor RuleActionExecutor) {
	evalCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	snapshot, err := gather(evalCtx)
	if err != nil {
		s.logger.Warnf("workload rules snapshot collection failed: %v", err)
		s.mu.Lock()
		s.lastCheck = &RuleCheck{Time: s.now(), Error: "the sessions could not be read, so no rule was checked; see the server log"}
		s.mu.Unlock()
		return
	}
	if err := s.Evaluate(ctx, snapshot, executor); err != nil {
		s.logger.Warnf("workload rules: could not save the state: %v", err)
	}
}
