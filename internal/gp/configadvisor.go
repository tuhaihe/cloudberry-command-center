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
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/apache/cloudberry-command-center/internal/storage"
)

const (
	configAdvisorMemoryDocURL = "https://cloudberry.apache.org/docs/performance/memory-overview/"
)

type ConfigAdvisorDetail struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type ConfigAdvisorCheck struct {
	ID          string                `json:"id"`
	Setting     string                `json:"setting"`
	Title       string                `json:"title"`
	Severity    string                `json:"severity"`
	Current     string                `json:"current"`
	Recommended string                `json:"recommended"`
	Reason      string                `json:"reason"`
	Fix         string                `json:"fix"`
	DocURL      string                `json:"docUrl"`
	Details     []ConfigAdvisorDetail `json:"details"`
}

type ConfigAdvisorSummary struct {
	Total    int `json:"total"`
	OK       int `json:"ok"`
	Info     int `json:"info"`
	Warning  int `json:"warning"`
	Critical int `json:"critical"`
	Unknown  int `json:"unknown"`
}

type ConfigMatrixColumn struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Unit  string `json:"unit"`
}

type ConfigMatrixRow struct {
	Host       string            `json:"host"`
	Role       string            `json:"role"`
	SegmentIDs []int             `json:"segmentIds"`
	Values     map[string]string `json:"values"`
}

type ConfigAdvisorMemoryBasis struct {
	Hostname           string  `json:"hostname"`
	MemoryTotalBytes   uint64  `json:"memoryTotalBytes"`
	SwapTotalBytes     uint64  `json:"swapTotalBytes"`
	PrimarySegments    int     `json:"primarySegments"`
	MirrorSegments     int     `json:"mirrorSegments"`
	MaxActingPrimaries int     `json:"maxActingPrimaries"`
	GPVmemGB           float64 `json:"gpVmemGB"`
	RecommendedMB      int64   `json:"recommendedLimitMB"`
}

type ConfigAdvisorReport struct {
	GeneratedAt        time.Time                  `json:"generatedAt"`
	Summary            ConfigAdvisorSummary       `json:"summary"`
	Checks             []ConfigAdvisorCheck       `json:"checks"`
	MatrixColumns      []ConfigMatrixColumn       `json:"matrixColumns"`
	MatrixRows         []ConfigMatrixRow          `json:"matrixRows"`
	MemoryBasis        []ConfigAdvisorMemoryBasis `json:"memoryBasis"`
	MissingMemoryHosts []string                   `json:"missingMemoryHosts,omitempty"`
}

type configAdvisorSettingDef struct {
	Name  string
	Label string
	Unit  string
}

var configAdvisorSettings = []configAdvisorSettingDef{
	{Name: "gp_vmem_protect_limit", Label: "VMEM protect limit", Unit: "MB"},
	{Name: "statement_mem", Label: "statement_mem", Unit: "kB"},
	{Name: "max_statement_mem", Label: "max_statement_mem", Unit: "kB"},
	{Name: "shared_buffers", Label: "shared_buffers", Unit: "32kB"},
	{Name: "gp_resource_manager", Label: "Resource manager", Unit: ""},
	{Name: "max_connections", Label: "max_connections", Unit: ""},
}

type configAdvisorSegmentRow struct {
	Content  int    `db:"content"`
	Hostname string `db:"hostname"`
	Role     string `db:"role"`
}

type configAdvisorParamRow struct {
	SegmentID int    `db:"segment_id"`
	Name      string `db:"name"`
	Value     string `db:"value"`
}

const configAdvisorSegmentsQ = `
SELECT content AS content, COALESCE(hostname, '') AS hostname, role::text AS role
FROM gp_segment_configuration
ORDER BY content, role`

const configAdvisorParamsQ = `
SELECT paramsegment AS segment_id, paramname AS name, paramvalue AS value
FROM gp_toolkit.gp_param_settings()
WHERE paramname IN (
  'gp_vmem_protect_limit',
  'statement_mem',
  'max_statement_mem',
  'shared_buffers',
  'gp_resource_manager',
  'max_connections'
)
ORDER BY paramname, paramsegment`

