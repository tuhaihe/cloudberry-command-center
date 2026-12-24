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

// Package recommendations runs the maintenance scan: once a day in a time
// window, or on request. It keeps the last result, so that no page view reads
// the sizes of all tables.
package recommendations

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/gp"
)

const (
	checkInterval = 30 * time.Second
	// retryDelay is the wait after a run in which every database failed.
	retryDelay = 10 * time.Minute
	// manualLimit ends a run that was started by hand.
	manualLimit = 4 * time.Hour
	// historyTimeout bounds the calls to ClickHouse.
	historyTimeout = time.Minute
	// estimateDays is how far back the query history is searched.
	estimateDays = 7
)

// What started a run.
const (
	TriggerSchedule = "schedule"
	TriggerManual   = "manual"
	// TriggerStartup is a quick run without the costly checks, for a Command
	// Center that has no result yet.
	TriggerStartup = "startup"
)

// How a run ended.
const (
	OutcomeCompleted   = "completed"
	OutcomePartial     = "partial" // some databases failed
	OutcomeFailed      = "failed"
	OutcomeOutOfTime   = "out_of_time" // the time window ended
	OutcomeInterrupted = "interrupted" // Command Center stopped
)

var (
	// ErrRunning is returned when a scan is already running.
	ErrRunning = errors.New("a scan is already running")
	// ErrConflict is returned when the schedule was changed by someone else.
	ErrConflict = errors.New("the schedule was changed meanwhile")
	// ErrNoStateFile is returned when the schedule cannot be saved.
	ErrNoStateFile = errors.New("recommendations.state_file is not set, so the schedule cannot be saved")
)

// Schedule is the daily time window of the scan.
type Schedule struct {
	Enabled bool   `json:"enabled"`
	Start   string `json:"start"` // HH:MM, local time of the coordinator host
	End     string `json:"end"`
}

func (s Schedule) validate() error {
	_, _, err := config.ParseScanWindow(s.Start, s.End)
	return err
}

// window returns the time window that contains at, or else the next one.
func (s Schedule) window(at time.Time) (start, end time.Time, err error) {
	from, to, err := config.ParseScanWindow(s.Start, s.End)
	if err != nil {
		return start, end, err
	}
	if to < from {
		to += 24 * time.Hour
	}
	// time.Date keeps the wall clock right on the days when it changes.
	on := func(day int, offset time.Duration) time.Time {
		return time.Date(at.Year(), at.Month(), at.Day()+day, 0, int(offset/time.Minute), 0, 0, at.Location())
	}
	for day := -1; ; day++ {
		start, end = on(day, from), on(day, to)
		if at.Before(end) {
			return start, end, nil
		}
	}
}

// Run is one run of the scan.
type Run struct {
	Trigger    string     `json:"trigger"`
	User       string     `json:"user,omitempty"`
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	Outcome    string     `json:"outcome,omitempty"`
	Error      string     `json:"error,omitempty"`
	// Database is the one being scanned now.
	Database string `json:"database,omitempty"`
	Done     int    `json:"done"`
	Total    int    `json:"total"`
}

// History keeps table sizes over time and knows the executed plans.
type History interface {
	StoreTableSizes(ctx context.Context, scan *gp.DatabaseScan) error
	// PlanEstimates returns the wrong row estimates by database.
	PlanEstimates(ctx context.Context, since time.Time) (map[string][]gp.PlanEstimate, error)
}

// Service runs the scan and keeps its last result.
type Service struct {
	cfg     config.RecommendationsConfig
	log     *zap.SugaredLogger
	history History // nil without ClickHouse

	databases func(ctx context.Context) ([]string, error)
	scan      func(ctx context.Context, database string, previous *gp.DatabaseScan, opts gp.ScanOptions) (*gp.DatabaseScan, error)
	now       func() time.Time

	mu      sync.Mutex
	runCtx  context.Context // set while Run is active
	state   state
	running *Run
	retryAt time.Time
	wg      sync.WaitGroup
}

// NewService loads the state file. history may be nil.
func NewService(cfg config.RecommendationsConfig, history History, log *zap.SugaredLogger) (*Service, error) {
	s := &Service{
		cfg: cfg, log: log, history: history,
		databases: gp.DatabaseNames, scan: gp.ScanDatabase, now: time.Now,
	}
	var err error
	if s.state, err = loadState(cfg.StateFile); err != nil {
		return nil, err
	}
	return s, nil
}

// Config returns the thresholds the service was created with.
func (s *Service) Config() config.RecommendationsConfig {
	return s.cfg
}

