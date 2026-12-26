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
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gofrs/flock"
	gogrpc "google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/reflection"

	pbm "github.com/apache/cloudberry-command-center/api/proto/agent_coordinator"
	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
	"github.com/apache/cloudberry-command-center/internal/alerts"
	"github.com/apache/cloudberry-command-center/internal/audit"
	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/baseapp"
	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/coordinator"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/gp/coordinator_sentinel"
	"github.com/apache/cloudberry-command-center/internal/gp/stat_activity"
	"github.com/apache/cloudberry-command-center/internal/gp/workfile_usage"
	"github.com/apache/cloudberry-command-center/internal/grpc"
	"github.com/apache/cloudberry-command-center/internal/hba"
	"github.com/apache/cloudberry-command-center/internal/httpcsv"
	"github.com/apache/cloudberry-command-center/internal/httpui"
	"github.com/apache/cloudberry-command-center/internal/logerrors"
	"github.com/apache/cloudberry-command-center/internal/metrics"
	"github.com/apache/cloudberry-command-center/internal/metricshistory"
	"github.com/apache/cloudberry-command-center/internal/nodeprogress"
	"github.com/apache/cloudberry-command-center/internal/operations"
	"github.com/apache/cloudberry-command-center/internal/probes"
	"github.com/apache/cloudberry-command-center/internal/queryhistory"
	"github.com/apache/cloudberry-command-center/internal/recommendations"
	"github.com/apache/cloudberry-command-center/internal/resize"
	"github.com/apache/cloudberry-command-center/internal/sqleditor"
	"github.com/apache/cloudberry-command-center/internal/storage"
	"github.com/apache/cloudberry-command-center/internal/uds"
	"github.com/apache/cloudberry-command-center/internal/usage"
	"github.com/apache/cloudberry-command-center/internal/workload"
	"go.uber.org/zap"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

type AgentApp struct {
	*baseapp.App
	Config               *config.Config
	GrpcServer           *gogrpc.Server
	SetQIServer          *grpc.SetQueryInfoServer
	getCoordinatorServer *grpc.GetCoordinatorInfoServer
	actionServer         *grpc.ActionsServer
	pingHttp             *http.Server
	csvHttp              *http.Server
	uiHttp               *http.Server
	authManager          *authn.Manager
	auditOnce            sync.Once
	auditLogger          *audit.Logger
	alertService         *alerts.Service
	probeService         *probes.Service
	sqlEditorService     *sqleditor.Service
	workloadRuleService  *workload.RuleService
	backgroundStorage    *coordinator.BackgroundStorage
	nodeSamples          *nodeprogress.Store
	logErrors            *logerrors.Collector // logs of this host
	clusterLogErrors     *logerrors.Cluster   // all hosts, on the coordinator
	metricsHistory       *metricshistory.Service
	maintenanceScan      *recommendations.Service
	usageService         *usage.Service
	usageScheduler       *usage.Scheduler
	// usageSchedulerMessage says why there is no usageScheduler.
	usageSchedulerMessage string
	filelock              *flock.Flock
}

type keepAliveCheck struct {
	name      string
	checkFunc func() bool
}

type pingHandler struct {
	mu     sync.Mutex // only one ping in progress
	logger *zap.SugaredLogger

	backgroundStorage *coordinator.BackgroundStorage
	keepAliveChecks   []keepAliveCheck
}

const (
	PING_TIMEOUT            = 1 * time.Second
	KEEPALIVE_CHECK_TIMEOUT = 16 * time.Minute
)

func NewPingHandler(logger *zap.SugaredLogger, backgroundStorage *coordinator.BackgroundStorage) *pingHandler {
	return &pingHandler{
		keepAliveChecks:   make([]keepAliveCheck, 0),
		logger:            logger,
		backgroundStorage: backgroundStorage,
	}
}

func (h *pingHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	start := time.Now()

	ctx, cancel := context.WithTimeout(context.Background(), PING_TIMEOUT)
	defer cancel()

	c := make(chan interface{})

	go func(ctx context.Context) {
		for {
			select {
			case <-ctx.Done():
				return
			default:
				if h.backgroundStorage.RQStorage.CanLock() {
					if h.backgroundStorage.SessionStorage.CanLock() {
						c <- struct{}{}
						close(c)
						return
					}
				}
				/* } */
			}
			time.Sleep(PING_TIMEOUT / 20)
		}
	}(ctx)

	for _, check := range h.keepAliveChecks {
		if !check.checkFunc() {
			h.logger.Infof("keep-alive check '%s' failed", check.name)
			w.WriteHeader(http.StatusInternalServerError)

			_, err := fmt.Fprintf(w, "2; Failed to check %s, took %s", check.name, time.Since(start))
			if err != nil {
				h.logger.Errorf("Failed to send data: %v", err)
			}
			return
		}
	}

	select {
	case <-ctx.Done():
		h.logger.Infof("lock check failed in %s", time.Since(start))
		w.WriteHeader(http.StatusInternalServerError)
		_, err := fmt.Fprintf(w, "2; Failed to lock data in %s", time.Since(start))
		if err != nil {
			h.logger.Errorf("Failed to send data: %v", err)
		}

	case <-c:
		_, err := fmt.Fprintf(w, "0; All Ok, took %s", time.Since(start))
		if err != nil {
			h.logger.Errorf("Failed to send data: %v", err)
		}
	}
}

