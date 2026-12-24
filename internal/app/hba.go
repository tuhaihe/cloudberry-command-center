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

package app

import (
	"net/http"
	"time"

	"github.com/apache/cloudberry-command-center/internal/audit"
	"github.com/apache/cloudberry-command-center/internal/hba"
)

// recoverHBA undoes a change of pg_hba.conf that the last stop interrupted.
func (app *AgentApp) recoverHBA(service *hba.Service) {
	for {
		result, err := service.Recover()
		if result != "" {
			entry := audit.Entry{
				Time: time.Now(), User: "system", Role: "system", Action: "action.save-pg-hba",
				Target: "pg_hba.conf " + result, Outcome: "success", Status: http.StatusOK,
			}
			app.L().Warnf("hba: %s", result)
			if auditErr := app.auditLog().Append(entry); auditErr != nil {
				app.L().Warnf("hba: write the audit log: %v", auditErr)
			}
		}
		if err == nil {
			return
		}
		app.L().Warnf("hba: undo the interrupted change: %v", err)
		time.Sleep(10 * time.Second)
	}
}
