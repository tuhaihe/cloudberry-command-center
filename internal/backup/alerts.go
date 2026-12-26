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
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/apache/cloudberry-command-center/internal/alerts"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/operations"
)

// failureAge is how long a failure outside a schedule is worth an alert.
const failureAge = 7 * 24 * time.Hour

// AlertSamples returns the state of each schedule and of each database.
func (s *Service) AlertSamples(ctx context.Context) ([]alerts.BackupSample, error) {
	f, err := s.clusterFacts(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	schedules := slices.Clone(s.schedules)
	s.mu.Unlock()
	var samples []alerts.BackupSample
	planned := map[string]time.Time{} // the oldest schedule of each database
	for _, r := range schedules {
		if !r.Schedule.Enabled {
			continue
		}
		samples = append(samples, scheduleSample(r))
		database := r.Schedule.Options.Database
		if at, ok := planned[database]; !ok || r.Created.Before(at) {
			planned[database] = r.Created
		}
	}
	failures := s.failures(f.history)
	for _, database := range f.cluster.Databases {
		sample := alerts.BackupSample{Database: database, Since: lastBackup(f.history, database)}
		if at, ok := planned[database]; ok && sample.Since == nil {
			sample.Since, sample.Never = &at, true
		}
		if failure, ok := failures[database]; ok && s.now().Sub(failure.at) < failureAge {
			sample.Failed = failure.text
		}
		if sample.Since != nil || sample.Failed != "" {
			samples = append(samples, sample)
		}
	}
	return samples, nil
}

func scheduleSample(r *saved) alerts.BackupSample {
	sample := alerts.BackupSample{ScheduleID: r.Schedule.ID, Schedule: r.Schedule.Name, Database: r.Schedule.Options.Database}
	for _, run := range r.Runs {
		text := fmt.Sprintf("planned for %s: %s", run.Planned.In(r.Schedule.location()).Format("2006-01-02 15:04 MST"), run.Message)
		switch run.State {
		case RunWaiting, RunStarting, string(operations.StateRunning):
			continue // the one before counts until it ends
		case string(operations.StateFailed), string(operations.StateInterrupted):
			sample.Failed = text
		case RunMissed:
			sample.Missed = text
		}
		break
	}
	return sample
}

// lastBackup returns the time of the latest backup that has rows. Once there is
// one of the whole database, smaller ones do not count, also after it was
// deleted.
func lastBackup(history []gp.BackupRecord, database string) *time.Time {
	var whole, part, deleted *time.Time
	for i := range history {
		r := &history[i]
		if r.Database != database || !strings.EqualFold(r.Status, "Success") || r.BackupTime == nil || r.BackupType == "metadata-only" {
			continue
		}
		last := &whole
		switch filtered := r.Filtered() || r.BackupType == "data-only"; {
		case filtered && !r.Usable():
			continue
		case filtered:
			last = &part
		case !r.Usable():
			last = &deleted
		}
		if *last == nil || r.BackupTime.After(**last) {
			*last = r.BackupTime
		}
	}
	if whole != nil {
		return whole
	}
	if deleted != nil {
		return deleted
	}
	return part
}

type failure struct {
	at   time.Time
	text string
}

// failures returns the latest failure of each database outside a schedule,
// unless a later backup succeeded. gpbackup does not record a backup that fails
// early, so the operations count too.
func (s *Service) failures(history []gp.BackupRecord) map[string]failure {
	skip := map[string]bool{} // backups whose operation says more
	latest := map[string]failure{}
	add := func(database string, at time.Time, text string) {
		if at.After(latest[database].at) {
			latest[database] = failure{at: at, text: text}
		}
	}
	for _, op := range s.runner.List() {
		if op.Kind != KindBackup {
			continue
		}
		if timestamp, _ := s.timestampOf(op); timestamp != "" {
			skip[timestamp] = true
		}
		p := paramsOf(op)
		if p.Schedule == "" && (op.State == operations.StateFailed || op.State == operations.StateInterrupted) {
			add(p.Database, op.Started, fmt.Sprintf("started %s: %s", op.Started.Local().Format("2006-01-02 15:04 MST"), op.Message))
		}
	}
	for i := range history {
		r := &history[i]
		if r.BackupTime == nil {
			continue
		}
		switch {
		case strings.EqualFold(r.Status, "Success"):
			add(r.Database, *r.BackupTime, "")
		case strings.EqualFold(r.Status, "Failure") && !skip[r.Timestamp]:
			add(r.Database, *r.BackupTime, fmt.Sprintf("backup %s failed", r.Timestamp))
		}
	}
	return latest
}