func requestDurationBuckets() []float64 {
	return []float64{
		(1 * time.Millisecond).Seconds(),
		(10 * time.Millisecond).Seconds(),
		(20 * time.Millisecond).Seconds(),
		(50 * time.Millisecond).Seconds(),
		(100 * time.Millisecond).Seconds(),
		(200 * time.Millisecond).Seconds(),
		(500 * time.Millisecond).Seconds(),
		(1 * time.Second).Seconds(),
		(2 * time.Second).Seconds(),
		(5 * time.Second).Seconds(),
		(10 * time.Second).Seconds(),
		(20 * time.Second).Seconds(),
		(30 * time.Second).Seconds(),
	}
}

func requestHistogramLabels() []string {
	return []string{
		"method",
	}
}

func requestQueryBuckets() []float64 {
	return []float64{
		(10 * time.Millisecond).Seconds(),
		(50 * time.Millisecond).Seconds(),
		(100 * time.Millisecond).Seconds(),
		(1 * time.Second).Seconds(),
		(2 * time.Second).Seconds(),
		(5 * time.Second).Seconds(),
		(10 * time.Second).Seconds(),
		(30 * time.Second).Seconds(),
		(1 * time.Minute).Seconds(),
		(2 * time.Minute).Seconds(),
		(5 * time.Minute).Seconds(),
		(10 * time.Minute).Seconds(),
		(30 * time.Minute).Seconds(),
		(1 * time.Hour).Seconds(),
		(2 * time.Hour).Seconds(),
		(3 * time.Hour).Seconds(),
		(5 * time.Hour).Seconds(),
		(12 * time.Hour).Seconds(),
	}
}

func requestQueryLabels() []string {
	return []string{}
}

func requestQueryStatuses() []string {
	return []string{
		"status",
	}
}

func (app *AgentApp) lockFile() error {
	lockfile := app.Config.Lockfile
	if lockfile == "" {
		switch {
		case app.Config.SocketFile != "":
			lockfile = app.Config.SocketFile + ".lock"
		case app.Config.UDSFile != "":
			lockfile = app.Config.UDSFile + ".lock"
		default:
			lockfile = filepath.Join(os.TempDir(), "cloudberry-command-center.sock.lock")
		}
	}
	app.filelock = flock.New(lockfile)
	if locked, err := app.filelock.TryLock(); !locked {
		msg := "Possibly another instance is running."
		if err != nil {
			msg = err.Error()
		}
		return fmt.Errorf("failed to acquire lock on %s: %s", lockfile, msg)
	}
	return nil
}

func (app *AgentApp) unlockFile() {
	_ = app.filelock.Unlock()
}

