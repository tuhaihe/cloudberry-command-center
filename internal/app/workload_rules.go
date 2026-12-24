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
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v4"

	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/audit"
	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/grpc"
	"github.com/apache/cloudberry-command-center/internal/storage"
	"github.com/apache/cloudberry-command-center/internal/workload"
)

// superuserCacheTTL is how long the list of superuser roles is reused.
const superuserCacheTTL = 5 * time.Minute

func (app *AgentApp) RunWorkloadRules(ctx context.Context) {
	if app.workloadRuleService == nil {
		return
	}
	// Use the same audit logger as the UI so rule actions show up next to
	// UI actions on the Audit Log page.
	app.workloadRuleService.SetAuditLogger(app.auditLog())
	pg := app.Config.CoordinatorConnection
	storages := app.backgroundStorage
	gatherer := &workloadGatherer{
		refresh:  func(ctx context.Context) error { return storages.TryRefreshSessionsFromGP(ctx, true) },
		sessions: storages.SessionStorage.ClientSessions,
		superusers: newSuperuserCache(superuserCacheTTL, func(queryCtx context.Context) (map[string]bool, error) {
			return querySuperusers(queryCtx, pg)
		}),
		usage:       storages.QueryUsageTracker(),
		maxUsageAge: max(3*app.Config.ProcfsRefreshInterval, time.Minute),
	}
	go app.workloadRuleService.Run(ctx, gatherer.gather, &workloadRuleExecutor{
		session: gp.GetLiveSession, isCurrent: storages.RQStorage.IsCurrentQuery, resourceManager: gp.GetResourceManager,
		cancel: gp.CancelIfSame, terminate: gp.TerminateIfSame, move: gp.MoveIfSame,
	})
}

// superuserLister returns the set of superuser role names.
type superuserLister interface {
	Superusers(ctx context.Context) (map[string]bool, error)
}

type superuserCache struct {
	mu        sync.Mutex
	ttl       time.Duration
	fetch     func(context.Context) (map[string]bool, error)
	names     map[string]bool
	fetchedAt time.Time
}

func newSuperuserCache(ttl time.Duration, fetch func(context.Context) (map[string]bool, error)) *superuserCache {
	return &superuserCache{ttl: ttl, fetch: fetch}
}

// Superusers returns the cached set while it is fresh. When a refresh fails,
// the last known set is kept; with no known set the error is returned so the
// caller does not act on sessions it cannot classify.
func (c *superuserCache) Superusers(ctx context.Context) (map[string]bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.names != nil && time.Since(c.fetchedAt) < c.ttl {
		return c.names, nil
	}
	names, err := c.fetch(ctx)
	if err != nil {
		if c.names != nil {
			return c.names, nil
		}
		return nil, err
	}
	c.names = names
	c.fetchedAt = time.Now()
	return names, nil
}

