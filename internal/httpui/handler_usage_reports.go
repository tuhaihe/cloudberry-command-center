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

	"github.com/apache/cloudberry-command-center/internal/alerts"
	"github.com/apache/cloudberry-command-center/internal/usage"
)

// usageSendTimeout bounds computing and sending one report.
const usageSendTimeout = 3 * time.Minute

// SetUsageScheduler attaches the scheduled usage reports. Without a scheduler,
// message says why there is none.
func (s *Server) SetUsageScheduler(scheduler *usage.Scheduler, message string) {
	s.usageScheduler, s.usageSchedulerMessage = scheduler, message
}

type usageReportsResponse struct {
	Available bool                   `json:"available"`
	Message   string                 `json:"message,omitempty"`
	Channels  []alerts.ReportChannel `json:"channels"`
	Reports   []usage.ReportView     `json:"reports"`
}

// handleGetUsageReports handles GET /api/usage/reports.
func (s *Server) handleGetUsageReports(w http.ResponseWriter, _ *http.Request) {
	if s.usageScheduler == nil {
		writeJSON(w, http.StatusOK, usageReportsResponse{
			Message: s.usageSchedulerMessage, Channels: []alerts.ReportChannel{}, Reports: []usage.ReportView{},
		})
		return
	}
	writeJSON(w, http.StatusOK, usageReportsResponse{
		Available: true, Channels: s.usageScheduler.Channels(), Reports: s.usageScheduler.List(),
	})
}

// decodeUsageReport reads the body of a request about scheduled reports. It
// writes the error response itself.
func (s *Server) decodeUsageReport(w http.ResponseWriter, r *http.Request, body any) bool {
	if s.usageScheduler == nil {
		writeJSONError(w, http.StatusServiceUnavailable, s.usageSchedulerMessage)
		return false
	}
	return validateActionRequest(w, r) && decodeJSONBodyStrict(w, r, body)
}

// writeUsageReportError also records what the request was about.
func (s *Server) writeUsageReportError(w http.ResponseWriter, r *http.Request, target string, err error) {
	var failure *alerts.DeliveryError
	status, text := http.StatusInternalServerError, ""
	switch {
	case errors.Is(err, usage.ErrInvalid):
		status, text = http.StatusBadRequest, err.Error()
	case errors.Is(err, usage.ErrNotFound):
		status, text = http.StatusNotFound, err.Error()
	case errors.Is(err, usage.ErrConflict), errors.Is(err, usage.ErrBusy):
		status, text = http.StatusConflict, err.Error()
	case errors.As(err, &failure):
		// Delivery errors hold no address or secret, see alerts.DeliveryError.
		status, text = http.StatusBadGateway, "the report was not sent: "+failure.Error()
		if failure.Uncertain {
			text = "it is not known whether the report was sent: " + failure.Error()
		}
	default:
		s.logger.Errorf("UI usage report error: %v", err)
		text = requestErrorText(r, err)
	}
	recordActionItems(w, []actionItem{{target: target, status: status}})
	writeJSONError(w, status, text)
}

func describeUsageReport(d *usage.Definition) string {
	if d == nil {
		return "none"
	}
	data, _ := json.Marshal(d) // plain fields only
	return string(data)
}

// handleSaveUsageReport handles POST /api/usage/reports/save.
func (s *Server) handleSaveUsageReport(w http.ResponseWriter, r *http.Request) {
	var definition usage.Definition
	if !s.decodeUsageReport(w, r, &definition) {
		return
	}
	before, after, err := s.usageScheduler.Save(definition)
	if err != nil {
		s.writeUsageReportError(w, r, "new="+describeUsageReport(&definition), err)
		return
	}
	recordActionItems(w, []actionItem{{
		target: "old=" + describeUsageReport(before) + " new=" + describeUsageReport(after), status: http.StatusOK,
	}})
	writeJSON(w, http.StatusOK, after)
}

type usageReportRequest struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}

// handleDeleteUsageReport handles POST /api/usage/reports/delete.
func (s *Server) handleDeleteUsageReport(w http.ResponseWriter, r *http.Request) {
	var request usageReportRequest
	if !s.decodeUsageReport(w, r, &request) {
		return
	}
	before, err := s.usageScheduler.Delete(request.ID, request.Version)
	if err != nil {
		s.writeUsageReportError(w, r, fmt.Sprintf("id=%q", request.ID), err)
		return
	}
	recordActionItems(w, []actionItem{{target: "old=" + describeUsageReport(before) + " new=none", status: http.StatusOK}})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleSendUsageReport handles POST /api/usage/reports/send.
func (s *Server) handleSendUsageReport(w http.ResponseWriter, r *http.Request) {
	var request usageReportRequest
	if !s.decodeUsageReport(w, r, &request) {
		return
	}
	// A closed browser tab must not interrupt the mail half way.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), usageSendTimeout)
	defer cancel()
	run, definition, err := s.usageScheduler.SendNow(ctx, request.ID)
	target := fmt.Sprintf("id=%q report=%s", request.ID, describeUsageReport(definition))
	if err != nil {
		s.writeUsageReportError(w, r, target, err)
		return
	}
	recordActionItems(w, []actionItem{{target: target, status: http.StatusOK}})
	writeJSON(w, http.StatusOK, run)
}

// handlePreviewUsageReport handles POST /api/usage/reports/preview. It takes a
// report that need not be saved and sends nothing.
func (s *Server) handlePreviewUsageReport(w http.ResponseWriter, r *http.Request) {
	var definition usage.Definition
	if !s.decodeUsageReport(w, r, &definition) {
		return
	}
	mail, err := s.usageScheduler.Preview(r.Context(), definition)
	if err != nil {
		s.writeUsageReportError(w, r, "", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"subject": mail.Subject, "html": mail.HTML, "fileName": mail.FileName})
}
