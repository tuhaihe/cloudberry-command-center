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

// Package probes runs small queries regularly to see whether the database
// answers and how fast.
package probes

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/sqleditor"
)

// Ids of the built-in probes.
const (
	ConnectID  = "connect"
	SegmentsID = "segments"

	customPrefix = "probe-"
)

const (
	SourceBuiltIn = "built-in"
	SourceUI      = "ui"
)

const (
	StatusOK     = "ok"
	StatusFailed = "failed"
	// StatusSkipped is the result of a run while the coordinator is down.
	StatusSkipped = "skipped"
)

const (
	maxCustomProbes    = 20
	maxNameRunes       = 80
	maxDatabaseBytes   = 63
	maxSQLBytes        = 10_000
	minIntervalSeconds = 30
	maxIntervalSeconds = 24 * 60 * 60
	maxTimeoutSeconds  = 300
	maxErrorRunes      = 500
)

var (
	ErrNotFound = errors.New("probe not found")
	// ErrConflict means that the probes changed since the caller read them.
	ErrConflict = errors.New("the probes were changed by someone else; reload and try again")
	// ErrReadOnly wraps the reason why no probe can be edited.
	ErrReadOnly = errors.New("probes cannot be edited")
)

// InvalidError says what is wrong with a probe. Its text is for the user.
type InvalidError string

func (e InvalidError) Error() string { return string(e) }

// Probe is one query and its schedule.
type Probe struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Source string `json:"source"`
	// Database is empty for a built-in probe, which uses the database of
	// coordinator_connection.
	Database        string `json:"database"`
	SQL             string `json:"sql"`
	IntervalSeconds int64  `json:"intervalSeconds"`
	TimeoutSeconds  int64  `json:"timeoutSeconds"`
	// SlowSeconds is the limit of the probe_slow alert for this probe. With 0
	// the threshold of the alert rule counts.
	SlowSeconds float64    `json:"slowSeconds"`
	Enabled     bool       `json:"enabled"`
	UpdatedAt   *time.Time `json:"updatedAt,omitempty"`
	UpdatedBy   string     `json:"updatedBy,omitempty"`
}

// Result is the outcome of one run.
type Result struct {
	ProbeID   string    `json:"-"`
	ProbeName string    `json:"-"`
	Time      time.Time `json:"time"`
	Status    string    `json:"status"`
	// ElapsedMs is nil when the run gave no answer.
	ElapsedMs *float64 `json:"elapsedMs"`
	Error     string   `json:"error,omitempty"`
}

func builtInProbes(cfg config.ProbesConfig) []Probe {
	probe := Probe{
		Source: SourceBuiltIn, Enabled: true,
		IntervalSeconds: int64(cfg.Interval / time.Second), TimeoutSeconds: int64(cfg.Timeout / time.Second),
	}
	connect, segments := probe, probe
	connect.ID, connect.Name, connect.SQL = ConnectID, "Connect", "SELECT 1"
	// gp_dist_random reads the table on every primary segment.
	segments.ID, segments.Name, segments.SQL = SegmentsID, "All segments", "SELECT count(*) FROM gp_dist_random('gp_id')"
	return []Probe{connect, segments}
}

func (p *Probe) normalize() error {
	p.Source = SourceUI
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" || utf8.RuneCountInString(p.Name) > maxNameRunes || strings.ContainsFunc(p.Name, unicode.IsControl) {
		return InvalidError(fmt.Sprintf("the name must have 1 to %d characters", maxNameRunes))
	}
	if p.Database == "" || len(p.Database) > maxDatabaseBytes || strings.ContainsFunc(p.Database, unicode.IsControl) {
		return InvalidError("choose a database")
	}
	p.SQL = strings.TrimSpace(p.SQL)
	if len(p.SQL) > maxSQLBytes {
		return InvalidError(fmt.Sprintf("the SQL must not be longer than %d bytes", maxSQLBytes))
	}
	if strings.ContainsRune(p.SQL, 0) || !slices.Contains([]string{"SELECT", "WITH", "VALUES", "TABLE"}, sqleditor.FirstKeyword(p.SQL)) {
		return InvalidError("the SQL must be a query that starts with SELECT, WITH, VALUES or TABLE")
	}
	if sqleditor.HasMultipleStatements(p.SQL) {
		return InvalidError("the SQL must be one statement")
	}
	if p.IntervalSeconds < minIntervalSeconds || p.IntervalSeconds > maxIntervalSeconds {
		return InvalidError(fmt.Sprintf("the interval must be between %d seconds and 24 hours", minIntervalSeconds))
	}
	if p.TimeoutSeconds < 1 || p.TimeoutSeconds > maxTimeoutSeconds || p.TimeoutSeconds >= p.IntervalSeconds {
		return InvalidError(fmt.Sprintf("the timeout must be between 1 and %d seconds and shorter than the interval", maxTimeoutSeconds))
	}
	if p.SlowSeconds < 0 || p.SlowSeconds > float64(p.TimeoutSeconds) {
		return InvalidError("the slow limit must not be longer than the timeout")
	}
	return nil
}
