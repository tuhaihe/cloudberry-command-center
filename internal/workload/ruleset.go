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
	"slices"
	"strings"
	"time"

	"github.com/apache/cloudberry-command-center/internal/config"
)

var (
	ErrRuleNotFound = errors.New("workload rule not found")
	// ErrRuleConflict means that the rules changed since the caller read them.
	ErrRuleConflict = errors.New("the workload rules were changed by someone else; reload and try again")
	// ErrRulesReadOnly wraps the reason why no rule can be edited.
	ErrRulesReadOnly = errors.New("workload rules cannot be edited")
)

// RuleError says what is wrong with a rule. Its text is for the user.
type RuleError string

func (e RuleError) Error() string { return string(e) }

const (
	uiRulePrefix      = "custom-"
	maxUIRules        = 100
	maxPreviewMatches = 50
	// maxNameBase leaves room for a suffix within the longest name.
	maxNameBase = 190

	sourceFile = "file"
	sourceUI   = "ui"
)

// RuleView is a rule as the API and the rules file have it.
type RuleView struct {
	ID                       string                         `json:"id"`
	Name                     string                         `json:"name"`
	Enabled                  bool                           `json:"enabled"`
	Conditions               []config.WorkloadRuleCondition `json:"conditions"`
	ForSeconds               float64                        `json:"forSeconds"`
	Role                     string                         `json:"role,omitempty"`
	Database                 string                         `json:"database,omitempty"`
	ResourceGroup            string                         `json:"resourceGroup,omitempty"`
	ApplicationName          string                         `json:"applicationName,omitempty"`
	QueryPattern             string                         `json:"queryPattern,omitempty"`
	ExcludeIdleInTransaction bool                           `json:"excludeIdleInTransaction,omitempty"`
	IncludeSuperusers        bool                           `json:"includeSuperusers"`
	Action                   string                         `json:"action"`
	TargetResourceGroup      string                         `json:"targetResourceGroup,omitempty"`
	Enforce                  bool                           `json:"enforce"`
	// Source is "file" for a rule of the config file and "ui" for one that can
	// be edited.
	Source    string     `json:"source,omitempty"`
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
	UpdatedBy string     `json:"updatedBy,omitempty"`
}

func (v RuleView) config() config.WorkloadRuleConfig {
	return config.WorkloadRuleConfig{
		ID: v.ID, Name: v.Name, Enabled: v.Enabled, Conditions: v.Conditions,
		For:  time.Duration(v.ForSeconds * float64(time.Second)),
		Role: v.Role, Database: v.Database, ResourceGroup: v.ResourceGroup,
		ApplicationName: v.ApplicationName, QueryPattern: v.QueryPattern,
		ExcludeIdleInTransaction: v.ExcludeIdleInTransaction, IncludeSuperusers: v.IncludeSuperusers,
		Action: v.Action, TargetResourceGroup: v.TargetResourceGroup, Enforce: v.Enforce,
	}
}

func viewOf(rule config.WorkloadRuleConfig) RuleView {
	return RuleView{
		ID: rule.ID, Name: rule.Name, Enabled: rule.Enabled, Conditions: rule.Conditions,
		ForSeconds: rule.For.Seconds(),
		Role:       rule.Role, Database: rule.Database, ResourceGroup: rule.ResourceGroup,
		ApplicationName: rule.ApplicationName, QueryPattern: rule.QueryPattern,
		ExcludeIdleInTransaction: rule.ExcludeIdleInTransaction, IncludeSuperusers: rule.IncludeSuperusers,
		Action: rule.Action, TargetResourceGroup: rule.TargetResourceGroup, Enforce: rule.Enforce,
	}
}

// normalizeView checks a rule in the way the config file is checked.
func normalizeView(view RuleView) (RuleView, error) {
	const maxSeconds = 365 * 24 * 3600
	if !(view.ForSeconds >= 0 && view.ForSeconds <= maxSeconds) {
		return RuleView{}, RuleError("the time must be between 0 seconds and 365 days")
	}
	if strings.TrimSpace(view.Name) == "" {
		return RuleView{}, RuleError("the rule needs a name")
	}
	rule := view.config()
	if err := rule.Normalize(); err != nil {
		return RuleView{}, RuleError(err.Error())
	}
	return viewOf(rule), nil
}

// ruleSet is the content of the rules file. Version counts the changes. The
// order of Rules is the order of evaluation.
type ruleSet struct {
	Version int64      `json:"version"`
	NextID  uint64     `json:"nextId"`
	Rules   []RuleView `json:"rules"`
}

func (set ruleSet) index(id string) int {
	return slices.IndexFunc(set.Rules, func(rule RuleView) bool { return rule.ID == id })
}

// rulesFile is next to the state file and named after it.
func rulesFile(stateFile string) string {
	if stateFile == "" {
		return ""
	}
	return strings.TrimSuffix(stateFile, filepath.Ext(stateFile)) + ".rules.json"
}

