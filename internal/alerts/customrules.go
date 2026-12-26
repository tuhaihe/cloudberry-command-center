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
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/utils"
)

var (
	ErrRuleNotFound = errors.New("alert rule not found")
	// ErrRuleConflict means that the rules changed since the caller read them.
	ErrRuleConflict = errors.New("the alert rules were changed by someone else; reload and try again")
	// ErrRulesReadOnly wraps the reason why no rule can be edited.
	ErrRulesReadOnly = errors.New("alert rules cannot be edited")
)

// RuleError says what is wrong with a rule. Its text is for the user.
type RuleError string

func (e RuleError) Error() string { return string(e) }

const (
	customRulePrefix = "custom-"
	maxCustomRules   = 100
	maxRuleNameRunes = 80
	maxRuleSeconds   = 30 * 24 * 60 * 60
	maxRuleBytes     = 1 << 60
	maxRuleRecords   = 1e9
	maxRuleDays      = 3650
	// MaxMuteMinutes is 30 days. Whoever wants silence for longer should
	// disable the rule, which everyone can see.
	MaxMuteMinutes = 30 * 24 * 60
)

// Rule is an alert rule that was created in the UI. It uses the condition of a
// built-in rule with its own limits and channels.
type Rule struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Condition  string  `json:"condition"`
	Enabled    bool    `json:"enabled"`
	Severity   string  `json:"severity"`
	Threshold  float64 `json:"threshold"`
	ForSeconds int64   `json:"forSeconds"`
	// Channels are the names of the channels that get the alerts of the rule.
	// Without one the alerts are only shown in the UI.
	Channels  []string  `json:"channels"`
	UpdatedAt time.Time `json:"updatedAt"`
	UpdatedBy string    `json:"updatedBy,omitempty"`
}

// Mute holds back the notifications of one rule for a time.
type Mute struct {
	Until time.Time `json:"until"`
	By    string    `json:"by,omitempty"`
}

// ruleSet is the content of the rules file. Version counts the changes.
type ruleSet struct {
	Version int64           `json:"version"`
	NextID  uint64          `json:"nextId"`
	Rules   []Rule          `json:"rules"`
	Mutes   map[string]Mute `json:"mutes,omitempty"`
}

func (set ruleSet) index(id string) int {
	return slices.IndexFunc(set.Rules, func(rule Rule) bool { return rule.ID == id })
}

func (set ruleSet) find(id string) *Rule {
	if index := set.index(id); index >= 0 {
		return &set.Rules[index]
	}
	return nil
}

func (set ruleSet) clone() ruleSet {
	set.Rules = slices.Clone(set.Rules)
	set.Mutes = maps.Clone(set.Mutes)
	if set.Mutes == nil {
		set.Mutes = make(map[string]Mute)
	}
	return set
}

// rulesFile is next to the state file and named after it.
func rulesFile(stateFile string) string {
	if stateFile == "" {
		return ""
	}
	return strings.TrimSuffix(stateFile, filepath.Ext(stateFile)) + ".rules.json"
}

func loadRules(path string) (ruleSet, error) {
	var set ruleSet
	if path == "" {
		return set, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return set, nil
	}
	if err != nil {
		return set, err
	}
	if err := json.Unmarshal(data, &set); err != nil {
		return ruleSet{}, err
	}
	for i := range set.Rules {
		rule := &set.Rules[i]
		if !isCustomRule(rule.ID) || set.index(rule.ID) != i {
			return ruleSet{}, fmt.Errorf("rule %q has an invalid or duplicate id", rule.ID)
		}
		// A channel can have left the configuration since; that is no error.
		if err := rule.normalize(); err != nil {
			return ruleSet{}, fmt.Errorf("rule %q: %w", rule.ID, err)
		}
	}
	return set, nil
}

func isCustomRule(id string) bool { return strings.HasPrefix(id, customRulePrefix) }

// splitFingerprint returns the id of the UI rule, or "" for a built-in rule,
// and the fingerprint that the condition gave.
func splitFingerprint(fingerprint string) (customID, condition string) {
	if isCustomRule(fingerprint) {
		if id, rest, ok := strings.Cut(fingerprint, "|"); ok {
			return id, rest
		}
	}
	return "", fingerprint
}

