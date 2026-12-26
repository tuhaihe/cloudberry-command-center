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

// Package httpui provides an HTTP server that serves a web-based Command Center
// UI and a JSON REST API wrapping the gRPC GetGPInfo and ActionService services.
//
// The JSON API endpoints mirror the existing CSV HTTP endpoints but return JSON
// instead of CSV, making them suitable for consumption by a browser-based SPA.
//
// Static frontend assets are served from an embedded filesystem (go:embed) with
// SPA fallback routing — any path that does not match an API route or a static
// file is served as index.html so that client-side routing works correctly.
package httpui

import (
	"context"
	"fmt"
	"net/http"
	"time"

	pbm "github.com/apache/cloudberry-command-center/api/proto/agent_coordinator"
	"github.com/apache/cloudberry-command-center/internal/alerts"
	"github.com/apache/cloudberry-command-center/internal/audit"
	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
	ygrpc "github.com/apache/cloudberry-command-center/internal/grpc"
	"github.com/apache/cloudberry-command-center/internal/hba"
	"github.com/apache/cloudberry-command-center/internal/logerrors"
	"github.com/apache/cloudberry-command-center/internal/metricshistory"
	"github.com/apache/cloudberry-command-center/internal/operations"
	"github.com/apache/cloudberry-command-center/internal/probes"
	"github.com/apache/cloudberry-command-center/internal/queryhistory"
	"github.com/apache/cloudberry-command-center/internal/recommendations"
	"github.com/apache/cloudberry-command-center/internal/sqleditor"
	"github.com/apache/cloudberry-command-center/internal/usage"
	"github.com/apache/cloudberry-command-center/internal/workload"
	"go.uber.org/zap"
)

// Server serves the web UI and its JSON API.
type Server struct {
	logger          *zap.SugaredLogger
	grpcServer      *ygrpc.GetCoordinatorInfoServer
	actionServer    *ygrpc.ActionsServer
	clusterID       string
	resourceManager func(context.Context) (string, error)
	history         *queryhistory.Service
	// exportHistory opens a history export; nil without an archive. Tests replace it.
	exportHistory         func(ctx context.Context, p queryhistory.SearchParams, limit int) (*queryhistory.Export, error)
	metricsHistory        metricsHistory
	probes                *probes.Service
	probeHistory          probeHistory
	tableHistory          tableHistory
	usage                 usageSource
	usageScheduler        *usage.Scheduler
	usageSchedulerMessage string
	recommendationService *recommendations.Service
	authConfig            config.AuthConfig
	authManager           *authn.Manager
	pgConfig              config.PGConfig
	auditLog              *audit.Logger
	alerts                *alerts.Service
	sqlEditor             *sqleditor.Service
	workloadRules         *workload.RuleService
	resourceGroups        resourceGroupService
	groupEditEnabled      bool
	assignment            assignmentService
	assignmentEditEnabled bool
	settings              *settingsSnapshot
	hba                   *hba.Service
	operations            *operations.Service
	resize                resizeService
	logErrors             *logerrors.Cluster
	logErrorArchive       logErrorArchive
	loginLimiter          *loginLimiter
	oidcProviders         []*authn.OIDCProvider
	// oidcLimiter only caps the logins in flight. It is separate, so that a slow
	// provider does not block the login with a database password.
	oidcLimiter  *loginLimiter
	nodeProgress nodeProgressFunc // nil when switched off
	// authenticateLogin checks a login password; tests replace it.
	authenticateLogin func(ctx context.Context, pg config.PGConfig, authConfig config.AuthConfig, username, password string) (*authn.Identity, error)
	startedAt         time.Time
}

// NewServer creates a new UI server that delegates data retrieval to the given
// gRPC servers.
func NewServer(
	logger *zap.SugaredLogger,
	grpcServer *ygrpc.GetCoordinatorInfoServer,
	actionServer *ygrpc.ActionsServer,
	clusterID string,
) *Server {
	return &Server{
		logger:            logger,
		grpcServer:        grpcServer,
		actionServer:      actionServer,
		clusterID:         clusterID,
		startedAt:         time.Now(),
		auditLog:          audit.NewLogger("", 1000),
		loginLimiter:      newLoginLimiter(),
		oidcLimiter:       newLoginLimiter(),
		authenticateLogin: authn.AuthenticateDatabase,
		resourceManager: func(ctx context.Context) (string, error) {
			if grpcServer == nil {
				return "", fmt.Errorf("coordinator service is not initialized")
			}
			response, err := grpcServer.GetResourceManager(ctx, &pbm.GetResourceManagerReq{})
			if err != nil {
				return "", err
			}
			return response.GetResourceManager(), nil
		},
	}
}

// SetHistoryService attaches the optional ClickHouse query-history reader. A
// nil service means query history is not available.
func (s *Server) SetHistoryService(history *queryhistory.Service) {
	s.history = history
	if history != nil {
		s.exportHistory = history.Export
	}
}

// SetMetricsHistory attaches the optional ClickHouse metric-history reader.
func (s *Server) SetMetricsHistory(service *metricshistory.Service) {
	if service != nil {
		s.metricsHistory = service
		s.probeHistory = service
		s.tableHistory = service
		s.logErrorArchive = service
	}
}

