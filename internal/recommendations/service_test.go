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

package recommendations

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/gp"
)

func at(clock string) time.Time {
	parsed, err := time.Parse("2006-01-02 15:04", clock)
	if err != nil {
		panic(err)
	}
	return parsed
}

type fakeCluster struct {
	names  []string
	failed map[string]bool
	calls  []string
	opts   []gp.ScanOptions
	now    time.Time
}

func (c *fakeCluster) scan(_ context.Context, database string, _ *gp.DatabaseScan, opts gp.ScanOptions) (*gp.DatabaseScan, error) {
	c.calls = append(c.calls, database)
	c.opts = append(c.opts, opts)
	if c.failed[database] {
		return nil, errors.New("no connection")
	}
	return &gp.DatabaseScan{Database: database, ScannedAt: c.now}, nil
}

func testService(t *testing.T, cluster *fakeCluster, stateFile string) *Service {
	t.Helper()
	cfg := config.DefaultRecommendationsConfig()
	cfg.StateFile = stateFile
	s, err := NewService(cfg, nil, zap.NewNop().Sugar())
	require.NoError(t, err)
	s.databases = func(context.Context) ([]string, error) { return cluster.names, nil }
	s.scan = cluster.scan
	s.now = func() time.Time { return cluster.now }
	s.runCtx = context.Background()
	return s
}

func (s *Service) tick() {
	s.startIfDue()
	s.wg.Wait()
}

func TestScanWindow(t *testing.T) {
	for _, tc := range []struct{ start, end, now, wantStart, wantEnd string }{
		{"01:00", "05:00", "2026-05-02 00:30", "2026-05-02 01:00", "2026-05-02 05:00"},
		{"01:00", "05:00", "2026-05-02 03:00", "2026-05-02 01:00", "2026-05-02 05:00"},
		{"01:00", "05:00", "2026-05-02 05:00", "2026-05-03 01:00", "2026-05-03 05:00"},
		{"22:00", "04:00", "2026-05-02 03:00", "2026-05-01 22:00", "2026-05-02 04:00"},
		{"22:00", "04:00", "2026-05-02 12:00", "2026-05-02 22:00", "2026-05-03 04:00"},
	} {
		start, end, err := Schedule{Enabled: true, Start: tc.start, End: tc.end}.window(at(tc.now))
		require.NoError(t, err)
		assert.Equal(t, at(tc.wantStart), start, "%+v", tc)
		assert.Equal(t, at(tc.wantEnd), end, "%+v", tc)
	}
}

func TestScheduledScanRunsOncePerNight(t *testing.T) {
	cluster := &fakeCluster{names: []string{"a", "b"}, now: at("2026-05-01 12:00")}
	s := testService(t, cluster, "")
	s.tick()
	assert.Equal(t, []string{"a", "b"}, cluster.calls)
	assert.True(t, cluster.opts[0].Quick, "the first run by day skips the costly checks")
	s.tick()
	assert.Len(t, cluster.calls, 2, "nothing is due")
	assert.Equal(t, at("2026-05-02 01:00"), *s.Status().NextRun)

	cluster.now = at("2026-05-02 01:10")
	s.tick()
	assert.Len(t, cluster.calls, 4)
	assert.False(t, cluster.opts[3].Quick)
	cluster.now = at("2026-05-02 02:00")
	s.tick()
	assert.Len(t, cluster.calls, 4, "one run per window")
	assert.Equal(t, at("2026-05-03 01:00"), *s.Status().NextRun)
}

