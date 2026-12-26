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
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/alerts"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/operations"
)

// fakeRunner keeps operations in memory and runs nothing.
type fakeRunner struct {
	busy    string
	ops     []operations.Operation
	specs   []operations.Spec
	logs    map[string]string
	started func()
}

func (r *fakeRunner) Start(ctx context.Context, kind string, build func(context.Context) (operations.Spec, error)) (operations.Operation, error) {
	if r.busy != "" {
		return operations.Operation{}, operations.BusyError(r.busy)
	}
	spec, err := build(ctx)
	if err != nil {
		return operations.Operation{}, err
	}
	op := operations.Operation{ID: string(rune('a' + len(r.ops))), Kind: kind, State: operations.StateRunning, Params: spec.Params, Started: time.Now()}
	r.ops, r.specs = append(r.ops, op), append(r.specs, spec)
	if r.started != nil {
		r.started()
	}
	return op, nil
}

func (r *fakeRunner) List() []operations.Operation { return r.ops }

func (r *fakeRunner) Get(id string) (operations.Operation, error) {
	for _, op := range r.ops {
		if op.ID == id {
			return op, nil
		}
	}
	return operations.Operation{}, operations.ErrNotFound
}

func (r *fakeRunner) Log(id string, _ int64) (operations.LogPart, error) {
	return operations.LogPart{Text: r.logs[id]}, nil
}

func (r *fakeRunner) end(i int, state operations.State, message, timestamp string) {
	now := time.Now()
	r.ops[i].State, r.ops[i].Message, r.ops[i].Finished = state, message, &now
	if timestamp != "" {
		r.logs[r.ops[i].ID] = "x\n20260101 gpbackup:-Backup Timestamp = " + timestamp + "\n"
	}
}

type world struct {
	*Service
	runner  *fakeRunner
	history []gp.BackupRecord
	clock   time.Time
	dir     string
}

func newWorld(t *testing.T) *world {
	w := &world{runner: &fakeRunner{logs: map[string]string{}}, dir: t.TempDir(), clock: time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)}
	w.restart(t)
	return w
}

// restart makes a new service from the files of the old one.
func (w *world) restart(t *testing.T) {
	bin := filepath.Join(w.dir, "bin")
	require.NoError(t, os.MkdirAll(bin, 0o755))
	for _, name := range []string{"gpbackup", "gprestore", "gpbackman"} {
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), nil, 0o755))
	}
	w.Service = newService(zap.NewNop().Sugar(), w.runner, filepath.Join(w.dir, "state"), true)
	w.now = func() time.Time { return w.clock }
	w.source = source{
		cluster: func(context.Context) (*gp.BackupCluster, error) {
			cluster := testCluster()
			cluster.BinDirectory = bin
			return cluster, nil
		},
		history: func(context.Context, string) (*gp.BackupHistoryReport, error) {
			return &gp.BackupHistoryReport{Backups: w.history}, nil
		},
		database: func(context.Context, string) (*gp.BackupDatabase, error) {
			return &gp.BackupDatabase{Schemas: []string{"app"}, Relations: []gp.BackupRelation{{Schema: "app", Name: "t"}}, SizeBytes: time.Now().UnixNano()}, nil
		},
	}
	require.NoError(t, w.loadErr)
}

func (w *world) save(t *testing.T, change ...func(*Schedule)) *Schedule {
	_, after, err := w.Save(testSchedule(append([]func(*Schedule){func(s *Schedule) { s.Timezone = "UTC" }}, change...)...), "admin")
	require.NoError(t, err)
	return after
}

func (w *world) at(t *testing.T, day, hour, minute int) []Run {
	w.clock = time.Date(2026, 1, day, hour, minute, 0, 0, time.UTC)
	w.tick(t.Context())
	return w.Schedules().Schedules[0].Runs
}

