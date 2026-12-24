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
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/audit"
	"github.com/apache/cloudberry-command-center/internal/config"
)

type RuleSession struct {
	SessID          int64
	TmID            int64
	SSID            int32
	CCNT            int32
	User            string
	Database        string
	ResourceGroup   string
	ApplicationName string
	// Superuser is true when User is a superuser role.
	Superuser       bool
	State           string
	QueryText       string
	DurationSeconds float64
	IdleSeconds     float64
	SpillBytes      int64
	Active          bool
}

type RuleSnapshot struct {
	Time     time.Time
	Sessions []RuleSession
}

type RuleMatch struct {
	Rule          config.WorkloadRuleConfig
	Fingerprint   string
	SessID        int64
	TmID          int64
	SSID          int32
	CCNT          int32
	User          string
	Database      string
	ResourceGroup string
	QueryText     string
	Value         float64
	Unit          string
}

type RuleView struct {
	ID                  string  `json:"id"`
	Name                string  `json:"name"`
	Enabled             bool    `json:"enabled"`
	Condition           string  `json:"condition"`
	Threshold           float64 `json:"threshold"`
	ThresholdUnit       string  `json:"thresholdUnit"`
	ForSeconds          float64 `json:"forSeconds"`
	Role                string  `json:"role,omitempty"`
	Database            string  `json:"database,omitempty"`
	ResourceGroup       string  `json:"resourceGroup,omitempty"`
	Action              string  `json:"action"`
	TargetResourceGroup string  `json:"targetResourceGroup,omitempty"`
	Enforce             bool    `json:"enforce"`
	IncludeSuperusers   bool    `json:"includeSuperusers"`
	Mode                string  `json:"mode"`
}

type RuleEvent struct {
	ID            string    `json:"id"`
	Time          time.Time `json:"time"`
	RuleID        string    `json:"ruleId"`
	RuleName      string    `json:"ruleName"`
	Condition     string    `json:"condition"`
	Value         float64   `json:"value"`
	Threshold     float64   `json:"threshold"`
	Unit          string    `json:"unit"`
	SessID        int64     `json:"sessId,omitempty"`
	TmID          int64     `json:"tmId,omitempty"`
	SSID          int32     `json:"ssid,omitempty"`
	CCNT          int32     `json:"ccnt,omitempty"`
	User          string    `json:"user,omitempty"`
	Database      string    `json:"database,omitempty"`
	ResourceGroup string    `json:"resourceGroup,omitempty"`
	QueryText     string    `json:"queryText,omitempty"`
	Action        string    `json:"action"`
	DryRun        bool      `json:"dryRun"`
	Result        string    `json:"result"`
	Error         string    `json:"error,omitempty"`
}

type RuleSummary struct {
	Total   int `json:"total"`
	Enabled int `json:"enabled"`
	DryRun  int `json:"dryRun"`
	Enforce int `json:"enforce"`
	Events  int `json:"events"`
	Errors  int `json:"errors"`
}

type RuleStateView struct {
	GeneratedAt               time.Time   `json:"generatedAt"`
	Enabled                   bool        `json:"enabled"`
	EvaluationIntervalSeconds float64     `json:"evaluationIntervalSeconds"`
	StateFile                 string      `json:"stateFile"`
	Rules                     []RuleView  `json:"rules"`
	History                   []RuleEvent `json:"history"`
	Summary                   RuleSummary `json:"summary"`
}

type RuleActionExecutor interface {
	TerminateQuery(ctx context.Context, ssid, ccnt int32) error
	TerminateSession(ctx context.Context, sessID, tmID int64) error
	MoveQueryToResourceGroup(ctx context.Context, ssid, ccnt int32, resourceGroup string) error
}

type RuleService struct {
	mu      sync.Mutex
	cfg     config.WorkloadRulesConfig
	logger  *zap.SugaredLogger
	audit   *audit.Logger
	pending map[string]time.Time
	fired   map[string]bool
	history []RuleEvent
	nextID  uint64
}

