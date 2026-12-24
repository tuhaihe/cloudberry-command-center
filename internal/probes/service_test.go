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
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/config"
)

var errDown = connectError{fmt.Errorf("failed to connect to `host=db1 user=svc`: %w",
	&net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)})}

func own(name string) Probe {
	return Probe{Name: name, Database: "sales", SQL: "SELECT 1", IntervalSeconds: 60, TimeoutSeconds: 10, Enabled: true}
}

// clock is a service whose runs and time the test controls.
type clock struct {
	*Service
	at      time.Time
	started chan string
	// answer ends the run of a probe.
	answer map[string]chan error
}

func newClock(t *testing.T, cfg config.ProbesConfig) *clock {
	t.Helper()
	c := &clock{
		Service: NewService(cfg, config.PGConfig{}, zap.NewNop().Sugar()),
		at:      time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), started: make(chan string, 100), answer: map[string]chan error{},
	}
	c.now = func() time.Time { return c.at }
	for _, id := range []string{ConnectID, SegmentsID, "probe-1", "probe-2", "probe-3", "probe-4", "probe-5"} {
		c.answer[id] = make(chan error, 1)
	}
	c.run = func(ctx context.Context, _ config.PGConfig, probe Probe, _ uint32) (time.Duration, uint32, error) {
		c.started <- probe.ID
		select {
		case err := <-c.answer[probe.ID]:
			return 5 * time.Millisecond, 0, err
		case <-ctx.Done():
			return 0, 0, ctx.Err()
		}
	}
	return c
}

func testConfig(t *testing.T) config.ProbesConfig {
	cfg := config.DefaultProbesConfig()
	cfg.CustomSQL = true
	cfg.StateFile = filepath.Join(t.TempDir(), "probes.json")
	return cfg
}

// tick lets the scheduler run and returns the ids of the probes it started.
func (c *clock) tick(after time.Duration) []string {
	c.at = c.at.Add(after)
	c.startDue(context.Background())
	var ids []string
	for deadline := time.After(50 * time.Millisecond); ; {
		select {
		case id := <-c.started:
			ids = append(ids, id)
		case <-deadline:
			return ids
		}
	}
}

func (c *clock) finish(t *testing.T, id string, err error) {
	t.Helper()
	c.answer[id] <- err
	require.Eventually(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return !c.states[id].running
	}, time.Second, time.Millisecond)
}

func (c *clock) last(id string) Result {
	recent, _ := c.Recent(id)
	if len(recent) == 0 {
		return Result{}
	}
	return recent[len(recent)-1]
}

func TestRunsNeverOverlap(t *testing.T) {
	c := newClock(t, config.DefaultProbesConfig())
	assert.ElementsMatch(t, []string{ConnectID, SegmentsID}, c.tick(0))
	c.finish(t, ConnectID, nil)
	assert.Equal(t, []string{ConnectID}, c.tick(time.Minute), "the query of the segments probe still runs")
	c.finish(t, SegmentsID, nil)
	assert.Equal(t, []string{SegmentsID}, c.tick(time.Second))
	assert.Equal(t, StatusOK, c.last(SegmentsID).Status)
	assert.InDelta(t, 5, *c.last(SegmentsID).ElapsedMs, 0.001)
}

func TestOnlyTheConnectProbeRunsWhileTheCoordinatorIsDown(t *testing.T) {
	c := newClock(t, config.DefaultProbesConfig())
	c.tick(0)
	c.finish(t, SegmentsID, nil)
	c.finish(t, ConnectID, errDown)
	assert.Equal(t, "Cannot connect: connection refused", c.last(ConnectID).Error)

	assert.Equal(t, []string{ConnectID}, c.tick(time.Minute))
	assert.Equal(t, StatusSkipped, c.last(SegmentsID).Status)
	assert.Nil(t, c.last(SegmentsID).ElapsedMs)
	assert.True(t, c.View(1).CoordinatorDown)

	c.finish(t, ConnectID, nil)
	assert.False(t, c.View(1).CoordinatorDown)
	assert.Equal(t, []string{SegmentsID}, c.tick(time.Second), "it does not wait for the next interval")
}