// GetConfigAdvisorReport evaluates database-level configuration rules and
// builds a host x setting matrix. hostMemory is optional; without it the
// formula-based memory checks are reported as unknown.
func GetConfigAdvisorReport(ctx context.Context, hostMemory []*storage.HostMemoryInfo) (*ConfigAdvisorReport, error) {
	currentDB, err := currentGPConnection()
	if err != nil {
		return nil, err
	}
	settings, err := GetGpSettings(ctx, 5*time.Minute)
	if err != nil {
		return nil, fmt.Errorf("query coordinator settings: %w", err)
	}
	coordinatorSettings := make(map[string]GpSetting, len(settings))
	for _, setting := range settings {
		coordinatorSettings[setting.Name] = setting
	}

	segments := make([]configAdvisorSegmentRow, 0)
	if err := currentDB.ExecQuery(ctx, configAdvisorSegmentsQ, &segments); err != nil {
		return nil, fmt.Errorf("query segment configuration: %w", err)
	}
	params := make([]configAdvisorParamRow, 0)
	if err := currentDB.ExecQuery(ctx, configAdvisorParamsQ, &params); err != nil {
		return nil, fmt.Errorf("query segment parameter settings: %w", err)
	}

	report := &ConfigAdvisorReport{
		GeneratedAt:   time.Now(),
		Checks:        make([]ConfigAdvisorCheck, 0),
		MatrixColumns: make([]ConfigMatrixColumn, 0, len(configAdvisorSettings)),
		MatrixRows:    make([]ConfigMatrixRow, 0),
		MemoryBasis:   make([]ConfigAdvisorMemoryBasis, 0),
	}
	for _, definition := range configAdvisorSettings {
		unit := definition.Unit
		if setting, ok := coordinatorSettings[definition.Name]; ok && setting.Unit != "" {
			unit = setting.Unit
		}
		report.MatrixColumns = append(report.MatrixColumns, ConfigMatrixColumn{
			Name: definition.Name, Label: definition.Label, Unit: unit,
		})
	}

	coordinatorHost := ""
	primaryByHost := make(map[string][]int)
	mirrorContentsByHost := make(map[string][]int)
	primaryHostByContent := make(map[int]string)
	seen := make(map[string]bool)
	for _, segment := range segments {
		if segment.Content == -1 && segment.Role == "p" {
			coordinatorHost = segment.Hostname
			continue
		}
		if segment.Content < 0 {
			continue
		}
		// Count each content once per host and role, even if the input
		// lists a segment twice.
		key := fmt.Sprintf("%s|%s|%d", segment.Hostname, segment.Role, segment.Content)
		if seen[key] {
			continue
		}
		seen[key] = true
		switch segment.Role {
		case "p":
			primaryByHost[segment.Hostname] = append(primaryByHost[segment.Hostname], segment.Content)
			primaryHostByContent[segment.Content] = segment.Hostname
		case "m":
			mirrorContentsByHost[segment.Hostname] = append(mirrorContentsByHost[segment.Hostname], segment.Content)
		}
	}
	if coordinatorHost == "" {
		coordinatorHost = "coordinator"
	}
	segmentHostnames := make([]string, 0, len(primaryByHost))
	for hostname := range primaryByHost {
		segmentHostnames = append(segmentHostnames, hostname)
	}
	sort.Strings(segmentHostnames)
	for hostname := range primaryByHost {
		sort.Ints(primaryByHost[hostname])
	}

	paramsBySegment := make(map[string]map[int]string)
	for _, param := range params {
		if paramsBySegment[param.Name] == nil {
			paramsBySegment[param.Name] = make(map[int]string)
		}
		paramsBySegment[param.Name][param.SegmentID] = param.Value
	}

	coordinatorValues := make(map[string]string, len(configAdvisorSettings))
	for _, definition := range configAdvisorSettings {
		if setting, ok := coordinatorSettings[definition.Name]; ok {
			coordinatorValues[definition.Name] = setting.Setting
		}
	}
	report.MatrixRows = append(report.MatrixRows, ConfigMatrixRow{
		Host: coordinatorHost, Role: "coordinator", SegmentIDs: []int{}, Values: coordinatorValues,
	})
	for _, hostname := range segmentHostnames {
		row := ConfigMatrixRow{
			Host: hostname, Role: "segment", SegmentIDs: primaryByHost[hostname],
			Values: make(map[string]string, len(configAdvisorSettings)),
		}
		for _, definition := range configAdvisorSettings {
			values := make([]string, 0, len(primaryByHost[hostname]))
			seen := make(map[string]struct{})
			for _, segmentID := range primaryByHost[hostname] {
				value := paramsBySegment[definition.Name][segmentID]
				if value == "" {
					value = "—"
				}
				if _, ok := seen[value]; ok {
					continue
				}
				seen[value] = struct{}{}
				values = append(values, value)
			}
			sort.Strings(values)
			if len(values) == 0 {
				row.Values[definition.Name] = "—"
			} else {
				row.Values[definition.Name] = strings.Join(values, " / ")
			}
		}
		report.MatrixRows = append(report.MatrixRows, row)
	}

	memoryByHost := make(map[string]*storage.HostMemoryInfo, len(hostMemory))
	for _, memory := range hostMemory {
		if memory != nil {
			memoryByHost[memory.Hostname] = memory
		}
	}
	for _, hostname := range segmentHostnames {
		memory := memoryByHost[hostname]
		primaryCount := len(primaryByHost[hostname])
		mirrorCount := len(mirrorContentsByHost[hostname])
		if memory == nil || memory.MemoryTotalBytes == 0 || primaryCount == 0 {
			report.MissingMemoryHosts = append(report.MissingMemoryHosts, hostname)
			continue
		}
		maxActing := primaryCount + maxPromotedOnHostFailure(mirrorContentsByHost[hostname], primaryHostByContent)
		basis := calculateMemoryBasis(hostname, memory.MemoryTotalBytes, memory.SwapTotalBytes, primaryCount, mirrorCount, maxActing)
		report.MemoryBasis = append(report.MemoryBasis, basis)
	}
	sort.SliceStable(report.MemoryBasis, func(i, j int) bool {
		return report.MemoryBasis[i].Hostname < report.MemoryBasis[j].Hostname
	})

	report.Checks = append(report.Checks, buildVmemCheck(coordinatorSettings, report.MemoryBasis, report.MissingMemoryHosts)...)
	report.Checks = append(report.Checks, buildStatementMemoryChecks(coordinatorSettings)...)
	report.Checks = append(report.Checks, buildMaxConnectionsCheck(coordinatorSettings, primaryByHost, paramsBySegment)...)
	report.Checks = append(report.Checks, buildSegmentConsistencyChecks(primaryByHost, paramsBySegment)...)
	report.Checks = append(report.Checks, buildSharedBuffersCheck(coordinatorSettings, report.MemoryBasis)...)
	report.Summary = sortAndSummarize(report.Checks)
	return report, nil
}

