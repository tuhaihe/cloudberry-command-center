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

package clickhouse

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Retention holds the configured TTLs in days. 0 keeps the TTL a table
// already has; a table created by a migration then gets its built-in default.
type Retention struct {
	// RetentionDays covers the sessions, statements and segments tables.
	RetentionDays int
	// MetricsRetentionDays covers the host, cluster and resource group metric
	// tables, the probe results and the log errors, FilesystemRetentionDays the filesystem usage
	// and table sizes.
	MetricsRetentionDays    int
	FilesystemRetentionDays int
}

func (r Retention) validate() error {
	for _, t := range r.tables() {
		if t.days < 0 {
			return fmt.Errorf("retention of %s must be >= 0, got %d", t.name, t.days)
		}
	}
	return nil
}

type tableRetention struct {
	name string
	days int
}

func (r Retention) tables() []tableRetention {
	return []tableRetention{
		{"sessions_part", r.RetentionDays},
		{"statements_part", r.RetentionDays},
		{"segments_part", r.RetentionDays},
		{TableHostMetrics, r.MetricsRetentionDays},
		{TableClusterMetrics, r.MetricsRetentionDays},
		{TableResgroupMetrics, r.MetricsRetentionDays},
		{TableProbeResults, r.MetricsRetentionDays},
		{TableLogErrors, r.MetricsRetentionDays},
		{TableHostFilesystem, r.FilesystemRetentionDays},
		{TableTableSizes, r.FilesystemRetentionDays},
	}
}

func (r Retention) templateParams(replicated bool) map[string]any {
	return map[string]any{
		"RetentionDays":           r.RetentionDays,
		"MetricsRetentionDays":    r.MetricsRetentionDays,
		"FilesystemRetentionDays": r.FilesystemRetentionDays,
		"Replicated":              replicated,
	}
}

// TableTableSizes has the sizes of the largest tables (migration 0004).
const TableTableSizes = "table_sizes_part"

// Tables of the metric history (migrations 0003 and 0006).
const (
	TableHostMetrics     = "host_metrics_part"
	TableClusterMetrics  = "cluster_metrics_part"
	TableHostFilesystem  = "host_filesystem_part"
	TableResgroupMetrics = "resgroup_metrics_part"
	TableProbeResults    = "probe_results_part"
)

const (
	schemaDatabase = "cloudberry_command_center"

	selectTableEnginesSQL = "SELECT name, engine, engine_full FROM system.tables WHERE database = ?"

	ttlColumnExpr = "toDate(collect_time, 'UTC') + toIntervalDay"
)

type tableEngineRow struct {
	Name       string `ch:"name"`
	Engine     string `ch:"engine"`
	EngineFull string `ch:"engine_full"`
}

var (
	ttlPattern         = regexp.MustCompile(`(?s)\sTTL\s+(.+?)(?:\s+SETTINGS\s|$)`)
	standardTTLPattern = regexp.MustCompile(`^` + regexp.QuoteMeta(ttlColumnExpr) + `\((\d+)\)$`)
)

// currentTTL returns the TTL clause of a table and, when the clause is the one
// the migrations write, its number of days (otherwise 0).
func currentTTL(engineFull string) (string, int) {
	match := ttlPattern.FindStringSubmatch(engineFull)
	if match == nil {
		return "none", 0
	}
	clause := strings.TrimSpace(match[1])
	if m := standardTTLPattern.FindStringSubmatch(clause); m != nil {
		days, err := strconv.Atoi(m[1])
		if err == nil {
			return fmt.Sprintf("%d days", days), days
		}
	}
	return clause, 0
}

// ApplyRetention compares the configured retention with the TTL of each table
// and runs ALTER TABLE ... MODIFY TTL where they differ. A shorter TTL makes
// ClickHouse delete the older rows, so the old and new values are logged
// before the statement runs. Tables with retention 0 are not touched, and with
// ReportRetentionOnly nothing is changed.
func ApplyRetention(ctx context.Context, conn MigrationConn, opts MigrateOptions) error {
	logf := opts.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	configured := false
	for _, want := range opts.tables() {
		configured = configured || want.days > 0
	}
	if !configured {
		return nil
	}

	var rows []tableEngineRow
	if err := conn.Select(ctx, &rows, selectTableEnginesSQL, schemaDatabase); err != nil {
		return fmt.Errorf("read table TTLs: %w", err)
	}
	engines := make(map[string]tableEngineRow, len(rows))
	for _, row := range rows {
		engines[row.Name] = row
	}

	for _, want := range opts.tables() {
		if want.days <= 0 {
			continue
		}
		row, ok := engines[want.name]
		if !ok {
			logf("retention: table %s.%s not found, skipped", schemaDatabase, want.name)
			continue
		}
		old, oldDays := currentTTL(row.EngineFull)
		if oldDays == want.days {
			continue
		}
		if opts.ReportRetentionOnly {
			logf("retention: %s.%s has TTL %s, the configuration asks for %d days (not changed)",
				schemaDatabase, want.name, old, want.days)
			continue
		}
		logf("retention: changing TTL of %s.%s from %s to %d days; ClickHouse deletes older rows",
			schemaDatabase, want.name, old, want.days)
		onCluster := ""
		if strings.HasPrefix(row.Engine, "Replicated") {
			onCluster = " ON CLUSTER '{cluster}'"
		}
		stmt := fmt.Sprintf("ALTER TABLE %s.%s%s MODIFY TTL %s(%d)",
			schemaDatabase, want.name, onCluster, ttlColumnExpr, want.days)
		if err := conn.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("change TTL of %s: %w", want.name, err)
		}
	}
	return nil
}