func TestScheduleRuns(t *testing.T) {
	w := newWorld(t)
	w.save(t)
	assert.Empty(t, w.at(t, 11, 2, 29))
	assert.Equal(t, "running", w.at(t, 11, 2, 30)[0].State)
	w.at(t, 11, 2, 31)
	require.Len(t, w.runner.ops, 1, "one start for one planned time")
	assert.Equal(t, "gpbackup", w.runner.specs[0].Steps[0].Program)

	w.runner.end(0, operations.StateSucceeded, "ok", "20260111023001")
	run := w.at(t, 11, 2, 40)[0]
	assert.Equal(t, "succeeded", run.State)
	assert.Equal(t, "20260111023001", run.Timestamp)
	assert.Equal(t, []string{"20260111023001"}, w.schedules[0].Made)

	info, err := os.Stat(w.path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestScheduleBusyThenMissed(t *testing.T) {
	w := newWorld(t)
	w.save(t)
	w.runner.busy = "a restore runs"
	assert.Equal(t, RunWaiting, w.at(t, 11, 2, 30)[0].State)
	assert.Equal(t, RunWaiting, w.at(t, 11, 3, 30)[0].State)
	run := w.at(t, 11, 3, 31)[0]
	assert.Equal(t, RunMissed, run.State)
	assert.Contains(t, run.Message, "a restore runs")

	w.runner.busy = ""
	assert.Len(t, w.at(t, 11, 4, 0), 1, "a missed backup does not start later")
	assert.Empty(t, w.runner.ops)
	assert.Equal(t, "running", w.at(t, 12, 2, 30)[0].State)
}

func TestScheduleAfterDowntime(t *testing.T) {
	w := newWorld(t)
	w.save(t)
	w.restart(t)
	runs := w.at(t, 13, 2, 45)
	require.Len(t, runs, 3)
	assert.Equal(t, []string{"running", RunMissed, RunMissed}, []string{runs[0].State, runs[1].State, runs[2].State})
	assert.Contains(t, runs[1].Message, "was not running")
}

func TestScheduleRestartWhileStarting(t *testing.T) {
	// The state on disk is what a crash right after, or right before, the start
	// of the operation leaves.
	for name, operationStarted := range map[string]bool{"after the start": true, "before the start": false} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.save(t)
			var state []byte
			w.runner.started = func() { state, _ = os.ReadFile(w.path) }
			w.at(t, 11, 2, 30)
			require.Contains(t, string(state), RunStarting)
			require.NoError(t, os.WriteFile(w.path, state, 0o600))
			if !operationStarted {
				w.runner.ops = nil
			}
			w.restart(t)
			assert.Equal(t, "running", w.at(t, 11, 2, 31)[0].State)
			w.at(t, 11, 2, 32)
			assert.Len(t, w.runner.ops, 1)
		})
	}
}

func TestScheduleRefusedBackupFails(t *testing.T) {
	w := newWorld(t)
	w.save(t, func(s *Schedule) { s.Options.Database = "gone" })
	run := w.at(t, 11, 2, 30)[0]
	assert.Equal(t, "failed", run.State)
	assert.Contains(t, run.Message, "does not exist")
	assert.Len(t, w.at(t, 11, 2, 31), 1)
	samples, err := w.AlertSamples(t.Context())
	require.NoError(t, err)
	assert.Contains(t, samples[0].Failed, "does not exist")
}

func TestScheduleChanges(t *testing.T) {
	w := newWorld(t)
	first := w.save(t)
	w.runner.busy = "busy"
	w.at(t, 11, 2, 30)

	changed := *first
	changed.Time = "02:00"
	before, after, err := w.Save(changed, "admin")
	require.NoError(t, err)
	assert.Equal(t, "02:30", before.Time)
	assert.Equal(t, 2, after.Version)
	assert.Empty(t, w.at(t, 11, 2, 31), "the new time is for the next day")

	_, _, err = w.Save(changed, "admin")
	assert.ErrorIs(t, err, ErrConflict)
	_, err = w.Delete(first.ID, 1)
	assert.ErrorIs(t, err, ErrConflict)

	paused := *after
	paused.Enabled = false
	_, after, err = w.Save(paused, "admin")
	require.NoError(t, err)
	assert.Empty(t, w.at(t, 20, 0, 0))
	assert.Nil(t, w.Schedules().Schedules[0].NextAt)
	after.Enabled = true
	_, after, err = w.Save(*after, "admin")
	require.NoError(t, err)
	assert.Empty(t, w.at(t, 20, 0, 1), "times during the pause are not missed")

	_, err = w.Delete(first.ID, after.Version)
	require.NoError(t, err)
	w.restart(t)
	assert.Empty(t, w.Schedules().Schedules)
}

