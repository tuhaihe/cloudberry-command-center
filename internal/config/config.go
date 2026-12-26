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

package config

import (
	"context"
	"fmt"
	"time"

	"github.com/heetch/confita"
	"github.com/heetch/confita/backend/file"
)

type SegmentDescription struct {
	DBID     int    `config:"dbid" yaml:"dbid"`
	Content  int    `config:"content" yaml:"content"`
	Hostname string `config:"hostname" yaml:"hostname"`
	PortN    int    `config:"portn" yaml:"portn"`
}

type SegmentList []SegmentDescription

// ArchiverConfigType holds the legacy archiver configuration.
// Kept for backward compatibility.
type ArchiverConfigType struct {
	ArciverProcesses   uint32 `config:"archiver_processes" yaml:"archiver_processes"`
	ArchiverQueueSize  uint32 `config:"archiver_queue_size" yaml:"archiver_queue_size"`
	SessionsFile       string `config:"sessions_file" yaml:"sessions_file"`
	SessionsQueueSize  uint32 `config:"sessions_queue_size" yaml:"sessions_queue_size"`
	SegmentsFile       string `config:"segments_file" yaml:"segments_file"`
	SegmentsQueueSize  uint32 `config:"segments_queue_size" yaml:"segments_queue_size"`
	QueriesFile        string `config:"queries_file" yaml:"queries_file"`
	QueriesQueueSize   uint32 `config:"queries_queue_size" yaml:"queries_queue_size"`
	PlanDetailFile     string `config:"plan_detail_file" yaml:"plan_detail_file"`
	PlanDetaiQueueSize uint32 `config:"plan_detail_queue_size" yaml:"plan_detail_queue_size"`
	MaxFileSize        int64  `config:"max_file_size" yaml:"max_file_size"`
	FileRecordLimit    int64  `config:"file_record_limit" yaml:"file_record_limit"`
}

// BatchProcessorConfig holds configuration for archive writer batching.
type BatchProcessorConfig struct {
	// BatchInterval is the interval at which batches are collected.
	BatchInterval time.Duration `config:"batch_interval" yaml:"batch_interval"`

	// WriteTimeout is the maximum time allowed to write a batch.
	WriteTimeout time.Duration `config:"write_timeout" yaml:"write_timeout"`

	// BatchQueueSize is the capacity of the pipe channel (number of batches).
	BatchQueueSize int `config:"batch_queue_size" yaml:"batch_queue_size"`
}

// WriterConfig holds configuration for the writer pipeline.
type WriterConfig struct {
	BatchProcessorConfig

	// Targets is the list of writer targets.
	Targets []WriterTarget `config:"targets" yaml:"targets"`
}

// WriterTarget describes a single writer target.
type WriterTarget struct {
	// Type is the writer type ("file" or "clickhouse").
	Type string `config:"type" yaml:"type"`

	// Enabled indicates whether this target is enabled.
	Enabled bool `config:"enabled" yaml:"enabled"`

	// File-based writer settings
	SessionsFile    string `config:"sessions_file" yaml:"sessions_file"`
	QueriesFile     string `config:"queries_file" yaml:"queries_file"`
	SegmentsFile    string `config:"segments_file" yaml:"segments_file"`
	MaxFileSize     int64  `config:"max_file_size" yaml:"max_file_size"`
	FileRecordLimit int64  `config:"file_record_limit" yaml:"file_record_limit"`

	// ClickHouse-based writer settings (Type == "clickhouse"). Password may be
	// left empty here and supplied through the CLOUDBERRY_COMMAND_CENTER_CH_PASSWORD env var.
	Addrs    []string            `config:"addrs" yaml:"addrs"`
	Database string              `config:"database" yaml:"database"`
	User     string              `config:"user" yaml:"user"`
	Password string              `config:"password" yaml:"password"`
	TLS      ClickhouseTLSConfig `config:"tls" yaml:"tls"`
}

