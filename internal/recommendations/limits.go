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
	"errors"
	"fmt"
	"time"

	"github.com/apache/cloudberry-command-center/internal/config"
)

// ErrInvalidLimits is returned for a limit out of range.
var ErrInvalidLimits = errors.New("counts must be between 0 and 1,000,000,000,000 and percentages between 0 and 1000")

// Limits are the thresholds an admin may change at run time. The ones that
// bound the cost of a scan stay in the config file.
type Limits struct {
	VacuumMinDeadTuples      int64   `json:"vacuumMinDeadTuples"`
	VacuumDeadTuplePercent   float64 `json:"vacuumDeadTuplePercent"`
	VacuumBloatPercent       float64 `json:"vacuumBloatPercent"`
	VacuumAOInvisiblePercent float64 `json:"vacuumAoInvisiblePercent"`
	AnalyzeMinModifiedRows   int64   `json:"analyzeMinModifiedRows"`
	AnalyzeModifiedPercent   float64 `json:"analyzeModifiedPercent"`
	IndexBloatPercent        float64 `json:"indexBloatPercent"`
	FreezeMinAge             int64   `json:"freezeMinAge"`
	SkewMinCoefficient       float64 `json:"skewMinCoefficient"`
}

// savedLimits is the part of the state file for the limits.
type savedLimits struct {
	Version int `json:"version"`
	// Limits is nil when the config file decides.
	Limits    *Limits   `json:"limits"`
	UpdatedAt time.Time `json:"updatedAt"`
	UpdatedBy string    `json:"updatedBy,omitempty"`
}

// LimitsState says where the limits in use come from.
type LimitsState struct {
	Version int `json:"version"`
	// Changed is true when the limits were changed in the UI.
	Changed bool `json:"changed"`
	// Editable is false without a state file.
	Editable  bool       `json:"editable"`
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
	UpdatedBy string     `json:"updatedBy,omitempty"`
}

func limitsOf(cfg config.RecommendationsConfig) Limits {
	return Limits{
		VacuumMinDeadTuples: cfg.VacuumMinDeadTuples, VacuumDeadTuplePercent: cfg.VacuumDeadTuplePercent,
		VacuumBloatPercent: cfg.VacuumBloatPercent, VacuumAOInvisiblePercent: cfg.VacuumAOInvisiblePercent,
		AnalyzeMinModifiedRows: cfg.AnalyzeMinModifiedRows, AnalyzeModifiedPercent: cfg.AnalyzeModifiedPercent,
		IndexBloatPercent: cfg.IndexBloatPercent, FreezeMinAge: cfg.FreezeMinAge,
		SkewMinCoefficient: cfg.SkewMinCoefficient,
	}
}

func (l Limits) applyTo(cfg *config.RecommendationsConfig) {
	cfg.VacuumMinDeadTuples, cfg.VacuumDeadTuplePercent = l.VacuumMinDeadTuples, l.VacuumDeadTuplePercent
	cfg.VacuumBloatPercent, cfg.VacuumAOInvisiblePercent = l.VacuumBloatPercent, l.VacuumAOInvisiblePercent
	cfg.AnalyzeMinModifiedRows, cfg.AnalyzeModifiedPercent = l.AnalyzeMinModifiedRows, l.AnalyzeModifiedPercent
	cfg.IndexBloatPercent, cfg.FreezeMinAge = l.IndexBloatPercent, l.FreezeMinAge
	cfg.SkewMinCoefficient = l.SkewMinCoefficient
}

func (l Limits) valid() bool {
	for _, count := range []int64{l.VacuumMinDeadTuples, l.AnalyzeMinModifiedRows, l.FreezeMinAge} {
		if count < 0 || count > 1e12 {
			return false
		}
	}
	for _, percent := range []float64{l.VacuumDeadTuplePercent, l.VacuumBloatPercent, l.VacuumAOInvisiblePercent, l.AnalyzeModifiedPercent, l.IndexBloatPercent, l.SkewMinCoefficient} {
		if percent < 0 || percent > 1000 {
			return false
		}
	}
	return true
}

// Config returns the thresholds that the next scan uses.
func (s *Service) Config() config.RecommendationsConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.configLocked()
}

func (s *Service) configLocked() config.RecommendationsConfig {
	cfg := s.cfg
	if s.state.Limits.Limits != nil {
		s.state.Limits.Limits.applyTo(&cfg)
	}
	return cfg
}

// Limits returns the thresholds that the next scan uses and where they come from.
func (s *Service) Limits() (config.RecommendationsConfig, LimitsState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	saved := s.state.Limits
	limits := LimitsState{Version: saved.Version, Changed: saved.Limits != nil, Editable: s.cfg.StateFile != ""}
	if saved.Version > 0 {
		limits.UpdatedAt, limits.UpdatedBy = &saved.UpdatedAt, saved.UpdatedBy
	}
	return s.configLocked(), limits
}

// SetLimits saves new limits for the next scan; nil goes back to the config
// file. version is the one the change is based on.
func (s *Service) SetLimits(limits *Limits, version int, user string) (before, after Limits, err error) {
	if limits != nil && !limits.valid() {
		return before, after, ErrInvalidLimits
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	before = limitsOf(s.configLocked())
	if s.cfg.StateFile == "" {
		return before, before, ErrNoStateFile
	}
	if version != s.state.Limits.Version {
		return before, before, ErrConflict
	}
	changed := s.state
	changed.Limits = savedLimits{Version: version + 1, Limits: limits, UpdatedAt: s.now().UTC(), UpdatedBy: user}
	if err := changed.save(s.cfg.StateFile); err != nil {
		return before, before, fmt.Errorf("save the limits: %w", err)
	}
	s.state = changed
	return before, limitsOf(s.configLocked()), nil
}