// sortAndSummarize orders the checks by severity and counts them.
func sortAndSummarize(checks []ConfigAdvisorCheck) ConfigAdvisorSummary {
	sort.SliceStable(checks, func(i, j int) bool {
		left, right := checks[i], checks[j]
		if severityOrder(left.Severity) != severityOrder(right.Severity) {
			return severityOrder(left.Severity) < severityOrder(right.Severity)
		}
		return left.ID < right.ID
	})
	summary := ConfigAdvisorSummary{}
	for _, check := range checks {
		summary.Total++
		switch check.Severity {
		case "ok":
			summary.OK++
		case "info":
			summary.Info++
		case "warning":
			summary.Warning++
		case "critical":
			summary.Critical++
		default:
			summary.Unknown++
		}
	}
	return summary
}

func calculateMemoryBasis(hostname string, memoryBytes, swapBytes uint64, primaryCount, mirrorCount, maxActing int) ConfigAdvisorMemoryBasis {
	ramGB := float64(memoryBytes) / (1024 * 1024 * 1024)
	swapGB := float64(swapBytes) / (1024 * 1024 * 1024)
	denominator := 1.7
	if ramGB >= 256 {
		denominator = 1.17
	}
	gpVmemGB := ((swapGB + ramGB) - (7.5 + 0.05*ramGB)) / denominator
	if gpVmemGB < 0 {
		gpVmemGB = 0
	}
	recommended := int64(0)
	if maxActing > 0 {
		recommended = int64(math.Floor(gpVmemGB / float64(maxActing) * 1024))
	}
	return ConfigAdvisorMemoryBasis{
		Hostname: hostname, MemoryTotalBytes: memoryBytes, SwapTotalBytes: swapBytes,
		PrimarySegments: primaryCount, MirrorSegments: mirrorCount, MaxActingPrimaries: maxActing,
		GPVmemGB: gpVmemGB, RecommendedMB: recommended,
	}
}