// Run starts the scans until ctx ends.
func (s *Service) Run(ctx context.Context) {
	s.mu.Lock()
	s.runCtx = ctx
	s.mu.Unlock()
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()
	for {
		s.startIfDue()
		select {
		case <-ctx.Done():
			s.wg.Wait()
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) startIfDue() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.running != nil || now.Before(s.retryAt) {
		return
	}
	schedule := s.scheduleLocked()
	if schedule.Enabled {
		start, end, err := schedule.window(now)
		if err == nil && !now.Before(start) && s.state.LastScheduled.Before(start) {
			s.startLocked(Run{Trigger: TriggerSchedule}, end)
			return
		}
	}
	if len(s.state.Databases) == 0 {
		s.startLocked(Run{Trigger: TriggerStartup}, now.Add(manualLimit))
	}
}

// Start runs a full scan now.
func (s *Service) Start(user string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running != nil {
		return ErrRunning
	}
	if s.runCtx == nil || s.runCtx.Err() != nil {
		return errors.New("the scan service is not running")
	}
	s.startLocked(Run{Trigger: TriggerManual, User: user}, s.now().Add(manualLimit))
	return nil
}

func (s *Service) startLocked(run Run, deadline time.Time) {
	run.StartedAt = s.now()
	s.running = &run
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ctx, cancel := context.WithTimeout(s.runCtx, deadline.Sub(run.StartedAt))
		defer cancel()
		s.runScan(ctx, run)
	}()
}

// runScan scans one database after the other. The result of each is kept at
// once; a database that fails keeps its previous result.
func (s *Service) runScan(ctx context.Context, run Run) {
	names, err := s.databases(ctx)
	failures := make([]gp.DatabaseError, 0)
	if err == nil {
		names = s.keepDatabases(names)
		run.Total = len(names)
		estimates := s.planEstimates(ctx)
		for _, name := range names {
			if ctx.Err() != nil {
				break
			}
			run.Database = name
			s.showProgress(run)
			result, scanErr := s.scan(ctx, name, s.database(name), gp.ScanOptions{
				Thresholds: s.cfg, Quick: run.Trigger == TriggerStartup, Estimates: estimates[name],
			})
			if scanErr != nil {
				if ctx.Err() != nil {
					break
				}
				s.log.Warnf("scan of database %s failed: %v", name, scanErr)
				failures = append(failures, gp.DatabaseError{Database: name, Error: scanErr.Error()})
				continue
			}
			if !result.Incomplete {
				run.Done++
			}
			s.keepResult(ctx, result)
		}
	}
	s.finish(ctx, run, failures, err)
}

func (s *Service) finish(ctx context.Context, run Run, failures []gp.DatabaseError, err error) {
	finished := s.now()
	run.FinishedAt, run.Database = &finished, ""
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		run.Outcome = OutcomeInterrupted
	case ctx.Err() != nil && run.Done < run.Total:
		run.Outcome = OutcomeOutOfTime
	case err != nil:
		run.Outcome, run.Error = OutcomeFailed, err.Error()
	case run.Total > 0 && len(failures) == run.Total:
		run.Outcome = OutcomeFailed
	case len(failures) > 0:
		run.Outcome = OutcomePartial
	default:
		run.Outcome = OutcomeCompleted
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.running = nil
	s.state.LastRun, s.state.Failures = &run, failures
	if run.Done == 0 {
		// Without a result the next check would start a scan again at once.
		s.retryAt = finished.Add(retryDelay)
	}
	if run.Trigger == TriggerSchedule && run.Outcome != OutcomeFailed && run.Outcome != OutcomeInterrupted {
		s.state.LastScheduled = run.StartedAt
	}
	s.saveLocked()
	s.log.Infof("maintenance scan (%s) ended: %s, %d of %d databases in %s",
		run.Trigger, run.Outcome, run.Done, run.Total, finished.Sub(run.StartedAt).Round(time.Millisecond))
}

// planEstimates reads the query history. Without it the scan goes on.
func (s *Service) planEstimates(ctx context.Context) map[string][]gp.PlanEstimate {
	if s.history == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, historyTimeout)
	defer cancel()
	estimates, err := s.history.PlanEstimates(ctx, s.now().AddDate(0, 0, -estimateDays))
	if err != nil {
		s.log.Warnf("maintenance scan without the row estimates of the query history: %v", err)
	}
	return estimates
}

// keepDatabases forgets dropped databases and returns the others, the one with
// the oldest result first. A window that is too short so reaches all in turn.
func (s *Service) keepDatabases(names []string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	scanned := make(map[string]time.Time)
	kept := make([]*gp.DatabaseScan, 0, len(names))
	for _, scan := range s.state.Databases {
		if slices.Contains(names, scan.Database) {
			kept = append(kept, scan)
			scanned[scan.Database] = scan.ScannedAt
		}
	}
	s.state.Databases = kept
	names = slices.Clone(names)
	slices.SortStableFunc(names, func(a, b string) int { return scanned[a].Compare(scanned[b]) })
	return names
}