func querySuperusers(ctx context.Context, pg config.PGConfig) (map[string]bool, error) {
	// Same failover as the other coordinator connections, so rule cycles
	// keep working after a coordinator switch.
	conn, err := authn.ConnectCoordinator(ctx, pg, func(connConfig *pgx.ConnConfig) {
		if connConfig.RuntimeParams == nil {
			connConfig.RuntimeParams = make(map[string]string)
		}
		connConfig.RuntimeParams["application_name"] = workload.OwnApplicationNamePrefix + "-workload-rules"
	})
	if err != nil {
		return nil, fmt.Errorf("connect to coordinator database: %w", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	rows, err := conn.Query(ctx, `SELECT rolname FROM pg_roles WHERE rolsuper`)
	if err != nil {
		return nil, fmt.Errorf("query superuser roles: %w", err)
	}
	defer rows.Close()
	names := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan superuser role: %w", err)
		}
		names[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read superuser roles: %w", err)
	}
	return names, nil
}

// minSkewCPUSeconds is the CPU time that the busiest segment needs before the
// skew of a query says something. Below it the skew is unknown.
const minSkewCPUSeconds = 10

var (
	// The first line of a plan has the cost of the whole plan.
	planCostPattern  = regexp.MustCompile(`cost=[0-9.]+\.\.([0-9.]+)`)
	planSlicePattern = regexp.MustCompile(`\(slice([0-9]+);`)
)

// workloadGatherer reads what the workload rules check.
type workloadGatherer struct {
	refresh     func(context.Context) error
	sessions    func() ([]gp.ClientSession, error)
	superusers  superuserLister
	usage       *storage.QueryUsageTracker
	maxUsageAge time.Duration
}

// gather lists the client sessions. It fails when the superusers are not known,
// rather than risk an action on one of them.
func (g *workloadGatherer) gather(ctx context.Context) (workload.RuleSnapshot, error) {
	now := time.Now()
	superusers, err := g.superusers.Superusers(ctx)
	if err != nil {
		return workload.RuleSnapshot{}, fmt.Errorf("list superuser roles for workload rules: %w", err)
	}
	if err = g.refresh(ctx); err != nil {
		return workload.RuleSnapshot{}, fmt.Errorf("refresh sessions for workload rules: %w", err)
	}
	listed, err := g.sessions()
	if err != nil {
		return workload.RuleSnapshot{}, err
	}
	snapshot := workload.RuleSnapshot{Time: now, Sessions: make([]workload.RuleSession, 0, len(listed))}
	running := make([]storage.UsageQuery, 0)
	for _, client := range listed {
		session := newRuleSession(client, now)
		session.Superuser = superusers[client.LoginUser]
		if session.CCNT > 0 {
			running = append(running, storage.UsageQuery{
				Key: storage.QueryKey{Ssid: session.SSID, Ccnt: session.CCNT}, Start: session.QueryStart,
			})
		}
		snapshot.Sessions = append(snapshot.Sessions, session)
	}
	usage := g.usage.Update(running, now, g.maxUsageAge)
	for i := range snapshot.Sessions {
		session := &snapshot.Sessions[i]
		if used, ok := usage[storage.QueryKey{Ssid: session.SSID, Ccnt: session.CCNT}]; ok && session.CCNT > 0 {
			addUsageValues(session.Values, used)
		}
	}
	return snapshot, nil
}

// newRuleSession takes over everything but the resource usage.
func newRuleSession(client gp.ClientSession, now time.Time) workload.RuleSession {
	state, info := client.State, client.State.GetSessionInfo()
	session := workload.RuleSession{
		SessID:          state.GetSessionKey().GetSessId(),
		SSID:            int32(state.GetSessionKey().GetSessId()),
		BackendStart:    info.GetBackendStart().AsTime(),
		ListedStart:     client.ListedQueryStart,
		User:            client.LoginUser,
		Database:        info.GetDatabase(),
		ResourceGroup:   info.GetRsgname(),
		ApplicationName: info.GetApplicationName(),
		State:           info.GetState(),
		Values:          make(map[string]float64),
	}
	// The collector can miss the end of a query, so the database has to agree
	// that the session is busy.
	if strings.HasPrefix(session.State, "idle") {
		if session.IdleSince = idleSince(info); !session.IdleSince.IsZero() {
			session.Values[config.RuleConditionIdle] = max(now.Sub(session.IdleSince).Seconds(), 0)
		}
		return session
	}
	query := state.GetRunningQueryInfo()
	switch {
	case grpc.IsRunningQuery(state) && state.GetRunningQuery().GetCcnt() > 0:
		session.Active = true
		session.CCNT = state.GetRunningQuery().GetCcnt()
		session.QueryText = query.GetQueryText()
		session.QueryStart = client.ListedQueryStart
		// These belong to this very query, while the list can be a bit older.
		if query.GetSubmitTime().GetSeconds() > 0 {
			session.QueryStart = query.GetSubmitTime().AsTime()
		} else if query.GetStartTime().GetSeconds() > 0 {
			session.QueryStart = query.GetStartTime().AsTime()
		}
		addPlanValues(session.Values, query.GetPlanText(), query.GetGenerator())
	case info.QueuedSeconds != nil:
		// With resource groups a query waits before the collector sees it.
		session.Active = true
		session.QueryText = client.ListedQuery
		session.QueryStart = client.ListedQueryStart
	default:
		return session
	}
	if session.QueryStart.IsZero() {
		return session
	}
	duration := max(now.Sub(session.QueryStart).Seconds(), 0)
	session.Values[config.RuleConditionDuration] = duration
	if info.QueuedSeconds != nil {
		session.Values[config.RuleConditionQueued] = min(*info.QueuedSeconds, duration)
	}
	return session
}

// addPlanValues reads the cost and the number of slices from the plan text. The
// slice count of the collector is not used: while a query runs it has only the
// slices that already reported.
func addPlanValues(values map[string]float64, plan string, generator pbc.PlanGenerator) {
	if plan == "" {
		return
	}
	first, _, _ := strings.Cut(plan, "\n")
	if found := planCostPattern.FindStringSubmatch(first); found != nil {
		if cost, err := strconv.ParseFloat(found[1], 64); err == nil {
			switch generator {
			case pbc.PlanGenerator_PLAN_GENERATOR_OPTIMIZER:
				values[config.RuleConditionORCACost] = cost
			case pbc.PlanGenerator_PLAN_GENERATOR_PLANNER:
				values[config.RuleConditionPostgresCost] = cost
			}
		}
		slices := make(map[string]struct{})
		for _, slice := range planSlicePattern.FindAllStringSubmatch(plan, -1) {
			slices[slice[1]] = struct{}{}
		}
		// The slice of the coordinator has no motion and so no name.
		values[config.RuleConditionSlices] = float64(len(slices) + 1)
	}
}

func addUsageValues(values map[string]float64, usage storage.QueryUsage) {
	for condition, value := range map[string]*float64{
		config.RuleConditionCPU:    usage.CPUSeconds,
		config.RuleConditionMemory: usage.MemoryBytes,
		config.RuleConditionSpill:  usage.SpillBytes,
		config.RuleConditionDiskIO: usage.DiskIOBytes,
	} {
		if value != nil {
			values[condition] = *value
		}
	}
	var sum, highest float64
	for _, seconds := range usage.SegmentCPUSeconds {
		sum += seconds
		highest = max(highest, seconds)
	}
	if highest >= minSkewCPUSeconds {
		values[config.RuleConditionCPUSkew] = 100 * (1 - sum/float64(len(usage.SegmentCPUSeconds))/highest)
	}
}

// idleSince is zero when the start of the idle time is unknown.
func idleSince(info *pbc.SessionInfo) time.Time {
	if info.GetStateChange().GetSeconds() > 0 {
		return info.GetStateChange().AsTime()
	}
	if info.GetQueryStart().GetSeconds() > 0 {
		return info.GetQueryStart().AsTime()
	}
	return time.Time{}
}

// workloadRuleExecutor does the actions of enforcing rules.
type workloadRuleExecutor struct {
	session         func(ctx context.Context, sessID int) (gp.LiveSession, error)
	isCurrent       func(storage.QueryKey) bool
	resourceManager func(context.Context) (string, error)

	cancel, terminate func(ctx context.Context, session gp.LiveSession, message string) error
	move              func(ctx context.Context, session gp.LiveSession, resourceGroup string) error
}

// Act reads the session again, checks that the rule still applies to it, and
// then acts on exactly the state that was read.
func (e *workloadRuleExecutor) Act(ctx context.Context, match workload.RuleMatch) error {
	live, err := e.session(ctx, int(match.Session.SessID))
	if errors.Is(err, gp.ErrSessionNotFound) {
		return workload.SkippedError("the session has already ended")
	}
	if err != nil {
		return err
	}
	if err = e.stillApplies(match, live); err != nil {
		return err
	}
	live.MustWait = match.Rule.HasCondition(config.RuleConditionQueued)
	message := gp.SignalMessage("", fmt.Sprintf("workload rule %q", match.Rule.Name))
	switch match.Rule.Action {
	case config.RuleActionTerminateQuery:
		err = e.cancel(ctx, live, message)
	case config.RuleActionTerminateSession:
		if strings.EqualFold(live.User, "gpadmin") {
			return workload.SkippedError("sessions of gpadmin are never terminated")
		}
		err = e.terminate(ctx, live, message)
	case config.RuleActionMoveGroup:
		if mode, modeErr := e.resourceManager(ctx); modeErr == nil && !gp.UsesResourceGroups(mode) {
			return workload.SkippedError("the cluster does not use resource groups")
		}
		err = e.move(ctx, live, match.Rule.TargetResourceGroup)
	default:
		return fmt.Errorf("unknown workload rule action %q", match.Rule.Action)
	}
	if errors.Is(err, gp.ErrStatementChanged) {
		return workload.SkippedError("the query ended just before the action")
	}
	return err
}

// sameQueryTolerance is how much later than the collector the database can put
// the start of the same query: with bind parameters the query is planned before
// the message that runs it arrives.
const sameQueryTolerance = time.Second

func (e *workloadRuleExecutor) stillApplies(match workload.RuleMatch, live gp.LiveSession) error {
	seen := match.Session
	idle := strings.HasPrefix(live.State, "idle")
	switch {
	case live.BackendStart != nil && live.BackendStart.Unix() != seen.BackendStart.Unix():
		return workload.SkippedError("the session has already ended")
	case live.Superuser && !match.Rule.IncludeSuperusers:
		return workload.SkippedError("the user is a superuser now")
	case strings.HasPrefix(live.ApplicationName, workload.OwnApplicationNamePrefix):
		return workload.SkippedError("the session belongs to Command Center")
	case !seen.Active && (!idle || live.StateSeconds < match.Rule.Conditions[0].Threshold ||
		(match.Rule.ExcludeIdleInTransaction && live.State != "idle")):
		return workload.SkippedError("the session is no longer idle for that long")
	case seen.Active && idle:
		return workload.SkippedError("the query has already ended")
	case seen.CCNT > 0 && live.QueryStart != nil && live.QueryStart.Sub(seen.QueryStart) > sameQueryTolerance:
		// The collector can miss the end of a query. The statement that runs
		// now was sent after the one that matched had begun.
		return workload.SkippedError("the query has already ended")
	case match.Rule.HasCondition(config.RuleConditionQueued) && !live.Queued:
		return workload.SkippedError("the query no longer waits in the queue")
	case seen.CCNT > 0 && !e.isCurrent(storage.QueryKey{Ssid: seen.SSID, Ccnt: seen.CCNT}),
		seen.Active && seen.CCNT == 0 && (live.QueryStart == nil || !live.QueryStart.Equal(seen.QueryStart)):
		return workload.SkippedError("the query has already ended")
	}
	return nil
}

// auditLog returns the process-wide audit logger shared by the UI server and
// background services. It is created on first use from the auth config.
func (app *AgentApp) auditLog() *audit.Logger {
	app.auditOnce.Do(func() {
		app.auditLogger = audit.NewLogger(app.Config.Auth.AuditLogFile, app.Config.Auth.AuditLogLimit)
	})
	return app.auditLogger
}
