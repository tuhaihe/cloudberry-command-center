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

package config

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Conditions of a workload rule. The value of a condition has to reach the
// threshold.
const (
	RuleConditionIdle          = "idle_seconds"
	RuleConditionDuration      = "query_duration_seconds"
	RuleConditionQueued        = "query_queued_seconds"
	RuleConditionCPU           = "query_cpu_seconds"
	RuleConditionCPUSkew       = "query_cpu_skew_percent"
	RuleConditionMemory        = "query_memory_bytes"
	RuleConditionSpill         = "query_spill_bytes"
	RuleConditionDiskIO        = "query_disk_io_bytes"
	RuleConditionSlices        = "query_slices"
	RuleConditionORCACost      = "query_orca_cost"
	RuleConditionPostgresCost  = "query_postgres_cost"
	RuleActionLog              = "log"
	RuleActionTerminateQuery   = "terminate_query"
	RuleActionTerminateSession = "terminate_session"
	RuleActionMoveGroup        = "move_resource_group"

	maxRuleFilterRunes  = 200
	maxRulePatternRunes = 500
	maxRuleFor          = 365 * 24 * time.Hour
	maxRuleSeconds      = 1e9
)

// ruleConditionLimits has the highest threshold of each condition.
var ruleConditionLimits = map[string]float64{
	RuleConditionIdle:         maxRuleSeconds,
	RuleConditionDuration:     maxRuleSeconds,
	RuleConditionQueued:       maxRuleSeconds,
	RuleConditionCPU:          1e12,
	RuleConditionCPUSkew:      100,
	RuleConditionMemory:       1 << 60,
	RuleConditionSpill:        1 << 60,
	RuleConditionDiskIO:       1 << 60,
	RuleConditionSlices:       10000,
	RuleConditionORCACost:     math.MaxFloat64,
	RuleConditionPostgresCost: math.MaxFloat64,
}

type WorkloadRuleCondition struct {
	Type      string  `config:"type" yaml:"type" json:"type"`
	Threshold float64 `config:"threshold" yaml:"threshold" json:"threshold"`
}

type WorkloadRuleConfig struct {
	ID      string `config:"id" yaml:"id" json:"id"`
	Name    string `config:"name" yaml:"name" json:"name"`
	Enabled bool   `config:"enabled" yaml:"enabled" json:"enabled"`
	// Condition and Threshold are the short form of a rule with one condition.
	// NormalizeAndValidate moves them to Conditions.
	Condition string  `config:"condition" yaml:"condition" json:"condition"`
	Threshold float64 `config:"threshold" yaml:"threshold" json:"threshold"`
	// Conditions must all hold.
	Conditions      []WorkloadRuleCondition `config:"conditions" yaml:"conditions" json:"conditions"`
	For             time.Duration           `config:"for" yaml:"for" json:"for"`
	Role            string                  `config:"role" yaml:"role" json:"role"`
	Database        string                  `config:"database" yaml:"database" json:"database"`
	ResourceGroup   string                  `config:"resource_group" yaml:"resource_group" json:"resourceGroup"`
	ApplicationName string                  `config:"application_name" yaml:"application_name" json:"applicationName"`
	// QueryPattern is a regular expression (RE2) that has to match somewhere
	// in the SQL text. Upper and lower case are the same.
	QueryPattern        string `config:"query_pattern" yaml:"query_pattern" json:"queryPattern"`
	Action              string `config:"action" yaml:"action" json:"action"`
	TargetResourceGroup string `config:"target_resource_group" yaml:"target_resource_group" json:"targetResourceGroup"`
	Enforce             bool   `config:"enforce" yaml:"enforce" json:"enforce"`
	// IncludeSuperusers lets the rule match sessions of superuser roles.
	// Off by default: rules never act on superuser sessions unless this is
	// set explicitly.
	IncludeSuperusers bool `config:"include_superusers" yaml:"include_superusers" json:"includeSuperusers"`
	// ExcludeIdleInTransaction leaves out sessions that are idle inside an open
	// transaction.
	ExcludeIdleInTransaction bool `config:"exclude_idle_in_transaction" yaml:"exclude_idle_in_transaction" json:"excludeIdleInTransaction"`
}

// HasCondition reports whether the rule has a condition of this type.
func (rule *WorkloadRuleConfig) HasCondition(condition string) bool {
	return slices.ContainsFunc(rule.Conditions, func(c WorkloadRuleCondition) bool { return c.Type == condition })
}

// CompileQueryPattern compiles QueryPattern. The matching time of these
// expressions grows only with the length of the text.
func CompileQueryPattern(pattern string) (*regexp.Regexp, error) {
	return regexp.Compile("(?is)" + pattern)
}

type WorkloadRulesConfig struct {
	Enabled            bool          `config:"enabled" yaml:"enabled" json:"enabled"`
	EvaluationInterval time.Duration `config:"evaluation_interval" yaml:"evaluation_interval" json:"evaluationInterval"`
	HistoryLimit       int           `config:"history_limit" yaml:"history_limit" json:"historyLimit"`
	// MaxActionsPerCycle limits what one evaluation may do. The rest waits for
	// the next evaluation.
	MaxActionsPerCycle int                  `config:"max_actions_per_cycle" yaml:"max_actions_per_cycle" json:"maxActionsPerCycle"`
	StateFile          string               `config:"state_file" yaml:"state_file" json:"stateFile"`
	Rules              []WorkloadRuleConfig `config:"rules" yaml:"rules" json:"rules"`
}

