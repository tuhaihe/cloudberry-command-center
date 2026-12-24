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

package httpui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/workload"
)

func (s *Server) SetWorkloadRuleService(service *workload.RuleService) {
	s.workloadRules = service
}

func (s *Server) handleGetWorkloadRules(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.workloadRules == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "workload rules service is not initialized")
		return
	}
	writeJSON(w, http.StatusOK, s.workloadRules.StateView())
}

// workloadRuleInput holds the fields of a rule that a user may set.
type workloadRuleInput struct {
	ID                       string                         `json:"id,omitempty"`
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
	IncludeSuperusers        bool                           `json:"includeSuperusers,omitempty"`
	Action                   string                         `json:"action"`
	TargetResourceGroup      string                         `json:"targetResourceGroup,omitempty"`
	Enforce                  bool                           `json:"enforce"`
}

func (in workloadRuleInput) view() workload.RuleView {
	return workload.RuleView{
		ID: in.ID, Name: in.Name, Enabled: in.Enabled, Conditions: in.Conditions, ForSeconds: in.ForSeconds,
		Role: in.Role, Database: in.Database, ResourceGroup: in.ResourceGroup,
		ApplicationName: in.ApplicationName, QueryPattern: in.QueryPattern,
		ExcludeIdleInTransaction: in.ExcludeIdleInTransaction, IncludeSuperusers: in.IncludeSuperusers,
		Action: in.Action, TargetResourceGroup: in.TargetResourceGroup, Enforce: in.Enforce,
	}
}

// workloadRuleAudit is the audit text of a changed rule. A nil rule is "none".
func workloadRuleAudit(id string, before, after *workload.RuleView) string {
	text := func(rule *workload.RuleView) string {
		if rule == nil {
			return "none"
		}
		data, err := json.Marshal(workloadRuleInput{
			Name: rule.Name, Enabled: rule.Enabled, Conditions: rule.Conditions, ForSeconds: rule.ForSeconds,
			Role: rule.Role, Database: rule.Database, ResourceGroup: rule.ResourceGroup,
			ApplicationName: rule.ApplicationName, QueryPattern: rule.QueryPattern,
			ExcludeIdleInTransaction: rule.ExcludeIdleInTransaction, IncludeSuperusers: rule.IncludeSuperusers,
			Action: rule.Action, TargetResourceGroup: rule.TargetResourceGroup, Enforce: rule.Enforce,
		})
		if err != nil {
			return "unknown"
		}
		return string(data)
	}
	return fmt.Sprintf("rule=%s old=%s new=%s", id, text(before), text(after))
}

func (s *Server) decodeWorkloadRuleRequest(w http.ResponseWriter, r *http.Request, request any) bool {
	if s.workloadRules == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "workload rules service is not initialized")
		return false
	}
	return validateActionRequest(w, r) && decodeJSONBodyStrict(w, r, request)
}

// finishWorkloadRuleChange audits a change and answers with the new state, or
// with the error.
func (s *Server) finishWorkloadRuleChange(w http.ResponseWriter, targets []string, err error) {
	status := http.StatusOK
	if err != nil {
		status, err = s.workloadRuleError(err)
	}
	items := make([]actionItem, 0, len(targets))
	for _, target := range targets {
		items = append(items, actionItem{target: target, status: status})
	}
	recordActionItems(w, items)
	if err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, status, s.workloadRules.StateView())
}

func (s *Server) workloadRuleError(err error) (int, error) {
	var invalid workload.RuleError
	switch {
	case errors.As(err, &invalid):
		return http.StatusBadRequest, err
	case errors.Is(err, workload.ErrRuleNotFound):
		return http.StatusNotFound, err
	case errors.Is(err, workload.ErrRuleConflict), errors.Is(err, workload.ErrRulesReadOnly):
		return http.StatusConflict, err
	default:
		s.logger.Errorf("workload rules: %v", err)
		return http.StatusInternalServerError, errors.New("the request failed, see the server log")
	}
}

// handleSaveWorkloadRule handles POST /api/workload/rules/save. It creates a
// rule when the request has no id.
func (s *Server) handleSaveWorkloadRule(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Version int64             `json:"version"`
		Rule    workloadRuleInput `json:"rule"`
	}
	if !s.decodeWorkloadRuleRequest(w, r, &request) {
		return
	}
	previous, saved, err := s.workloadRules.SaveRule(request.Rule.view(), request.Version, requestUser(r))
	target := fmt.Sprintf("rule=%.64q", request.Rule.ID)
	if err == nil {
		target = workloadRuleAudit(saved.ID, previous, &saved)
	}
	s.finishWorkloadRuleChange(w, []string{target}, err)
}

// handleDeleteWorkloadRule handles POST /api/workload/rules/delete.
func (s *Server) handleDeleteWorkloadRule(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Version int64  `json:"version"`
		ID      string `json:"id"`
	}
	if !s.decodeWorkloadRuleRequest(w, r, &request) {
		return
	}
	removed, err := s.workloadRules.DeleteRule(request.ID, request.Version)
	target := fmt.Sprintf("rule=%.64q", request.ID)
	if err == nil {
		target = workloadRuleAudit(removed.ID, &removed, nil)
	}
	s.finishWorkloadRuleChange(w, []string{target}, err)
}

// handleReorderWorkloadRules handles POST /api/workload/rules/reorder.
func (s *Server) handleReorderWorkloadRules(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Version int64    `json:"version"`
		IDs     []string `json:"ids"`
	}
	if !s.decodeWorkloadRuleRequest(w, r, &request) {
		return
	}
	previous, err := s.workloadRules.ReorderRules(request.IDs, request.Version)
	target := "order"
	if err == nil {
		target = fmt.Sprintf("order old=%s new=%s", strings.Join(previous, ","), strings.Join(request.IDs, ","))
	}
	s.finishWorkloadRuleChange(w, []string{target}, err)
}

// handleImportWorkloadRules handles POST /api/workload/rules/import.
func (s *Server) handleImportWorkloadRules(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Version int64               `json:"version"`
		Rules   []workloadRuleInput `json:"rules"`
	}
	if !s.decodeWorkloadRuleRequest(w, r, &request) {
		return
	}
	rules := make([]workload.RuleView, 0, len(request.Rules))
	for _, rule := range request.Rules {
		rules = append(rules, rule.view())
	}
	added, err := s.workloadRules.ImportRules(rules, request.Version, requestUser(r))
	targets := []string{fmt.Sprintf("rules=%d", len(rules))}
	if err == nil {
		targets = targets[:0]
		for i := range added {
			targets = append(targets, workloadRuleAudit(added[i].ID, nil, &added[i]))
		}
	}
	s.finishWorkloadRuleChange(w, targets, err)
}

// handleTestWorkloadRule handles POST /api/workload/rules/test. It says what a
// rule matches now, and changes nothing.
func (s *Server) handleTestWorkloadRule(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Rule workloadRuleInput `json:"rule"`
	}
	if !s.decodeWorkloadRuleRequest(w, r, &request) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	preview, err := s.workloadRules.TestRule(ctx, request.Rule.view())
	if err != nil {
		status, shown := s.workloadRuleError(err)
		writeJSONError(w, status, shown.Error())
		return
	}
	writeJSON(w, http.StatusOK, preview)
}