func loadRuleSet(path string, fileRules []config.WorkloadRuleConfig) (ruleSet, error) {
	if path == "" {
		return ruleSet{}, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return ruleSet{}, nil
	}
	if err != nil {
		return ruleSet{}, err
	}
	var set ruleSet
	if err := json.Unmarshal(data, &set); err != nil {
		return ruleSet{}, err
	}
	for i, rule := range set.Rules {
		inFile := slices.ContainsFunc(fileRules, func(other config.WorkloadRuleConfig) bool { return other.ID == rule.ID })
		if !strings.HasPrefix(rule.ID, uiRulePrefix) || set.index(rule.ID) != i || inFile {
			return ruleSet{}, fmt.Errorf("rule %q has an invalid or duplicate id", rule.ID)
		}
		checked, err := normalizeView(rule)
		if err != nil {
			return ruleSet{}, fmt.Errorf("rule %q: %w", rule.ID, err)
		}
		checked.UpdatedAt, checked.UpdatedBy = rule.UpdatedAt, rule.UpdatedBy
		set.Rules[i] = checked
	}
	return set, nil
}

func (s *RuleService) readOnlyReasonLocked() string {
	switch {
	case s.rulesPath == "":
		return "set workload_rules.state_file in the configuration, the rules are stored next to it"
	case s.rulesErr != nil:
		return "the rules file could not be read at startup, see the server log"
	}
	return ""
}

func (s *RuleService) ruleViewsLocked() []RuleView {
	views := make([]RuleView, 0, len(s.cfg.Rules)+len(s.set.Rules))
	for _, rule := range s.cfg.Rules {
		view := viewOf(rule)
		view.Source = sourceFile
		views = append(views, view)
	}
	for _, view := range s.set.Rules {
		view.Source = sourceUI
		views = append(views, view)
	}
	return views
}

// changeRules applies change to a copy of the rules, saves the copy and makes
// it current. version is the one the caller has read.
func (s *RuleService) changeRules(version int64, change func(set *ruleSet) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if reason := s.readOnlyReasonLocked(); reason != "" {
		return fmt.Errorf("%w: %s", ErrRulesReadOnly, reason)
	}
	if version != s.set.Version {
		return ErrRuleConflict
	}
	next := s.set
	next.Rules = slices.Clone(next.Rules)
	next.Version++
	if err := change(&next); err != nil {
		return err
	}
	if err := writeJSONFile(s.rulesPath, next); err != nil {
		return fmt.Errorf("save workload rules: %w", err)
	}
	s.set = next
	s.compileLocked()
	return nil
}

func (s *RuleService) addRule(set *ruleSet, rule RuleView, user string) (RuleView, error) {
	if len(set.Rules) >= maxUIRules {
		return RuleView{}, RuleError(fmt.Sprintf("there can be at most %d rules; delete one first", maxUIRules))
	}
	for {
		set.NextID++
		rule.ID = fmt.Sprintf("%s%d", uiRulePrefix, set.NextID)
		if !slices.ContainsFunc(s.cfg.Rules, func(other config.WorkloadRuleConfig) bool { return other.ID == rule.ID }) {
			break
		}
	}
	rule = s.stamp(rule, user)
	set.Rules = append(set.Rules, rule)
	return rule, nil
}

func (s *RuleService) stamp(rule RuleView, user string) RuleView {
	now := s.now().UTC()
	rule.UpdatedAt, rule.UpdatedBy = &now, user
	return rule
}

func (s *RuleService) nameTaken(set *ruleSet, name, exceptID string) bool {
	return slices.ContainsFunc(s.cfg.Rules, func(rule config.WorkloadRuleConfig) bool { return strings.EqualFold(rule.Name, name) }) ||
		slices.ContainsFunc(set.Rules, func(rule RuleView) bool { return rule.ID != exceptID && strings.EqualFold(rule.Name, name) })
}

// SaveRule creates a rule, or changes the one with the same id. previous is nil
// for a new rule. A new rule has to start as a dry run.
func (s *RuleService) SaveRule(rule RuleView, version int64, user string) (previous *RuleView, saved RuleView, err error) {
	rule, err = normalizeView(rule)
	if err != nil {
		return nil, RuleView{}, err
	}
	if rule.ID == "" && rule.Enforce {
		return nil, RuleView{}, RuleError("a new rule starts as a dry run; check what it matches, then let it act")
	}
	err = s.changeRules(version, func(set *ruleSet) error {
		if s.nameTaken(set, rule.Name, rule.ID) {
			return RuleError("another rule has this name")
		}
		if rule.ID == "" {
			var addErr error
			saved, addErr = s.addRule(set, rule, user)
			return addErr
		}
		index := set.index(rule.ID)
		if index < 0 {
			return ErrRuleNotFound
		}
		old := set.Rules[index]
		previous, saved = &old, s.stamp(rule, user)
		set.Rules[index] = saved
		return nil
	})
	return previous, saved, err
}

// DeleteRule removes a rule and returns it.
func (s *RuleService) DeleteRule(id string, version int64) (removed RuleView, err error) {
	err = s.changeRules(version, func(set *ruleSet) error {
		index := set.index(id)
		if index < 0 {
			return ErrRuleNotFound
		}
		removed = set.Rules[index]
		set.Rules = slices.Delete(set.Rules, index, index+1)
		return nil
	})
	return removed, err
}

