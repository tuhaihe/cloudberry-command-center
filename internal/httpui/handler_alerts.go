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
	"errors"
	"net/http"
	"strings"

	"github.com/apache/cloudberry-command-center/internal/alerts"
)

type ackAlertRequest struct {
	ID string `json:"id"`
}

// testNotificationRequest names a configured channel. It has no address field
// on purpose: a caller must not choose where the server connects to.
type testNotificationRequest struct {
	Channel string `json:"channel"`
}

func (s *Server) SetAlertsService(service *alerts.Service) {
	s.alerts = service
}

func (s *Server) handleGetAlerts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.alerts == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "alerts service is not initialized")
		return
	}
	writeJSON(w, http.StatusOK, s.alerts.Snapshot())
}

func (s *Server) handleAckAlert(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.alerts == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "alerts service is not initialized")
		return
	}
	if !s.requireOperator(w, r) {
		return
	}
	if !validateActionRequest(w, r) {
		return
	}
	var request ackAlertRequest
	if !decodeJSONBody(w, r, &request) {
		return
	}
	request.ID = strings.TrimSpace(request.ID)
	if request.ID == "" {
		writeJSONError(w, http.StatusBadRequest, "id is required")
		return
	}
	user := "anonymous"
	if identity, ok := authIdentityFromContext(r.Context()); ok {
		user = identity.Username
	}
	alert, err := s.alerts.Acknowledge(request.ID, user)
	if errors.Is(err, alerts.ErrAlertNotFound) {
		writeJSONError(w, http.StatusNotFound, "alert not found")
		return
	}
	if err != nil {
		s.logger.Errorf("ack alert %s: %v", request.ID, err)
		writeJSONError(w, http.StatusInternalServerError, "failed to acknowledge alert")
		return
	}
	writeJSON(w, http.StatusOK, alert)
}

// handleTestNotification handles POST /api/alerts/test-notification. It sends a
// test message to one configured channel and reports the result.
func (s *Server) handleTestNotification(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	// withActionAudit lets operators through; this endpoint is for admins.
	if !s.requireAdmin(w, r) {
		return
	}
	if s.alerts == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "alerts service is not initialized")
		return
	}
	if !validateActionRequest(w, r) {
		return
	}
	var request testNotificationRequest
	if !decodeJSONBodyStrict(w, r, &request) {
		return
	}
	if request.Channel == "" {
		writeJSONError(w, http.StatusBadRequest, "channel is required")
		return
	}
	err := s.alerts.TestNotification(r.Context(), request.Channel)
	if errors.Is(err, alerts.ErrChannelNotFound) {
		writeJSONError(w, http.StatusNotFound, "notification channel not found")
		return
	}
	if err != nil {
		// Delivery errors hold no address or secret, see alerts.DeliveryError.
		writeJSONError(w, http.StatusBadGateway, "test notification failed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
