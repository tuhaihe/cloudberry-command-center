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
	"fmt"
	"net/http"
	"time"

	"github.com/apache/cloudberry-command-center/internal/gp"
)

type GpSettingResponse struct {
	Name      string `json:"name"`
	Setting   string `json:"setting"`
	Unit      string `json:"unit"`
	Category  string `json:"category"`
	ShortDesc string `json:"short_desc"`
	Default   string `json:"default_setting"`
	Source    string `json:"source"`
}

type ConfigurationResponse struct {
	Settings []GpSettingResponse `json:"settings"`
}

// handleGetConfiguration handles GET /api/configuration
func (s *Server) handleGetConfiguration(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	// Get pg_settings from database
	settings, err := gp.GetGpSettings(ctx, 5*time.Minute)
	if err != nil {
		s.logger.Errorf("UI GetGpSettings error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("error: %v", err))
		return
	}

	// Convert to response format
	settingsResp := make([]GpSettingResponse, len(settings))
	for i, setting := range settings {
		settingsResp[i] = GpSettingResponse{
			Name:      setting.Name,
			Setting:   setting.Setting,
			Unit:      setting.Unit,
			Category:  setting.Category,
			ShortDesc: setting.ShortDesc,
			Default:   setting.Default,
			Source:    setting.Source,
		}
	}

	writeJSON(w, http.StatusOK, ConfigurationResponse{Settings: settingsResp})
}