func TestScheduleChangedWhileStarting(t *testing.T) {
	w := newWorld(t)
	first := w.save(t)
	w.clock = time.Date(2026, 1, 11, 2, 30, 0, 0, time.UTC)
	stale := w.schedule(first.ID)
	paused := *first
	paused.Enabled = false
	_, after, err := w.Save(paused, "admin")
	require.NoError(t, err)
	require.NoError(t, w.startDue(t.Context(), stale))
	assert.Empty(t, w.runner.ops, "paused just before the start")

	after.Enabled = true
	w.clock = time.Date(2026, 1, 11, 12, 0, 0, 0, time.UTC)
	_, after, err = w.Save(*after, "admin")
	require.NoError(t, err)
	w.runner.started = func() {
		w.clock = w.clock.Add(time.Hour)
		moved := *after
		moved.Time = "02:45"
		_, _, err = w.Save(moved, "admin")
	}
	w.at(t, 12, 2, 30)
	require.NoError(t, err)
	assert.Equal(t, time.Date(2026, 1, 12, 3, 30, 0, 0, time.UTC), w.schedules[0].LastPlanned, "the new time counts from the change on")
}

func TestDetailOfBrokenChain(t *testing.T) {
	const full, inc = "20260110000000", "20260111000000"
	w := newWorld(t)
	w.history = []gp.BackupRecord{record(full, func(r *gp.BackupRecord) { r.Deleted, r.DateDeleted = true, "20260112000000" }), record(inc, incremental(full))}
	detail, err := w.Detail(t.Context(), inc)
	require.NoError(t, err)
	assert.Contains(t, detail.Problems, "backup "+full+", which this one needs")
}

func TestSchedulesOff(t *testing.T) {
	w := newWorld(t)
	w.save(t)
	w.enabled = false
	_, _, err := w.Save(testSchedule(), "admin")
	assert.ErrorIs(t, err, operations.ErrDisabled)
	assert.NotEmpty(t, w.Schedules().ReadOnly)
	assert.Len(t, w.Schedules().Schedules, 1)
	_, err = w.PreviewSchedule(t.Context(), testSchedule())
	assert.NoError(t, err)

	require.NoError(t, os.WriteFile(w.path, []byte("{"), 0o600))
	broken := newService(zap.NewNop().Sugar(), w.runner, filepath.Dir(w.path), true)
	_, _, err = broken.Save(testSchedule(), "admin")
	assert.Error(t, err, "a broken file is not overwritten")
}

func TestScheduleIncremental(t *testing.T) {
	w := newWorld(t)
	w.save(t, func(s *Schedule) { s.Options.Type, s.FullEveryDays = TypeIncremental, 2 })
	stamps := []string{"20260111023001", "20260112023001", "20260113023001"}
	types := []string{}
	w.history = []gp.BackupRecord{record("20260110000000")} // not of this schedule
	for i, stamp := range stamps {
		w.at(t, 11+i, 2, 30)
		args := w.runner.specs[i].Steps[0].Args
		r := record(stamp)
		if args[2] == "--incremental" {
			types = append(types, "incremental from "+args[4])
			incremental(args[4])(&r)
		} else {
			types = append(types, "full")
		}
		w.history = append([]gp.BackupRecord{r}, w.history...)
		w.runner.end(i, operations.StateSucceeded, "", stamp)
		w.at(t, 11+i, 3, 0)
	}
	assert.Equal(t, []string{"full", "incremental from " + stamps[0], "full"}, types)
}