// RecommendationsConfig controls when a table becomes a maintenance
// recommendation and when the maintenance scan looks for them.
type RecommendationsConfig struct {
	// The scan runs once a day between ScanStart and ScanEnd (HH:MM, local time
	// of the coordinator host). A schedule saved in the UI has priority.
	ScanEnabled bool   `config:"scan_enabled" yaml:"scan_enabled" json:"-"`
	ScanStart   string `config:"scan_start" yaml:"scan_start" json:"-"`
	ScanEnd     string `config:"scan_end" yaml:"scan_end" json:"-"`
	// StateFile keeps the last result, the start of the activity observation
	// and the schedule and limits set in the UI. Without it results are lost in
	// a restart, and nothing can be changed in the UI.
	StateFile string `config:"state_file" yaml:"state_file" json:"-"`

	VacuumMinDeadTuples       int64   `config:"vacuum_min_dead_tuples" yaml:"vacuum_min_dead_tuples" json:"vacuumMinDeadTuples"`
	VacuumDeadTuplePercent    float64 `config:"vacuum_dead_tuple_percent" yaml:"vacuum_dead_tuple_percent" json:"vacuumDeadTuplePercent"`
	VacuumBloatPercent        float64 `config:"vacuum_bloat_percent" yaml:"vacuum_bloat_percent" json:"vacuumBloatPercent"`
	VacuumAOInvisiblePercent  float64 `config:"vacuum_ao_invisible_percent" yaml:"vacuum_ao_invisible_percent" json:"vacuumAoInvisiblePercent"`
	AnalyzeMinModifiedRows    int64   `config:"analyze_min_modified_rows" yaml:"analyze_min_modified_rows" json:"analyzeMinModifiedRows"`
	AnalyzeModifiedPercent    float64 `config:"analyze_modified_percent" yaml:"analyze_modified_percent" json:"analyzeModifiedPercent"`
	AnalyzeNeverMinTableBytes int64   `config:"analyze_never_min_table_bytes" yaml:"analyze_never_min_table_bytes" json:"analyzeNeverMinTableBytes"`
	SkewMinCoefficient        float64 `config:"skew_min_coefficient" yaml:"skew_min_coefficient" json:"skewMinCoefficient"`
	SkewMinRows               int64   `config:"skew_min_rows" yaml:"skew_min_rows" json:"skewMinRows"`
	// SkewMaxTables and AOHiddenMaxTables bound the costly checks to the
	// largest tables of each database (0 turns the check off). Skew counts
	// rows per segment, so it reads whole tables.
	SkewMaxTables     int `config:"skew_max_tables" yaml:"skew_max_tables" json:"skewMaxTables"`
	AOHiddenMaxTables int `config:"ao_hidden_max_tables" yaml:"ao_hidden_max_tables" json:"aoHiddenMaxTables"`
	// IndexBloatPercent is how much larger than a new index an index of at
	// least IndexMinBytes may be.
	IndexBloatPercent float64 `config:"index_bloat_percent" yaml:"index_bloat_percent" json:"indexBloatPercent"`
	IndexMinBytes     int64   `config:"index_min_bytes" yaml:"index_min_bytes" json:"indexMinBytes"`
	// FreezeMinAge is the transaction age of a table that needs VACUUM FREEZE.
	FreezeMinAge int64 `config:"freeze_min_age" yaml:"freeze_min_age" json:"freezeMinAge"`
}

// ParseScanWindow reads the start and end of the scan window as the time since
// midnight. The window may cross midnight.
func ParseScanWindow(start, end string) (from, to time.Duration, err error) {
	if from, err = parseTimeOfDay(start); err != nil {
		return 0, 0, fmt.Errorf("scan start: %w", err)
	}
	if to, err = parseTimeOfDay(end); err != nil {
		return 0, 0, fmt.Errorf("scan end: %w", err)
	}
	if from == to {
		return 0, 0, fmt.Errorf("scan start and scan end must differ")
	}
	return from, to, nil
}