// ReorderRules puts the rules in the order of ids, which has to name each rule
// that was made in the UI once. It returns the old order.
func (s *RuleService) ReorderRules(ids []string, version int64) (previous []string, err error) {
	err = s.changeRules(version, func(set *ruleSet) error {
		if len(ids) != len(set.Rules) {
			return RuleError("the new order must have every rule once")
		}
		ordered := make([]RuleView, 0, len(ids))
		for i, id := range ids {
			index := set.index(id)
			if index < 0 || slices.Contains(ids[:i], id) {
				return RuleError("the new order must have every rule once")
			}
			ordered = append(ordered, set.Rules[index])
			previous = append(previous, set.Rules[i].ID)
		}
		set.Rules = ordered
		return nil
	})
	return previous, err
}

// ImportRules adds rules after the present ones. They start as dry runs, and
// get another name when theirs is taken. Either all are added or none.
func (s *RuleService) ImportRules(rules []RuleView, version int64, user string) (added []RuleView, err error) {
	if len(rules) == 0 {
		return nil, RuleError("the file has no rules")
	}
	err = s.changeRules(version, func(set *ruleSet) error {
		for i, imported := range rules {
			imported.Enforce = false
			rule, ruleErr := normalizeView(imported)
			if ruleErr != nil {
				return RuleError(fmt.Sprintf("rule %d (%.80q): %v", i+1, imported.Name, ruleErr))
			}
			name := []rune(rule.Name)
			for n := 2; s.nameTaken(set, rule.Name, ""); n++ {
				rule.Name = fmt.Sprintf("%s (%d)", string(name[:min(len(name), maxNameBase)]), n)
			}
			saved, addErr := s.addRule(set, rule, user)
			if addErr != nil {
				return addErr
			}
			added = append(added, saved)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return added, nil
}

// PreviewMatch is a session or query that a rule matches now.
type PreviewMatch struct {
	SessID     int64                `json:"sessId"`
	SSID       int32                `json:"ssid,omitempty"`
	CCNT       int32                `json:"ccnt,omitempty"`
	User       string               `json:"user"`
	Database   string               `json:"database"`
	QueryText  string               `json:"queryText,omitempty"`
	Conditions []RuleConditionValue `json:"conditions"`
}

// RulePreview says what a rule matches now, without its waiting time.
type RulePreview struct {
	EvaluatedAt time.Time `json:"evaluatedAt"`
	// InScope counts the sessions that the filters of the rule select.
	InScope int `json:"inScope"`
	// Unseen counts sessions that run a statement which the collector did not
	// report, for example because it began before Command Center. Rules for
	// queries leave them alone.
	Unseen int `json:"unseen"`
	// Protected counts superuser sessions that the rule would match.
	Protected int `json:"protected"`
	// Unknown counts, per condition, the sessions in scope without a value.
	Unknown map[string]int `json:"unknown"`
	// Total counts the matches; Matches has the first of them.
	Total   int            `json:"total"`
	Matches []PreviewMatch `json:"matches"`
}

// TestRule checks a rule, which does not have to be saved, against the sessions
// of this moment. It changes nothing.
func (s *RuleService) TestRule(ctx context.Context, view RuleView) (RulePreview, error) {
	if strings.TrimSpace(view.Name) == "" {
		view.Name = "test"
	}
	view, err := normalizeView(view)
	if err != nil {
		return RulePreview{}, err
	}
	rule, err := compileRule(view.config())
	if err != nil {
		return RulePreview{}, err
	}
	s.mu.Lock()
	gather := s.gather
	s.mu.Unlock()
	if gather == nil {
		return RulePreview{}, errors.New("the session list is not available yet")
	}
	snapshot, err := gather(ctx)
	if err != nil {
		return RulePreview{}, err
	}
	preview := RulePreview{EvaluatedAt: snapshot.Time, Unknown: map[string]int{}, Matches: []PreviewMatch{}}
	for i := range snapshot.Sessions {
		session := &snapshot.Sessions[i]
		if isOwnSession(session.ApplicationName) {
			continue
		}
		if !rule.HasCondition(config.RuleConditionIdle) && !session.Active && session.State == "active" {
			preview.Unseen++
		}
		if !rule.inScope(session) || !rule.patternMatches(session) {
			continue
		}
		values, ok := rule.values(session)
		if rule.protected(session) {
			if ok {
				preview.Protected++
			}
			continue
		}
		preview.InScope++
		for _, condition := range rule.Conditions {
			if _, known := session.Values[condition.Type]; !known {
				preview.Unknown[condition.Type]++
			}
		}
		if !ok {
			continue
		}
		preview.Total++
		if len(preview.Matches) < maxPreviewMatches {
			match := PreviewMatch{SessID: session.SessID, User: session.User, Database: session.Database, Conditions: values}
			if session.Active {
				match.SSID, match.CCNT = session.SSID, session.CCNT
				match.QueryText = cutText(session.QueryText, maxHistoryText)
			}
			preview.Matches = append(preview.Matches, match)
		}
	}
	return preview, nil
}