func TestScheduleRetention(t *testing.T) {
	w := newWorld(t)
	s := w.save(t, func(s *Schedule) { s.Retention = Retention{Enabled: true, KeepDays: 1, KeepFull: 1} })
	old, latest := "20260108023001", "20260111023001"
	w.history = []gp.BackupRecord{record(old), record("20260107000000")}
	w.schedules[0].Made = []string{old}
	w.at(t, 11, 2, 30)
	w.history = append(w.history, record(latest))
	w.runner.end(0, operations.StateSucceeded, "", latest)
	w.runner.busy = "another backup"
	w.at(t, 11, 2, 40)
	require.Len(t, w.runner.ops, 1)

	preview, err := w.PreviewCleanup(t.Context(), s.ID)
	require.NoError(t, err)
	assert.Equal(t, "nightly", preview.Confirm)
	_, err = w.CleanupSpec(t.Context(), s.ID, Start{Hash: preview.Hash})
	assert.Error(t, err, "the name must be typed")

	w.history = append(w.history, record("20260109023001", incremental(old)))
	w.schedules[0].Made = append(w.schedules[0].Made, "20260109023001")
	_, err = w.CleanupSpec(t.Context(), s.ID, Start{Hash: preview.Hash, Confirm: "nightly"})
	require.ErrorIs(t, err, operations.ErrChanged, "one more backup would go")

	w.runner.busy = ""
	s.Enabled = false
	_, s, err = w.Save(*s, "admin")
	require.NoError(t, err)
	w.at(t, 11, 2, 41)
	require.Len(t, w.runner.ops, 1, "a paused schedule deletes nothing")
	s.Enabled = true
	_, _, err = w.Save(*s, "admin")
	require.NoError(t, err)
	w.at(t, 11, 2, 41)
	require.Len(t, w.runner.ops, 2)
	step := w.runner.specs[1].Steps[0]
	assert.Equal(t, "gpbackman", step.Program)
	assert.Contains(t, step.Args, old)
	assert.NotContains(t, step.Args, latest)
	assert.NotContains(t, step.Args, "20260107000000")
	w.at(t, 11, 2, 42)
	assert.Len(t, w.runner.ops, 2)

	result, err := w.checkCleanup(t.Context(), w.runner.ops[1])
	require.NoError(t, err)
	assert.False(t, result.OK, "gpbackman reports success for a backup that it skipped")
	w.history[0].Deleted, w.history[3].Deleted = true, true
	result, err = w.checkCleanup(t.Context(), w.runner.ops[1])
	require.NoError(t, err)
	assert.True(t, result.OK)
}

func TestStartNeedsThePreview(t *testing.T) {
	w := newWorld(t)
	preview, err := w.PreviewBackup(t.Context(), options())
	require.NoError(t, err)
	spec, err := w.BackupSpec(t.Context(), options(), Start{Hash: preview.Hash})
	require.NoError(t, err, "a database that grew is not a change")
	assert.Equal(t, preview.Commands[0], spec.Steps[0].Command())
	_, err = w.BackupSpec(t.Context(), options(func(o *Options) { o.Jobs = 2 }), Start{Hash: preview.Hash})
	assert.ErrorIs(t, err, operations.ErrChanged)

	require.NoError(t, os.Remove(filepath.Join(w.dir, "bin", "gpbackup")))
	_, err = w.BackupSpec(t.Context(), options(), Start{Hash: preview.Hash})
	assert.ErrorIs(t, err, operations.ErrChanged)
	preview, err = w.PreviewBackup(t.Context(), options())
	require.NoError(t, err)
	assert.Contains(t, preview.Blockers[0], "Install Apache Cloudberry Backup")
}

func TestCheckBackup(t *testing.T) {
	const stamp = "20260111023001"
	w := newWorld(t)
	data, err := json.Marshal(params{Database: "sales"})
	require.NoError(t, err)
	op := operations.Operation{ID: "a", Kind: KindBackup, State: operations.StateSucceeded, Params: data}
	check := func(id string) operations.Result {
		op.ID = id
		result, err := w.checkBackup(t.Context(), op)
		require.NoError(t, err)
		return result
	}
	assert.False(t, check("a").OK, "no backup began")
	w.runner.logs["b"] = "Backup Timestamp = " + stamp
	assert.False(t, check("b").OK, "not in the history")
	w.history = []gp.BackupRecord{record(stamp, func(r *gp.BackupRecord) { r.Status = "Failure" })}
	assert.False(t, check("b").OK)
	w.history[0].Status = "Success"
	assert.True(t, check("b").OK)

	w.source.history = func(context.Context, string) (*gp.BackupHistoryReport, error) { return nil, errors.New("locked") }
	_, err = w.checkBackup(t.Context(), op)
	assert.Error(t, err, "unknown is not failed")
}

