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

package gp

import (
	"strings"
	"time"

	"github.com/apache/cloudberry-command-center/internal/storage"
)

// PostgresProcessesKey is the number of postgres processes whose limits were
// read. It is missing on a host without a running database.
const PostgresProcessesKey = "limits.postgres_processes"

// SkippedCheck is a check that this run could not do, and why.
type SkippedCheck struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Reason string `json:"reason"`
}

// HostCheckReport is the result of checking one host without a cluster.
type HostCheckReport struct {
	GeneratedAt time.Time            `json:"generatedAt"`
	Hostname    string               `json:"hostname"`
	Summary     ConfigAdvisorSummary `json:"summary"`
	Checks      []ConfigAdvisorCheck `json:"checks"`
	Skipped     []SkippedCheck       `json:"skipped"`
}

// CheckHost runs the Config Advisor's OS checks on one host, without a
// database. The disk checks need the planned data directories.
func CheckHost(info *storage.HostOSInfo, memory *storage.HostMemoryInfo, dataDirs []string) *HostCheckReport {
	hosts := []*osAdvisorHost{{
		Hostname:         info.Hostname,
		Values:           info.Values,
		MemoryTotalBytes: memory.MemoryTotalBytes,
		SwapTotalBytes:   memory.SwapTotalBytes,
		DataDirs:         dataDirs,
	}}
	report := &HostCheckReport{
		GeneratedAt: time.Now(),
		Hostname:    info.Hostname,
		Checks:      osSystemChecks(hosts),
		Skipped: []SkippedCheck{
			{"os.port_range", "Ephemeral port range", "needs the segment ports of a running cluster"},
			{"os.host_consistency", "OS configuration consistency", "compares the hosts of a running cluster"},
			{"database", "Database settings", "needs a running cluster"},
		},
	}
	if len(dataDirs) > 0 {
		report.Checks = append(report.Checks, osDiskChecks(hosts)...)
	} else {
		report.Skipped = append(report.Skipped, SkippedCheck{
			"os.disk", "Data directory filesystem, read-ahead and I/O scheduler", "needs --data-dir",
		})
	}
	if info.Values[PostgresProcessesKey] == "" {
		for i := range report.Checks {
			if strings.HasPrefix(report.Checks[i].ID, "os.limit.") {
				report.Checks[i].Reason = "No postgres process was found, so these are the limits of the shell that started the check. Run it as the database user."
			}
		}
	}
	report.Summary = sortAndSummarize(report.Checks)
	return report
}
