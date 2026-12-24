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
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/storage"
	"github.com/apache/cloudberry-command-center/internal/workload"
)

type staticSuperusers struct {
	names map[string]bool
	err   error
}

func (s staticSuperusers) Superusers(context.Context) (map[string]bool, error) {
	return s.names, s.err
}

func clientSession(sessID int64, user string, info *pbc.SessionInfo) gp.ClientSession {
	return gp.ClientSession{
		LoginUser: user,
		State:     &pbc.SessionState{SessionKey: &pbc.SessionKey{SessId: sessID}, SessionInfo: info},
	}
}

func TestWorkloadGathererReadsEachKindOfSession(t *testing.T) {
	now := time.Now()
	queued := 40.0
	running := clientSession(1, "etl", &pbc.SessionInfo{State: "active", Database: "dw", Rsgname: "rg", ApplicationName: "loader"})
	running.State.RunningQuery = &pbc.QueryKey{Ssid: 1, Ccnt: 7}
	running.State.RunningQueryStatus = pbc.QueryStatus_QUERY_STATUS_START
	running.State.RunningQueryInfo = &pbc.QueryInfo{
		QueryText: "SELECT 1", SubmitTime: timestamppb.New(now.Add(-time.Minute)),
		Generator: pbc.PlanGenerator_PLAN_GENERATOR_OPTIMIZER,
		PlanText: "Gather Motion 3:1  (slice1; segments: 3)  (cost=0.00..1234.50 rows=1 width=8)\n" +
			"  ->  Redistribute Motion 3:3  (slice2; segments: 3)  (cost=0.00..99.00 rows=1 width=8)",
	}
	waiting := clientSession(2, "etl", &pbc.SessionInfo{State: "active", QueuedSeconds: &queued})
	waiting.ListedQuery, waiting.ListedQueryStart = "SELECT 2", now.Add(-50*time.Second)
	idle := clientSession(3, "gpadmin", &pbc.SessionInfo{State: "idle", User: "etl", StateChange: timestamppb.New(now.Add(-90 * time.Second))})
	// The collector missed the end of this query.
	stale := clientSession(4, "etl", &pbc.SessionInfo{State: "idle"})
	stale.State.RunningQuery, stale.State.RunningQueryStatus = running.State.RunningQuery, running.State.RunningQueryStatus

	gatherer := &workloadGatherer{
		refresh:    func(context.Context) error { return nil },
		sessions:   func() ([]gp.ClientSession, error) { return []gp.ClientSession{running, waiting, idle, stale}, nil },
		superusers: staticSuperusers{names: map[string]bool{"gpadmin": true}},
		usage:      storage.NewQueryUsageTracker(nil),
	}
	snapshot, err := gatherer.gather(context.Background())
	require.NoError(t, err)
	require.Len(t, snapshot.Sessions, 4)

	got := snapshot.Sessions[0]
	assert.True(t, got.Active)
	assert.EqualValues(t, 7, got.CCNT)
	assert.Equal(t, "loader", got.ApplicationName)
	assert.InDelta(t, 60, got.Values[config.RuleConditionDuration], 5)
	assert.InDelta(t, 1234.5, got.Values[config.RuleConditionORCACost], 0)
	assert.InDelta(t, 3, got.Values[config.RuleConditionSlices], 0)
	for _, unknown := range []string{config.RuleConditionPostgresCost, config.RuleConditionQueued, config.RuleConditionCPU, config.RuleConditionSpill} {
		assert.NotContains(t, got.Values, unknown)
	}

	got = snapshot.Sessions[1]
	assert.True(t, got.Active)
	assert.Zero(t, got.CCNT)
	assert.Equal(t, "SELECT 2", got.QueryText)
	assert.InDelta(t, 40, got.Values[config.RuleConditionQueued], 0)

	got = snapshot.Sessions[2]
	assert.False(t, got.Active)
	assert.True(t, got.Superuser, "the login counts, not the role of a SET ROLE")
	assert.InDelta(t, 90, got.Values[config.RuleConditionIdle], 5)

	assert.False(t, snapshot.Sessions[3].Active)
	assert.Empty(t, snapshot.Sessions[3].Values)

	gatherer.superusers = staticSuperusers{err: errors.New("db down")}
	_, err = gatherer.gather(context.Background())
	require.Error(t, err, "unknown superusers must fail the cycle instead of acting blindly")
}

