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
	"time"

	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/metricshistory"
	"github.com/apache/cloudberry-command-center/internal/workload"
)

const (
	resourceGroupAuditPrefix = "resource-group-"

	groupEditDisabled   = "Editing is off. Set workload.group_edit_enabled: true and restart the coordinator to turn it on."
	groupEditNoAuth     = "Editing needs the login of the web UI. Set auth.enabled: true and restart the coordinator."
	groupEditNoRights   = "The database account of Command Center must be a superuser or a member of pg_manage_resource_groups."
	groupHistoryMissing = "The history needs the metric history in ClickHouse. Add a type: clickhouse target to writers.targets, run --migrate-only and restart the coordinator."
)

type resourceGroupService interface {
	State(ctx context.Context) (*workload.GroupState, error)
	IOStats(ctx context.Context) ([]workload.GroupIORow, error)
	Preview(ctx context.Context, change workload.GroupChange) (*workload.GroupPlan, error)
	Apply(ctx context.Context, change workload.GroupChange) (*workload.GroupResult, error)
}

// SetResourceGroupService attaches the reader and editor of resource groups.
// Without editEnabled every change is refused.
func (s *Server) SetResourceGroupService(service resourceGroupService, editEnabled bool) {
	s.resourceGroups = service
	s.groupEditEnabled = editEnabled
}

type resourceGroupHostUsage struct {
	Hostname string `json:"hostname"`
	// CPUPercent is the share of all CPU cores of the host.
	CPUPercent *float64 `json:"cpuPercent"`
	MemoryMB   *float64 `json:"memoryMb"`
}

type resourceGroupView struct {
	*workload.ResourceGroup
	Running  *int64                   `json:"running"`
	Queueing *int64                   `json:"queueing"`
	Hosts    []resourceGroupHostUsage `json:"hosts"`
}

type resourceGroupEditStatus struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

type resourceGroupsResponse struct {
	Mode           string              `json:"mode"`
	Supported      bool                `json:"supported"`
	Groups         []resourceGroupView `json:"groups"`
	MaxConnections int64               `json:"maxConnections"`
	Tablespaces    []string            `json:"tablespaces"`
	// IOLimitSupported says whether io_limit can be set on this cluster.
	IOLimitSupported bool                    `json:"ioLimitSupported"`
	Edit             resourceGroupEditStatus `json:"edit"`
	// UsageAt is when the usage was measured, UsageError why it is missing.
	UsageAt    *time.Time `json:"usageAt"`
	UsageError string     `json:"usageError,omitempty"`
}

// resourceGroupMode returns gp_resource_manager. ok is false when an error was
// written.
func (s *Server) resourceGroupMode(ctx context.Context, w http.ResponseWriter) (mode string, ok bool) {
	if s.resourceGroups == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "resource group service is not initialized")
		return "", false
	}
	mode, err := s.resourceManager(ctx)
	if err != nil {
		s.logger.Errorf("resource group mode lookup: %v", err)
		writeJSONError(w, http.StatusServiceUnavailable, "could not determine cluster resource manager")
		return "", false
	}
	return mode, true
}

func (s *Server) handleGetResourceGroups(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	mode, ok := s.resourceGroupMode(ctx, w)
	if !ok {
		return
	}
	response := resourceGroupsResponse{Mode: mode, Supported: gp.UsesResourceGroups(mode), Groups: []resourceGroupView{}, Tablespaces: []string{}}
	if !response.Supported {
		writeJSON(w, http.StatusOK, response)
		return
	}
	state, err := s.resourceGroups.State(ctx)
	if err != nil {
		s.logger.Errorf("read resource groups: %v", err)
		writeJSONError(w, http.StatusBadGateway, "cannot read the resource groups; see the service log")
		return
	}
	response.MaxConnections = state.MaxConnections
	response.IOLimitSupported = state.IOLimitSupported
	for _, tablespace := range state.Tablespaces {
		response.Tablespaces = append(response.Tablespaces, tablespace.Name)
	}
	response.Edit.Reason = s.groupEditOff()
	if response.Edit.Reason == "" && !state.CanManage {
		response.Edit.Reason = groupEditNoRights
	}
	response.Edit.Available = response.Edit.Reason == ""

	samples, measuredAt, err := gp.RecentResourceGroupUsage(ctx)
	if err != nil {
		s.logger.Errorf("measure resource groups: %v", err)
		response.UsageError = "The usage could not be measured; see the service log."
	} else {
		response.UsageAt = &measuredAt
	}
	response.Groups = resourceGroupViews(state.Groups, samples)
	writeJSON(w, http.StatusOK, response)
}

func resourceGroupViews(groups []*workload.ResourceGroup, samples []gp.ResourceGroupSample) []resourceGroupView {
	views := make([]resourceGroupView, len(groups))
	byName := make(map[string]*resourceGroupView, len(groups))
	for i, group := range groups {
		views[i] = resourceGroupView{ResourceGroup: group, Hosts: []resourceGroupHostUsage{}}
		byName[group.Name] = &views[i]
	}
	for _, sample := range samples {
		view := byName[sample.GroupName]
		switch {
		case view == nil: // dropped since the measurement
		case sample.Hostname == "":
			view.Running, view.Queueing = sample.NumRunning, sample.NumQueueing
		default:
			view.Hosts = append(view.Hosts, resourceGroupHostUsage{
				Hostname: sample.Hostname, CPUPercent: sample.CPUUsage, MemoryMB: sample.MemoryUsageMB,
			})
		}
	}
	return views
}

