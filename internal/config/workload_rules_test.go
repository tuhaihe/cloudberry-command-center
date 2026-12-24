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
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkloadRulesValidateSafety(t *testing.T) {
	valid := func() WorkloadRuleConfig {
		return WorkloadRuleConfig{ID: "r", Enabled: true, Condition: "query_duration_seconds", Threshold: 60, Action: "terminate_query"}
	}
	check := func(rule WorkloadRuleConfig) error {
		cfg := DefaultWorkloadRulesConfig()
		cfg.Rules = []WorkloadRuleConfig{rule}
		return cfg.NormalizeAndValidate()
	}

	require.NoError(t, check(valid()), "dry-run rule without scope is allowed")

	enforced := valid()
	enforced.Enforce = true
	err := check(enforced)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scope")
	for _, scope := range []func(*WorkloadRuleConfig){
		func(r *WorkloadRuleConfig) { r.Role = "etl" },
		func(r *WorkloadRuleConfig) { r.Database = "dw" },
		func(r *WorkloadRuleConfig) { r.ResourceGroup = "rg" },
	} {
		scoped := enforced
		scope(&scoped)
		assert.NoError(t, check(scoped))
	}

	idle := valid()
	idle.Condition = "idle_seconds"
	for _, action := range []string{"terminate_query", "move_resource_group"} {
		idle.Action = action
		idle.TargetResourceGroup = "rg"
		err := check(idle)
		require.Error(t, err, action)
		assert.Contains(t, err.Error(), "terminate_session")
	}
	idle.Action = "terminate_session"
	assert.NoError(t, check(idle))
}

func TestWorkloadRuleOldFormIsMovedToConditions(t *testing.T) {
	cfg := WorkloadRulesConfig{Rules: []WorkloadRuleConfig{{ID: "r", Condition: "query_spill_bytes", Threshold: 1, Action: "terminate_query"}}}
	require.NoError(t, cfg.NormalizeAndValidate())
	assert.Equal(t, []WorkloadRuleCondition{{Type: "query_spill_bytes", Threshold: 1}}, cfg.Rules[0].Conditions)
	assert.Equal(t, "r", cfg.Rules[0].Name)
	assert.Equal(t, 10, cfg.MaxActionsPerCycle)
	require.NoError(t, cfg.NormalizeAndValidate(), "a second pass changes nothing")
}

func TestWorkloadRuleNormalize(t *testing.T) {
	condition := func(kind string, threshold float64) WorkloadRuleCondition {
		return WorkloadRuleCondition{Type: kind, Threshold: threshold}
	}
	for _, tc := range []struct {
		name   string
		change func(*WorkloadRuleConfig)
		want   string
	}{
		{name: "several conditions", change: func(r *WorkloadRuleConfig) {
			r.Conditions = append(r.Conditions, condition(RuleConditionCPUSkew, 50), condition(RuleConditionMemory, 1))
		}},
		{name: "application name is a scope", change: func(r *WorkloadRuleConfig) { r.Enforce, r.ApplicationName = true, "loader" }},
		{name: "a pattern is not a scope", change: func(r *WorkloadRuleConfig) { r.Enforce, r.QueryPattern = true, "x" }, want: "scope"},
		{name: "no condition", change: func(r *WorkloadRuleConfig) { r.Conditions = nil }, want: "at least one"},
		{name: "both forms", change: func(r *WorkloadRuleConfig) { r.Condition = RuleConditionCPU }, want: "either"},
		{name: "same condition twice", change: func(r *WorkloadRuleConfig) { r.Conditions = append(r.Conditions, r.Conditions[0]) }, want: "twice"},
		{name: "unknown condition", change: func(r *WorkloadRuleConfig) { r.Conditions[0].Type = "rows" }, want: "unknown condition"},
		{name: "not a number", change: func(r *WorkloadRuleConfig) { r.Conditions[0].Threshold = math.NaN() }, want: "threshold"},
		{name: "skew above 100", change: func(r *WorkloadRuleConfig) { r.Conditions[0] = condition(RuleConditionCPUSkew, 101) }, want: "at most 100"},
		{name: "idle with another", change: func(r *WorkloadRuleConfig) {
			r.Action, r.Conditions = RuleActionTerminateSession, append(r.Conditions, condition(RuleConditionIdle, 5))
		}, want: "cannot be combined"},
		{name: "two kinds of cost", change: func(r *WorkloadRuleConfig) {
			r.Conditions = []WorkloadRuleCondition{condition(RuleConditionORCACost, 1), condition(RuleConditionPostgresCost, 1)}
		}, want: "ORCA"},
		{name: "move a queued query", change: func(r *WorkloadRuleConfig) {
			r.Conditions[0], r.Action, r.TargetResourceGroup = condition(RuleConditionQueued, 5), RuleActionMoveGroup, "rg"
		}, want: "queue"},
		{name: "bad pattern", change: func(r *WorkloadRuleConfig) { r.QueryPattern = "(" }, want: "regular expression"},
		{name: "long pattern", change: func(r *WorkloadRuleConfig) { r.QueryPattern = strings.Repeat("x", 501) }, want: "500"},
		{name: "line break in a name", change: func(r *WorkloadRuleConfig) { r.Role = "a\nb" }, want: "control"},
		{name: "unknown action", change: func(r *WorkloadRuleConfig) { r.Action = "explode" }, want: "unknown action"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rule := WorkloadRuleConfig{ID: "r", Conditions: []WorkloadRuleCondition{condition(RuleConditionDuration, 60)}, Action: RuleActionTerminateQuery}
			tc.change(&rule)
			err := rule.Normalize()
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.want)
		})
	}
}