func TestCPUSkewNeedsEnoughCPUTime(t *testing.T) {
	values := make(map[string]float64)
	addUsageValues(values, storage.QueryUsage{SegmentCPUSeconds: map[int32]float64{0: 9, 1: 0}})
	assert.Empty(t, values)
	addUsageValues(values, storage.QueryUsage{SegmentCPUSeconds: map[int32]float64{0: 40, 1: 0}})
	assert.InDelta(t, 50, values[config.RuleConditionCPUSkew], 0.001)
}

func TestWorkloadRuleExecutorChecksTheSessionAgain(t *testing.T) {
	start := time.Unix(1700000000, 0)
	query := workload.RuleSession{SessID: 1, SSID: 1, CCNT: 7, Active: true, BackendStart: start, QueryStart: start}
	queued := query
	queued.CCNT = 0
	idle := workload.RuleSession{SessID: 1, BackendStart: start}
	cancel := config.WorkloadRuleConfig{Name: "r", Action: config.RuleActionTerminateQuery}
	move := config.WorkloadRuleConfig{Name: "r", Action: config.RuleActionMoveGroup, TargetResourceGroup: "rg"}
	end := config.WorkloadRuleConfig{
		Name: "r", Action: config.RuleActionTerminateSession, ExcludeIdleInTransaction: true,
		Conditions: []config.WorkloadRuleCondition{{Type: config.RuleConditionIdle, Threshold: 60}},
	}
	waits := cancel
	waits.Conditions = []config.WorkloadRuleCondition{{Type: config.RuleConditionQueued, Threshold: 60}}
	later, muchLater := start.Add(time.Second), start.Add(3*time.Second)
	for _, tc := range []struct {
		name    string
		rule    config.WorkloadRuleConfig
		session workload.RuleSession
		live    func(*gp.LiveSession)
		ended   bool
		noGroup bool
		want    string // the action, or the reason why there was none
	}{
		{name: "cancel", rule: cancel, session: query, want: "cancel CC: workload rule \"r\""},
		{name: "move", rule: move, session: query, want: "move rg"},
		{name: "move without resource groups", rule: move, session: query, noGroup: true, want: "does not use resource groups"},
		{name: "query ended", rule: cancel, session: query, ended: true, want: "already ended"},
		{name: "session is idle now", rule: cancel, session: query, live: func(s *gp.LiveSession) { s.State = "idle" }, want: "already ended"},
		{name: "session id was used again", rule: cancel, session: query, live: func(s *gp.LiveSession) { s.BackendStart = &later }, want: "already ended"},
		{name: "became superuser", rule: cancel, session: query, live: func(s *gp.LiveSession) { s.Superuser = true }, want: "superuser"},
		{name: "own session", rule: cancel, session: query, live: func(s *gp.LiveSession) { s.ApplicationName = "cloudberry-command-center" }, want: "Command Center"},
		{name: "queued query", rule: cancel, session: queued, want: "cancel CC: workload rule \"r\""},
		{name: "queued query is another now", rule: cancel, session: queued, live: func(s *gp.LiveSession) { s.QueryStart = &later }, want: "already ended"},
		{name: "query sent with bind parameters", rule: cancel, session: query, live: func(s *gp.LiveSession) { s.QueryStart = &later }, want: "cancel"},
		{name: "collector missed the end", rule: cancel, session: query, live: func(s *gp.LiveSession) { s.QueryStart = &muchLater }, want: "already ended"},
		{name: "still waits", rule: waits, session: queued, live: func(s *gp.LiveSession) { s.Queued = true }, want: "cancel"},
		{name: "waits no longer", rule: waits, session: query, want: "no longer waits"},
		{name: "idle session", rule: end, session: idle, live: func(s *gp.LiveSession) { s.State = "idle" }, want: "terminate CC: workload rule \"r\""},
		{name: "idle for less", rule: end, session: idle, live: func(s *gp.LiveSession) { s.State, s.StateSeconds = "idle", 5 }, want: "no longer idle"},
		{name: "in transaction now", rule: end, session: idle, live: func(s *gp.LiveSession) { s.State = "idle in transaction" }, want: "no longer idle"},
		{name: "gpadmin", rule: end, session: idle, live: func(s *gp.LiveSession) { s.State, s.User = "idle", "gpadmin" }, want: "never terminated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			live := gp.LiveSession{SessID: 1, State: "active", BackendStart: &start, QueryStart: &start, StateSeconds: 100}
			if tc.live != nil {
				tc.live(&live)
			}
			done := ""
			act := func(name string) func(context.Context, gp.LiveSession, string) error {
				return func(_ context.Context, _ gp.LiveSession, argument string) error {
					done = name + " " + argument
					return nil
				}
			}
			executor := &workloadRuleExecutor{
				session:   func(context.Context, int) (gp.LiveSession, error) { return live, nil },
				isCurrent: func(storage.QueryKey) bool { return !tc.ended },
				resourceManager: func(context.Context) (string, error) {
					if tc.noGroup {
						return "queue", nil
					}
					return "group", nil
				},
				cancel: act("cancel"), terminate: act("terminate"), move: act("move"),
			}
			err := executor.Act(context.Background(), workload.RuleMatch{Rule: tc.rule, Session: tc.session})
			if err != nil {
				require.ErrorAs(t, err, new(workload.SkippedError))
				assert.Empty(t, done)
				done = err.Error()
			}
			assert.Contains(t, done, tc.want)
		})
	}

	executor := &workloadRuleExecutor{
		session: func(context.Context, int) (gp.LiveSession, error) {
			return gp.LiveSession{State: "active"}, nil
		},
		isCurrent: func(storage.QueryKey) bool { return true },
		cancel:    func(context.Context, gp.LiveSession, string) error { return gp.ErrStatementChanged },
	}
	err := executor.Act(context.Background(), workload.RuleMatch{Rule: cancel, Session: query})
	require.ErrorAs(t, err, new(workload.SkippedError))
	executor.session = func(context.Context, int) (gp.LiveSession, error) { return gp.LiveSession{}, gp.ErrSessionNotFound }
	err = executor.Act(context.Background(), workload.RuleMatch{Rule: cancel, Session: query})
	require.ErrorAs(t, err, new(workload.SkippedError))
}

func TestSuperuserCacheKeepsLastKnownSet(t *testing.T) {
	calls := 0
	fail := false
	cache := newSuperuserCache(time.Nanosecond, func(context.Context) (map[string]bool, error) {
		calls++
		if fail {
			return nil, errors.New("db down")
		}
		return map[string]bool{"gpadmin": true}, nil
	})
	names, err := cache.Superusers(context.Background())
	if err != nil || !names["gpadmin"] {
		t.Fatalf("first fetch: %v %v", names, err)
	}
	fail = true
	time.Sleep(time.Millisecond)
	names, err = cache.Superusers(context.Background())
	if err != nil || !names["gpadmin"] || calls != 2 {
		t.Fatalf("refresh failure should keep the last set: %v %v calls=%d", names, err, calls)
	}

	empty := newSuperuserCache(time.Minute, func(context.Context) (map[string]bool, error) {
		return nil, errors.New("db down")
	})
	if _, err := empty.Superusers(context.Background()); err == nil {
		t.Fatal("no known set and a failed fetch must return an error")
	}
}