func TestFailedDatabaseKeepsItsResultAndComesFirst(t *testing.T) {
	cluster := &fakeCluster{names: []string{"a", "b"}, now: at("2026-05-01 12:00"), failed: map[string]bool{}}
	s := testService(t, cluster, "")
	s.tick()

	cluster.now, cluster.failed["b"] = at("2026-05-02 01:00"), true
	s.tick()
	assert.Equal(t, OutcomePartial, s.Status().LastRun.Outcome)
	scans, failures := s.Databases()
	require.Len(t, scans, 2)
	assert.Equal(t, at("2026-05-01 12:00"), scans[1].ScannedAt)
	assert.Equal(t, []gp.DatabaseError{{Database: "b", Error: "no connection"}}, failures)

	cluster.now, cluster.failed["b"], cluster.calls = at("2026-05-03 01:00"), false, nil
	cluster.names = []string{"a", "b", "c"}
	s.tick()
	assert.Equal(t, []string{"c", "b", "a"}, cluster.calls, "the oldest result first")

	cluster.now, cluster.names = at("2026-05-04 01:00"), []string{"a"}
	s.tick()
	scans, _ = s.Databases()
	assert.Len(t, scans, 1, "dropped databases are forgotten")
}

func TestFailedRunIsRetriedInTheWindow(t *testing.T) {
	cluster := &fakeCluster{names: []string{"a"}, now: at("2026-05-02 01:00"), failed: map[string]bool{"a": true}}
	s := testService(t, cluster, "")
	s.tick()
	s.tick()
	assert.Len(t, cluster.calls, 1, "waits before the next attempt")
	cluster.now, cluster.failed["a"] = cluster.now.Add(retryDelay), false
	s.tick()
	assert.Len(t, cluster.calls, 2)
	assert.Equal(t, OutcomeCompleted, s.Status().LastRun.Outcome)
}

func TestRunWithoutResultWaitsBeforeTheNext(t *testing.T) {
	cluster := &fakeCluster{names: []string{"a"}, now: at("2026-05-02 05:00").Add(-10 * time.Millisecond)}
	s := testService(t, cluster, "")
	calls := 0
	s.scan = func(ctx context.Context, _ string, _ *gp.DatabaseScan, _ gp.ScanOptions) (*gp.DatabaseScan, error) {
		calls++
		<-ctx.Done()
		return nil, ctx.Err()
	}
	s.tick()
	assert.Equal(t, OutcomeOutOfTime, s.Status().LastRun.Outcome)

	cluster.now = at("2026-05-02 05:01")
	s.startIfDue()
	assert.Nil(t, s.Status().Running)
	assert.Equal(t, 1, calls)
}

func TestOverflowCountsForAllDatabases(t *testing.T) {
	cluster := &fakeCluster{names: []string{"a", "b"}, now: at("2026-05-02 12:00")}
	s := testService(t, cluster, "")
	s.tick()
	before, _ := s.Databases()
	s.keepResult(context.Background(), &gp.DatabaseScan{Database: "a", Activity: gp.ActivityStatus{Overflow: true}})
	scans, _ := s.Databases()
	assert.False(t, scans[0].Activity.RecordsLost, "its own observation started again already")
	assert.True(t, scans[1].Activity.RecordsLost)
	assert.False(t, before[1].Activity.RecordsLost, "results in use are not changed")
}

func TestIncompleteScanIsNotReportedAsDone(t *testing.T) {
	cluster := &fakeCluster{names: []string{"a"}, now: at("2026-05-02 05:00").Add(-10 * time.Millisecond)}
	s := testService(t, cluster, "")
	s.scan = func(ctx context.Context, database string, _ *gp.DatabaseScan, _ gp.ScanOptions) (*gp.DatabaseScan, error) {
		<-ctx.Done()
		return &gp.DatabaseScan{Database: database, Incomplete: true}, nil
	}
	s.tick()
	assert.Equal(t, OutcomeOutOfTime, s.Status().LastRun.Outcome)
	scans, _ := s.Databases()
	assert.Len(t, scans, 1, "what was found is kept")
}

func TestStartRefusesSecondRun(t *testing.T) {
	cluster := &fakeCluster{names: []string{"a"}, now: at("2026-05-02 12:00")}
	s := testService(t, cluster, "")
	block := make(chan struct{})
	s.scan = func(ctx context.Context, name string, previous *gp.DatabaseScan, opts gp.ScanOptions) (*gp.DatabaseScan, error) {
		<-block
		return cluster.scan(ctx, name, previous, opts)
	}
	require.NoError(t, s.Start("bob"))
	assert.ErrorIs(t, s.Start("eve"), ErrRunning)
	assert.Equal(t, "bob", s.Status().Running.User)
	close(block)
	s.wg.Wait()
	assert.Nil(t, s.Status().Running)
	assert.Equal(t, TriggerManual, s.Status().LastRun.Trigger)
}

func TestScheduleIsSavedWithItsVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "recommendations.json")
	cluster := &fakeCluster{names: []string{"a"}, now: at("2026-05-02 12:00")}
	s := testService(t, cluster, path)
	s.tick()
	assert.True(t, s.Status().FromConfig)

	late := Schedule{Enabled: true, Start: "22:00", End: "02:00"}
	old, err := s.SetSchedule(late, 0)
	require.NoError(t, err)
	assert.Equal(t, "01:00", old.Start)
	_, err = s.SetSchedule(Schedule{Start: "03:00", End: "04:00"}, 0)
	assert.ErrorIs(t, err, ErrConflict)
	_, err = s.SetSchedule(Schedule{Start: "25:00", End: "04:00"}, 1)
	assert.Error(t, err)

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	restarted := testService(t, cluster, path)
	assert.Equal(t, late, restarted.Status().Schedule)
	assert.False(t, restarted.Status().FromConfig)
	scans, _ := restarted.Databases()
	assert.Len(t, scans, 1, "the last result survives a restart")

	_, err = testService(t, cluster, "").SetSchedule(late, 0)
	assert.ErrorIs(t, err, ErrNoStateFile)
}

func TestTableActivity(t *testing.T) {
	now := at("2026-05-31 01:00")
	day := func(back int) *time.Time { when := now.AddDate(0, 0, -back); return &when }
	table := func(name string, bytes int64, observed int, lastRead *time.Time) gp.TableInfo {
		return gp.TableInfo{Schema: "public", Table: name, TableBytes: bytes,
			TableActivity: gp.TableActivity{ObservedSince: *day(observed), LastRead: lastRead}}
	}
	s := testService(t, &fakeCluster{}, "")
	s.state.Databases = []*gp.DatabaseScan{{
		Database: "shop", ScannedAt: now,
		Tables: []gp.TableInfo{
			table("never_read", 500, 40, nil),
			table("read_long_ago", 400, 90, day(35)),
			table("read_yesterday", 900, 90, day(1)),
			table("new_observation", 700, 3, nil),
			table("old_read_new_observation", 100, 3, day(200)),
		},
		Rest: []gp.SchemaRest{{Schema: "public", Tables: 7, TableBytes: 70}},
	}}

	page := s.TableActivity(ActivityQuery{Use: UseCold, Days: 30, Desc: true, Page: 1, PageSize: 10})
	require.Len(t, page.Items, 2)
	assert.Equal(t, "never_read", page.Items[0].Table)
	assert.Equal(t, 40.0, page.Items[0].UnreadDays)
	assert.Equal(t, "read_long_ago", page.Items[1].Table)
	assert.Equal(t, TableSum{Tables: 2, Bytes: 900}, page.Cold)
	assert.Equal(t, TableSum{Tables: 2, Bytes: 800}, page.Unclear, "three days say nothing about 30")
	assert.Equal(t, TableSum{Tables: 1, Bytes: 900}, page.Read)
	assert.Equal(t, TableSum{Tables: 7, Bytes: 70}, page.Other)

	page = s.TableActivity(ActivityQuery{Days: 30, MinBytes: 450, Search: "PUBLIC.n", Page: 2, PageSize: 1, Desc: true})
	assert.Equal(t, 2, page.Total)
	require.Len(t, page.Items, 1)
	assert.Equal(t, "never_read", page.Items[0].Table)
	page = s.TableActivity(ActivityQuery{Days: 30, Page: 9, PageSize: 10})
	assert.Empty(t, page.Items)
	assert.Nil(t, s.Table("shop", "public", "missing", 30))
	assert.Equal(t, UseRead, s.Table("shop", "public", "read_yesterday", 30).Use)
}