// SetRecommendationsService attaches the optional maintenance scan.
func (s *Server) SetRecommendationsService(service *recommendations.Service) {
	s.recommendationService = service
}

// routeMux is what RegisterRoutes needs of http.ServeMux. A test uses it to see
// every route that is really registered.
type routeMux interface {
	Handle(pattern string, handler http.Handler)
	HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request))
}

// RegisterRoutes registers all UI and API routes on the given mux.
//
// Each route needs an entry in the policy table of package auth. Without one it
// is denied to everyone.
func (s *Server) RegisterRoutes(mux routeMux) {
	handle := func(pattern string, handler http.HandlerFunc) {
		mux.HandleFunc(pattern, s.guard(pattern, handler))
	}
	// An action also writes to the audit log, whether it is denied or not.
	action := func(pattern, name string, handler http.HandlerFunc) {
		mux.HandleFunc(pattern, s.withActionAudit(name, s.guard(pattern, handler)))
	}

	// JSON API — read endpoints
	handle("/api/resource-manager", s.handleGetResourceManager)
	handle("/api/sessions", s.handleGetSessions)
	handle("/api/session/", s.handleGetSession)
	handle("/api/locks", s.handleGetLocks)
	handle("/api/queries", s.handleGetQueries)
	handle("/api/sessions/export", s.handleExportSessions)
	handle("/api/queries/export", s.handleExportQueries)
	handle("/api/history/export", s.handleExportHistory)
	handle("/api/history/queries", s.handleGetHistoryQueries)
	handle("/api/history/query", s.handleGetHistoryQuery)
	handle("/api/query/", s.handleGetQuery)
	handle("/api/usage", s.handleGetUsage)
	handle("/api/usage/export", s.handleExportUsage)
	handle("/api/usage/reports", s.handleGetUsageReports)
	handle("/api/usage/reports/preview", s.handlePreviewUsageReport)
	handle("/api/stats/sessions", s.handleGetTotalSessionsStat)
	handle("/api/extensions", s.handleGetExtensions)
	handle("/api/extensions/consistency-check", s.handleGetExtensionConsistency)
	handle("/api/databases", s.handleListDatabases)
	handle("/api/databases/tree", s.handleDatabaseTree)
	handle("/api/databases/table", s.handleTableDetail)
	handle("/api/hosts/running-queries", s.handleGetHostsRunningQueries)
	handle("/api/hosts/", s.handleGetHostRunningQueries)
	handle("/api/metrics/trends", s.handleGetMetricsTrend)
	handle("/api/probes", s.handleGetProbes)
	handle("/api/probes/history", s.handleGetProbeHistory)
	handle("/api/events", s.handleProcfsEvents)
	handle("/api/procfs/pid-proc-info", s.handleGetPidProcInfo)
	handle("/api/cluster/health", s.handleGetClusterHealth)
	handle("/api/cluster/info", s.handleGetClusterInfo)
	handle("/api/cluster/xid-age", s.handleGetClusterXIDAge)
	handle("/api/cluster/replication", s.handleGetClusterReplication)
	handle("/api/cluster/vacuum", s.handleGetClusterVacuum)
	handle("/api/cluster/failover-history", s.handleGetFailoverHistory)
	handle("/api/cluster/resize", s.handleGetResize)
	handle("/api/cluster/resize/checks", s.handleGetResizeChecks)
	handle("/api/cluster/resize/tables", s.handleGetResizeTables)
	handle("/api/cluster/resize/preview", s.handlePreviewResize)
	handle("/api/configuration", s.handleGetConfiguration)
	handle("/api/configuration/hba", s.handleGetHBA)
	handle("/api/configuration/hba/match", s.handleMatchHBA)
	handle("/api/configuration/hba/preview", s.handlePreviewHBA)
	handle("/api/configuration/hba/standby", s.handleGetHBAStandby)
	handle("/api/configuration/hba/version", s.handleGetHBAVersion)
	handle("/api/configuration/hba/versions", s.handleGetHBAVersions)
	handle("/api/storage", s.handleGetStorage)
	handle("/api/recommendations", s.handleGetRecommendations)
	handle("/api/tables/activity", s.handleGetTableActivity)
	handle("/api/tables/growth", s.handleGetTableGrowth)
	handle("/api/tables/history", s.handleGetTableHistory)
	handle("/api/config-advisor", s.handleGetConfigAdvisor)
	handle("/api/config-advisor/os", s.handleGetHostConfigAdvisor)
	handle("/api/pxf", s.handleGetPXF)
	handle("/api/backups", s.handleGetBackups)
	handle("/api/errors", s.handleGetErrors)
	handle("/api/operations", s.handleGetOperations)
	handle("/api/operations/detail", s.handleGetOperation)
	handle("/api/operations/log", s.handleGetOperationLog)

	// Authentication and audit (login, me, logout and oidc are public).
	handle("/api/auth/me", s.handleAuthMe)
	handle("/api/auth/login", s.handleAuthLogin)
	handle("/api/auth/logout", s.handleAuthLogout)
	handle("/api/auth/oidc/login", s.handleOIDCLogin)
	handle(oidcCallbackPath, s.handleOIDCCallback)
	handle("/api/audit-log", s.handleGetAuditLog)
	handle("/api/roles", s.handleGetRoles)
	handle("/api/alerts", s.handleGetAlerts)
	handle("/api/settings", s.handleGetSettings)

	// JSON API — action endpoints, audit logged.
	action("/api/action/terminate-session", "terminate-session", s.handleTerminateSession)
	action("/api/action/terminate-query", "terminate-query", s.handleTerminateQuery)
	action("/api/action/terminate-queries", "terminate-queries", s.handleTerminateQueries)
	action("/api/action/terminate-sessions", "terminate-sessions", s.handleTerminateSessions)
	action("/api/action/move-query-rsg", "move-query-rsg", s.handleMoveQueryToResourceGroup)
	action("/api/probes/save", "save-probe", s.handleSaveProbe)
	action("/api/probes/delete", "delete-probe", s.handleDeleteProbe)
	action("/api/recommendations/run", "run-maintenance-scan", s.handleRunRecommendations)
	action("/api/recommendations/schedule", "set-scan-schedule", s.handleSetScanSchedule)
	action("/api/alerts/ack", "ack-alert", s.handleAckAlert)
	action("/api/alerts/rules/save", "save-alert-rule", s.handleSaveAlertRule)
	action("/api/alerts/rules/delete", "delete-alert-rule", s.handleDeleteAlertRule)
	action("/api/alerts/rules/mute", "mute-alert-rule", s.handleMuteAlertRule)
	handle("/api/alerts/rules/preview", s.handlePreviewAlertRule)
	action("/api/recommendations/limits", "set-recommendation-limits", s.handleSetRecommendationLimits)
	action("/api/configuration/hba/save", "save-pg-hba", s.handleSaveHBA)
	action("/api/cluster/resize/start", "resize-cluster", s.handleStartResize)
	action("/api/cluster/resize/finish", "finish-expansion", s.handleFinishResize)
	action("/api/operations/cancel", "cancel-operation", s.handleCancelOperation)
	action("/api/alerts/test-notification", "test-notification", s.handleTestNotification)
	action("/api/usage/reports/save", "save-usage-report", s.handleSaveUsageReport)
	action("/api/usage/reports/delete", "delete-usage-report", s.handleDeleteUsageReport)
	action("/api/usage/reports/send", "send-usage-report", s.handleSendUsageReport)
	handle("/api/sql/meta", s.handleGetSQLMeta)
	handle("/api/sql/history", s.handleGetSQLHistory)
	handle("/api/sql/execute", s.handleSQLExecute)
	handle("/api/workload/queues", s.handleGetWorkloadQueues)
	handle("/api/workload/rules", s.handleGetWorkloadRules)
	handle("/api/workload/groups", s.handleGetResourceGroups)
	handle("/api/workload/groups/history", s.handleGetResourceGroupHistory)
	handle("/api/workload/groups/io", s.handleGetResourceGroupIO)
	handle("/api/workload/groups/preview", s.handlePreviewResourceGroupChange)
	for _, change := range []workload.GroupAction{workload.GroupCreate, workload.GroupAlter, workload.GroupDrop, workload.GroupAssignRole} {
		action("/api/workload/groups/"+string(change), resourceGroupAuditPrefix+string(change), s.changeResourceGroup(change))
	}
	action("/api/workload/rules/save", "save-workload-rule", s.handleSaveWorkloadRule)
	action("/api/workload/rules/delete", "delete-workload-rule", s.handleDeleteWorkloadRule)
	action("/api/workload/rules/reorder", "reorder-workload-rules", s.handleReorderWorkloadRules)
	action("/api/workload/rules/import", "import-workload-rules", s.handleImportWorkloadRules)
	handle("/api/workload/rules/test", s.handleTestWorkloadRule)
	handle("/api/workload/assignment", s.handleGetAssignment)
	handle("/api/workload/assignment/check", s.handleCheckAssignment)
	action("/api/workload/assignment/save", "save-assignment-rules", s.handleSaveAssignment)

	// Static files — SPA fallback
	mux.Handle("/", spaHandler())
}

// grpcServerReady reports whether the gRPC backend is available.
// It writes an HTTP 503 response and returns false when the server is nil.
func (s *Server) grpcServerReady(w http.ResponseWriter) bool {
	if s.grpcServer == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "UI handler is not available: coordinator server not initialized")
		return false
	}
	return true
}

// actionServerReady reports whether the action gRPC backend is available.
func (s *Server) actionServerReady(w http.ResponseWriter) bool {
	if s.actionServer == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "action handler is not available: action server not initialized")
		return false
	}
	return true
}

// NewHTTPServer creates an http.Server with all UI routes registered.
func NewHTTPServer(addr string, server *Server) *http.Server {
	mux := http.NewServeMux()
	server.RegisterRoutes(mux)
	var handler http.Handler = mux
	if server.authEnabled() {
		handler = server.authMiddleware(mux)
	}
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}