func TestAnErrorOfTheServerIsAnAnswer(t *testing.T) {
	full := connectError{&pgconn.PgError{Code: "53300", Message: "sorry, too many clients already"}}
	assert.False(t, coordinatorDown(full))
	assert.False(t, coordinatorDown(&pgconn.PgError{Code: "57P01"}))
	assert.True(t, coordinatorDown(connectError{&pgconn.PgError{Code: "57P03", Message: "the database system is starting up"}}))
	assert.True(t, coordinatorDown(connectError{context.DeadlineExceeded}))
	assert.False(t, coordinatorDown(nil))

	probe := Probe{TimeoutSeconds: 7}
	assert.Equal(t, "Cannot connect: sorry, too many clients already (SQLSTATE 53300)", errorText(full, probe))
	assert.Equal(t, "No answer within 7 seconds", errorText(&pgconn.PgError{Code: "57014"}, probe))
	assert.Equal(t, "No answer within 7 seconds", errorText(fmt.Errorf("timeout: %w", context.DeadlineExceeded), probe))
	assert.Equal(t, "No answer within 7 seconds", errorText(connectError{context.DeadlineExceeded}, Probe{ID: ConnectID, TimeoutSeconds: 7}))
	assert.Equal(t, "Cannot connect: no answer within 10 seconds", errorText(connectError{context.DeadlineExceeded}, probe))
	assert.Len(t, []rune(errorText(errors.New(strings.Repeat("é", 2000)), probe)), maxErrorRunes+1)
}

func TestOwnProbesRunInParallelUpToALimit(t *testing.T) {
	c := newClock(t, testConfig(t))
	for i := range 5 {
		_, _, err := c.Save(own(fmt.Sprint("p", i)), int64(i), "ann")
		require.NoError(t, err)
	}
	assert.Len(t, c.tick(0), 2+maxParallel)
	c.finish(t, "probe-1", nil)
	assert.Equal(t, []string{"probe-5"}, c.tick(time.Second))
}

func TestSaveAndDelete(t *testing.T) {
	cfg := testConfig(t)
	c := newClock(t, cfg)
	_, saved, err := c.Save(own(" Orders "), 0, "ann")
	require.NoError(t, err)
	assert.Equal(t, "probe-1", saved.ID)
	assert.Equal(t, "Orders", saved.Name)
	info, err := os.Stat(cfg.StateFile)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	c.tick(0)
	_, _, err = c.Save(saved, 0, "bob")
	assert.ErrorIs(t, err, ErrConflict)
	_, _, err = c.Save(own("connect"), 1, "bob")
	assert.ErrorAs(t, err, new(InvalidError), "the name of a built-in probe is taken")
	builtIn := own("Mine")
	builtIn.ID = ConnectID
	_, _, err = c.Save(builtIn, 1, "bob")
	assert.ErrorIs(t, err, ErrNotFound)

	saved.SQL = "SELECT 2"
	previous, _, err := c.Save(saved, 1, "bob")
	require.NoError(t, err)
	assert.Equal(t, "SELECT 1", previous.SQL)
	require.Eventually(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return !c.states["probe-1"].running }, time.Second, time.Millisecond)
	assert.Empty(t, c.last("probe-1").Status, "a run that the change stopped is no failure")
	assert.Equal(t, []string{"probe-1"}, c.tick(time.Second), "the new SQL runs at once")

	reloaded := NewService(cfg, config.PGConfig{}, zap.NewNop().Sugar())
	assert.Equal(t, "SELECT 2", reloaded.View(0).Probes[2].SQL)

	_, err = c.Delete("probe-1", 2)
	require.NoError(t, err)
	_, saved, err = c.Save(own("Orders"), 3, "ann")
	require.NoError(t, err)
	assert.Equal(t, "probe-2", saved.ID, "an id is never used again")
}

func TestOwnSQLIsOffByDefault(t *testing.T) {
	cfg := testConfig(t)
	c := newClock(t, cfg)
	_, _, err := c.Save(own("Orders"), 0, "ann")
	require.NoError(t, err)

	off := cfg
	off.CustomSQL = config.DefaultProbesConfig().CustomSQL
	c = newClock(t, off)
	assert.ElementsMatch(t, []string{ConnectID, SegmentsID}, c.tick(0))
	assert.Len(t, c.View(0).Probes, 3, "it is still shown")
	_, _, err = c.Save(own("More"), 1, "ann")
	assert.ErrorIs(t, err, ErrReadOnly)
	_, err = c.Delete("probe-1", 1)
	assert.ErrorIs(t, err, ErrReadOnly)

	noFile := cfg
	noFile.StateFile = ""
	_, _, err = newClock(t, noFile).Save(own("Orders"), 0, "ann")
	assert.ErrorContains(t, err, "probes.state_file")
}