func buildVmemCheck(settings map[string]GpSetting, basis []ConfigAdvisorMemoryBasis, missingHosts []string) []ConfigAdvisorCheck {
	setting, ok := settings["gp_vmem_protect_limit"]
	current, currentOK := settingToMB(setting, "gp_vmem_protect_limit")
	currentText := "—"
	if ok {
		currentText = setting.Setting + " MB"
	}
	if len(basis) == 0 || !currentOK {
		reason := "Host memory or swap data is not available yet; cannot calculate the recommended VMEM protection limit."
		return []ConfigAdvisorCheck{{
			ID: "gp_vmem_protect_limit", Setting: "gp_vmem_protect_limit",
			Title: "VMEM protection limit", Severity: "unknown",
			Current: currentText, Recommended: "needs host memory data",
			Reason: reason, DocURL: configAdvisorMemoryDocURL,
		}}
	}

	var recommended int64 = -1
	var basisHost *ConfigAdvisorMemoryBasis
	for i := range basis {
		if basis[i].RecommendedMB <= 0 {
			continue
		}
		if recommended < 0 || basis[i].RecommendedMB < recommended {
			recommended = basis[i].RecommendedMB
			basisHost = &basis[i]
		}
	}
	if recommended <= 0 || basisHost == nil {
		return []ConfigAdvisorCheck{{
			ID: "gp_vmem_protect_limit", Setting: "gp_vmem_protect_limit",
			Title: "VMEM protection limit", Severity: "unknown",
			Current: currentText, Recommended: "needs host memory data",
			Reason: "Host memory data was found but the memory formula did not produce a positive recommendation.",
			DocURL: configAdvisorMemoryDocURL,
		}}
	}
	details := []ConfigAdvisorDetail{
		{Label: "Formula input", Value: fmt.Sprintf("%s: RAM %.2f GB, swap %.2f GB", basisHost.Hostname, float64(basisHost.MemoryTotalBytes)/(1024*1024*1024), float64(basisHost.SwapTotalBytes)/(1024*1024*1024))},
		{Label: "Max acting primaries", Value: fmt.Sprintf("%d (%d primary + %d mirror)", basisHost.MaxActingPrimaries, basisHost.PrimarySegments, basisHost.MirrorSegments)},
		{Label: "Calculated gp_vmem", Value: fmt.Sprintf("%.2f GB", basisHost.GPVmemGB)},
	}
	if len(missingHosts) > 0 {
		details = append(details, ConfigAdvisorDetail{Label: "Memory data missing", Value: strings.Join(missingHosts, ", ")})
	}
	severity := "ok"
	reason := fmt.Sprintf("Current value is within 25%% of the formula estimate %d MB for the lowest-memory segment host.", recommended)
	ratio := current / float64(recommended)
	if ratio > 1.25 {
		severity = "critical"
		reason = fmt.Sprintf("Current value is %.2fx the formula estimate %d MB. An oversized VMEM protection limit can let workloads over-allocate memory and fail under memory pressure.", ratio, recommended)
	}
	return []ConfigAdvisorCheck{{
		ID: "gp_vmem_protect_limit", Setting: "gp_vmem_protect_limit",
		Title: "VMEM protection limit", Severity: severity,
		Current: fmt.Sprintf("%.0f MB", current), Recommended: fmt.Sprintf("%d MB", recommended),
		Reason: reason,
		Fix:    fmt.Sprintf("gpconfig -c gp_vmem_protect_limit -v %d\ngpstop -ra", recommended),
		DocURL: configAdvisorMemoryDocURL, Details: details,
	}}
}

