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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/apache/cloudberry-command-center/internal/alerts"
)

// alertRuleInput holds the fields of a rule that a user may set.
type alertRuleInput struct {
	ID         string   `json:"id,omitempty"`
	Name       string   `json:"name"`
	Condition  string   `json:"condition"`
	Enabled    bool     `json:"enabled"`
	Severity   string   `json:"severity"`
	Threshold  float64  `json:"threshold"`
	ForSeconds int64    `json:"forSeconds"`
	Channels   []string `json:"channels"`
}

type saveAlertRuleRequest struct {
	Version int64          `json:"version"`
	Rule    alertRuleInput `json:"rule"`
}

type deleteAlertRuleRequest struct {
	Version int64  `json:"version"`
	ID      string `json:"id"`
}

type muteAlertRuleRequest struct {
	Version int64  `json:"version"`
	ID      string `json:"id"`
	// Minutes from now; 0 ends the mute.
	Minutes int `json:"minutes"`
}

// decodeAlertRuleRequest checks and reads the body of a rule change.
func (s *Server) decodeAlertRuleRequest(w http.ResponseWriter, r *http.Request, request any) bool {
	if s.alerts == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "alerts service is not initialized")
		return false
	}
	return validateActionRequest(w, r) && decodeJSONBodyStrict(w, r, request)
}

// finishAlertRuleChange writes the response of a rule change and its audit
// text.
func (s *Server) finishAlertRuleChange(w http.ResponseWriter, id string, before, after any, err error) {
	status, target := http.StatusOK, fmt.Sprintf("rule=%.64q", id)
	var invalid alerts.RuleError
	switch {
	case err == nil:
		target += " old=" + auditJSON(before) + " new=" + auditJSON(after)
	case errors.As(err, &invalid):
		status = http.StatusBadRequest
	case errors.Is(err, alerts.ErrRuleNotFound):
		status = http.StatusNotFound
	case errors.Is(err, alerts.ErrRuleConflict), errors.Is(err, alerts.ErrRulesReadOnly):
		status = http.StatusConflict
	default:
		s.logger.Errorf("change alert rule: %v", err)
		status, err = http.StatusInternalServerError, errors.New("the rule could not be saved, see the server log")
	}
	recordActionItems(w, []actionItem{{target: target, status: status}})
	if err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	writeJSON(w, status, map[string]string{"id": id})
}

// auditJSON formats a value for the audit log; nothing is "none".
func auditJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil || string(data) == "null" {
		return "none"
	}
	return string(data)
}

func alertRuleForAudit(rule alerts.Rule) *alertRuleInput {
	return &alertRuleInput{
		Name: rule.Name, Condition: rule.Condition, Enabled: rule.Enabled, Severity: rule.Severity,
		Threshold: rule.Threshold, ForSeconds: rule.ForSeconds, Channels: rule.Channels,
	}
}

// handleSaveAlertRule handles POST /api/alerts/rules/save. It creates a rule
// when the request has no id.
func (s *Server) handleSaveAlertRule(w http.ResponseWriter, r *http.Request) {
	var request saveAlertRuleRequest
	if !s.decodeAlertRuleRequest(w, r, &request) {
		return
	}
	in := request.Rule
	previous, saved, err := s.alerts.SaveRule(alerts.Rule{
		ID: in.ID, Name: in.Name, Condition: in.Condition, Enabled: in.Enabled, Severity: in.Severity,
		Threshold: in.Threshold, ForSeconds: in.ForSeconds, Channels: in.Channels,
	}, request.Version, requestUser(r))
	if err != nil {
		s.finishAlertRuleChange(w, in.ID, nil, nil, err)
		return
	}
	var before *alertRuleInput
	if previous != nil {
		before = alertRuleForAudit(*previous)
	}
	s.finishAlertRuleChange(w, saved.ID, before, alertRuleForAudit(saved), nil)
}

// handleDeleteAlertRule handles POST /api/alerts/rules/delete.
func (s *Server) handleDeleteAlertRule(w http.ResponseWriter, r *http.Request) {
	var request deleteAlertRuleRequest
	if !s.decodeAlertRuleRequest(w, r, &request) {
		return
	}
	removed, err := s.alerts.DeleteRule(request.ID, request.Version)
	s.finishAlertRuleChange(w, request.ID, alertRuleForAudit(removed), nil, err)
}

// handleMuteAlertRule handles POST /api/alerts/rules/mute.
func (s *Server) handleMuteAlertRule(w http.ResponseWriter, r *http.Request) {
	var request muteAlertRuleRequest
	if !s.decodeAlertRuleRequest(w, r, &request) {
		return
	}
	previous, current, err := s.alerts.MuteRule(request.ID, request.Minutes, request.Version, requestUser(r))
	s.finishAlertRuleChange(w, request.ID, muteForAudit(previous), muteForAudit(current), err)
}

func muteForAudit(mute *alerts.Mute) *string {
	if mute == nil {
		return nil
	}
	text := "muted until " + mute.Until.Format(time.RFC3339)
	return &text
}

// handlePreviewAlertRule handles GET /api/alerts/rules/preview. It says what a
// rule with this condition and threshold finds in the latest data.
func (s *Server) handlePreviewAlertRule(w http.ResponseWriter, r *http.Request) {
	if s.alerts == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "alerts service is not initialized")
		return
	}
	threshold := 0.0
	if raw := r.URL.Query().Get("threshold"); raw != "" {
		var err error
		if threshold, err = strconv.ParseFloat(raw, 64); err != nil {
			writeJSONError(w, http.StatusBadRequest, "threshold must be a number")
			return
		}
	}
	preview, err := s.alerts.PreviewRule(r.URL.Query().Get("condition"), threshold)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, preview)
}
