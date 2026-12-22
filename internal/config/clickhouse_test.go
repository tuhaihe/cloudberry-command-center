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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDefaultClickhouseConfig(t *testing.T) {
	c := DefaultClickhouseConfig()

	if c.Enabled {
		t.Errorf("expected Enabled=false by default, got true")
	}
	if c.Database != "cloudberry_command_center" {
		t.Errorf("expected Database=cloudberry_command_center, got %q", c.Database)
	}
	if c.User != "cloudberry_command_center_writer" {
		t.Errorf("expected User=cloudberry_command_center_writer, got %q", c.User)
	}
	if c.SchemaManagement != SchemaManagementAuto {
		t.Errorf("expected SchemaManagement=auto, got %q", c.SchemaManagement)
	}
	if c.RetentionDays != 0 {
		t.Errorf("expected RetentionDays=0 (keep the existing TTL), got %d", c.RetentionDays)
	}
	if c.MetricsRetentionDays != 30 {
		t.Errorf("expected MetricsRetentionDays=30, got %d", c.MetricsRetentionDays)
	}
	if c.FilesystemRetentionDays != 400 {
		t.Errorf("expected FilesystemRetentionDays=400, got %d", c.FilesystemRetentionDays)
	}
	if !c.AsyncInsert {
		t.Errorf("expected AsyncInsert=true")
	}
	if c.DialTimeout != 5*time.Second {
		t.Errorf("expected DialTimeout=5s, got %s", c.DialTimeout)
	}
	if c.ReadTimeout != 30*time.Second {
		t.Errorf("expected ReadTimeout=30s, got %s", c.ReadTimeout)
	}
}

func validClickhouseConfig() ClickhouseConfig {
	c := DefaultClickhouseConfig()
	c.Enabled = true
	c.Addrs = []string{"clickhouse-mon:9000"}
	c.Password = "secret"
	return c
}

func TestClickhouseConfigValidate_DisabledOK(t *testing.T) {
	c := DefaultClickhouseConfig()
	if err := c.Validate(); err != nil {
		t.Errorf("expected nil err when disabled, got %v", err)
	}
}

func TestClickhouseConfigValidate_HappyPath(t *testing.T) {
	c := validClickhouseConfig()
	if err := c.Validate(); err != nil {
		t.Errorf("expected nil err for valid config, got %v", err)
	}
}

func TestClickhouseConfigValidate_UnsupportedDatabase(t *testing.T) {
	c := validClickhouseConfig()
	c.Database = "otherdb"
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "database") {
		t.Errorf("expected database error, got %v", err)
	}
	c.Database = SupportedClickhouseDatabase
	if err := c.Validate(); err != nil {
		t.Errorf("expected nil err for supported database, got %v", err)
	}
}

func TestClickhouseConfigValidate_MissingAddrs(t *testing.T) {
	c := validClickhouseConfig()
	c.Addrs = nil
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "addrs") {
		t.Errorf("expected addrs error, got %v", err)
	}
}

func TestClickhouseConfigValidate_EmptyAddr(t *testing.T) {
	c := validClickhouseConfig()
	c.Addrs = []string{"clickhouse-mon:9000", ""}
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "addrs[1]") {
		t.Errorf("expected empty addr error, got %v", err)
	}
}

func TestClickhouseConfigValidate_MissingPassword(t *testing.T) {
	c := validClickhouseConfig()
	c.Password = ""
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "password") {
		t.Errorf("expected password error, got %v", err)
	}
}

func TestClickhouseConfigValidate_BadSchemaManagement(t *testing.T) {
	c := validClickhouseConfig()
	c.SchemaManagement = "magic"
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "schema_management") {
		t.Errorf("expected schema_management error, got %v", err)
	}

	for _, ok := range []string{SchemaManagementAuto, SchemaManagementVerifyOnly, SchemaManagementDumpOnly} {
		c.SchemaManagement = ok
		if err := c.Validate(); err != nil {
			t.Errorf("expected ok for schema_management=%q, got %v", ok, err)
		}
	}
}

func TestClickhouseConfigValidate_RetentionDays(t *testing.T) {
	for name, set := range map[string]func(*ClickhouseConfig, int){
		"retention_days":            func(c *ClickhouseConfig, days int) { c.RetentionDays = days },
		"metrics_retention_days":    func(c *ClickhouseConfig, days int) { c.MetricsRetentionDays = days },
		"filesystem_retention_days": func(c *ClickhouseConfig, days int) { c.FilesystemRetentionDays = days },
	} {
		c := validClickhouseConfig()
		set(&c, 0)
		if err := c.Validate(); err != nil {
			t.Errorf("%s=0 should be valid, got %v", name, err)
		}
		set(&c, -5)
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "clickhouse: "+name) {
			t.Errorf("expected %s error, got %v", name, err)
		}
	}
}