func buildStatementMemoryChecks(settings map[string]GpSetting) []ConfigAdvisorCheck {
	statement, statementOK := settingToMB(settings["statement_mem"], "statement_mem")
	maxStatement, maxOK := settingToMB(settings["max_statement_mem"], "max_statement_mem")
	vmem, vmemOK := settingToMB(settings["gp_vmem_protect_limit"], "gp_vmem_protect_limit")
	if !statementOK || !maxOK || !vmemOK {
		return []ConfigAdvisorCheck{{
			ID: "statement_mem", Setting: "statement_mem",
			Title: "Statement memory bounds", Severity: "unknown",
			Current: "—", Recommended: "≤ max_statement_mem",
			Reason: "One or more memory settings are missing from pg_settings.",
			DocURL: configAdvisorMemoryDocURL,
		}}
	}
	checks := make([]ConfigAdvisorCheck, 0, 2)
	statementSeverity := "ok"
	statementReason := "statement_mem is within max_statement_mem and the VMEM protection limit."
	if statement > maxStatement {
		statementSeverity = "critical"
		statementReason = "statement_mem is greater than max_statement_mem; a single statement can exceed the configured maximum."
	} else if statement > vmem*0.9 {
		statementSeverity = "warning"
		statementReason = "statement_mem is above 90% of gp_vmem_protect_limit, leaving little room for concurrent work."
	}
	checks = append(checks, ConfigAdvisorCheck{
		ID: "statement_mem", Setting: "statement_mem",
		Title: "Statement memory bounds", Severity: statementSeverity,
		Current:     fmt.Sprintf("%.1f MB", statement),
		Recommended: fmt.Sprintf("≤ max_statement_mem (%0.1f MB) and ≤ 90%% of vmem (%0.1f MB)", maxStatement, vmem*0.9),
		Reason:      statementReason,
		Fix: func() string {
			if statementSeverity == "ok" {
				return ""
			}
			return fmt.Sprintf("gpconfig -c statement_mem -v %dMB", int64(math.Floor(math.Min(maxStatement, vmem*0.9))))
		}(),
		DocURL: configAdvisorMemoryDocURL,
	})
	maxSeverity := "ok"
	maxReason := "max_statement_mem does not exceed gp_vmem_protect_limit."
	if maxStatement > vmem {
		maxSeverity = "warning"
		maxReason = "max_statement_mem is greater than gp_vmem_protect_limit; the per-statement ceiling cannot fit inside a segment's protection limit."
	}
	checks = append(checks, ConfigAdvisorCheck{
		ID: "max_statement_mem", Setting: "max_statement_mem",
		Title: "Maximum statement memory", Severity: maxSeverity,
		Current:     fmt.Sprintf("%.1f MB", maxStatement),
		Recommended: fmt.Sprintf("≤ gp_vmem_protect_limit (%0.1f MB)", vmem),
		Reason:      maxReason,
		Fix: func() string {
			if maxSeverity == "ok" {
				return ""
			}
			return fmt.Sprintf("gpconfig -c max_statement_mem -v %dMB", int64(math.Floor(vmem)))
		}(),
		DocURL: configAdvisorMemoryDocURL,
	})
	return checks
}