func parseTimeOfDay(value string) (time.Duration, error) {
	at, err := time.Parse("15:04", value)
	if err != nil {
		return 0, fmt.Errorf("%q is not a time in the form HH:MM", value)
	}
	return time.Duration(at.Hour())*time.Hour + time.Duration(at.Minute())*time.Minute, nil
}

func DefaultRecommendationsConfig() RecommendationsConfig {
	return RecommendationsConfig{
		ScanEnabled:               true,
		ScanStart:                 "01:00",
		ScanEnd:                   "05:00",
		VacuumMinDeadTuples:       1000,
		VacuumDeadTuplePercent:    20,
		VacuumBloatPercent:        30,
		VacuumAOInvisiblePercent:  10,
		AnalyzeMinModifiedRows:    1000,
		AnalyzeModifiedPercent:    20,
		AnalyzeNeverMinTableBytes: 1024 * 1024,
		SkewMinCoefficient:        50,
		SkewMinRows:               1000,
		SkewMaxTables:             50,
		AOHiddenMaxTables:         50,
		IndexBloatPercent:         100,
		IndexMinBytes:             10 * 1024 * 1024,
		FreezeMinAge:              200_000_000,
	}
}

// ClickhouseConfig builds a ClickhouseConfig for a Type=="clickhouse" target,
// filling connection defaults and applying the password env override. Direct
// batch inserts run synchronously, so async_insert is disabled.
func (t *WriterTarget) ClickhouseConfig() ClickhouseConfig {
	cfg := DefaultClickhouseConfig()
	cfg.Enabled = true
	cfg.Addrs = t.Addrs
	if t.Database != "" {
		cfg.Database = t.Database
	}
	if t.User != "" {
		cfg.User = t.User
	}
	if t.Password != "" {
		cfg.Password = t.Password
	}
	cfg.TLS = t.TLS
	cfg.AsyncInsert = false
	cfg.ApplyEnvOverrides()
	return cfg
}

