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

package recommendations

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/utils"
)

var (
	// ErrConflict means that the limits changed since the caller read them.
	ErrConflict = errors.New("the limits were changed by someone else; reload and try again")
	// ErrReadOnly wraps the reason why the limits cannot be changed.
	ErrReadOnly = errors.New("the limits cannot be changed")
	// ErrInvalid is returned for a limit out of range.
	ErrInvalid = errors.New("counts must be between 0 and 1,000,000,000,000 and percentages between 0 and 1000")
)

// Limits are the thresholds an admin may change at run time. The ones that
// bound the cost of a scan stay in the config file.
type Limits struct {
	VacuumMinDeadTuples      int64   `json:"vacuumMinDeadTuples"`
	VacuumDeadTuplePercent   float64 `json:"vacuumDeadTuplePercent"`
	VacuumBloatPercent       float64 `json:"vacuumBloatPercent"`
	VacuumAOInvisiblePercent float64 `json:"vacuumAoInvisiblePercent"`
	AnalyzeMinModifiedRows   int64   `json:"analyzeMinModifiedRows"`
	AnalyzeModifiedPercent   float64 `json:"analyzeModifiedPercent"`
	SkewMinCoefficient       float64 `json:"skewMinCoefficient"`
}

type savedLimits struct {
	Version int64 `json:"version"`
	// Limits is nil when the config file decides.
	Limits    *Limits   `json:"limits"`
	UpdatedAt time.Time `json:"updatedAt"`
	UpdatedBy string    `json:"updatedBy,omitempty"`
}

// LimitsState says where the limits in use come from.
type LimitsState struct {
	Version   int64      `json:"version"`
	Changed   bool       `json:"changed"`
	ReadOnly  string     `json:"readOnly,omitempty"`
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
	UpdatedBy string     `json:"updatedBy,omitempty"`
}

func limitsOf(cfg config.RecommendationsConfig) Limits {
	return Limits{
		VacuumMinDeadTuples: cfg.VacuumMinDeadTuples, VacuumDeadTuplePercent: cfg.VacuumDeadTuplePercent,
		VacuumBloatPercent: cfg.VacuumBloatPercent, VacuumAOInvisiblePercent: cfg.VacuumAOInvisiblePercent,
		AnalyzeMinModifiedRows: cfg.AnalyzeMinModifiedRows, AnalyzeModifiedPercent: cfg.AnalyzeModifiedPercent,
		SkewMinCoefficient: cfg.SkewMinCoefficient,
	}
}

func (l Limits) applyTo(cfg *config.RecommendationsConfig) {
	cfg.VacuumMinDeadTuples, cfg.VacuumDeadTuplePercent = l.VacuumMinDeadTuples, l.VacuumDeadTuplePercent
	cfg.VacuumBloatPercent, cfg.VacuumAOInvisiblePercent = l.VacuumBloatPercent, l.VacuumAOInvisiblePercent
	cfg.AnalyzeMinModifiedRows, cfg.AnalyzeModifiedPercent = l.AnalyzeMinModifiedRows, l.AnalyzeModifiedPercent
	cfg.SkewMinCoefficient = l.SkewMinCoefficient
}

func (l Limits) valid() bool {
	for _, count := range []int64{l.VacuumMinDeadTuples, l.AnalyzeMinModifiedRows} {
		if count < 0 || count > 1e12 {
			return false
		}
	}
	for _, percent := range []float64{l.VacuumDeadTuplePercent, l.VacuumBloatPercent, l.VacuumAOInvisiblePercent, l.AnalyzeModifiedPercent, l.SkewMinCoefficient} {
		if percent < 0 || percent > 1000 {
			return false
		}
	}
	return true
}

func loadLimits(path string) (savedLimits, error) {
	var saved savedLimits
	if path == "" {
		return saved, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return saved, nil
	}
	if err != nil {
		return saved, err
	}
	if err := json.Unmarshal(data, &saved); err != nil {
		return savedLimits{}, err
	}
	if saved.Limits != nil && !saved.Limits.valid() {
		return savedLimits{}, ErrInvalid
	}
	return saved, nil
}

func (s *Service) readOnlyReason() string {
	switch {
	case s.base.SettingsFile == "":
		return "set recommendations.settings_file in the configuration to change the limits here"
	case s.savedErr != nil:
		return "the settings file could not be read at startup, see the server log"
	}
	return ""
}

// LimitsState describes the limits in use.
func (s *Service) LimitsState() LimitsState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.limitsStateLocked()
}

func (s *Service) limitsStateLocked() LimitsState {
	state := LimitsState{Version: s.saved.Version, Changed: s.saved.Limits != nil, ReadOnly: s.readOnlyReason()}
	if state.Changed {
		updatedAt := s.saved.UpdatedAt
		state.UpdatedAt, state.UpdatedBy = &updatedAt, s.saved.UpdatedBy
	}
	return state
}

// SetLimits stores new limits and uses them from now on; nil goes back to the
// config file. version is the one the caller has read.
func (s *Service) SetLimits(limits *Limits, version int64, user string) (before, after Limits, err error) {
	if limits != nil && !limits.valid() {
		return before, after, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if reason := s.readOnlyReason(); reason != "" {
		return before, after, fmt.Errorf("%w: %s", ErrReadOnly, reason)
	}
	if version != s.saved.Version {
		return before, after, ErrConflict
	}
	next := savedLimits{Version: version + 1, Limits: limits, UpdatedAt: time.Now().UTC(), UpdatedBy: user}
	if err := utils.WriteJSONFile(s.base.SettingsFile, next); err != nil {
		return before, after, fmt.Errorf("save recommendation limits: %w", err)
	}
	before = limitsOf(s.cfg)
	s.saved = next
	s.applyLocked()
	return before, limitsOf(s.cfg), nil
}
