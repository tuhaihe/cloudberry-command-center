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
	"fmt"
	"os"
	"time"
)

const (
	SchemaManagementAuto       = "auto"
	SchemaManagementVerifyOnly = "verify_only"
	SchemaManagementDumpOnly   = "dump_only"

	DefaultMetricsRetentionDays    = 30
	DefaultFilesystemRetentionDays = 400

	ClickhousePasswordEnv = "CLOUDBERRY_COMMAND_CENTER_CH_PASSWORD"

	// SupportedClickhouseDatabase is the only ClickHouse database the embedded
	// DDL/migrations create tables in. The runtime writer qualifies its INSERTs
	// with the configured database, so a value other than this would insert into
	// a database whose tables were never created — every batch would fail and be
	// dropped silently. Reject such configs up front instead.
	SupportedClickhouseDatabase = "cloudberry_command_center"
)

type ClickhouseTLSConfig struct {
	Enabled            bool   `config:"enabled" yaml:"enabled"`
	CAFile             string `config:"ca_file" yaml:"ca_file"`
	InsecureSkipVerify bool   `config:"insecure_skip_verify" yaml:"insecure_skip_verify"`
}

type ClickhouseConfig struct {
	Enabled  bool     `config:"enabled" yaml:"enabled"`
	Addrs    []string `config:"addrs" yaml:"addrs"`
	Database string   `config:"database" yaml:"database"`
	User     string   `config:"user" yaml:"user"`
	Password string   `config:"password" yaml:"password"`

	SchemaManagement string `config:"schema_management" yaml:"schema_management"`
	// RetentionDays is the TTL of the sessions, statements and segments
	// tables. 0 keeps the TTL the tables already have. Lowering it deletes
	// data, so only an explicit value changes a table.
	RetentionDays int `config:"retention_days" yaml:"retention_days"`
	// MetricsRetentionDays is the TTL of the host, cluster and resource group
	// metric tables, probe results and log errors; FilesystemRetentionDays is the TTL of the filesystem
	// usage table. 0 keeps the existing TTL.
	MetricsRetentionDays    int `config:"metrics_retention_days" yaml:"metrics_retention_days"`
	FilesystemRetentionDays int `config:"filesystem_retention_days" yaml:"filesystem_retention_days"`

	AsyncInsert bool `config:"async_insert" yaml:"async_insert"`

	DialTimeout time.Duration `config:"dial_timeout" yaml:"dial_timeout"`
	ReadTimeout time.Duration `config:"read_timeout" yaml:"read_timeout"`

	TLS ClickhouseTLSConfig `yaml:"tls"`
}

func DefaultClickhouseConfig() ClickhouseConfig {
	return ClickhouseConfig{
		Enabled:                 false,
		Database:                "cloudberry_command_center",
		User:                    "cloudberry_command_center_writer",
		SchemaManagement:        SchemaManagementAuto,
		RetentionDays:           0,
		MetricsRetentionDays:    DefaultMetricsRetentionDays,
		FilesystemRetentionDays: DefaultFilesystemRetentionDays,
		AsyncInsert:             true,
		DialTimeout:             5 * time.Second,
		ReadTimeout:             30 * time.Second,
	}
}

// ApplyEnvOverrides reads CLOUDBERRY_COMMAND_CENTER_CH_PASSWORD and overrides Password if set.
// Called after the yaml file is loaded so deployments can keep secrets out of
// the config file.
func (c *ClickhouseConfig) ApplyEnvOverrides() {
	if v := os.Getenv(ClickhousePasswordEnv); v != "" {
		c.Password = v
	}
}

func (c *ClickhouseConfig) Validate() error {
	if !c.Enabled {
		return nil
	}

	if len(c.Addrs) == 0 {
		return fmt.Errorf("clickhouse: addrs must not be empty when enabled")
	}
	if c.Database != "" && c.Database != SupportedClickhouseDatabase {
		return fmt.Errorf("clickhouse: database must be %q, got %q (the embedded schema only creates tables in that database)", SupportedClickhouseDatabase, c.Database)
	}
	for i, a := range c.Addrs {
		if a == "" {
			return fmt.Errorf("clickhouse: addrs[%d] is empty", i)
		}
	}
	if c.Password == "" {
		return fmt.Errorf("clickhouse: password is required when enabled (set %s)", ClickhousePasswordEnv)
	}

	switch c.SchemaManagement {
	case SchemaManagementAuto, SchemaManagementVerifyOnly, SchemaManagementDumpOnly:
	default:
		return fmt.Errorf("clickhouse: schema_management must be one of auto|verify_only|dump_only, got %q", c.SchemaManagement)
	}

	for _, setting := range []struct {
		name string
		days int
	}{
		{"retention_days", c.RetentionDays},
		{"metrics_retention_days", c.MetricsRetentionDays},
		{"filesystem_retention_days", c.FilesystemRetentionDays},
	} {
		if setting.days < 0 {
			return fmt.Errorf("clickhouse: %s must be >= 0 (0 keeps the existing TTL), got %d", setting.name, setting.days)
		}
	}
	if c.DialTimeout <= 0 {
		return fmt.Errorf("clickhouse: dial_timeout must be > 0")
	}
	if c.ReadTimeout <= 0 {
		return fmt.Errorf("clickhouse: read_timeout must be > 0")
	}

	if c.TLS.Enabled && c.TLS.CAFile == "" && !c.TLS.InsecureSkipVerify {
		return fmt.Errorf("clickhouse: tls.ca_file is required when tls.enabled and not insecure_skip_verify")
	}

	return nil
}