// Config contains all Command Center agent configuration
type Config struct {
	App                             BaseConfig              `json:"app" yaml:"app"`
	SocketFile                      string                  `config:"socket_file" yaml:"socket_file"`
	UDSFile                         string                  `config:"uds_file" yaml:"uds_file"`
	UDSBuffer                       uint32                  `config:"uds_buffer" yaml:"uds_buffer"`
	ListenPort                      uint32                  `config:"listen_port" yaml:"listen_port"`
	GRPCListenAddress               string                  `config:"grpc_listen_address" yaml:"grpc_listen_address"`
	PingPort                        uint32                  `config:"ping_port" yaml:"ping_port"`
	CSVPort                         uint32                  `config:"csv_port" yaml:"csv_port"`
	CSVListenAddress                string                  `config:"csv_listen_address" yaml:"csv_listen_address"`
	UIPort                          uint32                  `config:"ui_port" yaml:"ui_port"`
	UIListenAddress                 string                  `config:"ui_listen_address" yaml:"ui_listen_address"`
	DebugPort                       uint32                  `config:"debug_port" yaml:"debug_port"`
	DebugMinutes                    int                     `config:"debug_minutes" yaml:"debug_minutes"`
	Lockfile                        string                  `config:"lockfile" yaml:"lockfile"`
	Role                            string                  `config:"role" yaml:"role"`
	ClearDeletedSessions            bool                    `config:"clear_deleted_sessions" yaml:"clear_deleted_sessions"`
	CoordinatorConnection           PGConfig                `config:"coordinator_connection" yaml:"coordinator_connection"`
	CoordinatorConnectionTries      uint32                  `config:"coordinator_connection_tries" yaml:"coordinator_connection_tries"`
	CoordinatorConnectionFirstTries uint32                  `config:"coordinator_connection_first_tries" yaml:"coordinator_connection_first_tries"`
	IgnoreDatabaseError             bool                    `config:"ignore_database_error" yaml:"ignore_database_error"`
	MinimumQueryDurationSec         uint32                  `config:"minimum_query_duration_sec" yaml:"minimum_query_duration_sec"`
	MaxShortQueriesPerUser          uint32                  `config:"max_short_queris_per_user" yaml:"max_short_queris_per_user"`
	ShortAggInterval                time.Duration           `config:"short_agg_interval" yaml:"short_agg_interval"`
	SessionRefreshInterval          time.Duration           `config:"session_refresh_interval" yaml:"session_refresh_interval"`
	QueriesRefreshInterval          time.Duration           `config:"session_refresh_interval" yaml:"queries_refresh_interval"`
	ProcfsEnabled                   bool                    `config:"procfs_enabled" yaml:"procfs_enabled"`
	ProcfsRefreshInterval           time.Duration           `config:"procfs_refresh_interval" yaml:"procfs_refresh_interval"`
	ExtendedProcfsStat              bool                    `config:"extended_procfs_stat" yaml:"extended_procfs_stat"`
	PlanNodeProgressEnabled         bool                    `config:"plan_node_progress_enabled" yaml:"plan_node_progress_enabled"`
	SessionSendMetricInterval       time.Duration           `config:"session_send_metric_interval" yaml:"session_send_metric_interval"`
	MinFreePercent                  uint32                  `config:"min_free_percent" yaml:"min_free_percent"`
	CustomSegmentList               *SegmentList            `config:"custom_segment_list" yaml:"custom_segment_list"`
	SegmentPullRateSec              float64                 `config:"segment_pull_rate_sec" yaml:"segment_pull_rate_sec"`
	SegmentPullThreads              uint32                  `config:"segment_pull_threads" yaml:"segment_pull_threads"`
	SegmentConnectTimeoutSec        float64                 `config:"segment_connect_timeout_sec" yaml:"segment_connect_timeout_sec"`
	SegmentGetTimeoutSec            float64                 `config:"segment_get_timeout_sec" yaml:"segment_get_timeout_sec"`
	SegmentLogWorkAmount            bool                    `config:"segment_log_work_amount" yaml:"segment_log_work_amount"`
	ConfigCacheDurabilitySec        float64                 `config:"config_cache_durability_sec" yaml:"config_cache_durability_sec"`
	StatActivityDurabilitySec       float64                 `config:"stat_activity_durability_sec" yaml:"stat_activity_durability_sec"`
	ExtensionsCacheTTL              float64                 `config:"extensions_cache_ttl_sec" yaml:"extensions_cache_ttl_sec"`
	ArchiverConfig                  ArchiverConfigType      `json:"arch_config" yaml:"arch_config"`
	Writers                         *WriterConfig           `json:"writers" yaml:"writers"`
	ClusterID                       string                  `config:"cluster_id" yaml:"cluster_id"`
	ConnectorEnabled                bool                    `config:"connector_enabled" yaml:"connector_enabled"`
	MaxMessageSize                  int64                   `config:"max_message_size" yaml:"max_message_size"`
	MaxOuterMessageSize             int64                   `config:"max_outer_message_size" yaml:"max_outer_message_size"`
	MaximumStoredQueries            uint32                  `config:"maximum_stored_queries" yaml:"maximum_stored_queries"`
	Clickhouse                      ClickhouseConfig        `json:"clickhouse" yaml:"clickhouse"`
	Recommendations                 RecommendationsConfig   `json:"recommendations" yaml:"recommendations"`
	Auth                            AuthConfig              `config:"auth" yaml:"auth"`
	UITLS                           UITLSConfig             `config:"ui_tls" yaml:"ui_tls"`
	CSVTLS                          UITLSConfig             `config:"csv_tls" yaml:"csv_tls"`
	GRPCTLS                         GRPCTLSConfig           `config:"grpc_tls" yaml:"grpc_tls"`
	Alerts                          AlertsConfig            `config:"alerts" yaml:"alerts"`
	SQLEditor                       SQLEditorConfig         `config:"sql_editor" yaml:"sql_editor"`
	WorkloadRules                   WorkloadRulesConfig     `config:"workload_rules" yaml:"workload_rules"`
	HBAEditor                       HBAEditorConfig         `config:"hba_editor" yaml:"hba_editor"`
	ClusterOperations               ClusterOperationsConfig `config:"cluster_operations" yaml:"cluster_operations"`
	Workload                        WorkloadConfig          `config:"workload" yaml:"workload"`
	Probes                          ProbesConfig            `config:"probes" yaml:"probes"`
	UsageReports                    UsageReportsConfig      `config:"usage_reports" yaml:"usage_reports"`
	LogErrors                       LogErrorsConfig         `config:"log_errors" yaml:"log_errors"`
}

