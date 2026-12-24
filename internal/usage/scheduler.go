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

package usage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/alerts"
)

const (
	maxDefinitions = 100
	keptRuns       = 10
	tickInterval   = 30 * time.Second

	// catchUp is how old a missed run can be. The latest one is always sent.
	catchUp = 7 * 24 * time.Hour
	// giveUpAfter ends the attempts to send a run.
	giveUpAfter = 24 * time.Hour
)

var retryDelays = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour}

var (
	ErrNotFound = errors.New("the report does not exist")
	ErrConflict = errors.New("the report was changed by someone else")
	ErrBusy     = errors.New("the report is being sent")
)

// States of a run.
const (
	RunPending = "pending" // waits for its next attempt
	RunSending = "sending"
	RunSent    = "sent"
	RunPartial = "partial" // some recipients were refused
	RunFailed  = "failed"
	// RunUnknown means that the mail server may have the message: the answer
	// was lost, or Command Center stopped. It is not sent again.
	RunUnknown = "unknown"
)

// Run is one sending of a report.
type Run struct {
	// Day is the planned day in the time zone of the report; empty for a
	// manual run.
	Day        string     `json:"day,omitempty"`
	From       time.Time  `json:"from"`
	To         time.Time  `json:"to"`
	Status     string     `json:"status"`
	Attempts   int        `json:"attempts"`
	QueuedAt   time.Time  `json:"queuedAt"`
	NextAt     *time.Time `json:"nextAt,omitempty"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	Error      string     `json:"error,omitempty"`
}

func (r *Run) open() bool { return r.Status == RunPending || r.Status == RunSending }

type savedReport struct {
	Definition Definition `json:"definition"`
	// LastDay is the last planned day that has a run or is skipped.
	LastDay string `json:"lastDay"`
	// Runs has the latest run first.
	Runs []Run `json:"runs"`
}

// wasSent reports whether a planned run may have delivered a period.
func (r *savedReport) wasSent(from, to time.Time) bool {
	return slices.ContainsFunc(r.Runs, func(run Run) bool {
		return run.Day != "" && run.Status != RunPending && run.Status != RunFailed && run.From.Equal(from) && run.To.Equal(to)
	})
}

type savedState struct {
	Version int            `json:"version"`
	Reports []*savedReport `json:"reports"`
}

// ReportView is a definition with its runs, for the UI.
type ReportView struct {
	Definition
	NextAt *time.Time `json:"nextAt"`
	Runs   []Run      `json:"runs"`
	// Problem says why the next run cannot be sent.
	Problem string `json:"problem,omitempty"`
}

type source interface {
	Report(ctx context.Context, p Params) (*Report, error)
	Settle() time.Duration
}

type mailer interface {
	ReportChannels() []alerts.ReportChannel
	SendReport(ctx context.Context, channel string, report alerts.ReportMail) error
}

// Scheduler sends the reports that admins define in the UI. Its state file says
// what was sent, so a restart sends nothing twice.
type Scheduler struct {
	logger    *zap.SugaredLogger
	clusterID string
	path      string
	source    source
	mailer    mailer
	audit     func(target, outcome string)
	now       func() time.Time

	mu      sync.Mutex
	reports []*savedReport
	// busy has the ids of the reports that are computed or sent right now.
	busy map[string]bool
}

// NewScheduler reads the state file. audit records each scheduled sending.
func NewScheduler(logger *zap.SugaredLogger, clusterID, path string, source source, mailer mailer, audit func(target, outcome string)) (*Scheduler, error) {
	s := &Scheduler{logger: logger, clusterID: clusterID, path: path, source: source, mailer: mailer, audit: audit, now: time.Now, busy: make(map[string]bool)}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read usage report state: %w", err)
	}
	var state savedState
	if err = json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("read usage report state: %w", err)
	}
	if state.Version != 1 {
		return nil, fmt.Errorf("read usage report state: unknown version %d", state.Version)
	}
	for _, report := range state.Reports {
		if report == nil {
			return nil, errors.New("read usage report state: empty report")
		}
		if err = report.Definition.normalize(); err != nil {
			return nil, fmt.Errorf("read usage report state: report %q: %w", report.Definition.Name, err)
		}
		if _, err = parseDay(report.LastDay); err != nil {
			return nil, fmt.Errorf("read usage report state: report %q: %w", report.Definition.Name, err)
		}
		for i := range report.Runs {
			if run := &report.Runs[i]; run.Status == RunSending {
				run.finish(RunUnknown, "Command Center stopped while it sent the mail", s.now())
			}
		}
	}
	s.reports = state.Reports
	return s, nil
}

func (r *Run) finish(status, text string, now time.Time) {
	r.Status, r.Error, r.NextAt, r.FinishedAt = status, text, nil, &now
}

func (s *Scheduler) saveLocked() error {
	data, err := json.MarshalIndent(savedState{Version: 1, Reports: s.reports}, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err = os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".usage-reports-*.tmp") // mode 0600
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(append(data, '\n'))
	if err == nil {
		// The file must be on disk before a mail goes out.
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}

func (s *Scheduler) findLocked(id string) *savedReport {
	for _, report := range s.reports {
		if report.Definition.ID == id {
			return report
		}
	}
	return nil
}

// Channels returns the channels and recipients that a report can use.
func (s *Scheduler) Channels() []alerts.ReportChannel { return s.mailer.ReportChannels() }

// checkRecipients returns why a report cannot be sent with the configuration.
func (s *Scheduler) checkRecipients(d *Definition) error {
	for _, channel := range s.mailer.ReportChannels() {
		if channel.Name != d.Channel {
			continue
		}
		for _, address := range d.Recipients {
			if !slices.ContainsFunc(channel.Recipients, func(allowed string) bool { return strings.EqualFold(allowed, address) }) {
				return fmt.Errorf("%w: the configuration of the channel does not allow a recipient", ErrInvalid)
			}
		}
		return nil
	}
	return fmt.Errorf("%w: the email channel does not exist", ErrInvalid)
}

// List returns all reports by name.
func (s *Scheduler) List() []ReportView {
	s.mu.Lock()
	defer s.mu.Unlock()
	views := make([]ReportView, 0, len(s.reports))
	for _, report := range s.reports {
		view := ReportView{Definition: report.Definition, Runs: slices.Clone(report.Runs)}
		if last, err := parseDay(report.LastDay); err == nil && view.Enabled {
			next := view.dueAt(view.nextDay(last), s.source.Settle()).UTC()
			view.NextAt = &next
		}
		if err := s.checkRecipients(&view.Definition); err != nil {
			view.Problem = strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ")
		}
		views = append(views, view)
	}
	slices.SortFunc(views, func(a, b ReportView) int { return strings.Compare(a.Name, b.Name) })
	return views
}

// Save creates a report, or changes the one with the id and version of d. It
// returns the report before and after the change; before is nil for a new one.
func (s *Scheduler) Save(d Definition) (before, after *Definition, err error) {
	if err = d.normalize(); err != nil {
		return nil, nil, err
	}
	if err = s.checkRecipients(&d); err != nil {
		return nil, nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A new schedule starts with the next planned time.
	started := dayOf(s.now().In(d.location()))
	if s.now().Before(d.dueAt(started, s.source.Settle())) {
		started = started.AddDate(0, 0, -1)
	}
	if d.ID == "" {
		if len(s.reports) >= maxDefinitions {
			return nil, nil, fmt.Errorf("%w: there are already %d reports", ErrInvalid, maxDefinitions)
		}
		d.ID, d.Version = newID(), 1
		s.reports = append(s.reports, &savedReport{Definition: d, LastDay: started.Format(time.DateOnly), Runs: []Run{}})
		if err = s.saveLocked(); err != nil {
			s.reports = s.reports[:len(s.reports)-1]
			return nil, nil, fmt.Errorf("save the report: %w", err)
		}
		return nil, &d, nil
	}
	report := s.findLocked(d.ID)
	if report == nil {
		return nil, nil, ErrNotFound
	}
	if report.Definition.Version != d.Version {
		return nil, nil, ErrConflict
	}
	old := *report
	d.Version++
	report.Definition = d
	if !d.sameSchedule(&old.Definition) {
		// A later time on the same day must not send the period again.
		if next := d.nextDay(started); report.wasSent(d.period(next)) {
			started = next
		}
		report.LastDay = started.Format(time.DateOnly)
		report.Runs = slices.DeleteFunc(slices.Clone(report.Runs), func(run Run) bool { return run.Status == RunPending })
	}
	if err = s.saveLocked(); err != nil {
		*report = old
		return nil, nil, fmt.Errorf("save the report: %w", err)
	}
	return &old.Definition, &d, nil
}

// Delete removes a report and returns it.
func (s *Scheduler) Delete(id string, version int) (*Definition, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	report := s.findLocked(id)
	if report == nil {
		return nil, ErrNotFound
	}
	if report.Definition.Version != version {
		return nil, ErrConflict
	}
	old := s.reports
	s.reports = slices.DeleteFunc(slices.Clone(old), func(r *savedReport) bool { return r == report })
	if err := s.saveLocked(); err != nil {
		s.reports = old
		return nil, fmt.Errorf("save the reports: %w", err)
	}
	return &report.Definition, nil
}

func newID() string {
	var id [8]byte
	_, _ = rand.Read(id[:]) // never fails
	return hex.EncodeToString(id[:])
}

// Preview renders the mail for the latest finished period, without sending it.
func (s *Scheduler) Preview(ctx context.Context, d Definition) (*alerts.ReportMail, error) {
	if err := d.normalize(); err != nil {
		return nil, err
	}
	from, to := d.period(dayOf(s.now().In(d.location())))
	return s.render(ctx, &d, from, to)
}

func (s *Scheduler) render(ctx context.Context, d *Definition, from, to time.Time) (*alerts.ReportMail, error) {
	report, err := s.source.Report(ctx, Params{From: from, To: to, Location: d.location(), GroupBy: d.GroupBy})
	if err != nil {
		return nil, err
	}
	mail, err := report.mail(d, s.clusterID)
	return &mail, err
}

// SendNow sends the report for its latest finished period and waits for the
// result. It does not change the schedule.
func (s *Scheduler) SendNow(ctx context.Context, id string) (Run, *Definition, error) {
	s.mu.Lock()
	report := s.findLocked(id)
	if report == nil {
		s.mu.Unlock()
		return Run{}, nil, ErrNotFound
	}
	if s.busy[id] {
		s.mu.Unlock()
		return Run{}, nil, ErrBusy
	}
	s.busy[id] = true
	defer s.release(id)
	d := report.Definition
	run := &Run{Status: RunPending, QueuedAt: s.now()}
	run.From, run.To = d.period(dayOf(s.now().In(d.location())))
	s.mu.Unlock()

	err := s.attempt(ctx, id, d, run, newID())
	return *run, &d, err
}

func (s *Scheduler) release(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.busy, id)
}

// Run sends the planned reports until ctx ends.
func (s *Scheduler) Run(ctx context.Context) {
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

func (s *Scheduler) tick(ctx context.Context) {
	s.plan()
	for ctx.Err() == nil {
		id, d, run := s.nextDue()
		if run == nil {
			return
		}
		// Each attempt of one run has the same message id.
		sum := sha256.Sum256([]byte(s.clusterID + "\n" + id + "\n" + run.Day))
		_ = s.attempt(ctx, id, d, run, hex.EncodeToString(sum[:16]))
		s.release(id)
		if run.Status != RunPending {
			s.audit(fmt.Sprintf("report=%q id=%s period=%s recipients=%s status=%s", d.Name, id,
				formatPeriod(run.From, run.To, d.location()), strings.Join(d.Recipients, ","), run.Status), run.Status)
		}
	}
}

// plan adds a run for each planned day that is due since the last one.
func (s *Scheduler) plan() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now, settle, changed := s.now(), s.source.Settle(), false
	for _, report := range s.reports {
		d := &report.Definition
		last, err := parseDay(report.LastDay)
		latest := d.latestDay(now, settle)
		if err != nil || !d.Enabled || !latest.After(last) {
			continue
		}
		day := last.AddDate(0, 0, 1)
		if oldest := dayOf(now.Add(-catchUp)); day.Before(oldest) {
			day = oldest
		}
		if day.After(latest) {
			day = latest
		}
		for ; !day.After(latest); day = day.AddDate(0, 0, 1) {
			if !d.runsOn(day) {
				continue
			}
			run := Run{Day: day.Format(time.DateOnly), Status: RunPending, QueuedAt: now, NextAt: &now}
			run.From, run.To = d.period(day)
			report.Runs = trimRuns(slices.Insert(report.Runs, 0, run))
		}
		report.LastDay = latest.Format(time.DateOnly)
		changed = true
	}
	if !changed {
		return
	}
	// Without the file the same runs are planned again after a restart; a
	// mail only goes out after the file is written.
	if err := s.saveLocked(); err != nil {
		s.logger.Errorf("usage reports: could not write the state file: %v", err)
	}
}

// trimRuns keeps all open runs and the latest finished ones, planned and manual
// ones apart: wasSent needs the planned ones.
func trimRuns(runs []Run) []Run {
	planned, manual := 0, 0
	return slices.DeleteFunc(runs, func(run Run) bool {
		if run.open() {
			return false
		}
		finished := &manual
		if run.Day != "" {
			finished = &planned
		}
		*finished++
		return *finished > keptRuns
	})
}

// nextDue returns a copy of the oldest planned run that is due. The report is
// busy until release.
func (s *Scheduler) nextDue() (string, Definition, *Run) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for _, report := range s.reports {
		if s.busy[report.Definition.ID] {
			continue
		}
		for i := len(report.Runs) - 1; i >= 0; i-- {
			run := report.Runs[i]
			if run.Status == RunPending && !run.NextAt.After(now) {
				s.busy[report.Definition.ID] = true
				return report.Definition.ID, report.Definition, &run
			}
		}
	}
	return "", Definition{}, nil
}

// record puts the run into the state file. Runs are found by their day, manual
// ones by the time they were queued. A mail made from an old version of the
// definition must not go out: its recipients may have been removed.
func (s *Scheduler) record(id string, version int, run *Run) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	report := s.findLocked(id)
	if report == nil {
		return ErrNotFound
	}
	if run.Status == RunSending && report.Definition.Version != version {
		return ErrConflict
	}
	old := report.Runs
	report.Runs = slices.Clone(old)
	at := slices.IndexFunc(report.Runs, func(r Run) bool { return r.Day == run.Day && r.QueuedAt.Equal(run.QueuedAt) })
	switch {
	case at >= 0:
		report.Runs[at] = *run
	case run.Day != "":
		// The schedule was changed meanwhile, which drops waiting runs.
		report.Runs = old
		return nil
	default:
		report.Runs = slices.Insert(report.Runs, 0, *run)
	}
	report.Runs = trimRuns(report.Runs)
	if err := s.saveLocked(); err != nil {
		if run.Status == RunSending {
			report.Runs = old
		}
		return fmt.Errorf("write the state file: %w", err)
	}
	return nil
}

// attempt tries once to send run and updates it. The state file says "sending"
// before the mail goes out, so a crash can lose the result but not cause a
// second mail.
func (s *Scheduler) attempt(ctx context.Context, id string, d Definition, run *Run, messageID string) error {
	planned := run.Day != ""
	run.Attempts++
	fail := func(err error, text string, permanent bool) error {
		delay := retryDelays[min(run.Attempts, len(retryDelays))-1]
		now := s.now()
		if !planned || permanent || now.Add(delay).After(run.QueuedAt.Add(giveUpAfter)) {
			run.finish(RunFailed, text, now)
		} else {
			next := now.Add(delay)
			run.Status, run.Error, run.NextAt = RunPending, text, &next
		}
		s.logger.Warnf("usage reports: report %s not sent: %v", id, err)
		if recordErr := s.record(id, d.Version, run); recordErr != nil && !errors.Is(recordErr, ErrNotFound) {
			s.logger.Errorf("usage reports: %v", recordErr)
		}
		return err
	}
	if err := s.checkRecipients(&d); err != nil {
		return fail(err, strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": "), true)
	}
	mail, err := s.render(ctx, &d, run.From, run.To)
	if err != nil {
		return fail(err, "could not compute the report, see the server log", false)
	}
	mail.ID = messageID
	run.Status, run.NextAt, run.Error = RunSending, nil, ""
	if err = s.record(id, d.Version, run); err != nil {
		if errors.Is(err, ErrConflict) {
			// A planned run is still waiting and starts again with the change.
			run.Status = RunPending
			return err
		}
		if errors.Is(err, ErrNotFound) {
			run.finish(RunFailed, "the report was deleted", s.now())
			return err
		}
		return fail(err, "could not write the state file", false)
	}
	err = s.mailer.SendReport(ctx, d.Channel, *mail)
	var failure *alerts.DeliveryError
	switch {
	case err == nil:
		run.finish(RunSent, "", s.now())
	case errors.As(err, &failure) && failure.Delivered:
		run.finish(RunPartial, failure.Error(), s.now())
		err = nil
	case failure != nil && failure.Uncertain:
		run.finish(RunUnknown, failure.Error(), s.now())
	default:
		return fail(err, err.Error(), failure == nil || failure.Permanent)
	}
	if recordErr := s.record(id, d.Version, run); recordErr != nil {
		s.logger.Errorf("usage reports: %v", recordErr)
	}
	return err
}
