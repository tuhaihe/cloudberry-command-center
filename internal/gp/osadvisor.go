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
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/apache/cloudberry-command-center/internal/storage"
)

const osAdvisorDocsURL = "https://cloudberry.apache.org/docs/deployment/prepare-to-deploy/"

type HostConfigAdvisorReport struct {
	GeneratedAt   time.Time                  `json:"generatedAt"`
	Summary       ConfigAdvisorSummary       `json:"summary"`
	Checks        []ConfigAdvisorCheck       `json:"checks"`
	MatrixColumns []ConfigMatrixColumn       `json:"matrixColumns"`
	MatrixRows    []ConfigMatrixRow          `json:"matrixRows"`
	MemoryBasis   []ConfigAdvisorMemoryBasis `json:"memoryBasis"`
	HostCount     int                        `json:"hostCount"`
}

type osAdvisorHost struct {
	Hostname         string
	Values           map[string]string
	MemoryTotalBytes uint64
	SwapTotalBytes   uint64
	PrimaryIDs       []int
	MirrorCount      int
	DataDirs         []string
}

type osSegmentRow struct {
	Content  int    `db:"content"`
	Hostname string `db:"hostname"`
	Role     string `db:"role"`
	Port     int    `db:"port"`
	DataDir  string `db:"data_dir"`
}

var osMatrixSettings = []struct {
	Name  string
	Label string
}{
	{"kernel.shmall", "shmall"},
	{"kernel.shmmax", "shmmax"},
	{"kernel.shmmni", "shmmni"},
	{"vm.overcommit_memory", "overcommit memory"},
	{"vm.overcommit_ratio", "overcommit ratio"},
	{"vm.min_free_kbytes", "min free kB"},
	{"vm.dirty_ratio", "dirty ratio"},
	{"vm.dirty_background_ratio", "dirty bg ratio"},
	{"net.ipv4.ip_local_port_range", "local port range"},
	{"net.ipv4.ipfrag_high_thresh", "ipfrag high"},
	{"net.ipv4.ipfrag_low_thresh", "ipfrag low"},
	{"net.ipv4.ipfrag_time", "ipfrag time"},
	{"transparent_hugepage.enabled", "THP"},
	{"limits.nofile.soft", "nofile soft"},
	{"limits.nofile.hard", "nofile hard"},
	{"limits.nproc.hard", "nproc hard"},
	{"limits.core.soft", "core soft"},
	{"data_disk.scheduler", "data disk scheduler"},
	{"data_disk.read_ahead_kb", "data disk readahead"},
}

const osSegmentsQ = `
SELECT content,
       COALESCE(hostname, '') AS hostname,
       role::text AS role,
       port,
       COALESCE(datadir, '') AS data_dir
FROM gp_segment_configuration
ORDER BY content, role`

func GetHostConfigAdvisorReport(ctx context.Context, osInfos []*storage.HostOSInfo, hostMemory []*storage.HostMemoryInfo) (*HostConfigAdvisorReport, error) {
	currentDB, err := currentGPConnection()
	if err != nil {
		return nil, err
	}
	segmentRows := make([]osSegmentRow, 0)
	if err := currentDB.ExecQuery(ctx, osSegmentsQ, &segmentRows); err != nil {
		return nil, fmt.Errorf("query segment configuration for OS advisor: %w", err)
	}

	byHost := make(map[string]*osAdvisorHost)
	for _, info := range osInfos {
		if info == nil {
			continue
		}
		byHost[info.Hostname] = &osAdvisorHost{
			Hostname: info.Hostname,
			Values:   info.Values,
		}
	}
	for _, memory := range hostMemory {
		if memory == nil {
			continue
		}
		if host, ok := byHost[memory.Hostname]; ok {
			host.MemoryTotalBytes = memory.MemoryTotalBytes
			host.SwapTotalBytes = memory.SwapTotalBytes
		}
	}

	configuredPorts := make(map[int]struct{})
	for _, row := range segmentRows {
		if row.Port > 0 {
			configuredPorts[row.Port] = struct{}{}
		}
		host, ok := byHost[row.Hostname]
		if !ok {
			continue
		}
		if row.Role == "p" && row.Content >= 0 {
			host.PrimaryIDs = append(host.PrimaryIDs, row.Content)
		}
		if row.Role == "m" {
			host.MirrorCount++
		}
		if row.DataDir != "" {
			host.DataDirs = append(host.DataDirs, row.DataDir)
		}
	}
	ports := make([]int, 0, len(configuredPorts))
	for port := range configuredPorts {
		ports = append(ports, port)
	}
	sort.Ints(ports)

	hostnames := make([]string, 0, len(byHost))
	for hostname := range byHost {
		hostnames = append(hostnames, hostname)
	}
	sort.Strings(hostnames)
	hosts := make([]*osAdvisorHost, 0, len(hostnames))
	for _, hostname := range hostnames {
		host := byHost[hostname]
		sort.Ints(host.PrimaryIDs)
		host.DataDirs = uniqueStrings(host.DataDirs)
		hosts = append(hosts, host)
	}

	report := &HostConfigAdvisorReport{
		GeneratedAt:   time.Now(),
		HostCount:     len(hosts),
		Checks:        make([]ConfigAdvisorCheck, 0),
		MatrixColumns: make([]ConfigMatrixColumn, 0, len(osMatrixSettings)),
		MatrixRows:    make([]ConfigMatrixRow, 0, len(hosts)),
		MemoryBasis:   make([]ConfigAdvisorMemoryBasis, 0),
	}
	for _, setting := range osMatrixSettings {
		report.MatrixColumns = append(report.MatrixColumns, ConfigMatrixColumn{
			Name: setting.Name, Label: setting.Label, Unit: "",
		})
	}
	for _, host := range hosts {
		row := ConfigMatrixRow{
			Host: host.Hostname, Role: "segment", SegmentIDs: host.PrimaryIDs,
			Values: make(map[string]string, len(osMatrixSettings)),
		}
		if len(host.PrimaryIDs) == 0 {
			row.Role = "coordinator"
		}
		for _, setting := range osMatrixSettings {
			value := osMatrixSettingValue(host, setting.Name)
			if value == "" {
				value = "—"
			}
			row.Values[setting.Name] = value
		}
		report.MatrixRows = append(report.MatrixRows, row)
		if host.MemoryTotalBytes > 0 && len(host.PrimaryIDs) > 0 {
			maxActing := len(host.PrimaryIDs) + host.MirrorCount
			report.MemoryBasis = append(report.MemoryBasis, calculateMemoryBasis(
				host.Hostname, host.MemoryTotalBytes, host.SwapTotalBytes,
				len(host.PrimaryIDs), host.MirrorCount, maxActing,
			))
		}
	}

	report.Checks = append(osSystemChecks(hosts), osDiskChecks(hosts)...)
	report.Checks = append(report.Checks, osPortRangeCheck(hosts, ports), osHostConsistencyCheck(hosts))
	report.Summary = sortAndSummarize(report.Checks)
	return report, nil
}