var _ AppConfig = &Config{}

func DefaultArchiverConfig() ArchiverConfigType {
	return ArchiverConfigType{
		ArciverProcesses:   4,
		ArchiverQueueSize:  1000,
		SessionsFile:       "sessions.json",
		SessionsQueueSize:  1000,
		SegmentsFile:       "segments.json",
		SegmentsQueueSize:  4000,
		QueriesFile:        "queries.json",
		QueriesQueueSize:   1000,
		PlanDetailFile:     "plan_details.json",
		PlanDetaiQueueSize: 4000,
		MaxFileSize:        400 * 1024 * 1024,
		FileRecordLimit:    1 << 20, // 1 MiB, including the trailing newline
	}
}

func DefaultBatchProcessorConfig() BatchProcessorConfig {
	return BatchProcessorConfig{
		BatchInterval:  time.Second,
		WriteTimeout:   time.Second,
		BatchQueueSize: 60,
	}
}

func DefaultWriterConfig() *WriterConfig {
	return &WriterConfig{
		BatchProcessorConfig: DefaultBatchProcessorConfig(),
		Targets: []WriterTarget{
			{
				Type:    "file",
				Enabled: true,
			},
		},
	}
}

func (cfg *Config) normalizeWriters() {
	if cfg.ArchiverConfig.FileRecordLimit == 0 {
		cfg.ArchiverConfig.FileRecordLimit = DefaultArchiverConfig().FileRecordLimit
	}
	if cfg.Writers == nil {
		cfg.Writers = DefaultWriterConfig()
	}
	if len(cfg.Writers.Targets) == 0 {
		cfg.Writers.Targets = []WriterTarget{{Type: "file", Enabled: true}}
	}

	fileTargetIndex := -1
	for i := range cfg.Writers.Targets {
		target := &cfg.Writers.Targets[i]
		if target.Type == "" {
			target.Type = "file"
		}
		if target.Type != "file" {
			continue
		}
		if !target.Enabled {
			target.Enabled = true
		}
		if target.SessionsFile == "" {
			target.SessionsFile = cfg.ArchiverConfig.SessionsFile
		}
		if target.QueriesFile == "" {
			target.QueriesFile = cfg.ArchiverConfig.QueriesFile
		}
		if target.SegmentsFile == "" {
			target.SegmentsFile = cfg.ArchiverConfig.SegmentsFile
		}
		if target.FileRecordLimit == 0 {
			target.FileRecordLimit = cfg.ArchiverConfig.FileRecordLimit
		}
		if target.MaxFileSize == 0 {
			target.MaxFileSize = cfg.ArchiverConfig.MaxFileSize
		}
		if fileTargetIndex == -1 {
			fileTargetIndex = i
		}
	}

	if fileTargetIndex == -1 {
		cfg.Writers.Targets = append([]WriterTarget{{
			Type:            "file",
			Enabled:         true,
			SessionsFile:    cfg.ArchiverConfig.SessionsFile,
			QueriesFile:     cfg.ArchiverConfig.QueriesFile,
			SegmentsFile:    cfg.ArchiverConfig.SegmentsFile,
			MaxFileSize:     cfg.ArchiverConfig.MaxFileSize,
			FileRecordLimit: cfg.ArchiverConfig.FileRecordLimit,
		}}, cfg.Writers.Targets...)
		return
	}

	cfg.Writers.Targets[0], cfg.Writers.Targets[fileTargetIndex] = cfg.Writers.Targets[fileTargetIndex], cfg.Writers.Targets[0]
}