type workloadRulesState struct {
	Version int                  `json:"version"`
	Pending map[string]time.Time `json:"pending,omitempty"`
	Fired   map[string]bool      `json:"fired,omitempty"`
	History []RuleEvent          `json:"history"`
	NextID  uint64               `json:"nextId"`
}

func NewRuleService(cfg config.WorkloadRulesConfig, logger *zap.SugaredLogger) *RuleService {
	if logger == nil {
		logger = zap.NewNop().Sugar()
	}
	service := &RuleService{
		cfg:     cfg,
		logger:  logger,
		pending: make(map[string]time.Time),
		fired:   make(map[string]bool),
		history: make([]RuleEvent, 0),
	}
	if err := service.load(); err != nil {
		logger.Warnf("workload rules: could not load state file %s: %v", cfg.StateFile, err)
	}
	return service
}

// SetAuditLogger makes the service record every enforced action, including
// failures, in the admin audit log.
func (s *RuleService) SetAuditLogger(logger *audit.Logger) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audit = logger
}

// NeedsSuperuserInfo reports whether any enabled rule must skip superuser
// sessions, so the caller has to resolve RuleSession.Superuser.
func (s *RuleService) NeedsSuperuserInfo() bool {
	return NeedsSuperuserInfo(s.cfg)
}

// NeedsSuperuserInfo reports whether any enabled rule in cfg must skip
// superuser sessions.
func NeedsSuperuserInfo(cfg config.WorkloadRulesConfig) bool {
	if !cfg.Enabled {
		return false
	}
	for _, rule := range cfg.Rules {
		if rule.Enabled && !rule.IncludeSuperusers {
			return true
		}
	}
	return false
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
	for key, since := range state.Pending {
		s.pending[key] = since
	}
	for key, fired := range state.Fired {
		s.fired[key] = fired
	}
	s.history = append(s.history, state.History...)
	s.nextID = state.NextID
	return nil
}

func (s *RuleService) saveLocked() error {
	if s.cfg.StateFile == "" {
		return nil
	}
	state := workloadRulesState{
		Version: 1,
		Pending: s.pending,
		Fired:   s.fired,
		History: append([]RuleEvent{}, s.history...),
		NextID:  s.nextID,
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.cfg.StateFile)
	if err = os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".workload-rules-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, s.cfg.StateFile)
}

func ruleConditionUnit(condition string) string {
	switch condition {
	case "idle_seconds", "query_duration_seconds":
		return "seconds"
	case "query_spill_bytes":
		return "bytes"
	default:
		return ""
	}
}

func (s *RuleService) RuleViews() []RuleView {
	views := make([]RuleView, 0, len(s.cfg.Rules))
	for _, rule := range s.cfg.Rules {
		mode := "dry-run"
		if rule.Enforce {
			mode = "enforce"
		}
		views = append(views, RuleView{
			ID: rule.ID, Name: rule.Name, Enabled: rule.Enabled,
			Condition: rule.Condition, Threshold: rule.Threshold,
			ThresholdUnit: ruleConditionUnit(rule.Condition), ForSeconds: rule.For.Seconds(),
			Role: rule.Role, Database: rule.Database, ResourceGroup: rule.ResourceGroup,
			Action: rule.Action, TargetResourceGroup: rule.TargetResourceGroup,
			Enforce: rule.Enforce, IncludeSuperusers: rule.IncludeSuperusers, Mode: mode,
		})
	}
	return views
}

func (s *RuleService) StateView() RuleStateView {
	s.mu.Lock()
	defer s.mu.Unlock()
	history := append([]RuleEvent{}, s.history...)
	summary := RuleSummary{Total: len(s.cfg.Rules), Events: len(history)}
	for _, rule := range s.cfg.Rules {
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
		GeneratedAt:               time.Now(),
		Enabled:                   s.cfg.Enabled,
		EvaluationIntervalSeconds: s.cfg.EvaluationInterval.Seconds(),
		StateFile:                 s.cfg.StateFile,
		Rules:                     s.RuleViews(),
		History:                   history,
		Summary:                   summary,
	}
}

