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

package alerts

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/apache/cloudberry-command-center/internal/config"
)

func TestBackupRules(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	ago := func(days int) *time.Time { at := now.AddDate(0, 0, -days); return &at }
	snapshot := Snapshot{Time: now, Backups: []BackupSample{
		{ScheduleID: "s1", Schedule: "nightly", Database: "sales", Failed: "exit code 2"},
		{ScheduleID: "s2", Schedule: "weekly", Database: "hr", Missed: "Command Center was not running"},
		{Database: "sales", Since: ago(6)},
		{Database: "hr", Since: ago(7)},
		{Database: "crm", Since: ago(9), Never: true},
		{Database: "scratch"},
	}}
	cfg := config.DefaultAlertsConfig()
	findings := EvaluateSnapshot(snapshot, cfg)
	var got []string
	for _, finding := range findings {
		got = append(got, finding.Fingerprint)
	}
	assert.Equal(t, []string{
		"backup_failed:schedule=s1", "backup_missed:schedule=s2",
		"backup_overdue:database=hr", "backup_overdue:database=crm",
	}, got)
	require.Len(t, findings, 4)
	assert.Equal(t, "critical", findings[0].Severity)
	assert.Contains(t, findings[0].Detail, "exit code 2")
	assert.Equal(t, 7.0, findings[2].Value)
	assert.Equal(t, "days", findings[2].Unit)
	assert.Contains(t, findings[3].Title, "no successful backup")

	snapshot.UnavailableRules = []string{"backup_failed", "backup_missed", "backup_overdue"}
	assert.Empty(t, EvaluateSnapshot(snapshot, cfg))
}
