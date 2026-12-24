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
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/utils"
)

var ErrAlertNotFound = errors.New("alert not found")

// stateFlushInterval bounds how stale the persisted LastSeenAt/Value fields
// of active alerts can get when no alert fires or resolves.
const stateFlushInterval = 5 * time.Minute

type Service struct {
	mu      sync.Mutex
	cfg     config.AlertsConfig
	logger  *zap.SugaredLogger
	active  map[string]*Alert
	history []Alert
	pending map[string]time.Time
	// clearing holds, per active alert, when its condition was first seen
	// absent. The alert resolves once that lasts cfg.ResolveFor.
	clearing map[string]time.Time
	nextID   uint64
	// dirty is set when the alert lifecycle changed (fire, resolve, ack) and
	// the state file must be rewritten. touched is set when only live fields
	// (LastSeenAt, Value, ...) changed; those are flushed at most once per
	// stateFlushInterval.
	dirty     bool
	touched   bool
	lastSaved time.Time

	// now is the clock for notifications; tests replace it.
	now       func() time.Time
	clusterID string
	// channels is set once by ConfigureNotifications, before Run.
	channels []*channel
	notify   notifyState

	// rules are the rules created in the UI, stored in rulesPath. rulesErr is
	// set when that file could not be read; it is then never overwritten.
	rules     ruleSet
	rulesPath string
	rulesErr  error
	// last is the snapshot of the latest evaluation.
	last *Snapshot
}

// persistedState is the alert state file. Pending timers are not persisted:
// downtime must not count toward a rule's For duration. The field is still
// read so old files decode, but its content is dropped.
type persistedState struct {
	Version int                  `json:"version"`
	Active  []Alert              `json:"active"`
	History []Alert              `json:"history"`
	Pending map[string]time.Time `json:"pending,omitempty"`
	NextID  uint64               `json:"nextId"`
	// The notification fields are absent in files of older versions: alerts
	// from such a file count as unknown to every channel and stay silent.
	notifyState
}

func NewService(cfg config.AlertsConfig, logger *zap.SugaredLogger) *Service {
	if logger == nil {
		logger = zap.NewNop().Sugar()
	}
	s := &Service{
		cfg:      cfg,
		logger:   logger,
		active:   make(map[string]*Alert),
		history:  make([]Alert, 0),
		pending:  make(map[string]time.Time),
		clearing: make(map[string]time.Time),
		now:      time.Now,
	}
	s.notify.init()
	if err := s.load(); err != nil {
		s.logger.Warnf("alerts: could not load state file %s: %v", cfg.StateFile, err)
	}
	s.rulesPath = rulesFile(cfg.StateFile)
	if s.rules, s.rulesErr = loadRules(s.rulesPath); s.rulesErr != nil {
		s.logger.Errorf("alerts: the rules created in the UI are not active, could not load %s: %v", s.rulesPath, s.rulesErr)
	}
	return s
}

func (s *Service) load() error {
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
	var state persistedState
	if err := json.Unmarshal(data, &state); err != nil {
		return err
	}
	for i := range state.Active {
		alert := state.Active[i]
		s.active[alert.Fingerprint] = &alert
	}
	s.history = append(s.history, state.History...)
	// state.Pending is dropped on purpose: a condition must be seen again
	// for the full For duration after a restart.
	s.nextID = state.NextID
	s.notify = state.notifyState
	s.notify.init()
	return nil
}

func (s *Service) saveLocked() error {
	if s.cfg.StateFile == "" {
		return nil
	}
	state := persistedState{
		Version: 1,
		Active:  make([]Alert, 0, len(s.active)),
		History: append([]Alert{}, s.history...),
		NextID:  s.nextID,

		notifyState: s.notify,
	}
	for _, alert := range s.active {
		state.Active = append(state.Active, *alert)
	}
	sortAlerts(state.Active)
	return utils.WriteJSONFile(s.cfg.StateFile, state)
}