func evaluateRuleSnapshot(snapshot RuleSnapshot, cfg config.WorkloadRulesConfig) []RuleMatch {
	matches := make([]RuleMatch, 0)
	seen := make(map[string]struct{})
	for _, rule := range cfg.Rules {
		if !rule.Enabled {
			continue
		}
		unit := ruleConditionUnit(rule.Condition)
		for _, session := range snapshot.Sessions {
			// Never act on Command Center itself, including its SQL editor.
			if strings.HasPrefix(session.ApplicationName, config.OwnApplicationName) {
				continue
			}
			if session.Superuser && !rule.IncludeSuperusers {
				continue
			}
			if rule.Role != "" && session.User != rule.Role {
				continue
			}
			if rule.Database != "" && session.Database != rule.Database {
				continue
			}
			if rule.ResourceGroup != "" && session.ResourceGroup != rule.ResourceGroup {
				continue
			}
			var value float64
			var fingerprint string
			switch rule.Condition {
			case "idle_seconds":
				lowerState := strings.ToLower(strings.TrimSpace(session.State))
				if lowerState != "idle" && lowerState != "idle in transaction" && lowerState != "idle in transaction (aborted)" {
					continue
				}
				value = session.IdleSeconds
				fingerprint = fmt.Sprintf("%s:session=%d", rule.ID, session.SessID)
			case "query_duration_seconds":
				if !session.Active {
					continue
				}
				value = session.DurationSeconds
				fingerprint = fmt.Sprintf("%s:query=%d/%d", rule.ID, session.SSID, session.CCNT)
			case "query_spill_bytes":
				if !session.Active {
					continue
				}
				value = float64(session.SpillBytes)
				fingerprint = fmt.Sprintf("%s:query=%d/%d", rule.ID, session.SSID, session.CCNT)
			default:
				continue
			}
			if value < rule.Threshold {
				continue
			}
			if _, duplicate := seen[fingerprint]; duplicate {
				continue
			}
			seen[fingerprint] = struct{}{}
			matches = append(matches, RuleMatch{
				Rule: rule, Fingerprint: fingerprint, SessID: session.SessID, TmID: session.TmID,
				SSID: session.SSID, CCNT: session.CCNT, User: session.User, Database: session.Database,
				ResourceGroup: session.ResourceGroup, QueryText: session.QueryText,
				Value: value, Unit: unit,
			})
		}
	}
	return matches
}