func DefaultWorkloadRulesConfig() WorkloadRulesConfig {
	return WorkloadRulesConfig{Enabled: true, EvaluationInterval: 15 * time.Second, HistoryLimit: 200, MaxActionsPerCycle: 10}
}

func (cfg *WorkloadRulesConfig) NormalizeAndValidate() error {
	if cfg.EvaluationInterval <= 0 {
		cfg.EvaluationInterval = 15 * time.Second
	}
	if cfg.HistoryLimit <= 0 {
		cfg.HistoryLimit = 200
	}
	if cfg.MaxActionsPerCycle <= 0 {
		cfg.MaxActionsPerCycle = 10
	}
	seen := make(map[string]struct{}, len(cfg.Rules))
	for i := range cfg.Rules {
		rule := &cfg.Rules[i]
		rule.ID = strings.TrimSpace(rule.ID)
		if rule.ID == "" {
			return fmt.Errorf("workload_rules.rules[%d].id is required", i)
		}
		if _, exists := seen[rule.ID]; exists {
			return fmt.Errorf("workload_rules duplicate rule id %q", rule.ID)
		}
		seen[rule.ID] = struct{}{}
		if err := rule.Normalize(); err != nil {
			return fmt.Errorf("workload_rules.%s %w", rule.ID, err)
		}
	}
	return nil
}

// Normalize fills in defaults and checks everything but the ID. The error text
// is for the user.
func (rule *WorkloadRuleConfig) Normalize() error {
	for _, field := range []*string{
		&rule.Name, &rule.Role, &rule.Database, &rule.ResourceGroup, &rule.ApplicationName, &rule.TargetResourceGroup,
	} {
		*field = strings.TrimSpace(*field)
		if utf8.RuneCountInString(*field) > maxRuleFilterRunes || strings.ContainsFunc(*field, unicode.IsControl) {
			return fmt.Errorf("names must have at most %d characters and no control characters", maxRuleFilterRunes)
		}
	}
	if rule.Name == "" {
		rule.Name = rule.ID
	}
	if err := rule.normalizeConditions(); err != nil {
		return err
	}
	if rule.For < 0 || rule.For > maxRuleFor {
		return fmt.Errorf("for must be >= 0 and at most 365 days")
	}
	if utf8.RuneCountInString(rule.QueryPattern) > maxRulePatternRunes {
		return fmt.Errorf("query_pattern must have at most %d characters", maxRulePatternRunes)
	}
	if _, err := CompileQueryPattern(rule.QueryPattern); err != nil {
		return fmt.Errorf("query_pattern is not a valid regular expression: %w", err)
	}
	switch rule.Action {
	case RuleActionLog, RuleActionTerminateQuery, RuleActionTerminateSession, RuleActionMoveGroup:
	default:
		return fmt.Errorf("unknown action %q", rule.Action)
	}
	if rule.Action != RuleActionMoveGroup {
		rule.TargetResourceGroup = ""
	} else if rule.TargetResourceGroup == "" {
		return fmt.Errorf("target_resource_group is required for move_resource_group")
	}
	if rule.HasCondition(RuleConditionIdle) {
		if len(rule.Conditions) > 1 {
			return fmt.Errorf("idle_seconds cannot be combined with other conditions, because an idle session has no running query")
		}
		if rule.QueryPattern != "" {
			return fmt.Errorf("query_pattern cannot be used with idle_seconds, because an idle session has no running query")
		}
		// Idle sessions have no running query, so query actions would target
		// query 0/0.
		if rule.Action != RuleActionTerminateSession && rule.Action != RuleActionLog {
			return fmt.Errorf("condition idle_seconds only supports the actions terminate_session and log")
		}
	} else {
		rule.ExcludeIdleInTransaction = false
	}
	if rule.HasCondition(RuleConditionORCACost) && rule.HasCondition(RuleConditionPostgresCost) {
		return fmt.Errorf("a query has either an ORCA cost or a Postgres planner cost, so one rule cannot need both; use two rules")
	}
	if rule.HasCondition(RuleConditionQueued) && rule.Action == RuleActionMoveGroup {
		return fmt.Errorf("a query that waits in a queue cannot be moved to another resource group")
	}
	if rule.Action == RuleActionLog {
		rule.Enforce = false
	}
	if rule.Enforce && rule.Role == "" && rule.Database == "" && rule.ResourceGroup == "" && rule.ApplicationName == "" {
		return fmt.Errorf("enforce requires at least one scope field (role, database, resource_group or application_name)")
	}
	return nil
}

func (rule *WorkloadRuleConfig) normalizeConditions() error {
	if rule.Condition != "" {
		if len(rule.Conditions) > 0 {
			return fmt.Errorf("use either condition and threshold, or conditions")
		}
		rule.Conditions = []WorkloadRuleCondition{{Type: rule.Condition, Threshold: rule.Threshold}}
		rule.Condition, rule.Threshold = "", 0
	}
	if len(rule.Conditions) == 0 {
		return fmt.Errorf("needs at least one condition")
	}
	seen := make(map[string]struct{}, len(rule.Conditions))
	for _, condition := range rule.Conditions {
		limit, known := ruleConditionLimits[condition.Type]
		if !known {
			return fmt.Errorf("unknown condition %q", condition.Type)
		}
		if _, duplicate := seen[condition.Type]; duplicate {
			return fmt.Errorf("condition %s is there twice", condition.Type)
		}
		seen[condition.Type] = struct{}{}
		if !(condition.Threshold > 0 && condition.Threshold <= limit) {
			return fmt.Errorf("threshold of %s must be > 0 and at most %g", condition.Type, limit)
		}
	}
	return nil
}