func buildMaxConnectionsCheck(coordinatorSettings map[string]GpSetting, primaryByHost map[string][]int, params map[string]map[int]string) []ConfigAdvisorCheck {
	coordinatorText := coordinatorSettings["max_connections"].Setting
	coordinatorValue, _ := strconv.Atoi(coordinatorText)
	segmentValues := make([]int, 0)
	segmentText := make([]string, 0)
	for _, ids := range primaryByHost {
		for _, id := range ids {
			text := params["max_connections"][id]
			value, err := strconv.Atoi(text)
			if err != nil {
				continue
			}
			segmentValues = append(segmentValues, value)
			segmentText = append(segmentText, text)
		}
	}
	sort.Strings(segmentText)
	severity := "ok"
	reason := fmt.Sprintf("Segment max_connections (%s) is at least the coordinator value (%d).", strings.Join(uniqueStrings(segmentText), ", "), coordinatorValue)
	if len(segmentValues) == 0 || coordinatorValue <= 0 {
		severity = "unknown"
		reason = "Could not compare max_connections because coordinator or segment values are unavailable."
	} else {
		minSegment := segmentValues[0]
		for _, value := range segmentValues {
			if value < minSegment {
				minSegment = value
			}
		}
		if minSegment < coordinatorValue {
			severity = "warning"
			reason = fmt.Sprintf("A primary segment allows only %d connections, below the coordinator max_connections of %d.", minSegment, coordinatorValue)
		}
	}
	check := ConfigAdvisorCheck{
		ID: "max_connections", Setting: "max_connections",
		Title: "max_connections capacity", Severity: severity,
		Current:     fmt.Sprintf("coordinator %d; segments %s", coordinatorValue, strings.Join(uniqueStrings(segmentText), ", ")),
		Recommended: "segment value ≥ coordinator max_connections",
		Reason:      reason,
		DocURL:      "https://cloudberry.apache.org/docs/performance/manage-resources/",
	}
	if severity != "ok" && severity != "unknown" {
		check.Fix = fmt.Sprintf("gpconfig -c max_connections -v %d -m %d", coordinatorValue, coordinatorValue)
	}
	return []ConfigAdvisorCheck{check}
}

func buildSegmentConsistencyChecks(primaryByHost map[string][]int, params map[string]map[int]string) []ConfigAdvisorCheck {
	inconsistent := make([]string, 0)
	checks := make([]ConfigAdvisorCheck, 0)
	segmentCount := 0
	for _, ids := range primaryByHost {
		segmentCount += len(ids)
	}
	for _, definition := range configAdvisorSettings {
		valuesBySegment := params[definition.Name]
		uniqueBySegment := make(map[string]int)
		values := make([]string, 0)
		for _, ids := range primaryByHost {
			for _, id := range ids {
				value := valuesBySegment[id]
				if _, ok := uniqueBySegment[value]; !ok {
					values = append(values, value)
				}
				uniqueBySegment[value]++
			}
		}
		if len(values) <= 1 {
			continue
		}
		inconsistent = append(inconsistent, definition.Name)
		sort.Strings(values)
		mostCommon := mostCommonValue(uniqueBySegment)
		checks = append(checks, ConfigAdvisorCheck{
			ID: "consistency:" + definition.Name, Setting: definition.Name,
			Title: "Segment consistency: " + definition.Name, Severity: "warning",
			Current: strings.Join(values, " / "), Recommended: "same value on all primary segments",
			Reason: fmt.Sprintf("Primary segments report %d different values for %s.", len(values), definition.Name),
			Fix:    fmt.Sprintf("gpconfig -c %s -v %s", definition.Name, mostCommon),
			DocURL: configAdvisorMemoryDocURL,
		})
	}
	if len(inconsistent) == 0 {
		return []ConfigAdvisorCheck{{
			ID: "segment-consistency", Setting: "gp_param_settings",
			Title: "Segment GUC consistency", Severity: "ok",
			Current:     fmt.Sprintf("%d primary segments; %d settings", segmentCount, len(configAdvisorSettings)),
			Recommended: "identical values on all primary segments",
			Reason:      "All primary segments report the same values for the checked GUCs.",
			DocURL:      configAdvisorMemoryDocURL,
		}}
	}
	return checks
}