// The removed options never had an effect. A config file that still sets them
// must load, and must not change the retention.
func TestReadFromFile_RemovedClickhouseOptions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cloudberry-command-center.yaml")
	body := `
role: coordinator
clickhouse:
  enabled: true
  addrs: ["ch:9000"]
  password: secret
  min_duration_ms: 100
  session_snapshot_interval_sec: 0
  batch_size: 0
  flush_interval: 10s
  buffer_max_rows: 100000
  on_buffer_overflow: block
  sinks:
    query_events: true
    aggregated_metrics: false
    session_snapshots: true
    plan_nodes: true
  metrics_retention_days: 45
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := ReadFromFile(path)
	if err != nil {
		t.Fatalf("config with removed options must load: %v", err)
	}
	if cfg.Clickhouse.RetentionDays != 0 {
		t.Errorf("RetentionDays = %d, want 0", cfg.Clickhouse.RetentionDays)
	}
	if cfg.Clickhouse.MetricsRetentionDays != 45 {
		t.Errorf("MetricsRetentionDays = %d, want 45", cfg.Clickhouse.MetricsRetentionDays)
	}
	if cfg.Clickhouse.FilesystemRetentionDays != 400 {
		t.Errorf("FilesystemRetentionDays = %d, want 400", cfg.Clickhouse.FilesystemRetentionDays)
	}
}

func TestClickhouseConfigValidate_Timeouts(t *testing.T) {
	c := validClickhouseConfig()
	c.DialTimeout = 0
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "dial_timeout") {
		t.Errorf("expected dial_timeout error, got %v", err)
	}

	c = validClickhouseConfig()
	c.ReadTimeout = 0
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "read_timeout") {
		t.Errorf("expected read_timeout error, got %v", err)
	}
}

func TestClickhouseConfigValidate_TLSCAFileRequired(t *testing.T) {
	c := validClickhouseConfig()
	c.TLS.Enabled = true
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "ca_file") {
		t.Errorf("expected tls.ca_file error, got %v", err)
	}

	c.TLS.CAFile = "/etc/ssl/ca.crt"
	if err := c.Validate(); err != nil {
		t.Errorf("expected ok with ca_file, got %v", err)
	}

	c.TLS.CAFile = ""
	c.TLS.InsecureSkipVerify = true
	if err := c.Validate(); err != nil {
		t.Errorf("expected ok with insecure_skip_verify, got %v", err)
	}
}

func TestClickhouseConfigApplyEnvOverrides(t *testing.T) {
	t.Setenv(ClickhousePasswordEnv, "from-env")
	c := DefaultClickhouseConfig()
	c.Password = "from-yaml"
	c.ApplyEnvOverrides()
	if c.Password != "from-env" {
		t.Errorf("expected env override to win, got %q", c.Password)
	}
}

func TestClickhouseConfigApplyEnvOverrides_EmptyEnvKeepsYaml(t *testing.T) {
	t.Setenv(ClickhousePasswordEnv, "")
	c := DefaultClickhouseConfig()
	c.Password = "from-yaml"
	c.ApplyEnvOverrides()
	if c.Password != "from-yaml" {
		t.Errorf("expected yaml password to remain, got %q", c.Password)
	}
}

func TestConfigValidate_NonCoordinatorSkipsClickhouse(t *testing.T) {
	cfg, err := DefaultConfig()
	if err != nil {
		t.Fatalf("DefaultConfig: %v", err)
	}
	cfg.Role = "segment"
	cfg.Clickhouse.Enabled = true
	cfg.Clickhouse.Addrs = nil
	cfg.Clickhouse.Password = ""
	if err := cfg.Validate(); err != nil {
		t.Errorf("non-coordinator role should skip clickhouse validation, got %v", err)
	}
}

func TestConfigValidate_CoordinatorRunsClickhouseValidate(t *testing.T) {
	cfg, err := DefaultConfig()
	if err != nil {
		t.Fatalf("DefaultConfig: %v", err)
	}
	cfg.Role = "coordinator"
	cfg.Clickhouse.Enabled = true
	cfg.Clickhouse.Addrs = nil
	cfg.Clickhouse.Password = ""
	if err := cfg.Validate(); err == nil {
		t.Errorf("coordinator role with bad clickhouse cfg should fail validation, got nil")
	}
}
