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

package backup

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/operations"
	"github.com/apache/cloudberry-command-center/internal/utils"
)

const (
	maxSchedules = 100
	keptRuns     = 20
	keptMade     = 5000
	tickInterval = 15 * time.Second
	stateVersion = 1
)

// ErrConflict means that somebody else changed the schedule.
var ErrConflict = errors.New("the schedule was changed by someone else")

// States of a run besides those of an operation.
const (
	RunWaiting  = "waiting" // another operation holds the lock
	RunStarting = "starting"
	RunMissed   = "missed"
)

// Run is one planned time of a schedule.
type Run struct {
	Planned     time.Time  `json:"planned"`
	State       string     `json:"state"`
	Message     string     `json:"message"`
	OperationID string     `json:"operationId,omitempty"`
	Timestamp   string     `json:"timestamp,omitempty"`
	Started     *time.Time `json:"started"`
	Finished    *time.Time `json:"finished"`
}

// saved is a schedule in the state file.
type saved struct {
	Schedule Schedule  `json:"schedule"`
	Created  time.Time `json:"created"`
	// LastPlanned is the last planned time that is dealt with.
	LastPlanned time.Time `json:"lastPlanned"`
	// Runs has the latest one first.
	Runs []Run `json:"runs"`
	// Made has the backups of this schedule. Retention deletes no others.
	Made []string `json:"made"`
	// CleanupDue is set until old backups were looked for.
	CleanupDue bool `json:"cleanupDue"`
}

func (r *saved) clone() *saved {
	c := *r
	c.Runs, c.Made = slices.Clone(r.Runs), slices.Clone(r.Made)
	return &c
}

// run returns the run of a planned time, a new one if there is none.
func (r *saved) run(planned time.Time) *Run {
	i := slices.IndexFunc(r.Runs, func(run Run) bool { return run.Planned.Equal(planned) })
	if i < 0 {
		r.Runs = slices.Insert(r.Runs, 0, Run{Planned: planned.UTC()})
		r.Runs = r.Runs[:min(len(r.Runs), keptRuns)]
		i = 0
	}
	return &r.Runs[i]
}

type savedState struct {
	Version   int      `json:"version"`
	Schedules []*saved `json:"schedules"`
}

func loadSchedules(path string) ([]*saved, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var state savedState
	if err = json.Unmarshal(data, &state); err != nil {
		return nil, err
	}
	if state.Version != stateVersion {
		return nil, fmt.Errorf("unknown version %d", state.Version)
	}
	for _, r := range state.Schedules {
		if r == nil {
			return nil, errors.New("empty schedule")
		}
		if err = r.Schedule.normalize(); err != nil {
			return nil, fmt.Errorf("schedule %q: %w", r.Schedule.Name, err)
		}
	}
	return state.Schedules, nil
}

// replaceLocked saves the schedules before it uses them.
func (s *Service) replaceLocked(schedules []*saved) error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	if err := utils.WriteJSONFile(s.path, savedState{Version: stateVersion, Schedules: schedules}); err != nil {
		return err
	}
	s.schedules = schedules
	return nil
}

func (s *Service) indexLocked(id string) int {
	return slices.IndexFunc(s.schedules, func(r *saved) bool { return r.Schedule.ID == id })
}

// change edits a copy of a schedule and saves it. It reports false when the
// schedule is gone.
func (s *Service) change(id string, edit func(r *saved)) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.indexLocked(id)
	if i < 0 {
		return false, nil
	}
	schedules := slices.Clone(s.schedules)
	schedules[i] = schedules[i].clone()
	edit(schedules[i])
	return true, s.replaceLocked(schedules)
}

func (s *Service) schedule(id string) *saved {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := s.indexLocked(id); i >= 0 {
		return s.schedules[i].clone()
	}
	return nil
}

// ScheduleView is a schedule with its runs.
type ScheduleView struct {
	Schedule
	NextAt *time.Time `json:"nextAt"`
	Runs   []Run      `json:"runs"`
}

// Schedules is the answer to the list of schedules.
type Schedules struct {
	// ReadOnly says why no schedule can be changed or run; empty if they can.
	ReadOnly  string         `json:"readOnly"`
	Schedules []ScheduleView `json:"schedules"`
}