func buildSharedBuffersCheck(settings map[string]GpSetting, basis []ConfigAdvisorMemoryBasis) []ConfigAdvisorCheck {
	current, ok := settingToMB(settings["shared_buffers"], "shared_buffers")
	if !ok || len(basis) == 0 {
		return []ConfigAdvisorCheck{{
			ID: "shared_buffers", Setting: "shared_buffers",
			Title: "shared_buffers tuning band", Severity: "unknown",
			Current: "—", Recommended: "15–25% of host RAM across segment primaries",
			Reason: "shared_buffers or host memory data is unavailable.",
			DocURL: configAdvisorMemoryDocURL,
		}}
	}
	var lowMB, highMB float64 = -1, -1
	for _, host := range basis {
		if host.PrimarySegments <= 0 {
			continue
		}
		hostMB := float64(host.MemoryTotalBytes) / (1024 * 1024)
		low := hostMB * 0.15 / float64(host.PrimarySegments)
		high := hostMB * 0.25 / float64(host.PrimarySegments)
		if lowMB < 0 || low < lowMB {
			lowMB = low
		}
		if highMB < 0 || high < highMB {
			highMB = high
		}
	}
	severity := "ok"
	reason := fmt.Sprintf("shared_buffers is within the 15–25%% host-memory tuning band (%.1f–%.1f MB per segment on the checked hosts).", lowMB, highMB)
	if current < lowMB*0.8 {
		severity = "info"
		reason = fmt.Sprintf("shared_buffers is below the 15–25%% host-memory tuning band (%.1f–%.1f MB per segment). This is a tuning opportunity, not a hard failure.", lowMB, highMB)
	} else if current > highMB*1.25 {
		severity = "warning"
		reason = fmt.Sprintf("shared_buffers is above the 15–25%% host-memory tuning band (%.1f–%.1f MB per segment).", lowMB, highMB)
	}
	check := ConfigAdvisorCheck{
		ID: "shared_buffers", Setting: "shared_buffers",
		Title: "shared_buffers tuning band", Severity: severity,
		Current:     fmt.Sprintf("%.1f MB per segment", current),
		Recommended: fmt.Sprintf("%.1f–%.1f MB per segment (15–25%% of host RAM)", lowMB, highMB),
		Reason:      reason,
		DocURL:      "https://techdocs.broadcom.com/us/en/vmware-tanzu/data-solutions/tanzu-greenplum/6/greenplum-database/best_practices-sysconfig.html",
	}
	if severity != "ok" {
		target := (lowMB + highMB) / 2
		check.Fix = fmt.Sprintf("gpconfig -c shared_buffers -v %dMB", int64(math.Round(target)))
	}
	return []ConfigAdvisorCheck{check}
}

func settingToMB(setting GpSetting, name string) (float64, bool) {
	value, err := strconv.ParseFloat(strings.TrimSpace(setting.Setting), 64)
	if err != nil {
		return 0, false
	}
	multiplier := 0.0
	unit := strings.TrimSpace(setting.Unit)
	switch {
	case name == "gp_vmem_protect_limit":
		multiplier = 1024 * 1024
	case unit == "kB":
		multiplier = 1024
	case unit == "MB":
		multiplier = 1024 * 1024
	case unit == "GB":
		multiplier = 1024 * 1024 * 1024
	case strings.HasSuffix(unit, "kB") && unit != "kB":
		// PostgreSQL reports shared_buffers in units of a block size, e.g. 32kB.
		sizeText := strings.TrimSuffix(unit, "kB")
		blockSize, err := strconv.ParseFloat(sizeText, 64)
		if err != nil {
			return 0, false
		}
		multiplier = blockSize * 1024
	case unit == "" && (name == "statement_mem" || name == "max_statement_mem" || name == "shared_buffers"):
		multiplier = 1024
	default:
		return 0, false
	}
	return value * multiplier / (1024 * 1024), true
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func mostCommonValue(counts map[string]int) string {
	best := ""
	bestCount := -1
	for value, count := range counts {
		if count > bestCount || (count == bestCount && value < best) {
			best = value
			bestCount = count
		}
	}
	return best
}

func severityOrder(severity string) int {
	switch severity {
	case "critical":
		return 0
	case "warning":
		return 1
	case "unknown":
		return 2
	case "info":
		return 3
	case "ok":
		return 4
	default:
		return 5
	}
}

// maxPromotedOnHostFailure returns how many mirrors on a host become primaries
// when the worst single other host fails. With group mirroring that is every
// mirror on the host; with spread mirroring it is only the mirrors whose
// primaries share one host. A mirror whose primary host is unknown counts as
// its own group.
func maxPromotedOnHostFailure(mirrorContents []int, primaryHostByContent map[int]string) int {
	byPrimaryHost := make(map[string]int)
	worst := 0
	for _, content := range mirrorContents {
		host, ok := primaryHostByContent[content]
		if !ok {
			host = fmt.Sprintf("unknown:%d", content)
		}
		byPrimaryHost[host]++
		if byPrimaryHost[host] > worst {
			worst = byPrimaryHost[host]
		}
	}
	return worst
}
