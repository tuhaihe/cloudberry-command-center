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
	"fmt"
	"sync"
	"time"

	"google.golang.org/protobuf/types/known/emptypb"

	pbm "github.com/apache/cloudberry-command-center/api/proto/agent_coordinator"
	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/audit"
	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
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
	var superusers superuserLister
	if app.workloadRuleService.NeedsSuperuserInfo() {
		pg := app.Config.CoordinatorConnection
		superusers = newSuperuserCache(superuserCacheTTL, func(queryCtx context.Context) (map[string]bool, error) {
			return querySuperusers(queryCtx, pg)
		})
	}
	go app.workloadRuleService.Run(ctx, func(evalCtx context.Context) (workload.RuleSnapshot, error) {
		return gatherWorkloadRuleSnapshot(evalCtx, app.getCoordinatorServer, superusers)
	}, &workloadRuleExecutor{actions: app.actionServer})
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
	conn, err := authn.ConnectCoordinator(ctx, pg, nil)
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

// gatherWorkloadRuleSnapshot lists live sessions for rule evaluation. When
// superusers is non-nil, sessions of superuser roles are flagged; if that set
// cannot be loaded the cycle fails rather than risk acting on a superuser.
func gatherWorkloadRuleSnapshot(ctx context.Context, grpcServer interface {
	GetGPQueries(context.Context, *pbm.GetGPQueriesReq) (*pbm.GetGPSessionsResponse, error)
}, superusers superuserLister) (workload.RuleSnapshot, error) {
	var superuserNames map[string]bool
	if superusers != nil {
		names, err := superusers.Superusers(ctx)
		if err != nil {
			return workload.RuleSnapshot{}, fmt.Errorf("list superuser roles for workload rules: %w", err)
		}
		superuserNames = names
	}
	now := time.Now()
	snapshot := workload.RuleSnapshot{Time: now, Sessions: make([]workload.RuleSession, 0)}
	pageToken := ""
	for page := 0; page < 1000; page++ {
		response, err := grpcServer.GetGPQueries(ctx, &pbm.GetGPQueriesReq{PageSize: 500, PageToken: pageToken})
		if err != nil {
			return workload.RuleSnapshot{}, fmt.Errorf("get queries for workload rules: %w", err)
		}
		for _, session := range response.SessionsState {
			if session == nil || session.SessionInfo == nil {
				continue
			}
			sample := workload.RuleSession{
				SessID:          session.SessionKey.GetSessId(),
				TmID:            session.SessionKey.GetTmId(),
				User:            session.SessionInfo.GetUser(),
				Database:        session.SessionInfo.GetDatabase(),
				ResourceGroup:   session.SessionInfo.GetRsgname(),
				ApplicationName: session.SessionInfo.GetApplicationName(),
				Superuser:       superuserNames[session.SessionInfo.GetUser()],
				State:           session.SessionInfo.GetState(),
				Active:          alertableQueryStatus(session.RunningQueryStatus) && session.RunningQuery != nil,
				DurationSeconds: queryDurationSeconds(session, now),
				IdleSeconds:     idleDurationSeconds(session.SessionInfo, now),
				SpillBytes:      session.GetQueryMetrics().GetSpill().GetTotalBytes(),
			}
			if session.RunningQuery != nil {
				sample.SSID = session.RunningQuery.GetSsid()
				sample.CCNT = session.RunningQuery.GetCcnt()
			}
			if info := session.RunningQueryInfo; info != nil {
				sample.QueryText = info.GetQueryText()
			}
			snapshot.Sessions = append(snapshot.Sessions, sample)
		}
		if response.NextPageToken == "" {
			break
		}
		if response.NextPageToken == pageToken {
			return workload.RuleSnapshot{}, fmt.Errorf("get queries for workload rules: pagination did not advance")
		}
		pageToken = response.NextPageToken
	}
	return snapshot, nil
}

func idleDurationSeconds(info *pbc.SessionInfo, now time.Time) float64 {
	if info == nil {
		return 0
	}
	var since time.Time
	if info.StateChange != nil && info.StateChange.Seconds > 0 {
		since = info.StateChange.AsTime()
	} else if info.QueryStart != nil && info.QueryStart.Seconds > 0 {
		since = info.QueryStart.AsTime()
	}
	if since.IsZero() {
		return 0
	}
	seconds := now.Sub(since).Seconds()
	if seconds < 0 {
		return 0
	}
	return seconds
}

type workloadRuleExecutor struct {
	actions interface {
		TerminateQuery(context.Context, *pbm.TerminateQueryRequest) (*pbm.TerminateResponse, error)
		TerminateSession(context.Context, *pbm.TerminateSessionRequest) (*pbm.TerminateResponse, error)
		MoveQueryToResourceGroup(context.Context, *pbm.MoveQueryToResourceGroupRequest) (*emptypb.Empty, error)
	}
}

func (e *workloadRuleExecutor) TerminateQuery(ctx context.Context, ssid, ccnt int32) error {
	response, err := e.actions.TerminateQuery(ctx, &pbm.TerminateQueryRequest{
		QueryKey: &pbc.QueryKey{Ssid: ssid, Ccnt: ccnt},
	})
	if err != nil {
		return err
	}
	return terminateStatusError(response)
}

func (e *workloadRuleExecutor) TerminateSession(ctx context.Context, sessID, tmID int64) error {
	response, err := e.actions.TerminateSession(ctx, &pbm.TerminateSessionRequest{
		SessionKey: &pbc.SessionKey{SessId: sessID, TmId: tmID},
	})
	if err != nil {
		return err
	}
	return terminateStatusError(response)
}

func (e *workloadRuleExecutor) MoveQueryToResourceGroup(ctx context.Context, ssid, ccnt int32, resourceGroup string) error {
	_, err := e.actions.MoveQueryToResourceGroup(ctx, &pbm.MoveQueryToResourceGroupRequest{
		QueryKey: &pbc.QueryKey{Ssid: ssid, Ccnt: ccnt}, ResourceGroupName: resourceGroup,
	})
	return err
}

func terminateStatusError(response *pbm.TerminateResponse) error {
	if response == nil {
		return fmt.Errorf("termination returned no response")
	}
	if response.GetStatusCode() != pbm.TerminateResponseStatusCode_TERMINATE_RESPONSE_STATUS_CODE_SUCCESS {
		return fmt.Errorf("termination failed: %s", response.GetStatusText())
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