func (s *Service) Evaluate(snapshot Snapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := snapshot.Time
	if now.IsZero() {
		now = time.Now()
	}
	s.last = &snapshot
	s.closeOrphansLocked()
	findings := EvaluateSnapshot(snapshot, s.cfg)
	for _, rule := range s.rules.Rules {
		findings = append(findings, rule.findings(snapshot)...)
	}
	byFingerprint := make(map[string]Finding, len(findings))
	ordered := make([]string, 0, len(findings))
	for _, finding := range findings {
		if _, exists := byFingerprint[finding.Fingerprint]; !exists {
			ordered = append(ordered, finding.Fingerprint)
		}
		byFingerprint[finding.Fingerprint] = finding
	}

	for _, fingerprint := range ordered {
		finding := byFingerprint[fingerprint]
		if higher := higherFingerprint(fingerprint); higher != "" && s.active[higher] != nil {
			// The alert of the stricter rule covers this one.
			delete(s.pending, fingerprint)
			continue
		}
		if existing, ok := s.active[fingerprint]; ok {
			delete(s.clearing, fingerprint)
			escalated := existing.Severity != "critical" && finding.Severity == "critical"
			if existing.Severity != finding.Severity {
				s.dirty = true
			}
			s.touched = true
			existing.apply(finding, now)
			if escalated {
				s.notifyActiveLocked(existing, eventEscalated)
			}
			continue
		}
		since, pending := s.pending[fingerprint]
		if !pending {
			since = now
			s.pending[fingerprint] = since
		}
		if !hasElapsed(since, now, finding.For) {
			continue
		}
		if existing := s.active[lowerFingerprint(fingerprint)]; existing != nil {
			// The condition got worse: the active alert moves to the stricter
			// rule instead of resolving next to a new one. Whoever acknowledged
			// the milder condition has not seen this one.
			s.moveLocked(existing, finding, now)
			existing.AcknowledgedAt, existing.AcknowledgedBy = nil, ""
			s.notifyActiveLocked(existing, eventEscalated)
			continue
		}

		s.nextID++
		alert := &Alert{ID: fmt.Sprintf("alert-%06d", s.nextID), StartedAt: since, FiredAt: now}
		alert.apply(finding, now)
		s.active[fingerprint] = alert
		delete(s.pending, fingerprint)
		s.notifyActiveLocked(alert, eventFired)
		s.dirty = true
	}

	for fingerprint, alert := range s.active {
		if _, present := byFingerprint[fingerprint]; present {
			continue
		}
		if snapshot.unknown(fingerprint, s.cfg, alert.LastSeenAt, now) {
			continue
		}
		if s.rulesErr != nil && isCustomRule(fingerprint) {
			// Its rule was not evaluated.
			continue
		}
		clearSince, clearing := s.clearing[fingerprint]
		if !clearing {
			clearSince = now
			s.clearing[fingerprint] = clearSince
		}
		if !hasElapsed(clearSince, now, s.cfg.ResolveFor) {
			continue
		}
		if lower, stillPresent := byFingerprint[lowerFingerprint(fingerprint)]; stillPresent {
			// Better, but not over: back to the milder rule. A resolved
			// notification would be wrong here.
			s.moveLocked(alert, lower, now)
			continue
		}
		s.endLocked(alert, now, "")
	}
	for fingerprint := range s.clearing {
		if _, active := s.active[fingerprint]; !active {
			delete(s.clearing, fingerprint)
		}
	}
	for fingerprint := range s.pending {
		if _, present := byFingerprint[fingerprint]; !present && !snapshot.unknown(fingerprint, s.cfg, time.Time{}, now) {
			delete(s.pending, fingerprint)
		}
	}
	s.releaseHeldLocked()
	s.queueRepeatsLocked()
	s.trimHistoryLocked()
	return s.maybeSaveLocked(now)
}

// endLocked moves an active alert to the history. closeReason is empty when the
// condition went away.
func (s *Service) endLocked(alert *Alert, now time.Time, closeReason string) {
	alert.ResolvedAt = &now
	alert.CloseReason = closeReason
	alert.HeldEvent = ""
	s.history = append(s.history, *alert)
	s.notifyEndedLocked(alert)
	delete(s.active, alert.Fingerprint)
	delete(s.pending, alert.Fingerprint)
	delete(s.clearing, alert.Fingerprint)
	s.dirty = true
}

// apply copies the current state of the condition into the alert.
func (a *Alert) apply(finding Finding, now time.Time) {
	a.RuleID = finding.RuleID
	a.RuleName = cmp.Or(finding.RuleName, ruleCatalog[finding.RuleID].Name)
	a.Severity = finding.Severity
	a.Fingerprint = finding.Fingerprint
	a.Title = finding.Title
	a.Detail = finding.Detail
	a.QueryText = finding.QueryText
	a.Target = finding.Target
	a.Value = finding.Value
	a.Threshold = finding.Threshold
	a.Unit = finding.Unit
	a.LastSeenAt = now
}

