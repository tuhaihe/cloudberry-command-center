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
	"errors"
	"fmt"
	"strings"
	"testing"
)

func engineRow(table, engine, ttl string) tableEngineRow {
	full := engine + " PARTITION BY toDate(collect_time, 'UTC') ORDER BY (cluster_id, collect_time)"
	if ttl != "" {
		full += " TTL " + ttl
	}
	return tableEngineRow{Name: table, Engine: engine, EngineFull: full + " SETTINGS index_granularity = 8192"}
}

func ttlDays(days int) string {
	return fmt.Sprintf("toDate(collect_time, 'UTC') + toIntervalDay(%d)", days)
}

func currentSchema(tables ...tableEngineRow) *fakeConn {
	return &fakeConn{
		selectResponses: []selectResponse{metaExistsResp(true), maxVersionResp(int32(ExpectedSchemaVersion))},
		tables:          tables,
	}
}

func TestApplyMigrations_DefaultRetentionKeepsTTL(t *testing.T) {
	conn := currentSchema(engineRow("sessions_part", "ReplacingMergeTree", ttlDays(60)))
	if err := ApplyMigrations(context.Background(), conn, MigrateOptions{}); err != nil {
		t.Fatal(err)
	}
	if findExec(conn.execLog, "MODIFY TTL") >= 0 {
		t.Errorf("default options must not change a TTL: %v", execQueries(conn.execLog))
	}
}

func TestApplyMigrations_ExplicitRetentionChangesTTL(t *testing.T) {
	conn := currentSchema(
		engineRow("sessions_part", "ReplacingMergeTree", ttlDays(60)),
		engineRow("statements_part", "ReplicatedReplacingMergeTree", ttlDays(180)),
		engineRow("segments_part", "ReplacingMergeTree", ttlDays(30)),
	)
	var lines []string
	opts := MigrateOptions{Retention: Retention{RetentionDays: 30}}
	opts.Logf = func(format string, args ...any) {
		// Every change is logged before its statement runs.
		if got := countExec(conn.execLog, "MODIFY TTL"); got != len(lines) {
			t.Errorf("%d ALTERs ran before log line %d", got, len(lines)+1)
		}
		lines = append(lines, fmt.Sprintf(format, args...))
	}
	if err := ApplyMigrations(context.Background(), conn, opts); err != nil {
		t.Fatal(err)
	}
	var alters []string
	for _, i := range findAllExec(conn.execLog, "MODIFY TTL") {
		alters = append(alters, conn.execLog[i].query)
	}
	want := []string{
		"ALTER TABLE cloudberry_command_center.sessions_part MODIFY TTL " + ttlDays(30),
		"ALTER TABLE cloudberry_command_center.statements_part ON CLUSTER '{cluster}' MODIFY TTL " + ttlDays(30),
	}
	if strings.Join(alters, "\n") != strings.Join(want, "\n") {
		t.Errorf("got ALTERs\n%s\nwant\n%s", strings.Join(alters, "\n"), strings.Join(want, "\n"))
	}
	if len(lines) != 2 || !strings.Contains(lines[0], "from 60 days to 30 days") ||
		!strings.Contains(lines[1], "from 180 days to 30 days") {
		t.Errorf("unexpected log lines: %q", lines)
	}
}

func TestApplyRetention_ReportOnly(t *testing.T) {
	conn := &fakeConn{tables: []tableEngineRow{engineRow("sessions_part", "ReplacingMergeTree", "collect_time + toIntervalMonth(2)")}}
	var lines []string
	err := ApplyRetention(context.Background(), conn, MigrateOptions{
		Retention:           Retention{RetentionDays: 30},
		ReportRetentionOnly: true,
		Logf:                func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(conn.execLog) != 0 {
		t.Errorf("report-only mode ran %v", execQueries(conn.execLog))
	}
	if len(lines) != 3 || !strings.Contains(lines[0], "collect_time + toIntervalMonth(2)") {
		t.Errorf("unexpected report: %q", lines)
	}
}

func TestApplyRetention_AlterError(t *testing.T) {
	boom := errors.New("boom")
	conn := &fakeConn{
		tables:    []tableEngineRow{engineRow("sessions_part", "ReplacingMergeTree", "")},
		execErrAt: map[int]error{0: boom},
	}
	err := ApplyRetention(context.Background(), conn, MigrateOptions{Retention: Retention{RetentionDays: 5}})
	if !errors.Is(err, boom) {
		t.Errorf("got %v, want the ALTER error", err)
	}
}

func TestCurrentTTL(t *testing.T) {
	for _, tc := range []struct {
		engineFull, clause string
		days               int
	}{
		{"ReplacingMergeTree ORDER BY a TTL " + ttlDays(60) + " SETTINGS index_granularity = 8192", "60 days", 60},
		{"ReplacingMergeTree ORDER BY a TTL " + ttlDays(7), "7 days", 7},
		{"ReplacingMergeTree ORDER BY a SETTINGS index_granularity = 8192", "none", 0},
		{"ReplacingMergeTree ORDER BY a TTL x + toIntervalDay(5) DELETE", "x + toIntervalDay(5) DELETE", 0},
	} {
		clause, days := currentTTL(tc.engineFull)
		if clause != tc.clause || days != tc.days {
			t.Errorf("currentTTL(%q) = %q, %d; want %q, %d", tc.engineFull, clause, days, tc.clause, tc.days)
		}
	}
}
