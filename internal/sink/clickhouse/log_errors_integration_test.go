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

//go:build integration

package clickhouse_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/coordinator"
	"github.com/apache/cloudberry-command-center/internal/logerrors"
	"github.com/apache/cloudberry-command-center/internal/metricshistory"
	"github.com/apache/cloudberry-command-center/internal/sink/clickhouse"
)

// TestClickHouseIntegrationLogErrors writes groups with the coordinator writer
// and reads them back, on a new schema and on one that was at version 3.
func TestClickHouseIntegrationLogErrors(t *testing.T) {
	addr := os.Getenv("CLOUDBERRY_COMMAND_CENTER_CH_ADDR")
	if addr == "" {
		t.Skip("set CLOUDBERRY_COMMAND_CENTER_CH_ADDR (host:port) to run the ClickHouse integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	conn, err := clickhouse.NewClient(ctx, &config.ClickhouseConfig{
		Addrs: []string{addr}, Database: "default", User: "default",
		DialTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second,
	})
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	for _, baseline := range []int{0, 3} {
		t.Run(map[int]string{0: "new schema", 3: "upgrade from version 3"}[baseline], func(t *testing.T) {
			require.NoError(t, conn.Exec(ctx, "DROP DATABASE IF EXISTS cloudberry_command_center"))
			if baseline > 0 {
				ddl, err := clickhouse.DumpMigration(0, baseline, clickhouse.DumpOptions{})
				require.NoError(t, err)
				for _, stmt := range clickhouse.SplitStatements(ddl) {
					require.NoError(t, conn.Exec(ctx, stmt), stmt)
				}
				require.NoError(t, conn.Exec(ctx,
					"INSERT INTO cloudberry_command_center._schema_meta (version, agent_version, direction) VALUES (?, ?, ?)", int32(baseline), "integration", "up"))
			}
			var lines []string
			options := clickhouse.MigrateOptions{
				AgentVersion: "integration",
				Logf:         func(format string, _ ...any) { lines = append(lines, format) },
			}
			options.MetricsRetentionDays = 45
			require.NoError(t, clickhouse.ApplyMigrations(ctx, conn, options))
			require.NoError(t, clickhouse.VerifySchema(ctx, conn))
			lines = nil
			require.NoError(t, clickhouse.ApplyMigrations(ctx, conn, options))
			assert.Empty(t, lines, "the TTL of the migration is the one that the retention asks for")
			testLogErrorsArchive(ctx, t, conn, addr)

			ddl, err := clickhouse.DumpMigration(5, 4, clickhouse.DumpOptions{})
			require.NoError(t, err)
			for _, stmt := range clickhouse.SplitStatements(ddl) {
				require.NoError(t, conn.Exec(ctx, stmt), stmt)
			}
			assert.Zero(t, scanCount(ctx, t, conn, "SELECT count() FROM system.tables WHERE database = 'cloudberry_command_center' AND name = 'log_errors_part'"))
		})
	}
}

func scanCount(ctx context.Context, t *testing.T, conn driver.Conn, query string) (n uint64) {
	t.Helper()
	require.NoError(t, conn.QueryRow(ctx, query).Scan(&n))
	return n
}