func (rule *Rule) normalize() error {
	rule.Name = strings.TrimSpace(rule.Name)
	if rule.Name == "" || utf8.RuneCountInString(rule.Name) > maxRuleNameRunes || strings.ContainsFunc(rule.Name, unicode.IsControl) {
		return RuleError(fmt.Sprintf("name must have 1 to %d characters", maxRuleNameRunes))
	}
	condition, ok := ruleCatalog[rule.Condition]
	if !ok {
		return RuleError("unknown condition")
	}
	if rule.Severity != "warning" && rule.Severity != "critical" {
		return RuleError("severity must be warning or critical")
	}
	if rule.ForSeconds < 0 || rule.ForSeconds > maxRuleSeconds {
		return RuleError("the time must be between 0 seconds and 30 days")
	}
	limit := 0.0
	switch condition.Unit {
	case "":
		rule.Threshold = 0
	case "percent":
		limit = 100
	case "seconds":
		limit = maxRuleSeconds
	case "bytes":
		limit = maxRuleBytes
	case "records":
		limit = maxRuleRecords
	case "days":
		limit = maxRuleDays
	}
	if condition.Unit != "" && (rule.Threshold <= 0 || rule.Threshold > limit) {
		return RuleError(fmt.Sprintf("threshold must be above 0 and at most %.0f %s", limit, condition.Unit))
	}
	rule.Channels = slices.Compact(slices.Sorted(slices.Values(rule.Channels)))
	if rule.Channels == nil {
		rule.Channels = []string{}
	}
	return nil
}

func (rule Rule) findings(snapshot Snapshot) []Finding {
	if !rule.Enabled {
		return nil
	}
	findings := conditionFindings(snapshot, rule.Condition, config.AlertRuleConfig{
		Severity: rule.Severity, Threshold: rule.Threshold, For: time.Duration(rule.ForSeconds) * time.Second,
	})
	for i := range findings {
		findings[i].RuleID = rule.ID
		findings[i].RuleName = rule.Name
		findings[i].Fingerprint = rule.ID + "|" + findings[i].Fingerprint
	}
	return findings
}

// conditionFindings evaluates the condition of one built-in rule with other
// settings.
func conditionFindings(snapshot Snapshot, condition string, settings config.AlertRuleConfig) []Finding {
	// segment_down stays on, because mirror_not_in_sync skips a content that
	// has a down segment.
	cfg := config.AlertsConfig{SegmentDown: config.AlertRuleConfig{Enabled: true}}
	settings.Enabled = true
	*ruleConfig(&cfg, condition) = settings
	return slices.DeleteFunc(EvaluateSnapshot(snapshot, cfg), func(finding Finding) bool {
		return finding.RuleID != condition
	})
}

// ConditionUse reports whether an enabled rule uses the condition, and the
// longest time that such a rule waits before it fires.
func (s *Service) ConditionUse(condition string) (longest time.Duration, used bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if builtIn := ruleConfig(&s.cfg, condition); builtIn.Enabled {
		longest, used = builtIn.For, true
	}
	for _, rule := range s.rules.Rules {
		if rule.Enabled && rule.Condition == condition {
			longest, used = max(longest, time.Duration(rule.ForSeconds)*time.Second), true
		}
	}
	return longest, used
}

// beginChangeLocked returns a copy of the rules that the caller may change.
func (s *Service) beginChangeLocked(version int64) (ruleSet, error) {
	if reason := s.readOnlyReasonLocked(); reason != "" {
		return ruleSet{}, fmt.Errorf("%w: %s", ErrRulesReadOnly, reason)
	}
	if version != s.rules.Version {
		return ruleSet{}, ErrRuleConflict
	}
	next := s.rules.clone()
	next.Version++
	maps.DeleteFunc(next.Mutes, func(_ string, mute Mute) bool { return !mute.Until.After(s.now()) })
	return next, nil
}

func (s *Service) readOnlyReasonLocked() string {
	switch {
	case s.rulesPath == "":
		return "set alerts.state_file in the configuration, the rules are stored next to it"
	case s.rulesErr != nil:
		return "the rules file could not be read at startup, see the server log"
	}
	return ""
}

// commitRulesLocked saves next, makes it current and ends the alerts whose rule
// is gone.
func (s *Service) commitRulesLocked(next ruleSet) error {
	if err := utils.WriteJSONFile(s.rulesPath, next); err != nil {
		return fmt.Errorf("save alert rules: %w", err)
	}
	s.rules = next
	s.closeOrphansLocked()
	return nil
}

// flushRuleChangeLocked saves alerts that a rule change ended. The change itself
// is already on disk, so a failure is left to the next evaluation.
func (s *Service) flushRuleChangeLocked() {
	if err := s.maybeSaveLocked(s.now()); err != nil {
		s.logger.Warnf("alerts: could not save the alert state after a rule change: %v", err)
	}
}

