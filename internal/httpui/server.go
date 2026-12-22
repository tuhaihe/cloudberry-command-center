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
	"github.com/apache/cloudberry-command-center/internal/queryhistory"
	"github.com/apache/cloudberry-command-center/internal/recommendations"
	"github.com/apache/cloudberry-command-center/internal/sqleditor"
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
	recommendationService *recommendations.Service
	authConfig            config.AuthConfig
	authManager           *authn.Manager
	pgConfig              config.PGConfig
	auditLog              *audit.Logger
	alerts                *alerts.Service
	sqlEditor             *sqleditor.Service
	workloadRules         *workload.RuleService
	settings              *settingsSnapshot
	loginLimiter          *loginLimiter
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

// SetRecommendationsService attaches the optional cached maintenance
// recommendation service.
func (s *Server) SetRecommendationsService(service *recommendations.Service) {
	s.recommendationService = service
}

// RegisterRoutes registers all UI and API routes on the given mux.
func (s *Server) RegisterRoutes(mux *http.ServeMux) {
	// JSON API — read endpoints
	mux.HandleFunc("/api/resource-manager", s.handleGetResourceManager)
	mux.HandleFunc("/api/sessions", s.handleGetSessions)
	mux.HandleFunc("/api/session/", s.handleGetSession)
	mux.HandleFunc("/api/locks", s.handleGetLocks)
	mux.HandleFunc("/api/queries", s.handleGetQueries)
	mux.HandleFunc("/api/sessions/export", s.handleExportSessions)
	mux.HandleFunc("/api/queries/export", s.handleExportQueries)
	mux.HandleFunc("/api/history/export", s.handleExportHistory)
	mux.HandleFunc("/api/history/queries", s.handleGetHistoryQueries)
	mux.HandleFunc("/api/history/query", s.handleGetHistoryQuery)
	mux.HandleFunc("/api/query/", s.handleGetQuery)
	mux.HandleFunc("/api/stats/sessions", s.handleGetTotalSessionsStat)
	mux.HandleFunc("/api/extensions", s.handleGetExtensions)
	mux.HandleFunc("/api/extensions/consistency-check", s.handleGetExtensionConsistency)
	mux.HandleFunc("/api/databases", s.handleListDatabases)
	mux.HandleFunc("/api/databases/tree", s.handleDatabaseTree)
	mux.HandleFunc("/api/databases/table", s.handleTableDetail)
	mux.HandleFunc("/api/hosts/running-queries", s.handleGetHostsRunningQueries)
	mux.HandleFunc("/api/hosts/", s.handleGetHostRunningQueries)
	mux.HandleFunc("/api/metrics/trends", s.handleGetMetricsTrend)
	mux.HandleFunc("/api/events", s.handleProcfsEvents)
	mux.HandleFunc("/api/procfs/pid-proc-info", s.handleGetPidProcInfo)
	mux.HandleFunc("/api/cluster/health", s.handleGetClusterHealth)
	mux.HandleFunc("/api/cluster/info", s.handleGetClusterInfo)
	mux.HandleFunc("/api/cluster/xid-age", s.handleGetClusterXIDAge)
	mux.HandleFunc("/api/cluster/replication", s.handleGetClusterReplication)
	mux.HandleFunc("/api/cluster/vacuum", s.handleGetClusterVacuum)
	mux.HandleFunc("/api/configuration", s.handleGetConfiguration)
	mux.HandleFunc("/api/storage", s.handleGetStorage)
	mux.HandleFunc("/api/recommendations", s.handleGetRecommendations)
	mux.HandleFunc("/api/config-advisor", s.handleGetConfigAdvisor)
	mux.HandleFunc("/api/config-advisor/os", s.handleGetHostConfigAdvisor)
	mux.HandleFunc("/api/pxf", s.handleGetPXF)
	mux.HandleFunc("/api/backups", s.handleGetBackups)

	// Authentication and audit (the global middleware allows login/me/logout).
	mux.HandleFunc("/api/auth/me", s.handleAuthMe)
	mux.HandleFunc("/api/auth/login", s.handleAuthLogin)
	mux.HandleFunc("/api/auth/logout", s.handleAuthLogout)
	mux.HandleFunc("/api/audit-log", s.handleGetAuditLog)
	mux.HandleFunc("/api/roles", s.handleGetRoles)
	mux.HandleFunc("/api/alerts", s.handleGetAlerts)
	mux.HandleFunc("/api/settings", s.handleGetSettings)

	// JSON API — action endpoints, role-gated and audit logged.
	mux.HandleFunc("/api/action/terminate-session", s.withActionAudit("terminate-session", s.handleTerminateSession))
	mux.HandleFunc("/api/action/terminate-query", s.withActionAudit("terminate-query", s.handleTerminateQuery))
	mux.HandleFunc("/api/action/terminate-queries", s.withActionAudit("terminate-queries", s.handleTerminateQueries))
	mux.HandleFunc("/api/action/terminate-sessions", s.withActionAudit("terminate-sessions", s.handleTerminateSessions))
	mux.HandleFunc("/api/action/move-query-rsg", s.withActionAudit("move-query-rsg", s.handleMoveQueryToResourceGroup))
	mux.HandleFunc("/api/alerts/ack", s.withActionAudit("ack-alert", s.handleAckAlert))
	mux.HandleFunc("/api/alerts/test-notification", s.withActionAudit("test-notification", s.handleTestNotification))
	mux.HandleFunc("/api/sql/meta", s.handleGetSQLMeta)
	mux.HandleFunc("/api/sql/history", s.handleGetSQLHistory)
	mux.HandleFunc("/api/sql/execute", s.handleSQLExecute)
	mux.HandleFunc("/api/workload/queues", s.handleGetWorkloadQueues)
	mux.HandleFunc("/api/workload/rules", s.handleGetWorkloadRules)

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
