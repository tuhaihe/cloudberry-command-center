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
	"errors"
	"time"
)

// ProbesConfig controls the small queries that Command Center runs regularly to
// see whether the database answers and how fast.
type ProbesConfig struct {
	Enabled bool `config:"enabled" yaml:"enabled" json:"enabled"`
	// Interval and Timeout are for the built-in probes.
	Interval time.Duration `config:"interval" yaml:"interval" json:"interval"`
	Timeout  time.Duration `config:"timeout" yaml:"timeout" json:"timeout"`
	// CustomSQL lets admins add their own SQL. It runs as the user of
	// coordinator_connection. A read-only transaction does not stop functions
	// with side effects, such as pg_terminate_backend, so it is off by default.
	CustomSQL bool `config:"custom_sql" yaml:"custom_sql" json:"customSql"`
	// StateFile stores the probes that were added in the UI.
	StateFile string `config:"state_file" yaml:"state_file" json:"stateFile"`
}

func DefaultProbesConfig() ProbesConfig {
	return ProbesConfig{Enabled: true, Interval: time.Minute, Timeout: 10 * time.Second}
}

func (cfg ProbesConfig) Validate() error {
	if !cfg.Enabled {
		return nil
	}
	if cfg.Interval%time.Second != 0 || cfg.Timeout%time.Second != 0 {
		return errors.New("probes.interval and probes.timeout must be whole seconds")
	}
	if cfg.Interval < 10*time.Second {
		return errors.New("probes.interval must be at least 10s")
	}
	if cfg.Timeout < time.Second || cfg.Timeout >= cfg.Interval {
		return errors.New("probes.timeout must be at least 1s and shorter than probes.interval")
	}
	return nil
}