func InitMetrics() {
	metrics.AgentMetrics = &metrics.AgentMetricsType{
		NewSessions:          promauto.NewCounter(prometheus.CounterOpts{Name: "new_sessions"}),
		NewQueries:           promauto.NewCounter(prometheus.CounterOpts{Name: "new_queries"}),
		DeletedSessions:      promauto.NewCounter(prometheus.CounterOpts{Name: "deleted_sessions"}),
		DeletedQueries:       promauto.NewCounter(prometheus.CounterOpts{Name: "deleted_queries"}),
		NewAggregatedQueries: promauto.NewCounter(prometheus.CounterOpts{Name: "new_aggregated_queries"}),
		DroppedQueries:       promauto.NewCounter(prometheus.CounterOpts{Name: "dropped_queries"}),

		TotalSessions:     promauto.NewGauge(prometheus.GaugeOpts{Name: "total_sessions"}),
		TotalQueries:      promauto.NewGauge(prometheus.GaugeOpts{Name: "total_queries"}),
		AggregatedQueries: promauto.NewGauge(prometheus.GaugeOpts{Name: "aggregated_queries"}),

		HandleLatencies: promauto.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "time",
			Buckets: requestDurationBuckets(),
		}, requestHistogramLabels()),
		QueryLatencies: promauto.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "query",
			Buckets: requestQueryBuckets(),
		}, requestQueryLabels()),
		SliceLatencies: promauto.NewHistogramVec(
			prometheus.HistogramOpts{
				Name:    "slice",
				Buckets: requestQueryBuckets(),
			}, requestQueryLabels()),
		FailedQueries:           promauto.NewCounter(prometheus.CounterOpts{Name: "failed_queries"}),
		QueryStatuses:           promauto.NewCounterVec(prometheus.CounterOpts{Name: "query_statuses"}, requestQueryStatuses()),
		QueriesInFlight:         promauto.NewGauge(prometheus.GaugeOpts{Name: "queries_in_flight"}),
		ExecutingQueryLatencies: metrics.NewTimeGaugeHistogram("executing_query", "executing queries latencies", prometheus.DefaultRegisterer, requestQueryBuckets()),

		ProcfsRefreshes:              promauto.NewCounter(prometheus.CounterOpts{Name: "procfs_refreshes_total", Help: "Total successful procfs refresh cycles"}),
		ProcfsRefreshErrors:          promauto.NewCounter(prometheus.CounterOpts{Name: "procfs_refresh_errors_total", Help: "Total failed procfs refresh cycles"}),
		ProcfsStorageSnapshots:       promauto.NewGauge(prometheus.GaugeOpts{Name: "procfs_storage_snapshots", Help: "Number of procfs snapshots currently stored"}),
		ProcfsStorageRows:            promauto.NewGauge(prometheus.GaugeOpts{Name: "procfs_storage_rows", Help: "Total number of process rows across all stored procfs snapshots"}),
		ProcfsLatestRows:             promauto.NewGauge(prometheus.GaugeOpts{Name: "procfs_latest_rows", Help: "Number of process rows in the latest procfs snapshot"}),
		ProcfsHostsExpected:          promauto.NewGauge(prometheus.GaugeOpts{Name: "procfs_hosts_expected", Help: "Number of hosts expected in the latest procfs refresh"}),
		ProcfsHostsResponded:         promauto.NewGauge(prometheus.GaugeOpts{Name: "procfs_hosts_responded", Help: "Number of hosts that responded in the latest procfs refresh"}),
		ProcfsLastRefreshUnix:        promauto.NewGauge(prometheus.GaugeOpts{Name: "procfs_last_refresh_unix", Help: "Unix timestamp of the latest successful procfs refresh"}),
		ProcfsRefreshIntervalSeconds: promauto.NewGauge(prometheus.GaugeOpts{Name: "procfs_refresh_interval_seconds", Help: "Observed interval between successful procfs refreshes"}),
		ProcfsFreshnessSeconds:       promauto.NewGauge(prometheus.GaugeOpts{Name: "procfs_freshness_seconds", Help: "Age in seconds of the latest stored procfs snapshot at update time"}),

		GCRuns:            promauto.NewCounter(prometheus.CounterOpts{Name: "gc_runs"}),
		GCDeletedQueries:  promauto.NewCounter(prometheus.CounterOpts{Name: "gc_deleted_queries"}),
		GCArchivedQueries: promauto.NewCounter(prometheus.CounterOpts{Name: "gc_archived_queries"}),

		QueriesArchivedComplete:      promauto.NewCounter(prometheus.CounterOpts{Name: "queries_archived_complete"}),
		QueriesArchivedTimeout:       promauto.NewCounter(prometheus.CounterOpts{Name: "queries_archived_timeout"}),
		QueriesArchivedSessionFailed: promauto.NewCounter(prometheus.CounterOpts{Name: "queries_archived_session_failed"}),

		// Writer pipeline metrics
		WriterProcessedMessages: promauto.NewCounterVec(prometheus.CounterOpts{
			Name: "writer_processed_messages_total",
			Help: "Total number of messages successfully processed by writer pipeline",
		}, []string{"stream", "target"}),
		FileArchiveRecords: promauto.NewCounterVec(prometheus.CounterOpts{
			Name: "file_archive_records_total",
			Help: "File archive records by stream and size-limit outcome (unchanged, truncated, or dropped).",
		}, []string{"stream", "outcome"}),
		WriterDroppedMessages: promauto.NewCounterVec(prometheus.CounterOpts{
			Name: "writer_dropped_messages_total",
			Help: "Total number of messages dropped by writer pipeline",
		}, []string{"stream", "target"}),
		WriterDuration: promauto.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "writer_duration_seconds",
			Help:    "Duration of writer batch operations",
			Buckets: prometheus.DefBuckets,
		}, []string{"stream", "target"}),
		WriterBatchSize: promauto.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "writer_batch_size",
			Help:    "Size of batches processed by writer pipeline",
			Buckets: []float64{1, 5, 10, 25, 50, 100, 250, 500, 1000},
		}, []string{"stream", "target"}),
		WriterQueuedBatches: promauto.NewGaugeVec(prometheus.GaugeOpts{
			Name: "writer_queued_batches",
			Help: "Number of batches currently queued in writer pipeline",
		}, []string{"stream", "target"}),
	}
}

