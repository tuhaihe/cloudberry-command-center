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

package probes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/utils"
)

const (
	// maxParallel bounds the runs of own SQL at one time. The built-in probes
	// do not count, so that slow SQL cannot hold them up.
	maxParallel = 4
	// maxRecent is the number of results of each probe that stay in memory.
	maxRecent       = 500
	archiveQueue    = 200
	scheduleTick    = time.Second
	skippedBecause  = "Not run, because the coordinator does not accept connections"
	customSQLOff    = "own SQL is off; set probes.custom_sql in the configuration to allow it"
	stateFileNeeded = "set probes.state_file in the configuration, the probes are stored there"
	stateFileBroken = "the state file could not be read at startup, see the server log"
)

// probeSet is the content of the state file. Version counts the changes.
type probeSet struct {
	Version int64   `json:"version"`
	NextID  uint64  `json:"nextId"`
	Probes  []Probe `json:"probes"`
}

func (set probeSet) index(id string) int {
	return slices.IndexFunc(set.Probes, func(probe Probe) bool { return probe.ID == id })
}

// runState is what the scheduler knows about one probe.
type runState struct {
	next    time.Time
	running bool
	cancel  context.CancelFunc
	hanging uint32
	recent  []Result // oldest first
}

// Service schedules the probes and keeps their latest results.
type Service struct {
	cfg     config.ProbesConfig
	pg      config.PGConfig
	logger  *zap.SugaredLogger
	builtIn []Probe
	results chan Result
	now     func() time.Time
	run     func(context.Context, config.PGConfig, Probe, uint32) (time.Duration, uint32, error)

	mu      sync.Mutex
	set     probeSet
	loadErr error
	states  map[string]*runState
	// down is set while the connect probe finds no coordinator.
	down bool
}

func NewService(cfg config.ProbesConfig, pg config.PGConfig, logger *zap.SugaredLogger) *Service {
	s := &Service{
		cfg: cfg, pg: pg, logger: logger, builtIn: builtInProbes(cfg),
		results: make(chan Result, archiveQueue), now: time.Now, run: runProbe,
		states: make(map[string]*runState),
	}
	if cfg.Enabled {
		if s.set, s.loadErr = loadProbes(cfg.StateFile); s.loadErr != nil {
			logger.Errorf("probes: cannot read %s, so no own probe runs: %v", cfg.StateFile, s.loadErr)
		}
	}
	return s
}

func customID(number uint64) string { return fmt.Sprintf("%s%d", customPrefix, number) }

func loadProbes(path string) (probeSet, error) {
	var set probeSet
	if path == "" {
		return set, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return set, nil
	}
	if err != nil {
		return set, err
	}
	if err = json.Unmarshal(data, &set); err != nil {
		return probeSet{}, err
	}
	for i := range set.Probes {
		probe := &set.Probes[i]
		number, err := strconv.ParseUint(strings.TrimPrefix(probe.ID, customPrefix), 10, 32)
		if err != nil || probe.ID != customID(number) || set.index(probe.ID) != i {
			return probeSet{}, fmt.Errorf("probe %q has an invalid or duplicate id", probe.ID)
		}
		set.NextID = max(set.NextID, number)
		if err = probe.normalize(); err != nil {
			return probeSet{}, fmt.Errorf("probe %q: %w", probe.ID, err)
		}
	}
	return set, nil
}

// Enabled reports whether any probe runs.
func (s *Service) Enabled() bool { return s.cfg.Enabled }

// Results has every result, for the archive. Without a reader the results that
// do not fit are dropped.
func (s *Service) Results() <-chan Result { return s.results }