// osSystemChecks need only the host itself.
func osSystemChecks(hosts []*osAdvisorHost) []ConfigAdvisorCheck {
	return []ConfigAdvisorCheck{
		osSharedMemoryCheck(hosts),
		osOvercommitCheck(hosts),
		osMinFreeCheck(hosts),
		osDirtyPageCheck(hosts),
		osIPFragCheck(hosts),
		osSocketBufferCheck(hosts),
		osProcessLimitCheck(hosts, "nofile", 524288, 524288, false),
		osProcessLimitCheck(hosts, "nproc", 131072, 131072, false),
		osProcessLimitCheck(hosts, "core", -1, -1, true),
		osTHPCheck(hosts),
		osSELinuxCheck(hosts),
		osRemoveIPCCheck(hosts),
		osSSHDCheck(hosts),
		osNTPCheck(hosts),
	}
}

// osDiskChecks also need the data directories.
func osDiskChecks(hosts []*osAdvisorHost) []ConfigAdvisorCheck {
	return []ConfigAdvisorCheck{
		osFilesystemCheck(hosts),
		osReadAheadCheck(hosts),
		osSchedulerCheck(hosts),
	}
}

func osMatrixSettingValue(host *osAdvisorHost, name string) string {
	switch name {
	case "data_disk.scheduler", "data_disk.read_ahead_kb":
		mounts := hostDataMounts(host)
		if len(mounts) == 0 {
			return ""
		}
		suffix := ".scheduler"
		if name == "data_disk.read_ahead_kb" {
			suffix = ".read_ahead_kb"
		}
		return host.Values["disk."+mounts[0]+suffix]
	default:
		return host.Values[name]
	}
}

func osText(host *osAdvisorHost, key string) string {
	if value := host.Values[key]; value != "" {
		return value
	}
	return "—"
}

func osInt(host *osAdvisorHost, key string) (int64, bool) {
	value, ok := host.Values[key]
	if !ok {
		return 0, false
	}
	parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return 0, false
	}
	return parsed, true
}

func osUint(host *osAdvisorHost, key string) (uint64, bool) {
	value, ok := host.Values[key]
	if !ok {
		return 0, false
	}
	parsed, err := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return 0, false
	}
	return parsed, true
}

func osSeverityFromCounts(failed, unknown, total int) string {
	if total == 0 || unknown == total {
		return "unknown"
	}
	if failed > 0 {
		return "warning"
	}
	if unknown > 0 {
		return "unknown"
	}
	return "ok"
}

func osHostConsistencyCheck(hosts []*osAdvisorHost) ConfigAdvisorCheck {
	diffs := make([]ConfigAdvisorDetail, 0)
	checked := 0
	for _, setting := range osMatrixSettings {
		values := make(map[string]struct{})
		for _, host := range hosts {
			value := osMatrixSettingValue(host, setting.Name)
			if value != "" {
				values[value] = struct{}{}
			}
		}
		if len(values) == 0 {
			continue
		}
		checked++
		if len(values) > 1 {
			_ = setting
			diffs = append(diffs, ConfigAdvisorDetail{Label: setting.Name, Value: fmt.Sprintf("%d distinct values across hosts", len(values))})
		}
	}
	severity := "ok"
	reason := "All hosts report the same values for the OS settings in the matrix."
	if len(diffs) > 0 {
		severity = "warning"
		reason = "Some OS settings differ between hosts; use the hosts × settings matrix to find the outlier."
	}
	return ConfigAdvisorCheck{
		ID: "os.host_consistency", Setting: "OS host consistency",
		Title: "OS configuration consistency", Severity: severity,
		Current:     fmt.Sprintf("%d OS settings compared across %d hosts", checked, len(hosts)),
		Recommended: "identical values on all hosts in the same role",
		Reason:      reason, DocURL: osAdvisorDocsURL, Details: diffs,
	}
}

func absInt64(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
}