func grpcServerOptions(cfg *config.Config) ([]gogrpc.ServerOption, error) {
	options := []gogrpc.ServerOption{
		gogrpc.MaxRecvMsgSize(int(cfg.MaxMessageSize)),
		gogrpc.MaxSendMsgSize(int(cfg.MaxMessageSize)),
	}
	if cfg.GRPCTLS.Enabled {
		serverTLS, err := config.LoadGRPCServerTLS(cfg.GRPCTLS)
		if err != nil {
			return nil, fmt.Errorf("configure gRPC server TLS: %w", err)
		}
		options = append(options, gogrpc.Creds(credentials.NewTLS(serverTLS)))
	}
	return options, nil
}

func NewApp(
	baseApp *baseapp.App,
	config *config.Config,
	backgroundStorage *coordinator.BackgroundStorage,
) (*AgentApp, error) {
	if err := coordinator.ConfigureGRPCTLS(config.GRPCTLS); err != nil {
		return nil, fmt.Errorf("configure gRPC client TLS: %w", err)
	}
	serverOptions, err := grpcServerOptions(config)
	if err != nil {
		return nil, err
	}
	s := gogrpc.NewServer(serverOptions...)
	agentApp := &AgentApp{
		App:                 baseApp,
		Config:              config,
		GrpcServer:          s,
		authManager:         authn.NewManager(config.Auth.SessionSecret, config.Auth.SessionTTL),
		alertService:        alerts.NewService(config.Alerts, baseApp.L()),
		sqlEditorService:    sqleditor.NewService(config.SQLEditor, config.CoordinatorConnection, baseApp.L()),
		workloadRuleService: workload.NewRuleService(config.WorkloadRules, baseApp.L()),
		backgroundStorage:   backgroundStorage,
		nodeSamples:         nodeprogress.NewStore(),
		probeService:        probes.NewService(config.Probes, config.CoordinatorConnection, baseApp.L()),
		metricsHistory:      metricshistory.NewService(config),
	}
	// Only the UI shows the results of the scan.
	if config.Role == "coordinator" && config.UIPort > 0 {
		// A nil *Service in the interface would not be nil.
		var history recommendations.History
		if agentApp.metricsHistory != nil {
			history = agentApp.metricsHistory
		}
		if agentApp.maintenanceScan, err = recommendations.NewService(config.Recommendations, history, baseApp.L()); err != nil {
			return nil, err
		}
	}
	if config.Role == "coordinator" && config.Alerts.Enabled {
		if err = agentApp.alertService.ConfigureNotifications(config.ClusterID, os.LookupEnv); err != nil {
			return nil, err
		}
	}
	if config.Role == "coordinator" {
		agentApp.configureUsage()
	}
	if config.LogErrors.Enabled {
		agentApp.logErrors = logerrors.NewCollector(config.LogErrors, baseApp.L())
		if config.Role == "coordinator" {
			agentApp.clusterLogErrors = logerrors.NewCluster(config.LogErrors.MaxClusterGroups, config.LogErrors.Retention)
		}
	}
	if config.Role == "segment" {
		agentApp.SetQIServer = &grpc.SetQueryInfoServer{Logger: baseApp.L(), LogWorkAmount: config.SegmentLogWorkAmount, RQStorage: backgroundStorage.RQStorage, SessionsStorage: backgroundStorage.SessionStorage}
		pb.RegisterSetQueryInfoServer(s, agentApp.SetQIServer)
		pb.RegisterGetQueryInfoServer(s, &grpc.GetQueryInfoServer{Logger: baseApp.L(), MaxMessageSize: int(config.MaxMessageSize), RQStorage: backgroundStorage.RQStorage, NodeSamples: agentApp.nodeSamples, LogErrors: agentApp.logErrors})
		pb.RegisterAgentControlServer(s, &grpc.AgentControlServer{Logger: baseApp.L(), RQStorage: backgroundStorage.RQStorage})
	}
	if config.Role == "coordinator" {
		agentApp.SetQIServer = &grpc.SetQueryInfoServer{Logger: baseApp.L(), UpdateSessionMetrics: true, RQStorage: backgroundStorage.RQStorage, SessionsStorage: backgroundStorage.SessionStorage}
		pb.RegisterSetQueryInfoServer(s, agentApp.SetQIServer)
		pb.RegisterGetQueryInfoServer(s, &grpc.GetQueryInfoServer{Coordinator: true, Logger: baseApp.L(), MaxMessageSize: int(config.MaxOuterMessageSize), RQStorage: backgroundStorage.RQStorage, NodeSamples: agentApp.nodeSamples, LogErrors: agentApp.logErrors})
		pb.RegisterAgentControlServer(s, &grpc.AgentControlServer{Logger: baseApp.L(), RQStorage: backgroundStorage.RQStorage})

		getCoordinatorInfo := grpc.NewGetCoordinatorInfoServer(config.ClusterID, baseApp.L(), int(config.MaxOuterMessageSize), backgroundStorage, time.Duration(config.ExtensionsCacheTTL*float64(time.Second)), config.ExtendedProcfsStat)
		getCoordinatorInfo.SetServiceRole(config.CoordinatorConnection.User)
		agentApp.getCoordinatorServer = getCoordinatorInfo
		actionInfo := &grpc.ActionsServer{ClusterID: config.ClusterID, Logger: baseApp.L(), Timeout: 5 * time.Minute, BackgroundStorage: backgroundStorage}
		agentApp.actionServer = actionInfo

		pbm.RegisterGetGPInfoServer(s, getCoordinatorInfo)
		pbm.RegisterActionServiceServer(s, actionInfo)
	}
	// Register reflection service on gRPC server.
	reflection.Register(s)

	return agentApp, nil
}