func (s *RuleService) Evaluate(ctx context.Context, snapshot RuleSnapshot, executor RuleActionExecutor) error {
	now := snapshot.Time
	if now.IsZero() {
		now = time.Now()
	}
	matches := evaluateRuleSnapshot(snapshot, s.cfg)
	matchKeys := make(map[string]struct{}, len(matches))
	for _, match := range matches {
		matchKeys[match.Fingerprint] = struct{}{}
	}

	plans := make([]RuleMatch, 0)
	s.mu.Lock()
	for _, match := range matches {
		if s.fired[match.Fingerprint] {
			continue
		}
		since, pending := s.pending[match.Fingerprint]
		if !pending {
			since = now
			s.pending[match.Fingerprint] = since
		}
		if now.Sub(since) < match.Rule.For {
			continue
		}
		s.fired[match.Fingerprint] = true
		delete(s.pending, match.Fingerprint)
		plans = append(plans, match)
	}
	for fingerprint := range s.pending {
		if _, present := matchKeys[fingerprint]; !present {
			delete(s.pending, fingerprint)
		}
	}
	for fingerprint := range s.fired {
		if _, present := matchKeys[fingerprint]; !present {
			delete(s.fired, fingerprint)
		}
	}
	s.mu.Unlock()

	for _, match := range plans {
		event := RuleEvent{
			Time: now, RuleID: match.Rule.ID, RuleName: match.Rule.Name,
			Condition: match.Rule.Condition, Value: match.Value, Threshold: match.Rule.Threshold,
			Unit: match.Unit, SessID: match.SessID, TmID: match.TmID, SSID: match.SSID,
			CCNT: match.CCNT, User: match.User, Database: match.Database,
			ResourceGroup: match.ResourceGroup, QueryText: match.QueryText,
			Action: match.Rule.Action, DryRun: !match.Rule.Enforce,
		}
		s.mu.Lock()
		s.nextID++
		event.ID = fmt.Sprintf("workload-%06d", s.nextID)
		s.mu.Unlock()

		if !match.Rule.Enforce {
			event.Result = "dry_run"
		} else if executor == nil {
			event.Result = "error"
			event.Error = "action executor is not configured"
		} else {
			actionCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			err := executeRuleAction(actionCtx, executor, match)
			cancel()
			if err != nil {
				event.Result = "error"
				event.Error = err.Error()
				s.logger.Warnf("workload rule %s action %s failed: %v", match.Rule.ID, match.Rule.Action, err)
			} else {
				event.Result = "success"
			}
		}
		if match.Rule.Enforce {
			s.recordAudit(match, event)
		}
		s.mu.Lock()
		s.history = append(s.history, event)
		if s.cfg.HistoryLimit > 0 && len(s.history) > s.cfg.HistoryLimit {
			s.history = append([]RuleEvent{}, s.history[len(s.history)-s.cfg.HistoryLimit:]...)
		}
		s.mu.Unlock()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked()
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
	var target string
	switch match.Rule.Action {
	case "terminate_session":
		target = fmt.Sprintf("sess_id=%d tm_id=%d", match.SessID, match.TmID)
	case "move_resource_group":
		target = fmt.Sprintf("ssid=%d ccnt=%d resource_group=%s", match.SSID, match.CCNT, match.Rule.TargetResourceGroup)
	default:
		target = fmt.Sprintf("ssid=%d ccnt=%d", match.SSID, match.CCNT)
	}
	return fmt.Sprintf("%s user=%s database=%s", target, match.User, match.Database)
}

func executeRuleAction(ctx context.Context, executor RuleActionExecutor, match RuleMatch) error {
	switch match.Rule.Action {
	case "terminate_query":
		return executor.TerminateQuery(ctx, match.SSID, match.CCNT)
	case "terminate_session":
		return executor.TerminateSession(ctx, match.SessID, match.TmID)
	case "move_resource_group":
		return executor.MoveQueryToResourceGroup(ctx, match.SSID, match.CCNT, match.Rule.TargetResourceGroup)
	default:
		return fmt.Errorf("unknown workload rule action %q", match.Rule.Action)
	}
}

func (s *RuleService) Run(ctx context.Context, gather func(context.Context) (RuleSnapshot, error), executor RuleActionExecutor) {
	if !s.cfg.Enabled {
		return
	}
	hasRule := false
	for _, rule := range s.cfg.Rules {
		if rule.Enabled {
			hasRule = true
			break
		}
	}
	if !hasRule {
		return
	}
	interval := s.cfg.EvaluationInterval
	if interval <= 0 {
		interval = 15 * time.Second
	}
	firstWait := time.NewTimer(interval + 2*time.Second)
	select {
	case <-ctx.Done():
		firstWait.Stop()
		return
	case <-firstWait.C:
	}
	for {
		evalCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		snapshot, err := gather(evalCtx)
		cancel()
		if err != nil {
			s.logger.Warnf("workload rules snapshot collection failed: %v", err)
		} else if err := s.Evaluate(ctx, snapshot, executor); err != nil {
			s.logger.Warnf("workload rules evaluation failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}