// DefaultConfig returns default configuration for Agent
func DefaultConfig() (*Config, error) {
	coordinatorConnection := PGConfig{
		Addrs: []string{"localhost:5432"},
		DB:    "postgres",
		User:  "gpadmin",
		// Without idle connections, every poll opens a new session. It would
		// end before pg_stat_activity shows it as Command Center's own.
		MaxIdleConn: 8,
	}
	archiverConfig := DefaultArchiverConfig()
	config := Config{
		App:                             DefaultBaseConfig(),
		SocketFile:                      "/tmp/cloudberry-command-center.sock",
		UDSFile:                         "/tmp/gpsc_agent.sock",
		UDSBuffer:                       4 * 1024,
		ListenPort:                      1432,
		PingPort:                        1435,
		CSVPort:                         1440,
		CSVListenAddress:                "::1",
		Alerts:                          DefaultAlertsConfig(),
		SQLEditor:                       DefaultSQLEditorConfig(),
		WorkloadRules:                   DefaultWorkloadRulesConfig(),
		Probes:                          DefaultProbesConfig(),
		LogErrors:                       DefaultLogErrorsConfig(),
		UIPort:                          0, // disabled by default; set to 1441 to enable web UI
		UIListenAddress:                 "::1",
		Lockfile:                        "",
		Role:                            "segment",
		ClearDeletedSessions:            true,
		CoordinatorConnection:           coordinatorConnection,
		CoordinatorConnectionTries:      3,
		CoordinatorConnectionFirstTries: 86400,
		IgnoreDatabaseError:             false,
		MinimumQueryDurationSec:         10 * 60,
		MaxShortQueriesPerUser:          2000,
		ShortAggInterval:                time.Minute * 10,
		SessionRefreshInterval:          time.Second * 30,
		QueriesRefreshInterval:          time.Second * 1,
		ProcfsEnabled:                   true,
		ProcfsRefreshInterval:           time.Second * 15,
		ExtendedProcfsStat:              false,
		SessionSendMetricInterval:       time.Second * 60,
		MinFreePercent:                  10,
		CustomSegmentList:               nil,
		SegmentPullRateSec:              2,
		SegmentPullThreads:              15,
		SegmentConnectTimeoutSec:        5.0,
		SegmentGetTimeoutSec:            10.0,
		ConfigCacheDurabilitySec:        60,
		StatActivityDurabilitySec:       1,
		ExtensionsCacheTTL:              900, // 15 minutes
		ArchiverConfig:                  archiverConfig,
		Writers:                         DefaultWriterConfig(),
		ClusterID:                       "unknown",
		ConnectorEnabled:                false,
		MaxMessageSize:                  12 * 1024 * 1024,
		MaxOuterMessageSize:             4 * 1024 * 1024,
		MaximumStoredQueries:            50 * 1000,
		Clickhouse:                      DefaultClickhouseConfig(),
		Recommendations:                 DefaultRecommendationsConfig(),
		Auth:                            DefaultAuthConfig(),
	}
	config.normalizeWriters()
	return &config, nil
}

func (cfg *Config) AppConfig() *BaseConfig {
	return &cfg.App
}