func OpenUDS(path string, logger *zap.SugaredLogger) (net.Listener, error) {
	if _, err := os.Stat(path); err == nil {
		// we holding the exclusive lock and may recreate UDS file
		err = os.Remove(path)
		if err != nil {
			logger.Errorf("failed to remove socket file %v", err)
		}
	}
	uds, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	// group members should also can connect to UDS
	err = os.Chmod(path, 0775)
	if err != nil {
		return nil, err
	}
	return uds, nil
}

func (app *AgentApp) RunPingHandler(backgroundStorage *coordinator.BackgroundStorage) error {
	mux := http.NewServeMux()
	pingH := NewPingHandler(app.L(), backgroundStorage)
	// this check runs only on coordinator
	mux.Handle("/ping", pingH)
	pingAddr := fmt.Sprintf("[::1]:%d", app.Config.PingPort)
	app.pingHttp = &http.Server{Addr: pingAddr, Handler: mux}
	if err := baseapp.Serve(app.pingHttp, app.L()); err != nil {
		app.L().Errorf("got error in serve ping %v", err)
		return err
	}
	return nil
}

// httpListenAddr joins a configured listen address and port. An empty address
// means loopback, not all interfaces.
func httpListenAddr(host string, port uint32) string {
	if host == "" {
		host = "::1"
	}
	return net.JoinHostPort(host, fmt.Sprint(port))
}

// isLoopbackHost reports whether host, an IP address or a name, is reachable
// from this machine only. A name that does not resolve counts as exposed.
func isLoopbackHost(host string) bool {
	if host == "" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return false
	}
	for _, ip := range ips {
		if !ip.IsLoopback() {
			return false
		}
	}
	return len(ips) > 0
}

// warnIfExposed logs a warning when an HTTP listener without authentication is
// reachable from other hosts. Authentication without TLS has its own warning.
func (app *AgentApp) warnIfExposed(name, host, tlsKey string) {
	if app.Config.Auth.Enabled || isLoopbackHost(host) {
		return
	}
	app.L().Warnf("%s listens on %s without authentication; anyone who can reach this address can use it. Set auth.enabled and %s.enabled", name, host, tlsKey)
}

// RunCSVHandler starts the HTTP server that serves CSV endpoints mirroring the gRPC GetGPInfo service.
func (app *AgentApp) RunCSVHandler() error {
	csvHandler := httpcsv.NewHandler(app.L(), app.getCoordinatorServer)
	csvAddr := httpListenAddr(app.Config.CSVListenAddress, app.Config.CSVPort)
	app.warnIfExposed("CSV", app.Config.CSVListenAddress, "csv_tls")
	app.csvHttp = httpcsv.NewCSVServer(csvAddr, csvHandler)
	if app.Config.Auth.Enabled {
		app.csvHttp.Handler = httpcsv.WithSessionAuth(app.csvHttp.Handler, app.authManager, app.Config.Auth.CookieName)
	}
	if app.Config.CSVTLS.Enabled {
		tlsConfig, err := config.LoadUIServerTLS(app.Config.CSVTLS)
		if err != nil {
			app.L().Errorf("failed to load CSV TLS config: %v", err)
			return err
		}
		app.csvHttp.TLSConfig = tlsConfig
		if err := baseapp.ServeTLS(app.csvHttp, app.L(), app.Config.CSVTLS.CertFile, app.Config.CSVTLS.KeyFile); err != nil {
			app.L().Errorf("got error in serve CSV TLS %v", err)
			return err
		}
	} else {
		if app.Config.Auth.Enabled {
			app.L().Warn("CSV authentication is enabled but csv_tls is disabled; session tokens are sent over plaintext HTTP")
		}
		if err := baseapp.Serve(app.csvHttp, app.L()); err != nil {
			app.L().Errorf("got error in serve csv %v", err)
			return err
		}
	}
	return nil
}