func (s *Service) showProgress(run Run) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running = &run
}

func (s *Service) database(name string) *gp.DatabaseScan {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, scan := range s.state.Databases {
		if scan.Database == name {
			return scan
		}
	}
	return nil
}

func (s *Service) keepResult(ctx context.Context, result *gp.DatabaseScan) {
	if s.history != nil {
		// The result of a scan that used up its time is still worth keeping.
		storeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), historyTimeout)
		if err := s.history.StoreTableSizes(storeCtx, result); err != nil {
			s.log.Warnf("cannot save the table sizes of database %s: %v", result.Database, err)
			result.Warnings = append(result.Warnings, "The table sizes were not saved to ClickHouse, so this day is missing in the growth.")
		}
		cancel()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.Databases = slices.DeleteFunc(slices.Clone(s.state.Databases),
		func(scan *gp.DatabaseScan) bool { return scan.Database == result.Database })
	if result.Activity.Overflow {
		for i, scan := range s.state.Databases {
			lost := *scan
			lost.Activity.RecordsLost = true
			s.state.Databases[i] = &lost
		}
	}
	s.state.Databases = append(s.state.Databases, result)
	slices.SortFunc(s.state.Databases, func(a, b *gp.DatabaseScan) int { return cmp.Compare(a.Database, b.Database) })
	s.saveLocked()
}

func (s *Service) saveLocked() {
	if err := s.state.save(s.cfg.StateFile); err != nil {
		s.log.Errorf("cannot save the state of the maintenance scan: %v", err)
	}
}

func (s *Service) scheduleLocked() Schedule {
	if s.state.Schedule != nil {
		return *s.state.Schedule
	}
	return Schedule{Enabled: s.cfg.ScanEnabled, Start: s.cfg.ScanStart, End: s.cfg.ScanEnd}
}

// SetSchedule saves a new schedule. version is the one the change is based on.
// It returns the schedule before the change.
func (s *Service) SetSchedule(schedule Schedule, version int) (Schedule, error) {
	if err := schedule.validate(); err != nil {
		return Schedule{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.scheduleLocked()
	if s.cfg.StateFile == "" {
		return old, ErrNoStateFile
	}
	if version != s.state.ScheduleVersion {
		return old, ErrConflict
	}
	changed := s.state
	changed.Schedule = &schedule
	changed.ScheduleVersion++
	if err := changed.save(s.cfg.StateFile); err != nil {
		return old, fmt.Errorf("save the schedule: %w", err)
	}
	s.state = changed
	return old, nil
}

// Status describes the schedule and the runs.
type Status struct {
	Schedule Schedule `json:"schedule"`
	// FromConfig is true until the schedule is changed in the UI.
	FromConfig bool `json:"fromConfig"`
	Version    int  `json:"version"`
	// Editable is false without a state file.
	Editable bool `json:"editable"`
	// TimeZone is the zone of Start and End.
	TimeZone string     `json:"timeZone"`
	NextRun  *time.Time `json:"nextRun"`
	Running  *Run       `json:"running"`
	LastRun  *Run       `json:"lastRun"`
}

// Status returns the current schedule and the last run.
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	zone, offset := now.Zone()
	status := Status{
		Schedule:   s.scheduleLocked(),
		FromConfig: s.state.Schedule == nil,
		Version:    s.state.ScheduleVersion,
		Editable:   s.cfg.StateFile != "",
		TimeZone:   fmt.Sprintf("%s, UTC%+03d:%02d", zone, offset/3600, max(offset, -offset)%3600/60),
		Running:    s.running,
		LastRun:    s.state.LastRun,
	}
	if status.Schedule.Enabled {
		start, end, err := status.Schedule.window(now)
		if err == nil && !start.After(s.state.LastScheduled) {
			start, _, err = status.Schedule.window(end)
		}
		if err == nil {
			if start.Before(now) {
				start = now
			}
			status.NextRun = &start
		}
	}
	return status
}

// Databases returns the last result of each database, sorted by name, and the
// databases that failed in the last run. The results must not be changed.
func (s *Service) Databases() ([]*gp.DatabaseScan, []gp.DatabaseError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.state.Databases), slices.Clone(s.state.Failures)
}

// Recommendations returns the recommendations of all databases, most urgent
// first. ok is false when there is no result yet.
func (s *Service) Recommendations() (items []gp.Recommendation, ok bool) {
	databases, _ := s.Databases()
	items = make([]gp.Recommendation, 0)
	for _, scan := range databases {
		items = append(items, scan.Recommendations...)
	}
	gp.SortRecommendations(items)
	return items, len(databases) > 0
}