func (s *Server) handleGetResourceGroupIO(w http.ResponseWriter, r *http.Request) {
	mode, ok := s.resourceGroupMode(r.Context(), w)
	if !ok {
		return
	}
	if !gp.UsesResourceGroups(mode) {
		writeJSONError(w, http.StatusConflict, "this cluster does not use resource groups")
		return
	}
	rows, err := s.resourceGroups.IOStats(r.Context())
	if errors.Is(err, workload.ErrNoIOStatistics) {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		s.logger.Errorf("read resource group I/O: %v", err)
		writeJSONError(w, http.StatusBadGateway, "cannot read the resource group I/O; see the service log")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rows": rows})
}

func (s *Server) handleGetResourceGroupHistory(w http.ResponseWriter, r *http.Request) {
	params, err := parseTrendParams(r.URL.Query())
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	group := r.URL.Query().Get("group")
	if group == "" || params.From.IsZero() {
		writeJSONError(w, http.StatusBadRequest, "group and from are required")
		return
	}
	if params.To.IsZero() {
		params.To = time.Now()
	}
	if length := params.To.Sub(params.From); length < 0 || length > metricshistory.MaxRange {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("the range must end after from and not be longer than %d days", metricshistory.MaxRangeDays))
		return
	}
	response := struct {
		*metricshistory.Report
		Source    string `json:"source"`
		Available bool   `json:"available"`
		Reason    string `json:"reason,omitempty"`
	}{Source: trendSourceClickHouse}
	if s.metricsHistory == nil {
		response.Reason = groupHistoryMissing
		writeJSON(w, http.StatusOK, response)
		return
	}
	response.Report, err = s.metricsHistory.GetGroupTrend(r.Context(), group, params)
	if err != nil {
		s.logger.Errorf("UI resource group history error: %v", err)
		writeJSONError(w, http.StatusBadGateway, "cannot read the metric history from ClickHouse; see the service log")
		return
	}
	response.Available = true
	writeJSON(w, http.StatusOK, response)
}

// groupEditOff says why the configuration does not allow changes, "" if it does.
// Without a login everybody would be an administrator here.
func (s *Server) groupEditOff() string {
	switch {
	case !s.groupEditEnabled:
		return groupEditDisabled
	case !s.authEnabled():
		return groupEditNoAuth
	}
	return ""
}

// readGroupChange reads and checks a change request. ok is false when an error
// was written.
func (s *Server) readGroupChange(w http.ResponseWriter, r *http.Request) (change workload.GroupChange, ok bool) {
	if !validateActionRequest(w, r) {
		return change, false
	}
	if reason := s.groupEditOff(); reason != "" {
		writeJSONError(w, http.StatusForbidden, reason)
		return change, false
	}
	if !decodeJSONBodyStrict(w, r, &change) {
		return change, false
	}
	mode, ok := s.resourceGroupMode(r.Context(), w)
	if ok && !gp.UsesResourceGroups(mode) {
		writeJSONError(w, http.StatusConflict, "this cluster does not use resource groups")
		return change, false
	}
	return change, ok
}

func (s *Server) handlePreviewResourceGroupChange(w http.ResponseWriter, r *http.Request) {
	change, ok := s.readGroupChange(w, r)
	if !ok {
		return
	}
	plan, err := s.resourceGroups.Preview(r.Context(), change)
	if err != nil {
		s.writeGroupChangeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) changeResourceGroup(action workload.GroupAction) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		change, ok := s.readGroupChange(w, r)
		if !ok {
			return
		}
		change.Action = action
		result, err := s.resourceGroups.Apply(r.Context(), change)
		if err != nil {
			s.writeGroupChangeError(w, err)
			return
		}
		gp.ForgetResourceGroupUsage()
		// One entry per statement, so the log shows which part took effect.
		items := make([]actionItem, 0, len(result.Results))
		for _, item := range result.Results {
			status := http.StatusOK
			target := item.SQL
			if item.Status != workload.StatementApplied {
				status = http.StatusInternalServerError
				target += " (" + item.Status + ")"
				s.logger.Errorf("resource group change %q: %s: %s", item.SQL, item.Status, item.Error)
			}
			items = append(items, actionItem{target: target, status: status})
		}
		recordActionItems(w, items)
		writeJSON(w, http.StatusOK, result)
	}
}

func (s *Server) writeGroupChangeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, workload.ErrGroupChangeInvalid):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, workload.ErrGroupChangeConflict):
		writeJSONError(w, http.StatusConflict, err.Error())
	case errors.Is(err, workload.ErrGroupNotFound):
		writeJSONError(w, http.StatusNotFound, err.Error())
	default:
		s.logger.Errorf("resource group change: %v", err)
		writeJSONError(w, http.StatusBadGateway, "cannot read the resource groups, nothing was changed; see the service log")
	}
}

// describeResourceGroupChange is the audit target of a change that was refused.
func describeResourceGroupChange(body []byte) string {
	var change workload.GroupChange
	if json.Unmarshal(body, &change) != nil {
		return "request"
	}
	target := fmt.Sprintf("group=%q", change.Group)
	if change.Role != "" {
		target += fmt.Sprintf(" role=%q", change.Role)
	}
	return target
}