// lastBackupSegments returns the number of segments of the last good backup.
func lastBackupSegments(ctx context.Context) (int, bool, error) {
	report, err := gp.GetBackupHistory(ctx)
	if err != nil {
		return 0, false, err
	}
	for _, backup := range report.Backups { // the newest first
		if strings.EqualFold(backup.Status, "Success") && !backup.Deleted {
			return int(backup.SegmentCount), true, nil
		}
	}
	return 0, false, nil
}

// RunUIHandler starts the HTTP server that serves the web UI and JSON API endpoints.
func (app *AgentApp) RunUIHandler() error {
	uiServer := httpui.NewServer(app.L(), app.getCoordinatorServer, app.actionServer, app.Config.ClusterID)
	uiServer.SetHistoryService(queryhistory.NewService(app.Config))
	uiServer.SetMetricsHistory(app.metricsHistory)
	uiServer.SetProbes(app.probeService)
	uiServer.SetUsageService(app.usageService)
	uiServer.SetUsageScheduler(app.usageScheduler, app.usageSchedulerMessage)
	uiServer.SetRecommendationsService(app.maintenanceScan)
	uiServer.ConfigureAuth(app.Config.Auth, app.Config.CoordinatorConnection)
	uiServer.SetAuditLogger(app.auditLog())
	uiServer.SetAuthManager(app.authManager)
	if err := uiServer.ConfigureOIDC(os.LookupEnv); err != nil {
		app.L().Errorf("failed to configure single sign-on: %v", err)
		return err
	}
	uiServer.SetAlertsService(app.alertService)
	uiServer.SetSQLEditorService(app.sqlEditorService)
	uiServer.SetWorkloadRuleService(app.workloadRuleService)
	uiServer.SetResourceGroupService(workload.NewGroupService(app.Config.CoordinatorConnection), app.Config.Workload.GroupEditEnabled)
	uiServer.SetAssignmentService(workload.NewAssignmentService(app.Config.CoordinatorConnection), app.Config.Workload.AssignmentEditEnabled)
	if app.Config.PlanNodeProgressEnabled {
		uiServer.SetNodeProgress(nodeprogress.NewSampler(app.L(), app.nodeSamples, coordinator.NodeSampleFetcher(app.Config)).Sample)
	}
	uiServer.SetLogErrors(app.clusterLogErrors)
	uiServer.SetSettingsConfig(app.Config)
	hbaService := hba.NewService(app.Config.HBAEditor, app.Config.CoordinatorConnection, app.L())
	uiServer.SetHBAService(hbaService)
	go app.recoverHBA(hbaService)
	operationsService := operations.NewService(app.Config.ClusterOperations, app.Config.CoordinatorConnection, app.L(), app.auditLog().Append)
	uiServer.SetResize(resize.NewService(app.Config, operationsService, lastBackupSegments))
	operationsService.Resume(app.ShutdownContext())
	uiServer.SetOperations(operationsService)
	uiAddr := httpListenAddr(app.Config.UIListenAddress, app.Config.UIPort)
	app.warnIfExposed("UI", app.Config.UIListenAddress, "ui_tls")
	app.uiHttp = httpui.NewHTTPServer(uiAddr, uiServer)
	if app.Config.UITLS.Enabled {
		tlsConfig, err := config.LoadUIServerTLS(app.Config.UITLS)
		if err != nil {
			app.L().Errorf("failed to load UI TLS config: %v", err)
			return err
		}
		app.uiHttp.TLSConfig = tlsConfig
		if err := baseapp.ServeTLS(app.uiHttp, app.L(), app.Config.UITLS.CertFile, app.Config.UITLS.KeyFile); err != nil {
			app.L().Errorf("got error in serve UI TLS %v", err)
			return err
		}
	} else {
		if app.Config.Auth.Enabled {
			app.L().Warn("UI authentication is enabled but ui_tls is disabled; login credentials are sent over plaintext HTTP")
		}
		if err := baseapp.Serve(app.uiHttp, app.L()); err != nil {
			app.L().Errorf("got error in serve ui %v", err)
			return err
		}
	}
	return nil
}

func (app *AgentApp) RunDebugHandler() {
	debugAddr := fmt.Sprintf("[::1]:%d", app.Config.DebugPort)
	dws := NewDebugWebServer(debugAddr, app.L())

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGUSR2)

	go func() {
		for {
			select {
			case <-sigChan:
				app.L().Info("SIGUSR2 received")
				err := dws.ServeFor(time.Duration(app.Config.DebugMinutes) * time.Minute)
				if err != nil {
					app.L().Errorf("Error in debug server: %v", err)
				}
			case <-app.ShutdownContext().Done():
				app.L().Info("Shutting down debug server due to application shutdown")
				err := dws.Shutdown(app.ShutdownContext())
				if err != nil {
					app.L().Errorf("Error during debug server shutdown: %v", err)
				}
				return // shutdown this goroutine as well
			}
		}
	}()
}