// SaveRule creates a rule, or changes the one with the same id. version is the
// one the caller has read. previous is nil for a new rule.
func (s *Service) SaveRule(rule Rule, version int64, user string) (previous *Rule, saved Rule, err error) {
	if rule.ID != "" && !isCustomRule(rule.ID) {
		return nil, Rule{}, RuleError("rules from the config file are read-only here")
	}
	if err = rule.normalize(); err != nil {
		return nil, Rule{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := s.beginChangeLocked(version)
	if err != nil {
		return nil, Rule{}, err
	}
	for _, name := range rule.Channels {
		if c := s.channelLocked(name); c == nil || !c.takesAlerts() {
			return nil, Rule{}, RuleError(fmt.Sprintf("notification channel %q is not configured", name))
		}
	}
	for _, other := range next.Rules {
		if other.ID != rule.ID && strings.EqualFold(other.Name, rule.Name) {
			return nil, Rule{}, RuleError("another rule has this name")
		}
	}
	rule.UpdatedAt, rule.UpdatedBy = s.now().UTC(), user
	if rule.ID == "" {
		if len(next.Rules) >= maxCustomRules {
			return nil, Rule{}, RuleError(fmt.Sprintf("there are already %d rules; delete one first", maxCustomRules))
		}
		next.NextID++
		rule.ID = fmt.Sprintf("%s%d", customRulePrefix, next.NextID)
		next.Rules = append(next.Rules, rule)
	} else {
		index := next.index(rule.ID)
		if index < 0 {
			return nil, Rule{}, ErrRuleNotFound
		}
		old := next.Rules[index]
		previous = &old
		next.Rules[index] = rule
	}
	if err := s.commitRulesLocked(next); err != nil {
		return nil, Rule{}, err
	}
	if previous != nil && rule.Threshold > previous.Threshold {
		// The time above the old threshold does not count for the new one.
		maps.DeleteFunc(s.pending, func(fingerprint string, _ time.Time) bool {
			id, _ := splitFingerprint(fingerprint)
			return id == rule.ID
		})
	}
	s.flushRuleChangeLocked()
	return previous, rule, nil
}

// DeleteRule removes a rule and returns it.
func (s *Service) DeleteRule(id string, version int64) (Rule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := s.beginChangeLocked(version)
	if err != nil {
		return Rule{}, err
	}
	index := next.index(id)
	if index < 0 {
		return Rule{}, ErrRuleNotFound
	}
	removed := next.Rules[index]
	next.Rules = slices.Delete(next.Rules, index, index+1)
	delete(next.Mutes, id)
	if err := s.commitRulesLocked(next); err != nil {
		return Rule{}, err
	}
	s.flushRuleChangeLocked()
	return removed, nil
}

// MuteRule holds back the notifications of a rule for some minutes; 0 ends the
// mute. It also works for rules of the config file. previous is nil when the
// rule was not muted.
func (s *Service) MuteRule(id string, minutes int, version int64, user string) (previous, current *Mute, err error) {
	if minutes < 0 || minutes > MaxMuteMinutes {
		return nil, nil, RuleError("a rule can be muted for at most 30 days")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := s.beginChangeLocked(version)
	if err != nil {
		return nil, nil, err
	}
	if _, builtIn := ruleCatalog[id]; !builtIn && next.index(id) < 0 {
		return nil, nil, ErrRuleNotFound
	}
	if mute, ok := next.Mutes[id]; ok {
		previous = &mute
	}
	delete(next.Mutes, id)
	if minutes > 0 {
		current = &Mute{Until: s.now().Add(time.Duration(minutes) * time.Minute).UTC(), By: user}
		next.Mutes[id] = *current
	}
	if err := s.commitRulesLocked(next); err != nil {
		return nil, nil, err
	}
	if current != nil {
		s.holdQueuedLocked(id)
	}
	s.flushRuleChangeLocked()
	return previous, current, nil
}

func (s *Service) mutedLocked(ruleID string) bool {
	return s.rules.Mutes[ruleID].Until.After(s.now())
}

// closeOrphansLocked ends the alerts whose rule was deleted, disabled or got
// another condition. They did not recover, so this is not a resolution.
func (s *Service) closeOrphansLocked() {
	if s.rulesErr != nil {
		return
	}
	orphaned := func(fingerprint string) string {
		id, rest := splitFingerprint(fingerprint)
		if id == "" {
			return ""
		}
		condition, _, _ := strings.Cut(rest, ":")
		switch rule := s.rules.find(id); {
		case rule == nil:
			return "rule deleted"
		case !rule.Enabled:
			return "rule disabled"
		case rule.Condition != condition:
			return "rule changed"
		}
		return ""
	}
	for fingerprint, alert := range s.active {
		reason := orphaned(fingerprint)
		// The value is the last one that met the threshold. When it is below the
		// threshold now, the threshold moved and the object did not recover.
		if rule := s.rules.find(alert.RuleID); reason == "" && rule != nil && alert.Value < rule.Threshold {
			if _, clearing := s.clearing[fingerprint]; !clearing {
				reason = "rule changed"
			}
		}
		if reason != "" {
			s.endLocked(alert, s.now(), reason)
		}
	}
	maps.DeleteFunc(s.pending, func(fingerprint string, _ time.Time) bool { return orphaned(fingerprint) != "" })
}

// PreviewItem is one object that a rule looks at.
type PreviewItem struct {
	Title  string  `json:"title"`
	Target string  `json:"target"`
	Value  float64 `json:"value"`
}

// RulePreview says what a rule would find in the latest data.
type RulePreview struct {
	EvaluatedAt *time.Time `json:"evaluatedAt,omitempty"`
	// Unavailable is set when there is no data to answer with.
	Unavailable string `json:"unavailable,omitempty"`
	// Highest is the object with the highest value; nil when none is above 0.
	Highest *PreviewItem `json:"highest,omitempty"`
	// Total counts the objects at or above the threshold; Matches has the
	// highest of them.
	Total   int           `json:"total"`
	Matches []PreviewItem `json:"matches"`
}

const maxPreviewItems = 5

// PreviewRule checks a condition against the data of the last evaluation.
func (s *Service) PreviewRule(condition string, threshold float64) (RulePreview, error) {
	meta, ok := ruleCatalog[condition]
	if !ok {
		return RulePreview{}, RuleError("unknown condition")
	}
	preview := RulePreview{Matches: []PreviewItem{}}
	_, used := s.ConditionUse(condition)
	s.mu.Lock()
	last := s.last
	s.mu.Unlock()
	switch {
	case last == nil && !s.cfg.Enabled:
		preview.Unavailable = "Alert evaluation is off, so there is no data."
		return preview, nil
	case last == nil:
		preview.Unavailable = "There is no data yet. The first check runs shortly after the start."
		return preview, nil
	}
	preview.EvaluatedAt = &last.Time
	switch {
	case last.RuleSuppressed(condition),
		strings.HasPrefix(condition, "host_disk_") && len(last.Disks) == 0,
		(condition == "host_cpu_high" || condition == "host_memory_high") && len(last.Hosts) == 0,
		condition == "connections_high" && last.Connections == nil:
		preview.Unavailable = "The last check could not read the data for this condition."
		return preview, nil
	case condition == "coordinator_unreachable" && !used:
		preview.Unavailable = "The coordinator is only checked while an enabled rule uses this condition."
		return preview, nil
	}
	const lowest = math.SmallestNonzeroFloat64
	findings := conditionFindings(*last, condition, config.AlertRuleConfig{Threshold: lowest})
	slices.SortStableFunc(findings, func(a, b Finding) int {
		switch {
		case a.Value > b.Value:
			return -1
		case a.Value < b.Value:
			return 1
		}
		return 0
	})
	for _, finding := range findings {
		item := PreviewItem{Title: finding.Title, Target: finding.Target, Value: finding.Value}
		if preview.Highest == nil && meta.Unit != "" {
			preview.Highest = &item
		}
		limit := threshold
		if finding.Threshold > lowest {
			limit = finding.Threshold // a probe with its own limit
		}
		if meta.Unit != "" && finding.Value < limit {
			continue
		}
		preview.Total++
		if len(preview.Matches) < maxPreviewItems {
			preview.Matches = append(preview.Matches, item)
		}
	}
	return preview, nil
}

func (s *Service) ruleViewsLocked() []RuleView {
	views := make([]RuleView, 0, len(ruleOrder)+len(s.rules.Rules))
	for _, id := range ruleOrder {
		rule := ruleConfig(&s.cfg, id)
		meta := ruleCatalog[id]
		view := RuleView{
			ID: id, Name: meta.Name, Description: meta.Description, Condition: id, Source: "file",
			Severity: rule.Severity, Enabled: rule.Enabled,
			Threshold: rule.Threshold, ThresholdUnit: meta.Unit, ForSeconds: rule.For.Seconds(),
			Channels: []string{},
		}
		for _, c := range s.channels {
			if c.matches(&Alert{RuleID: id, Severity: rule.Severity}) {
				view.Channels = append(view.Channels, c.cfg.Name)
			}
		}
		views = append(views, view)
	}
	for _, rule := range s.rules.Rules {
		meta := ruleCatalog[rule.Condition]
		updatedAt := rule.UpdatedAt
		views = append(views, RuleView{
			ID: rule.ID, Name: rule.Name, Description: meta.Description, Condition: rule.Condition, Source: "ui",
			Severity: rule.Severity, Enabled: rule.Enabled,
			Threshold: rule.Threshold, ThresholdUnit: meta.Unit, ForSeconds: float64(rule.ForSeconds),
			Channels: rule.Channels, UpdatedAt: &updatedAt, UpdatedBy: rule.UpdatedBy,
		})
	}
	for i := range views {
		if s.mutedLocked(views[i].ID) {
			mute := s.rules.Mutes[views[i].ID]
			views[i].MutedUntil, views[i].MutedBy = &mute.Until, mute.By
		}
	}
	return views
}