// Run schedules the probes until ctx ends.
func (s *Service) Run(ctx context.Context) {
	if !s.cfg.Enabled {
		return
	}
	ticker := time.NewTicker(scheduleTick)
	defer ticker.Stop()
	for {
		s.startDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) activeLocked() []Probe {
	if !s.cfg.CustomSQL {
		return s.builtIn
	}
	return slices.Concat(s.builtIn, s.set.Probes)
}

func (s *Service) stateLocked(id string) *runState {
	state, ok := s.states[id]
	if !ok {
		state = &runState{}
		s.states[id] = state
	}
	return state
}

func (s *Service) startDue(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	parallel := 0
	var due []Probe
	for _, probe := range s.activeLocked() {
		state := s.stateLocked(probe.ID)
		if state.running && probe.Source == SourceUI {
			parallel++
		}
		if probe.Enabled && !state.running && !now.Before(state.next) {
			due = append(due, probe)
		}
	}
	// Who has waited longest goes first.
	slices.SortStableFunc(due, func(a, b Probe) int { return s.states[a.ID].next.Compare(s.states[b.ID].next) })
	for _, probe := range due {
		if probe.Source == SourceUI {
			if parallel >= maxParallel {
				continue
			}
			parallel++
		}
		state := s.states[probe.ID]
		interval := time.Duration(probe.IntervalSeconds) * time.Second
		// Not from now, or the length of a tick would be added to every interval.
		if state.next = state.next.Add(interval); !state.next.After(now) {
			state.next = now.Add(interval)
		}
		// The connect probe goes on, to find out when the coordinator is back.
		if s.down && probe.ID != ConnectID {
			s.recordLocked(probe, Result{Time: now, Status: StatusSkipped, Error: skippedBecause})
			continue
		}
		runCtx, cancel := context.WithCancel(ctx)
		state.running, state.cancel = true, cancel
		go s.runOnce(runCtx, probe, now, state.hanging)
	}
}

func (s *Service) runOnce(ctx context.Context, probe Probe, started time.Time, hanging uint32) {
	elapsed, hanging, err := s.run(ctx, s.pg, probe, hanging)
	result := Result{Time: started, Status: StatusOK}
	if err != nil {
		result.Status, result.Error = StatusFailed, errorText(err, probe)
	} else {
		milliseconds := float64(elapsed.Microseconds()) / 1000
		result.ElapsedMs = &milliseconds
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	state, ok := s.states[probe.ID]
	if !ok {
		return // deleted meanwhile
	}
	stopped := ctx.Err() != nil
	state.cancel()
	state.running, state.cancel, state.hanging = false, nil, hanging
	if stopped {
		return
	}
	// Only the connect probe decides, so that one bad connection of another
	// probe does not hold up all of them.
	down := coordinatorDown(err)
	switch {
	case probe.ID == ConnectID:
		if s.down && !down {
			s.wakeSkippedLocked()
		}
		s.down = down
	case down:
		s.stateLocked(ConnectID).next = time.Time{}
	}
	s.recordLocked(probe, result)
}

// wakeSkippedLocked runs the probes that were skipped during the outage now, or
// a probe with a long interval would show the outage for hours.
func (s *Service) wakeSkippedLocked() {
	for _, state := range s.states {
		if n := len(state.recent); n > 0 && state.recent[n-1].Status == StatusSkipped {
			state.next = time.Time{}
		}
	}
}

func (s *Service) recordLocked(probe Probe, result Result) {
	result.ProbeID, result.ProbeName = probe.ID, probe.Name
	state := s.states[probe.ID]
	state.recent = append(state.recent, result)
	if extra := len(state.recent) - maxRecent; extra > 0 {
		state.recent = slices.Delete(state.recent, 0, extra)
	}
	select {
	case s.results <- result:
	default:
	}
}

// ProbeView is a probe with its latest results, oldest first.
type ProbeView struct {
	Probe
	Recent []Result `json:"recent"`
}

type View struct {
	Enabled bool `json:"enabled"`
	// Version is needed to change a probe.
	Version int64 `json:"version"`
	// ReadOnly says why no probe can be added or changed. It is empty when it is
	// possible.
	ReadOnly string `json:"readOnly,omitempty"`
	// CustomSQL is false when own probes are kept but do not run.
	CustomSQL       bool        `json:"customSql"`
	CoordinatorDown bool        `json:"coordinatorDown"`
	Probes          []ProbeView `json:"probes"`
}

// View returns all probes, each with at most recent results.
func (s *Service) View(recent int) View {
	s.mu.Lock()
	defer s.mu.Unlock()
	view := View{
		Enabled: s.cfg.Enabled, Version: s.set.Version, ReadOnly: s.readOnlyLocked(),
		CustomSQL: s.cfg.CustomSQL, CoordinatorDown: s.down, Probes: []ProbeView{},
	}
	if !s.cfg.Enabled {
		return view
	}
	for _, probe := range slices.Concat(s.builtIn, s.set.Probes) {
		view.Probes = append(view.Probes, ProbeView{Probe: probe, Recent: s.recentLocked(probe.ID, recent)})
	}
	return view
}

func (s *Service) recentLocked(id string, limit int) []Result {
	state, ok := s.states[id]
	if !ok {
		return []Result{}
	}
	return append([]Result{}, state.recent[max(0, len(state.recent)-limit):]...)
}

// Recent returns the results of one probe that are in memory, oldest first.
func (s *Service) Recent(id string) ([]Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.ContainsFunc(s.builtIn, func(probe Probe) bool { return probe.ID == id }) && s.set.index(id) < 0 {
		return nil, ErrNotFound
	}
	return s.recentLocked(id, maxRecent), nil
}

// LatestResult is a probe that runs, with its last result.
type LatestResult struct {
	Probe  Probe
	Result Result
}

// Latest returns the last result of every probe that runs and has one.
func (s *Service) Latest() []LatestResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	var latest []LatestResult
	for _, probe := range s.activeLocked() {
		if recent := s.recentLocked(probe.ID, 1); probe.Enabled && len(recent) > 0 {
			latest = append(latest, LatestResult{Probe: probe, Result: recent[0]})
		}
	}
	return latest
}

func (s *Service) readOnlyLocked() string {
	switch {
	case !s.cfg.Enabled:
		return "probes are off; set probes.enabled in the configuration"
	case !s.cfg.CustomSQL:
		return customSQLOff
	case s.cfg.StateFile == "":
		return stateFileNeeded
	case s.loadErr != nil:
		return stateFileBroken
	}
	return ""
}

// beginChangeLocked returns a copy of the probes that the caller may change.
func (s *Service) beginChangeLocked(version int64) (probeSet, error) {
	if reason := s.readOnlyLocked(); reason != "" {
		return probeSet{}, fmt.Errorf("%w: %s", ErrReadOnly, reason)
	}
	if version != s.set.Version {
		return probeSet{}, ErrConflict
	}
	next := s.set
	next.Version++
	next.Probes = slices.Clone(next.Probes)
	return next, nil
}

// commitLocked saves next and stops a run of the probe, which has old settings.
func (s *Service) commitLocked(next probeSet, id string) error {
	if err := utils.WriteJSONFile(s.cfg.StateFile, next); err != nil {
		return fmt.Errorf("save probes: %w", err)
	}
	s.set = next
	if state, ok := s.states[id]; ok {
		if state.cancel != nil {
			state.cancel()
		}
		state.next = time.Time{}
	}
	return nil
}

// Save creates a probe, or changes the one with the same id. version is the one
// the caller has read. previous is nil for a new probe.
func (s *Service) Save(probe Probe, version int64, user string) (previous *Probe, saved Probe, err error) {
	if err = probe.normalize(); err != nil {
		return nil, Probe{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := s.beginChangeLocked(version)
	if err != nil {
		return nil, Probe{}, err
	}
	for _, other := range slices.Concat(s.builtIn, next.Probes) {
		if other.ID != probe.ID && strings.EqualFold(other.Name, probe.Name) {
			return nil, Probe{}, InvalidError("another probe has this name")
		}
	}
	now := s.now().UTC()
	probe.UpdatedAt, probe.UpdatedBy = &now, user
	if probe.ID == "" {
		if len(next.Probes) >= maxCustomProbes {
			return nil, Probe{}, InvalidError(fmt.Sprintf("there are already %d own probes; delete one first", maxCustomProbes))
		}
		next.NextID++
		probe.ID = customID(next.NextID)
		next.Probes = append(next.Probes, probe)
	} else {
		index := next.index(probe.ID)
		if index < 0 {
			return nil, Probe{}, ErrNotFound
		}
		old := next.Probes[index]
		previous = &old
		next.Probes[index] = probe
	}
	if err = s.commitLocked(next, probe.ID); err != nil {
		return nil, Probe{}, err
	}
	if previous != nil && (previous.SQL != probe.SQL || previous.Database != probe.Database) {
		// The old results say nothing about the new query.
		s.stateLocked(probe.ID).recent = nil
	}
	return previous, probe, nil
}

// Delete removes a probe that was added in the UI. Its archived results stay.
func (s *Service) Delete(id string, version int64) (Probe, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, err := s.beginChangeLocked(version)
	if err != nil {
		return Probe{}, err
	}
	index := next.index(id)
	if index < 0 {
		return Probe{}, ErrNotFound
	}
	removed := next.Probes[index]
	next.Probes = slices.Delete(next.Probes, index, index+1)
	if err = s.commitLocked(next, id); err != nil {
		return Probe{}, err
	}
	delete(s.states, id)
	return removed, nil
}
