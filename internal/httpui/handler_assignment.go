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
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/workload"
)

const (
	assignmentEditDisabled = "Editing is off. Set workload.assignment_edit_enabled: true and restart the coordinator to turn it on."
	assignmentEditNoAuth   = "Editing needs the login of the web UI. Set auth.enabled: true and restart the coordinator."
	assignmentEditNoRights = "The database account of Command Center must be a superuser."

	assignmentTimeout     = 10 * time.Second
	assignmentTagsTimeout = 2 * time.Second
)

// assignmentService is implemented by workload.AssignmentService; tests replace it.
type assignmentService interface {
	State(ctx context.Context) (*workload.AssignmentState, error)
	Save(ctx context.Context, rules []workload.AssignmentRule, enabled bool, version string) (string, error)
	Check(ctx context.Context, role, database, application, tags string) (*workload.AssignmentCheck, error)
	Tags(ctx context.Context) (map[int64]workload.SessionTags, error)
}

// SetAssignmentService attaches the assignment rules. editEnabled is the
// configuration switch for changing them.
func (s *Server) SetAssignmentService(service assignmentService, editEnabled bool) {
	s.assignment = service
	s.assignmentEditEnabled = editEnabled
}

type assignmentResponse struct {
	Mode string `json:"mode"`
	// Supported is false when the cluster does not use resource groups.
	Supported bool `json:"supported"`
	*workload.AssignmentState
	EditReason string `json:"editReason,omitempty"`
}

type saveAssignmentRequest struct {
	Rules       []workload.AssignmentRule `json:"rules"`
	Enabled     *bool                     `json:"enabled"`
	RuleVersion string                    `json:"ruleVersion"`
}

func (s *Server) assignmentReady(w http.ResponseWriter) bool {
	if s.assignment == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "assignment rules are not initialized")
		return false
	}
	return true
}

// assignmentEditOff returns why the rules cannot be changed, or "".
func (s *Server) assignmentEditOff() string {
	switch {
	case !s.assignmentEditEnabled:
		return assignmentEditDisabled
	case !s.authEnabled():
		return assignmentEditNoAuth
	}
	return ""
}

func (s *Server) handleGetAssignment(w http.ResponseWriter, r *http.Request) {
	if !s.assignmentReady(w) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), assignmentTimeout)
	defer cancel()
	mode, err := s.resourceManager(ctx)
	if err != nil {
		s.logger.Errorf("assignment resource manager lookup: %v", err)
		writeJSONError(w, http.StatusServiceUnavailable, "could not determine cluster resource manager")
		return
	}
	response := assignmentResponse{Mode: mode, Supported: gp.UsesResourceGroups(mode)}
	if !response.Supported {
		writeJSON(w, http.StatusOK, response)
		return
	}
	if response.AssignmentState, err = s.assignment.State(ctx); err != nil {
		s.logger.Errorf("read assignment rules: %v", err)
		writeJSONError(w, http.StatusBadGateway, "cannot read the assignment rules; see the service log")
		return
	}
	response.EditReason = s.assignmentEditOff()
	if response.EditReason == "" && !response.Superuser {
		response.EditReason = assignmentEditNoRights
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) handleSaveAssignment(w http.ResponseWriter, r *http.Request) {
	if !validateActionRequest(w, r) || !s.assignmentReady(w) {
		return
	}
	if reason := s.assignmentEditOff(); reason != "" {
		writeJSONError(w, http.StatusForbidden, reason)
		return
	}
	var request saveAssignmentRequest
	if !decodeJSONBodyStrict(w, r, &request) {
		return
	}
	// The request replaces all rules, so a missing field must not mean "none".
	if request.Rules == nil || request.Enabled == nil {
		writeJSONError(w, http.StatusBadRequest, "rules and enabled are required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), assignmentTimeout)
	defer cancel()
	change, err := s.assignment.Save(ctx, request.Rules, *request.Enabled, request.RuleVersion)
	if err != nil {
		s.writeAssignmentError(w, err)
		return
	}
	recordActionItems(w, []actionItem{{target: change, status: http.StatusOK}})
	writeJSON(w, http.StatusOK, map[string]bool{"saved": true})
}

func (s *Server) handleCheckAssignment(w http.ResponseWriter, r *http.Request) {
	if !s.assignmentReady(w) {
		return
	}
	query := r.URL.Query()
	if query.Get("role") == "" {
		writeJSONError(w, http.StatusBadRequest, "role is required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), assignmentTimeout)
	defer cancel()
	check, err := s.assignment.Check(ctx, query.Get("role"), query.Get("database"), query.Get("application"), query.Get("tags"))
	if err != nil {
		s.writeAssignmentError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, check)
}

func (s *Server) writeAssignmentError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, workload.ErrAssignmentInvalid):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, workload.ErrRoleNotFound):
		writeJSONError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, workload.ErrAssignmentConflict), errors.Is(err, workload.ErrAssignmentUnavailable):
		writeJSONError(w, http.StatusConflict, err.Error())
	default:
		s.logger.Errorf("assignment rules: %v", err)
		writeJSONError(w, http.StatusBadGateway, "the database did not accept the request; see the service log")
	}
}

// addSessionTags adds the query tags and the assignment rule to rows that have
// a sessionKey. Without them the rows stay as they are.
func (s *Server) addSessionTags(ctx context.Context, rows ...map[string]interface{}) {
	if s.assignment == nil || len(rows) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, assignmentTagsTimeout)
	defer cancel()
	tags, err := s.assignment.Tags(ctx)
	if err != nil {
		s.logger.Warnf("read query tags: %v", err)
		return
	}
	owner, _ := ctx.Value(ownerContextKey{}).(string)
	for _, row := range rows {
		key, _ := row["sessionKey"].(map[string]interface{})
		id, _ := key["sessId"].(string)
		sessID, err := strconv.ParseInt(id, 10, 64)
		entry, ok := tags[sessID]
		// After a database restart the ID can belong to a session of another user.
		if ok && err == nil && (owner == "" || entry.User == owner) {
			row["queryTags"] = entry.Tags
			row["assignmentRule"] = entry.Rule
		}
	}
}