func (app *AgentApp) Shutdown() {
	if app.pingHttp != nil {
		if err := baseapp.ShutdownHttp(app.pingHttp, PING_TIMEOUT); err != nil {
			app.L().Error("error while shutting down ping server", zap.Error(err))
		}
	}

	if app.csvHttp != nil {
		if err := baseapp.ShutdownHttp(app.csvHttp, PING_TIMEOUT); err != nil {
			app.L().Error("error while shutting down csv server", zap.Error(err))
		}
	}

	if app.uiHttp != nil {
		if err := baseapp.ShutdownHttp(app.uiHttp, PING_TIMEOUT); err != nil {
			app.L().Error("error while shutting down ui server", zap.Error(err))
		}
	}

	if app.Config.ListenPort > 0 || app.Config.SocketFile != "" {
		defer app.GrpcServer.Stop()
	}
}

func Run(ctx context.Context, configFile string) error {
	cfg, err := config.DefaultConfig()
	if err != nil {
		return err
	}
	if configFile != "" {
		if cfg, err = config.ReadFromFile(configFile); err != nil {
			return err
		}
	}
	opts := baseapp.DefaultOptions(cfg.App)
	opts = append(opts, baseapp.WithMetrics())
	opts = append(opts, baseapp.WithInstrumentation())

	baseApp, err := baseapp.New(opts...)
	if err != nil {
		return err
	}
	logger := baseApp.L()
	defer baseApp.Shutdown()
	logger.Debug("Init metrics")
	InitMetrics()
	logger.Debug("Inited metrics")

	rqStorage := storage.NewConfiguredRunningQueriesStorage(cfg)
	metrics.AgentMetrics.ExecutingQueryLatencies.AssignQueryGetter(rqStorage.GetQueriesStartTime)
	aggStorage := storage.NewConfiguredAggregatedStorage(logger, cfg)
	procfsStorage := storage.NewProcfsStorage(
		storage.WithRetentionWindow(storage.DefaultProcfsRetention, cfg.ProcfsRefreshInterval),
	)
	sessionsStorage := gp.NewSessionsStorage(logger, rqStorage, procfsStorage)

	coordinatorConnection := gp.NewConnection(baseApp.L(), &cfg.CoordinatorConnection, nil)

	coordinatorSentinel := coordinator_sentinel.NewSentinel(baseApp.L(), coordinatorConnection)
	var activityOptions []stat_activity.Option
	if cfg.ProcfsEnabled {
		activityOptions = append(activityOptions, stat_activity.WithBackgroundAllSessionsCollectionInterval(cfg.ProcfsRefreshInterval))
	}
	statActivityLister := stat_activity.NewLister(baseApp.L(), coordinatorConnection, activityOptions...)
	workFileLister := workfile_usage.NewLister(baseApp.L(), coordinatorConnection)
	backgroundStorage := coordinator.NewBackgroundStorage(logger, sessionsStorage, rqStorage, aggStorage, procfsStorage, statActivityLister, workFileLister)

	agentApp, err := NewApp(baseApp, cfg, backgroundStorage)
	if err != nil {
		logger.Fatalf("failed to start application %v", err)
		return err
	}

	if cfg.Role == "coordinator" {
		prometheus.MustRegister(coordinator.NewClusterCollector(cfg.ClusterID, backgroundStorage))
	}

	err = agentApp.lockFile()
	defer agentApp.unlockFile()
	if err != nil {
		logger.Error(err.Error())
		return err
	}

	if agentApp.logErrors != nil {
		go agentApp.logErrors.Run(ctx)
	}
	if agentApp.Config.PingPort > 0 {
		err = agentApp.RunPingHandler(backgroundStorage)
		if err != nil {
			logger.Error(err.Error())
			return err
		}
	}
	if agentApp.Config.CSVPort > 0 {
		if agentApp.getCoordinatorServer == nil {
			logger.Warn("csv handler is configured but coordinator server is not initialized; skipping csv startup")
		} else {
			err = agentApp.RunCSVHandler()
			if err != nil {
				logger.Error(err.Error())
				return err
			}
		}
	}
	if agentApp.Config.UIPort > 0 {
		if agentApp.getCoordinatorServer == nil {
			logger.Warn("ui handler is configured but coordinator server is not initialized; skipping ui startup")
		} else {
			err = agentApp.RunUIHandler()
			if err != nil {
				logger.Error(err.Error())
				return err
			}
		}
	}
	if agentApp.Config.DebugPort > 0 {
		agentApp.RunDebugHandler()
	}
	defer agentApp.Shutdown()

	if agentApp.Config.ListenPort > 0 {
		listenAddr := fmt.Sprintf(":%d", agentApp.Config.ListenPort)
		if agentApp.Config.GRPCListenAddress != "" {
			listenAddr = net.JoinHostPort(agentApp.Config.GRPCListenAddress, fmt.Sprint(agentApp.Config.ListenPort))
		}
		lisTCP, lisErr := net.Listen("tcp", listenAddr)
		if lisErr != nil {
			logger.Fatalf("failed to listen tcp %v", lisErr)
			return lisErr
		}
		defer func() {
			_ = lisTCP.Close()
		}()
		go func() {
			logger.Infof("grpc ran on tcp protocol %v addr %s", agentApp.Config.ListenPort, listenAddr)
			serveErr := agentApp.GrpcServer.Serve(lisTCP)
			if serveErr != nil {
				logger.Fatalf("failed to serve GRPC on tcp - got %v", serveErr)
			}
		}()
	}

	if agentApp.Config.SocketFile != "" {
		lisUDS, udsErr := OpenUDS(agentApp.Config.SocketFile, logger)
		if udsErr != nil {
			logger.Fatalf("failed to listen UDS GRPC %v", udsErr)
			return udsErr
		}
		defer func() {
			_ = lisUDS.Close()
		}()
		go func() {
			logger.Infof("grpc ran on unix socket  protocol %v", agentApp.Config.SocketFile)
			serveErr := agentApp.GrpcServer.Serve(lisUDS)
			if serveErr != nil {
				logger.Fatalf("failed to serve GRPC on UDS - got %v", serveErr)
			}
		}()
	}

	if agentApp.Config.UDSFile != "" {
		// todo: MDB-38186
		lisUDSYa, udsYaErr := OpenUDS(agentApp.Config.UDSFile, logger)
		if udsYaErr != nil {
			logger.Fatalf("failed to listen on agent UDS: %v", udsYaErr)
			return udsYaErr
		}
		defer func() {
			_ = lisUDSYa.Close()
		}()

		clientProcessor := uds.NewProcessor(
			logger,
			agentApp.SetQIServer,
			agentApp.nodeSamples,
			uds.WithBufferSize(agentApp.Config.UDSBuffer),
		)

		go func() {
			logger.Infof("agent UDS reader listening on unix socket %v", agentApp.Config.UDSFile)
			for {
				select {
				case <-ctx.Done():
					return
				default:
					connection, acceptErr := lisUDSYa.Accept()
					if acceptErr != nil {
						logger.Errorf("error accepting: %v", acceptErr.Error())
						continue
					}
					go func() {
						processErr := clientProcessor.Process(ctx, connection)
						if processErr != nil {
							logger.Error(processErr.Error())
						}
					}()
				}
			}
		}()
	}

	if cfg.Role == "coordinator" {
		initErr := coordinator.InitConnection(ctx, logger, cfg, true)
		if initErr != nil {
			logger.Fatal(initErr.Error())
			return initErr
		}
		modernStatActivity, modErr := gp.UsesModernStatActivity(ctx)
		if modErr != nil {
			logger.Fatal(modErr.Error())
			return modErr
		}
		if modernStatActivity {
			setErr := statActivityLister.SetModernSessionLister(ctx)
			if setErr != nil {
				logger.Fatal(setErr.Error())
				return setErr
			}
		}
	}

	// InitBG spawns long-lived goroutines and the listers; it must run once, not
	// on every iteration of the heartbeat loop below.
	if cfg.Role == "coordinator" {
		logger.Infof("Starting coordinator background tasks")
		ctxC, ctxF := context.WithCancel(ctx)
		defer ctxF()
		agentApp.RunAlerts(ctxC)
		agentApp.RunWorkloadRules(ctxC)
		backgroundStorage.ProbeResults = agentApp.probeService.Results()
		backgroundStorage.LogErrors = agentApp.clusterLogErrors
		agentApp.RunProbes(ctxC)
		if agentApp.maintenanceScan != nil {
			go agentApp.maintenanceScan.Run(ctxC)
		}
		if agentApp.usageScheduler != nil {
			go agentApp.usageScheduler.Run(ctxC)
		}
		if agentApp.clusterLogErrors != nil {
			go coordinator.PullLogErrors(ctxC, logger, cfg, agentApp.clusterLogErrors)
		}
		if err = coordinator.InitBG(ctxC, logger, coordinatorSentinel, cfg, backgroundStorage); err != nil {
			agentApp.awaitOutageNotice(ctxC, agentApp.probeCoordinator)
			logger.Fatal(err.Error())
			return err
		}

		if connErr := coordinator.InitConnection(ctx, logger, cfg, false); connErr != nil {
			logger.Fatal(connErr.Error())
			return connErr
		}
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			logger.Info("All Ok, I'm alive")
			time.Sleep(time.Second * 1)
		}
	}
}
