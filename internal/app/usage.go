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
	"context"

	"github.com/apache/cloudberry-command-center/internal/audit"
	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/usage"
)

func (app *AgentApp) configureUsage() {
	app.usageService = usage.NewService(app.Config, app.databaseRoleGroups)
	switch {
	case app.usageService == nil:
		app.usageSchedulerMessage = "Scheduled reports need the query history: add a type: clickhouse target to writers.targets and restart the coordinator."
		return
	case app.Config.UsageReports.StateFile == "":
		app.usageSchedulerMessage = "Scheduled reports are off: set usage_reports.state_file in the configuration file and restart the coordinator."
		return
	}
	scheduler, err := usage.NewScheduler(app.L(), app.Config.ClusterID, app.Config.UsageReports.StateFile, app.usageService, app.alertService, app.auditUsageReport)
	if err != nil {
		// Starting without the file would lose the reports, and send some twice.
		app.L().Errorf("usage reports are off: %v", err)
		app.usageSchedulerMessage = "Scheduled reports are off: usage_reports.state_file cannot be read. See the server log."
		return
	}
	app.usageScheduler = scheduler
}

func (app *AgentApp) auditUsageReport(target, outcome string) {
	entry := audit.Entry{User: "usage-reports", Role: "system", Action: "usage_report.send", Target: target, Outcome: "success"}
	if outcome != usage.RunSent && outcome != usage.RunPartial {
		entry.Outcome = "failure"
	}
	if err := app.auditLog().Append(entry); err != nil {
		app.L().Warnf("audit log append failed: %v", err)
	}
}

// databaseRoleGroups returns the direct groups of each database role.
func (app *AgentApp) databaseRoleGroups(ctx context.Context) (map[string][]string, error) {
	roles, err := authn.ListDatabaseRoles(ctx, app.Config.CoordinatorConnection, app.Config.Auth)
	if err != nil {
		return nil, err
	}
	groups := make(map[string][]string, len(roles))
	for i := range roles {
		groups[roles[i].Name] = roles[i].MemberOf
	}
	return groups, nil
}