func (s *Service) readOnly() error {
	switch {
	case !s.enabled:
		return operations.ErrDisabled
	case s.path == "":
		return operations.UnavailableError("cluster_operations.state_dir is not set, the schedules are kept there")
	case s.loadErr != nil:
		return operations.UnavailableError("the file of the schedules could not be read at the start, see the server log")
	}
	return nil
}

func (s *Service) Schedules() Schedules {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := Schedules{Schedules: []ScheduleView{}}
	if err := s.readOnly(); err != nil {
		result.ReadOnly = err.Error()
	}
	for _, r := range s.schedules {
		view := ScheduleView{Schedule: r.Schedule, Runs: append([]Run{}, r.Runs...)}
		if r.Schedule.Enabled && result.ReadOnly == "" {
			next := r.Schedule.next(s.now()).UTC()
			view.NextAt = &next
		}
		result.Schedules = append(result.Schedules, view)
	}
	slices.SortStableFunc(result.Schedules, func(a, b ScheduleView) int {
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return result
}

// Save adds a schedule, or changes the one with the id and version of schedule.
// It returns the schedule before and after; before is nil for a new one.
func (s *Service) Save(schedule Schedule, user string) (before, after *Schedule, err error) {
	if err = schedule.normalize(); err != nil {
		return nil, nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = s.readOnly(); err != nil {
		return nil, nil, err
	}
	now := s.now().UTC()
	schedule.UpdatedBy, schedule.UpdatedAt = user, &now
	schedules := slices.Clone(s.schedules)
	if schedule.ID == "" {
		if len(schedules) >= maxSchedules {
			return nil, nil, invalid("there are already %d schedules", maxSchedules)
		}
		var id [8]byte
		_, _ = rand.Read(id[:]) // never fails
		schedule.ID, schedule.Version = hex.EncodeToString(id[:]), 1
		schedules = append(schedules, &saved{Schedule: schedule, Created: now, LastPlanned: now, Runs: []Run{}, Made: []string{}})
		return nil, &schedule, s.replaceLocked(schedules)
	}
	i := s.indexLocked(schedule.ID)
	if i < 0 {
		return nil, nil, fmt.Errorf("schedule %q: %w", schedule.ID, ErrNotFound)
	}
	old := schedules[i]
	if old.Schedule.Version != schedule.Version {
		return nil, nil, ErrConflict
	}
	schedule.Version++
	changed := old.clone()
	changed.Schedule = schedule
	if !schedule.sameTimes(&old.Schedule) {
		// The new times count from now on.
		changed.LastPlanned = now
		changed.Runs = slices.DeleteFunc(changed.Runs, func(run Run) bool { return run.State == RunWaiting })
	}
	schedules[i] = changed
	return &old.Schedule, &schedule, s.replaceLocked(schedules)
}

// Delete removes a schedule. Its backups stay.
func (s *Service) Delete(id string, version int) (*Schedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.readOnly(); err != nil {
		return nil, err
	}
	i := s.indexLocked(id)
	if i < 0 {
		return nil, fmt.Errorf("schedule %q: %w", id, ErrNotFound)
	}
	old := s.schedules[i]
	if old.Schedule.Version != version {
		return nil, ErrConflict
	}
	return &old.Schedule, s.replaceLocked(slices.Delete(slices.Clone(s.schedules), i, i+1))
}

// planned returns what a schedule would run at a time.
func (s *Service) planned(ctx context.Context, schedule *Schedule, made []string, at time.Time) (*plan, *Options, *facts, error) {
	f, err := s.facts(ctx, schedule.Options.Database, schedule.Options.PluginConfig)
	if err != nil {
		return nil, nil, nil, err
	}
	o := schedule.optionsAt(&f, made, at)
	// An incremental backup continues only what this schedule made, so that
	// retention sees whole chains.
	own := f
	own.history = slices.DeleteFunc(slices.Clone(f.history), func(r gp.BackupRecord) bool { return !slices.Contains(made, r.Timestamp) })
	p := planBackup(o, &own)
	p.installed(f.cluster)
	return p, o, &f, nil
}

// optionsAt makes an incremental backup a full one when there is none to
// continue, or when the last full one is old enough.
func (s *Schedule) optionsAt(f *facts, made []string, at time.Time) *Options {
	o := s.Options
	if o.Type != TypeIncremental {
		return &o
	}
	own := slices.DeleteFunc(slices.Clone(f.history), func(r gp.BackupRecord) bool { return !slices.Contains(made, r.Timestamp) })
	base := o.findBase(own, f.plugin, f.segments())
	if base != nil {
		full := base
		if len(base.Needs) > 0 {
			full = f.record(base.Needs[0])
		}
		// Whole days in the time zone of the schedule: a backup at 02:00 is
		// seven days old at 02:00, also if it started some seconds later.
		if full.BackupTime != nil && s.days(at)-s.days(*full.BackupTime) < s.FullEveryDays {
			return &o
		}
	}
	o.Type = TypeFull
	return &o
}

func (s *Schedule) days(t time.Time) int {
	year, month, day := t.In(s.location()).Date()
	return int(time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Unix() / (24 * 60 * 60))
}

// SchedulePreview is what a schedule would do.
type SchedulePreview struct {
	operations.Preview
	Next []time.Time `json:"next"`
	// Chains says what retention would do now with the backups so far.
	Chains []Chain `json:"chains"`
}

// PreviewSchedule works for a schedule that is not saved.
func (s *Service) PreviewSchedule(ctx context.Context, schedule Schedule) (*SchedulePreview, error) {
	if err := schedule.normalize(); err != nil {
		return nil, err
	}
	var made []string
	if r := s.schedule(schedule.ID); r != nil {
		made = r.Made
	}
	result := &SchedulePreview{Next: []time.Time{}, Chains: []Chain{}}
	for at := s.now(); len(result.Next) < 3; {
		at = schedule.next(at)
		result.Next = append(result.Next, at.UTC())
	}
	p, _, f, err := s.planned(ctx, &schedule, made, result.Next[0])
	if err != nil {
		return nil, err
	}
	result.Preview = p.preview()
	if schedule.Retention.Enabled {
		result.Chains = planRetention(schedule.Retention, made, f, schedule.Options.PluginConfig, s.now())
	}
	return result, nil
}

// CleanupPreview is what a cleanup of a schedule would delete.
type CleanupPreview struct {
	operations.Preview
	Chains []Chain `json:"chains"`
}

func (s *Service) planCleanup(ctx context.Context, id string) (*plan, *saved, []Chain, *facts, error) {
	r := s.schedule(id)
	if r == nil {
		return nil, nil, nil, nil, fmt.Errorf("schedule %q: %w", id, ErrNotFound)
	}
	f, err := s.facts(ctx, r.Schedule.Options.Database, r.Schedule.Options.PluginConfig)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	p := &plan{program: "gpbackman", confirm: r.Schedule.Name}
	if !r.Schedule.Retention.Enabled {
		p.block("Schedule %q keeps all backups.", r.Schedule.Name)
		return p, r, []Chain{}, &f, nil
	}
	chains := planRetention(r.Schedule.Retention, r.Made, &f, r.Schedule.Options.PluginConfig, s.now())
	deletes := deletedBackups(chains)
	if len(deletes) == 0 {
		p.block("There is nothing to delete.")
		return p, r, chains, &f, nil
	}
	p.change("%s of schedule %q deleted, with all files on all hosts.", plural(len(deletes), "backup"), r.Schedule.Name)
	p.warn("Deleted backups cannot be restored.")
	p.deletes = deletes
	p.args = deleteArgs(gp.BackupHistoryFile(f.cluster.DataDirectory), r.Schedule.Options.PluginConfig, chains)
	p.installed(f.cluster)
	return p, r, chains, &f, nil
}

func deletedBackups(chains []Chain) []string {
	var deletes []string
	for _, chain := range chains {
		if chain.Delete {
			deletes = append(append(deletes, chain.Full), chain.Incrementals...)
		}
	}
	return deletes
}

func (s *Service) PreviewCleanup(ctx context.Context, id string) (*CleanupPreview, error) {
	p, _, chains, _, err := s.planCleanup(ctx, id)
	if err != nil {
		return nil, err
	}
	return &CleanupPreview{Preview: p.preview(), Chains: chains}, nil
}

// CleanupSpec is for operations.Service.Start.
func (s *Service) CleanupSpec(ctx context.Context, id string, start Start) (operations.Spec, error) {
	p, r, chains, f, err := s.planCleanup(ctx, id)
	if err != nil {
		return operations.Spec{}, err
	}
	if err = p.preview().Check(start.Hash, start.Confirm); err != nil {
		return operations.Spec{}, err
	}
	return cleanupSpec(p, r, chains, f, start.Reason)
}

func cleanupSpec(p *plan, r *saved, chains []Chain, f *facts, reason string) (operations.Spec, error) {
	return p.spec("Delete old backups", r.Schedule.Options.Database, reason, params{
		Database: r.Schedule.Options.Database, DataDirectory: f.cluster.DataDirectory, Schedule: r.Schedule.ID, Deletes: deletedBackups(chains),
	})
}

// Run starts the planned backups until ctx ends.
func (s *Service) Run(ctx context.Context) {
	if s.readOnly() != nil {
		return
	}
	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()
	for {
		s.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Service) tick(ctx context.Context) {
	s.mu.Lock()
	ids := make([]string, len(s.schedules))
	for i, r := range s.schedules {
		ids[i] = r.Schedule.ID
	}
	s.mu.Unlock()
	for _, id := range ids {
		for _, step := range []func(context.Context, *saved) error{s.settle, s.startDue, s.startCleanup} {
			r := s.schedule(id)
			if r == nil || ctx.Err() != nil {
				break
			}
			if err := step(ctx, r); err != nil {
				s.log.Errorf("backup: schedule %q: %v", r.Schedule.Name, err)
			}
		}
	}
}

// settle takes over the results of operations that ended.
func (s *Service) settle(_ context.Context, r *saved) error {
	for i := range r.Runs {
		run := r.Runs[i]
		switch run.State {
		case RunStarting:
			// Command Center stopped just then. Did the operation start?
			op := s.startedBy(r.Schedule.ID, run.Planned)
			_, err := s.change(r.Schedule.ID, func(r *saved) {
				if op == nil {
					r.Runs = slices.DeleteFunc(r.Runs, func(other Run) bool { return other.Planned.Equal(run.Planned) })
					return
				}
				current := r.run(run.Planned)
				current.State, current.OperationID, current.Message = string(operations.StateRunning), op.ID, ""
				r.passed(run.Planned)
			})
			if err != nil {
				return err
			}
		case string(operations.StateRunning):
			op, err := s.runner.Get(run.OperationID)
			if err != nil {
				op.State, op.Message = operations.StateInterrupted, "The record of the operation is gone."
			} else if op.State == operations.StateRunning {
				continue
			}
			timestamp, _ := s.timestampOf(op)
			finished := s.now().UTC()
			if op.Finished != nil {
				finished = *op.Finished
			}
			if _, err = s.change(r.Schedule.ID, func(r *saved) {
				current := r.run(run.Planned)
				current.State, current.Message, current.Finished, current.Timestamp = string(op.State), op.Message, &finished, timestamp
				if timestamp != "" {
					r.Made = append(r.Made, timestamp)
					r.Made = r.Made[max(0, len(r.Made)-keptMade):]
				}
				if op.State == operations.StateSucceeded && r.Schedule.Retention.Enabled {
					r.CleanupDue = true
				}
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// passed notes that a planned time is dealt with. A change of the schedule in
// the meantime can have set a later one.
func (r *saved) passed(at time.Time) {
	if at.After(r.LastPlanned) {
		r.LastPlanned = at
	}
}

func (s *Service) startedBy(id string, planned time.Time) *operations.Operation {
	for _, op := range s.runner.List() {
		if p := paramsOf(op); op.Kind == KindBackup && p.Schedule == id && p.Planned != nil && p.Planned.Equal(planned) {
			return &op
		}
	}
	return nil
}

// startDue starts the latest planned backup. Older ones are missed.
func (s *Service) startDue(ctx context.Context, r *saved) error {
	if !r.Schedule.Enabled {
		return nil
	}
	now := s.now()
	var missed []time.Time
	due := time.Time{}
	for at := r.Schedule.next(r.LastPlanned); !at.IsZero() && !at.After(now); at = r.Schedule.next(at) {
		if !due.IsZero() {
			missed = append(missed, due)
		}
		due = at
	}
	if due.IsZero() {
		return nil
	}
	start := now.Sub(due) <= time.Duration(r.Schedule.LateMinutes)*time.Minute
	if !start {
		missed = append(missed, due)
	}
	if len(missed) > 0 {
		missed = missed[max(0, len(missed)-keptRuns):]
		version := r.Schedule.Version
		if _, err := s.change(r.Schedule.ID, func(r *saved) {
			if r.Schedule.Version != version {
				return
			}
			for _, at := range missed {
				run := r.run(at)
				why := "Command Center was not running, or cluster operations were off."
				if run.Message != "" {
					why = run.Message
				}
				run.State, run.Message = RunMissed, fmt.Sprintf("The backup did not start within %s. %s", plural(r.Schedule.LateMinutes, "minute"), why)
				r.passed(at)
			}
		}); err != nil {
			return err
		}
		s.log.Warnf("backup: schedule %q missed %s", r.Schedule.Name, plural(len(missed), "planned time"))
	}
	if !start {
		return nil
	}
	return s.startRun(ctx, r, due)
}

func (s *Service) startRun(ctx context.Context, r *saved, at time.Time) error {
	id := r.Schedule.ID
	// It is saved first, so that a restart just now does not start it twice.
	version, current := r.Schedule.Version, false
	_, err := s.change(id, func(r *saved) {
		// An admin may have paused or changed the schedule just now.
		if current = r.Schedule.Version == version; current {
			r.run(at).State = RunStarting
		}
	})
	if !current || err != nil {
		return err
	}
	planned := at.UTC()
	op, startErr := s.runner.Start(ctx, KindBackup, func(ctx context.Context) (operations.Spec, error) {
		p, o, f, planErr := s.planned(ctx, &r.Schedule, r.Made, at)
		if planErr != nil {
			return operations.Spec{}, planErr
		}
		if len(p.blockers) > 0 {
			return operations.Spec{}, operations.InvalidError(p.blockers[0])
		}
		return p.spec(backupTitle(o), o.Database, "schedule: "+r.Schedule.Name, params{
			Database: o.Database, DataDirectory: f.cluster.DataDirectory, Schedule: id, Planned: &planned,
		})
	})
	now := s.now().UTC()
	_, err = s.change(id, func(r *saved) {
		run := r.run(at)
		var busy operations.BusyError
		var unavailable operations.UnavailableError
		switch {
		case startErr == nil:
			run.State, run.Message, run.OperationID, run.Started = string(operations.StateRunning), "", op.ID, &op.Started
			r.passed(planned)
		case (errors.As(startErr, &busy) || errors.As(startErr, &unavailable) || ctx.Err() != nil) && r.Schedule.Version != version:
			r.Runs = slices.DeleteFunc(r.Runs, func(other Run) bool { return other.Planned.Equal(at) })
		case errors.As(startErr, &busy), errors.As(startErr, &unavailable), ctx.Err() != nil:
			run.State, run.Message = RunWaiting, startErr.Error()
		default:
			run.State, run.Message, run.Finished = string(operations.StateFailed), startErr.Error(), &now
			r.passed(planned)
		}
	})
	return err
}

var errNothing = errors.New("nothing to delete")

// startCleanup deletes old backups after a successful one. While the schedule
// is paused, it waits.
func (s *Service) startCleanup(ctx context.Context, r *saved) error {
	if !r.CleanupDue || !r.Schedule.Enabled {
		return nil
	}
	_, startErr := s.runner.Start(ctx, KindCleanup, func(ctx context.Context) (operations.Spec, error) {
		p, current, chains, f, err := s.planCleanup(ctx, r.Schedule.ID)
		if err != nil {
			return operations.Spec{}, err
		}
		if len(deletedBackups(chains)) == 0 {
			return operations.Spec{}, errNothing
		}
		if len(p.blockers) > 0 {
			return operations.Spec{}, operations.InvalidError(p.blockers[0])
		}
		return cleanupSpec(p, current, chains, f, "retention of schedule: "+current.Schedule.Name)
	})
	var busy operations.BusyError
	var unavailable operations.UnavailableError
	again := errors.As(startErr, &busy) || errors.As(startErr, &unavailable) || ctx.Err() != nil
	if !again {
		if _, err := s.change(r.Schedule.ID, func(r *saved) { r.CleanupDue = false }); err != nil {
			return err
		}
		if startErr != nil && !errors.Is(startErr, errNothing) {
			return fmt.Errorf("delete old backups: %w", startErr)
		}
	}
	return nil
}
