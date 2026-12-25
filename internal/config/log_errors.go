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
	"time"
)

// LogErrorsConfig controls the collection of errors from the server logs.
type LogErrorsConfig struct {
	Enabled bool `config:"enabled" yaml:"enabled"`
	// MinLevel is the lowest severity to collect: warning, error, fatal or
	// panic.
	MinLevel string `config:"min_level" yaml:"min_level"`
	// CaptureStatement also keeps the statement, detail and context of a
	// sample. All three can contain SQL text with user data.
	CaptureStatement bool `config:"capture_statement" yaml:"capture_statement"`
	// Interval is the time between two reads of the logs on a host, and
	// between two pulls on the coordinator.
	Interval time.Duration `config:"interval" yaml:"interval"`
	// MaxReadBytes bounds what one host reads per interval, over all its
	// instances.
	MaxReadBytes int64 `config:"max_read_bytes" yaml:"max_read_bytes"`
	// Retention is how long groups are kept in memory, and how far back the
	// log of a new instance is read.
	Retention time.Duration `config:"retention" yaml:"retention"`
	// MaxGroups bounds the groups in the memory of one host agent,
	// MaxClusterGroups those of all hosts on the coordinator.
	MaxGroups        int `config:"max_groups" yaml:"max_groups"`
	MaxClusterGroups int `config:"max_cluster_groups" yaml:"max_cluster_groups"`
	// MaxSamples bounds the distinct messages kept per group.
	MaxSamples int `config:"max_samples" yaml:"max_samples"`
	// StateFile keeps the read positions and the groups over a restart.
	StateFile string `config:"state_file" yaml:"state_file"`
}

func DefaultLogErrorsConfig() LogErrorsConfig {
	return LogErrorsConfig{
		MinLevel:         "warning",
		Interval:         5 * time.Second,
		MaxReadBytes:     32 << 20,
		Retention:        24 * time.Hour,
		MaxGroups:        5000,
		MaxClusterGroups: 50000,
		MaxSamples:       3,
		StateFile:        "log_errors_state.json",
	}
}

func (cfg LogErrorsConfig) Validate() error {
	switch cfg.MinLevel {
	case "warning", "error", "fatal", "panic":
	default:
		return fmt.Errorf("log_errors.min_level must be warning, error, fatal or panic, got %q", cfg.MinLevel)
	}
	if cfg.Interval < time.Second {
		return fmt.Errorf("log_errors.interval must be at least 1s, got %v", cfg.Interval)
	}
	if cfg.MaxReadBytes < 1<<20 {
		return fmt.Errorf("log_errors.max_read_bytes must be at least 1048576, got %d", cfg.MaxReadBytes)
	}
	if cfg.Retention <= 0 {
		return fmt.Errorf("log_errors.retention must be > 0, got %v", cfg.Retention)
	}
	if cfg.MaxGroups <= 0 || cfg.MaxClusterGroups <= 0 {
		return fmt.Errorf("log_errors.max_groups and max_cluster_groups must be > 0")
	}
	// A group has to fit into one gRPC message.
	if cfg.MaxSamples < 1 || cfg.MaxSamples > 100 {
		return fmt.Errorf("log_errors.max_samples must be from 1 to 100, got %d", cfg.MaxSamples)
	}
	return nil
}