func TestCheckRestore(t *testing.T) {
	w := newWorld(t)
	check := func(state operations.State, p params) operations.Result {
		data, err := json.Marshal(p)
		require.NoError(t, err)
		result, err := w.checkRestore(t.Context(), operations.Operation{Kind: KindRestore, State: state, Params: data})
		require.NoError(t, err)
		return result
	}
	created := params{Database: "copy", Restore: &RestoreOptions{Timestamp: "20260101000000", Database: "copy"}, CreatesDatabase: true}
	assert.False(t, check(operations.StateSucceeded, created).OK, "there is no database")
	existing := created
	existing.Database, existing.Restore = "sales", &RestoreOptions{Timestamp: "20260101000000", Database: "sales"}
	assert.True(t, check(operations.StateSucceeded, existing).OK)
	assert.Contains(t, check(operations.StateFailed, existing).NextSteps[1], "Drop database")
}

func TestAlertSamples(t *testing.T) {
	w := newWorld(t)
	sample := func() alerts.BackupSample {
		samples, err := w.AlertSamples(t.Context())
		require.NoError(t, err)
		for _, sample := range samples {
			if sample.ScheduleID == "" {
				require.Equal(t, "sales", sample.Database)
				return sample
			}
		}
		return alerts.BackupSample{}
	}
	assert.Zero(t, sample(), "nobody backs up this cluster")

	w.save(t)
	assert.True(t, sample().Never)
	assert.Equal(t, w.clock, *sample().Since)

	part := func(r *gp.BackupRecord) { r.IncludeSchemas = []string{"app"} }
	w.history = []gp.BackupRecord{record("20260109000000", part)}
	assert.Equal(t, 9, sample().Since.Day())
	w.history = append(w.history, record("20260108000000"))
	assert.Equal(t, 8, sample().Since.Day(), "a part does not replace the whole database")
	w.history = append(w.history, record("20260110000000", func(r *gp.BackupRecord) { r.Status = "Failure" }))
	assert.Contains(t, sample().Failed, "20260110000000")
	w.clock = w.clock.AddDate(0, 0, 8)
	assert.Empty(t, sample().Failed, "an old failure")
	w.clock = w.clock.AddDate(0, 0, -8)
	w.history[1].DateDeleted = "20260110000000"
	assert.Equal(t, 8, sample().Since.Day(), "also after it was deleted")
	w.history = append(w.history, record("20260110010000"))
	assert.Empty(t, sample().Failed)
}

func TestOwnLines(t *testing.T) {
	log := "20260101:10:00:00 gpbackup:u:h:0011-[INFO]:-gpbackup version\n" +
		"20260101:10:00:00 gpbackup:u:h:0022-[INFO]:-Backup Timestamp = 20260101100001\n" +
		"20260101:10:00:00 gpbackup:u:h:0011-[INFO]:-Backup Timestamp = 20260101100000\n" +
		"20260101:10:00:01 gpbackup:u:h:0011-[CRITICAL]:-ERROR\nDETAIL: more\n"
	own := ownLines(log, "20260101100000")
	assert.Contains(t, own, "gpbackup version")
	assert.Contains(t, own, "DETAIL: more")
	assert.NotContains(t, own, "0022")
	assert.Empty(t, ownLines(log, "20260101100009"))
}

func TestProgress(t *testing.T) {
	items := progress(t.Context(), operations.Operation{}, []string{"Locks acquired:  0 / 6    0.00%", "Tables backed up:  3 / 4 [====>--]  75.00%"})
	require.Len(t, items, 2)
	assert.Equal(t, "Locks acquired", items[0].Name)
	assert.Equal(t, "3 of 4", items[1].Detail)
	assert.InDelta(t, 75, *items[1].Percent, 0.01)
	for _, line := range []string{"Pre-data objects restored:  2 / 9", "Tables backed up:  3 / 4 [==>"} {
		assert.Regexp(t, progressLine, line)
	}
	assert.NotRegexp(t, progressLine, "20260101:10:00:00 gpbackup:u:h:0011-[INFO]:-Backup Timestamp = 20260101100000")
}