func TestABrokenStateFileIsNotOverwritten(t *testing.T) {
	cfg := testConfig(t)
	require.NoError(t, os.WriteFile(cfg.StateFile, []byte("{"), 0o600))
	_, _, err := newClock(t, cfg).Save(own("Orders"), 0, "ann")
	assert.ErrorIs(t, err, ErrReadOnly)
	data, _ := os.ReadFile(cfg.StateFile)
	assert.Equal(t, "{", string(data))
}

func TestInvalidProbes(t *testing.T) {
	for name, change := range map[string]func(*Probe){
		"no name":                 func(p *Probe) { p.Name = " " },
		"no database":             func(p *Probe) { p.Database = "" },
		"writes":                  func(p *Probe) { p.SQL = "DELETE FROM a" },
		"hides the first word":    func(p *Probe) { p.SQL = "/* SELECT */ SET x = 1" },
		"copy to a program":       func(p *Probe) { p.SQL = "COPY a TO PROGRAM 'x'" },
		"two statements":          func(p *Probe) { p.SQL = "SELECT 1; SELECT 2" },
		"too often":               func(p *Probe) { p.IntervalSeconds = 5 },
		"timeout is the interval": func(p *Probe) { p.TimeoutSeconds = 60 },
		"no timeout":              func(p *Probe) { p.TimeoutSeconds = 0 },
		"slow after the timeout":  func(p *Probe) { p.SlowSeconds = 11 },
	} {
		probe := own("Orders")
		change(&probe)
		assert.ErrorAs(t, probe.normalize(), new(InvalidError), name)
	}
	probe := own("Orders")
	probe.SQL = "-- orders\nwith a as (select 1) select * from a;"
	assert.NoError(t, probe.normalize())
}

func TestOneBadConnectionDoesNotHoldUpOtherProbes(t *testing.T) {
	c := newClock(t, config.DefaultProbesConfig())
	c.tick(0)
	c.finish(t, ConnectID, nil)
	c.finish(t, SegmentsID, errDown)
	assert.False(t, c.View(1).CoordinatorDown)
	assert.Equal(t, []string{ConnectID}, c.tick(time.Second), "the connect probe checks it at once")
	c.finish(t, ConnectID, errDown)
	assert.True(t, c.View(1).CoordinatorDown)
}

func TestIntervalsDoNotGrowByTheTick(t *testing.T) {
	c := newClock(t, config.DefaultProbesConfig())
	c.tick(0)
	c.finish(t, ConnectID, nil)
	assert.Equal(t, []string{ConnectID}, c.tick(time.Minute+900*time.Millisecond))
	c.finish(t, ConnectID, nil)
	assert.Equal(t, []string{ConnectID}, c.tick(time.Minute-900*time.Millisecond))
}

func TestANewQueryDropsTheOldResults(t *testing.T) {
	c := newClock(t, testConfig(t))
	_, probe, err := c.Save(own("orders"), 0, "ann")
	require.NoError(t, err)
	c.tick(0)
	c.finish(t, probe.ID, errors.New("relation does not exist"))

	probe.Name = "Orders"
	_, _, err = c.Save(probe, 1, "ann")
	require.NoError(t, err)
	assert.Equal(t, StatusFailed, c.last(probe.ID).Status, "it is still the same query")

	probe.SQL = "SELECT 2"
	_, _, err = c.Save(probe, 2, "ann")
	require.NoError(t, err)
	recent, err := c.Recent(probe.ID)
	require.NoError(t, err)
	assert.Empty(t, recent)
}

func TestAStateFileWithoutCounterKeepsIDsUnique(t *testing.T) {
	cfg := testConfig(t)
	require.NoError(t, os.WriteFile(cfg.StateFile, []byte(`{"version":1,"probes":[
		{"id":"probe-3","name":"a","database":"sales","sql":"SELECT 1","intervalSeconds":60,"timeoutSeconds":10}]}`), 0o600))
	_, probe, err := newClock(t, cfg).Save(own("b"), 1, "ann")
	require.NoError(t, err)
	assert.Equal(t, "probe-4", probe.ID)
}

func TestAnUnfinishedQueryIsRemembered(t *testing.T) {
	assert.True(t, answered(nil))
	assert.True(t, answered(&pgconn.PgError{Code: "57014"}))
	assert.False(t, answered(context.DeadlineExceeded))
	assert.False(t, answered(errors.New("unexpected EOF")))
}