func testLogErrorsArchive(ctx context.Context, t *testing.T, conn driver.Conn, addr string) {
	writer := coordinator.NewClickHouseWriters(zap.NewNop().Sugar(), conn, "cloudberry_command_center", nil)
	now := time.Now().UTC().Truncate(time.Second)
	group := func(host, epoch string, id, seq uint64, ssid int32, severity string, count int64, first, last time.Duration, users ...string) logerrors.HostGroup {
		g := &pb.LogErrorGroup{
			Id: id, Seq: seq, DataDir: "/data/gpseg0", Dbid: 2, Segindex: 0, Ssid: ssid, Ccnt: ssid, PostmasterStart: 5,
			Severity: severity, Sqlstate: "22012", Count: count,
			FirstTime: timestamppb.New(now.Add(-first)), LastTime: timestamppb.New(now.Add(-last)),
		}
		for _, user := range users {
			g.Samples = append(g.Samples, &pb.LogErrorSample{
				Time: g.FirstTime, Message: "it's 100% \"broken\"?\n", Hint: "hint", User: user, Database: "db", RemoteHost: "[local]",
				Pid: 42, SliceId: 1, Detail: "detail", Context: "context", Statement: "select '?'",
			})
		}
		return logerrors.HostGroup{Host: host, Epoch: epoch, LogErrorGroup: g}
	}
	const day = 24 * time.Hour
	long := group("sdw1", "a", 1, 9, 16, "ERROR", 7, 3*day, 2*day, "bob", "bob")
	for _, batch := range [][]logerrors.HostGroup{
		// Two states of one group in different parts, the newer one first.
		{long, group("sdw1", "a", 2, 2, 17, "ERROR", 2, 3*day, 3*day, "alice")},
		{group("sdw1", "a", 1, 4, 16, "ERROR", 3, 3*day, 3*day, "bob")},
		// The agent restarts: a new epoch with the same groups.
		{group("sdw1", "b", 1, 12, 16, "ERROR", 8, 3*day, 2*day, "bob", "bob"), group("sdw1", "b", 2, 2, 17, "ERROR", 2, 3*day, 3*day, "alice")},
		{
			group("sdw2", "c", 1, 1, 18, "FATAL", 1, day, day, "bob", "alice"),
			group("sdw2", "c", 2, 2, 0, "FATAL", 50, day, day, "bob"),
			group("sdw2", "c", 3, 3, 19, "WARNING", 1, day, day),
			group("sdw2", "c", 4, 4, 20, "WARNING", 1, day, day, "bob"),
		},
	} {
		require.NoError(t, writer.StoreLogErrors(ctx, "c1", batch))
	}
	require.NoError(t, writer.StoreLogErrors(ctx, "c2", []logerrors.HostGroup{long}))
	assert.EqualValues(t, 10, scanCount(ctx, t, conn, "SELECT count() FROM cloudberry_command_center.log_errors_part"))

	reader := metricshistory.NewService(&config.Config{
		ClusterID: "c1", ProcfsRefreshInterval: 15 * time.Second,
		Writers: &config.WriterConfig{Targets: []config.WriterTarget{{
			Type: "clickhouse", Enabled: true, Addrs: []string{addr}, User: "default",
			Database: "cloudberry_command_center",
		}}},
	})
	defer func() { _ = reader.Close() }()
	number := func(n int32) *int32 { return &n }
	page := logerrors.Page{Number: 1, Size: 20}
	for _, test := range []struct {
		name   string
		filter logerrors.Filter
		page   logerrors.Page
		counts map[string]int64
		total  int
		first  string // host of the first group
	}{
		{"everything once", logerrors.Filter{}, page, map[string]int64{"ERROR": 10, "FATAL": 51, "WARNING": 2}, 6, "sdw2"},
		{"by count", logerrors.Filter{Host: "sdw1"}, logerrors.Page{Number: 1, Size: 1, ByCount: true}, map[string]int64{"ERROR": 10}, 2, "sdw1"},
		{"severity", logerrors.Filter{}, logerrors.Page{Number: 1, Size: 20, Severity: "ERROR"}, map[string]int64{"ERROR": 10, "FATAL": 51, "WARNING": 2}, 2, "sdw1"},
		{"one query", logerrors.Filter{SSID: number(16), CCNT: number(16)}, page, map[string]int64{"ERROR": 8}, 1, "sdw1"},
		{"after", logerrors.Filter{From: now.Add(-2*day - time.Hour)}, page, map[string]int64{"ERROR": 8, "FATAL": 51, "WARNING": 2}, 5, "sdw2"},
		{"before", logerrors.Filter{To: now.Add(-2 * day)}, page, map[string]int64{"ERROR": 10}, 2, "sdw1"},
		{"server events", logerrors.Filter{Scope: logerrors.ScopeServer}, page, map[string]int64{"FATAL": 50}, 1, "sdw2"},
		{"queries with a code", logerrors.Filter{Scope: logerrors.ScopeQuery, SQLState: "22", Segment: number(0)}, page, map[string]int64{"ERROR": 10, "FATAL": 1, "WARNING": 2}, 5, "sdw2"},
		{"another code", logerrors.Filter{SQLState: "42"}, page, map[string]int64{}, 0, ""},
		{"own queries", logerrors.Filter{Owner: "bob"}, page, map[string]int64{"ERROR": 8, "WARNING": 1}, 2, "sdw2"},
		{"a query of someone else", logerrors.Filter{Owner: "bob", SSID: number(17)}, page, map[string]int64{}, 0, ""},
		{"an owner is no SQL", logerrors.Filter{Owner: "bob' OR '1'='1"}, page, map[string]int64{}, 0, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := reader.GetLogErrors(ctx, test.filter, test.page)
			require.NoError(t, err)
			assert.Equal(t, test.counts, result.Counts)
			assert.Equal(t, test.total, result.Total)
			assert.Len(t, result.Groups, min(test.total, test.page.Size))
			if test.first != "" {
				assert.Equal(t, test.first, result.Groups[0].Host)
			}
			for _, g := range result.Groups {
				assert.True(t, test.filter.Match(g), "the archive and the memory select the same groups")
			}
		})
	}

	result, err := reader.GetLogErrors(ctx, logerrors.Filter{SSID: number(16)}, page)
	require.NoError(t, err)
	got := result.Groups[0]
	want := group("sdw1", "b", 1, 12, 16, "ERROR", 8, 3*day, 2*day, "bob", "bob")
	assert.Equal(t, "b", got.Epoch)
	assert.Equal(t, want.String(), got.String(), "every field is kept")

	require.NoError(t, conn.Exec(ctx, "OPTIMIZE TABLE cloudberry_command_center.log_errors_part FINAL"))
	assert.EqualValues(t, 9, scanCount(ctx, t, conn, "SELECT count() FROM cloudberry_command_center.log_errors_part"), "the old state is removed")
}