// moveLocked turns an active alert into the alert of a related rule. It keeps
// its id and history.
func (s *Service) moveLocked(alert *Alert, finding Finding, now time.Time) {
	for _, fingerprint := range []string{alert.Fingerprint, finding.Fingerprint} {
		delete(s.active, fingerprint)
		delete(s.pending, fingerprint)
		delete(s.clearing, fingerprint)
	}
	alert.apply(finding, now)
	s.active[alert.Fingerprint] = alert
	s.dirty = true
}

// maybeSaveLocked writes the state file when the alert lifecycle changed, or
// when only live fields changed and the last write is older than
// stateFlushInterval.
func (s *Service) maybeSaveLocked(now time.Time) error {
	if !s.dirty && (!s.touched || now.Sub(s.lastSaved) < stateFlushInterval) {
		return nil
	}
	if err := s.saveLocked(); err != nil {
		return err
	}
	s.dirty = false
	s.touched = false
	s.lastSaved = now
	return nil
}

func (s *Service) trimHistoryLocked() {
	if s.cfg.HistoryLimit <= 0 || len(s.history) <= s.cfg.HistoryLimit {
		return
	}
	s.dirty = true
	s.history = append([]Alert(nil), s.history[len(s.history)-s.cfg.HistoryLimit:]...)
}

// Run evaluates alerts and delivers notifications until ctx is cancelled; it
// returns after all deliveries have stopped. Each cycle collects one
// snapshot; data-source failures are carried in the snapshot so available
// rules still run and another attempt follows at the next interval.
func (s *Service) Run(ctx context.Context, gather func(context.Context) (Snapshot, error)) {
	if !s.cfg.Enabled {
		return
	}
	var delivery sync.WaitGroup
	delivery.Go(func() { s.runDelivery(ctx) })
	defer delivery.Wait()

	interval := s.cfg.EvaluationInterval
	if interval <= 0 {
		interval = 15 * time.Second
	}
	// Procfs and query storage are empty right after a restart. Wait for the
	// first background collection tick so old active alerts are not resolved
	// merely because their data source is not populated yet.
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
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			s.logger.Warnf("alert evaluation data collection failed: %v", err)
		} else if err := s.Evaluate(snapshot); err != nil {
			s.logger.Warnf("alert evaluation persist failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

func (s *Service) Snapshot() View {
	s.mu.Lock()
	defer s.mu.Unlock()
	active := make([]Alert, 0, len(s.active))
	for _, alert := range s.active {
		active = append(active, *alert)
	}
	sortAlerts(active)
	history := append([]Alert{}, s.history...)
	sort.SliceStable(history, func(i, j int) bool {
		left, right := history[i].ResolvedAt, history[j].ResolvedAt
		if left == nil || right == nil {
			return left != nil
		}
		return left.After(*right)
	})
	summary := Summary{Active: len(active)}
	for _, alert := range active {
		if alert.Severity == "critical" {
			summary.Critical++
		} else {
			summary.Warning++
		}
		if alert.AcknowledgedAt != nil {
			summary.Acknowledged++
		}
	}
	return View{
		GeneratedAt:               time.Now(),
		Enabled:                   s.cfg.Enabled,
		EvaluationIntervalSeconds: s.cfg.EvaluationInterval.Seconds(),
		StateFile:                 s.cfg.StateFile,
		Active:                    active,
		History:                   history,
		Rules:                     s.ruleViewsLocked(),
		RulesVersion:              s.rules.Version,
		RulesReadOnly:             s.readOnlyReasonLocked(),
		Summary:                   summary,
		Notifications:             s.channelStatusesLocked(),
	}
}

func (s *Service) Acknowledge(id, user string) (Alert, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, alert := range s.active {
		if alert.ID != id {
			continue
		}
		if alert.AcknowledgedAt == nil {
			now := time.Now()
			alert.AcknowledgedAt = &now
			alert.AcknowledgedBy = user
			alert.HeldEvent = ""
			s.dropRepeatsLocked(alert.ID)
			if err := s.saveLocked(); err != nil {
				return Alert{}, err
			}
		}
		return *alert, nil
	}
	return Alert{}, ErrAlertNotFound
}

func sortAlerts(list []Alert) {
	sort.SliceStable(list, func(i, j int) bool {
		left, right := list[i], list[j]
		if left.Severity != right.Severity {
			return left.Severity == "critical"
		}
		if !left.FiredAt.Equal(right.FiredAt) {
			return left.FiredAt.After(right.FiredAt)
		}
		return left.RuleID < right.RuleID
	})
}