// ReadFromFile reads config from file, performing all necessary checks
func ReadFromFile(configFile string) (*Config, error) {
	config, err := DefaultConfig()
	if err != nil {
		return nil, err
	}
	// DefaultConfig returns a fully normalized config for in-memory callers.
	// For file loading, keep writer targets unexpanded until after YAML values
	// are loaded so legacy arch_config file paths can populate the default file
	// writer target instead of being shadowed by sessions.json/queries.json/etc.
	config.Writers = DefaultWriterConfig()
	loader := confita.NewLoader(file.NewBackend(configFile))
	if err = loader.Load(context.Background(), config); err != nil {
		err = fmt.Errorf("failed to load config from %s: %s", configFile, err.Error())
		return nil, err
	}
	config.normalizeWriters()
	// Apply the password env override before validating so a deployment that
	// keeps the ClickHouse secret out of the YAML (CLOUDBERRY_COMMAND_CENTER_CH_PASSWORD) does not
	// trip the "password is required when enabled" check at startup.
	config.Clickhouse.ApplyEnvOverrides()
	err = config.Validate()
	if err != nil {
		return nil, err
	}
	return config, nil
}

func (cfg *Config) Validate() error {
	if err := cfg.Alerts.Validate(); err != nil {
		return err
	}
	if err := cfg.Alerts.Notifications.NormalizeAndValidate(cfg.Alerts.RulesByID()); err != nil {
		return err
	}
	if err := cfg.HBAEditor.validate(cfg.Auth.Enabled); err != nil {
		return err
	}
	if err := cfg.ClusterOperations.validate(cfg.Auth.Enabled); err != nil {
		return err
	}
	if err := cfg.SQLEditor.NormalizeAndValidate(); err != nil {
		return err
	}
	if err := cfg.WorkloadRules.NormalizeAndValidate(); err != nil {
		return err
	}
	if err := cfg.Probes.Validate(); err != nil {
		return err
	}
	if err := cfg.LogErrors.Validate(); err != nil {
		return err
	}
	if cfg.UITLS.Enabled && (cfg.UITLS.CertFile == "" || cfg.UITLS.KeyFile == "") {
		return fmt.Errorf("ui_tls.cert_file and ui_tls.key_file are required when ui_tls.enabled")
	}
	if cfg.CSVTLS.Enabled && (cfg.CSVTLS.CertFile == "" || cfg.CSVTLS.KeyFile == "") {
		return fmt.Errorf("csv_tls.cert_file and csv_tls.key_file are required when csv_tls.enabled")
	}
	if cfg.GRPCTLS.Enabled {
		if cfg.GRPCTLS.CertFile == "" || cfg.GRPCTLS.KeyFile == "" || cfg.GRPCTLS.CAFile == "" {
			return fmt.Errorf("grpc_tls.cert_file, grpc_tls.key_file and grpc_tls.ca_file are required when grpc_tls.enabled")
		}
	}
	if err := cfg.Auth.normalizeDefaultRole(); err != nil {
		return err
	}
	if err := cfg.Auth.normalizeOIDC(); err != nil {
		return err
	}
	if cfg.Auth.Enabled {
		if cfg.Auth.SessionTTL <= 0 {
			return fmt.Errorf("auth.session_ttl must be > 0, got %v", cfg.Auth.SessionTTL)
		}
		if cfg.Auth.CookieName == "" {
			cfg.Auth.CookieName = "cc_session"
		}
	}
	if cfg.Auth.AuditLogLimit <= 0 {
		cfg.Auth.AuditLogLimit = 1000
	}
	if cfg.ArchiverConfig.FileRecordLimit < 0 {
		return fmt.Errorf("arch_config.file_record_limit must be >= 0")
	}
	if cfg.SessionRefreshInterval <= 0 {
		return fmt.Errorf("session_refresh_interval must be > 0, got %v", cfg.SessionRefreshInterval)
	}
	if cfg.QueriesRefreshInterval <= 0 {
		return fmt.Errorf("queries_refresh_interval must be > 0, got %v", cfg.QueriesRefreshInterval)
	}
	if cfg.ProcfsEnabled && cfg.ProcfsRefreshInterval <= 0 {
		return fmt.Errorf("procfs_refresh_interval must be > 0, got %v", cfg.ProcfsRefreshInterval)
	}
	if cfg.SessionSendMetricInterval <= 0 {
		return fmt.Errorf("session_send_metric_interval must be > 0, got %v", cfg.SessionSendMetricInterval)
	}
	if cfg.Writers == nil {
		return fmt.Errorf("writers config must be initialized")
	}
	if cfg.Writers.BatchInterval <= 0 {
		return fmt.Errorf("writers.batch_interval must be > 0, got %v", cfg.Writers.BatchInterval)
	}
	if cfg.Writers.WriteTimeout <= 0 {
		return fmt.Errorf("writers.write_timeout must be > 0, got %v", cfg.Writers.WriteTimeout)
	}
	if cfg.Writers.BatchQueueSize <= 0 {
		return fmt.Errorf("writers.batch_queue_size must be > 0, got %v", cfg.Writers.BatchQueueSize)
	}
	if len(cfg.Writers.Targets) == 0 {
		return fmt.Errorf("writers.targets must contain at least one target")
	}
	fileTarget := cfg.Writers.Targets[0]
	if fileTarget.Type != "file" || !fileTarget.Enabled {
		return fmt.Errorf("writers.targets must start with an enabled file target")
	}
	if fileTarget.SessionsFile == "" {
		return fmt.Errorf("writers.targets[0].sessions_file must not be empty")
	}
	if fileTarget.QueriesFile == "" {
		return fmt.Errorf("writers.targets[0].queries_file must not be empty")
	}
	if fileTarget.SegmentsFile == "" {
		return fmt.Errorf("writers.targets[0].segments_file must not be empty")
	}
	if fileTarget.MaxFileSize <= 0 {
		return fmt.Errorf("writers.targets[0].max_file_size must be > 0, got %v", fileTarget.MaxFileSize)
	}
	for i := range cfg.Writers.Targets {
		target := &cfg.Writers.Targets[i]
		switch target.Type {
		case "file":
			if target.FileRecordLimit < 0 {
				return fmt.Errorf("writers.targets[%d].file_record_limit must be >= 0", i)
			}
		case "clickhouse":
			if target.Enabled && len(target.Addrs) == 0 {
				return fmt.Errorf("writers.targets[%d]: clickhouse target requires addrs when enabled", i)
			}
			if target.Database != "" && target.Database != SupportedClickhouseDatabase {
				return fmt.Errorf("writers.targets[%d]: clickhouse target database must be %q, got %q (the embedded schema only creates tables in that database)", i, SupportedClickhouseDatabase, target.Database)
			}
		default:
			return fmt.Errorf("writers.targets[%d]: unknown target type %q", i, target.Type)
		}
	}
	if cfg.Role == "coordinator" {
		if err := cfg.Clickhouse.Validate(); err != nil {
			return err
		}
	}
	if _, _, err := ParseScanWindow(cfg.Recommendations.ScanStart, cfg.Recommendations.ScanEnd); err != nil {
		return fmt.Errorf("recommendations: %w", err)
	}
	if cfg.Recommendations.VacuumMinDeadTuples < 0 ||
		cfg.Recommendations.VacuumDeadTuplePercent < 0 ||
		cfg.Recommendations.VacuumBloatPercent < 0 ||
		cfg.Recommendations.VacuumAOInvisiblePercent < 0 ||
		cfg.Recommendations.AnalyzeMinModifiedRows < 0 ||
		cfg.Recommendations.AnalyzeModifiedPercent < 0 ||
		cfg.Recommendations.AnalyzeNeverMinTableBytes < 0 ||
		cfg.Recommendations.SkewMinCoefficient < 0 ||
		cfg.Recommendations.SkewMinRows < 0 ||
		cfg.Recommendations.SkewMaxTables < 0 ||
		cfg.Recommendations.AOHiddenMaxTables < 0 ||
		cfg.Recommendations.IndexBloatPercent < 0 ||
		cfg.Recommendations.IndexMinBytes < 0 ||
		cfg.Recommendations.FreezeMinAge < 0 {
		return fmt.Errorf("recommendations thresholds must be >= 0")
	}
	return nil
}
