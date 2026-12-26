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

package operations

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/audit"
	"github.com/apache/cloudberry-command-center/internal/config"
)

// The test binary is its own supervisor, like the real one.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == SupervisorCommand {
		if err := Supervise(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type fixture struct {
	t        *testing.T
	home     string
	stateDir string
	enabled  bool
	kinds    []Kind

	mu      sync.Mutex
	entries []audit.Entry
}

func newFixture(t *testing.T, kinds ...Kind) *fixture {
	f := &fixture{t: t, home: t.TempDir(), stateDir: filepath.Join(t.TempDir(), "operations"), enabled: true, kinds: kinds}
	require.NoError(t, os.Mkdir(filepath.Join(f.home, "bin"), 0o700))
	return f
}

// utility creates a fake one.
func (f *fixture) utility(name, script string) {
	require.NoError(f.t, os.WriteFile(filepath.Join(f.home, "bin", name), []byte("#!/bin/bash\n"+script+"\n"), 0o700))
}

// service is one life of Command Center. The returned function ends it.
func (f *fixture) service() (*Service, func()) {
	s := NewService(config.ClusterOperationsConfig{Enabled: f.enabled, StateDir: f.stateDir}, config.PGConfig{}, zap.NewNop().Sugar(),
		func(entry audit.Entry) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.entries = append(f.entries, entry)
			return nil
		})
	s.locate = func(context.Context) (cluster, error) {
		return cluster{home: f.home, env: []string{"PATH=/usr/bin:/bin", "COORDINATOR_DATA_DIRECTORY=/data"}}, nil
	}
	s.runningUtility = func([]Lock) string { return "" }
	s.interval, s.checkInterval, s.checkTime = 20*time.Millisecond, 10*time.Millisecond, 50*time.Millisecond
	for _, kind := range f.kinds {
		s.Register(kind)
	}
	ctx, stop := context.WithCancel(context.Background())
	f.t.Cleanup(stop)
	s.Resume(ctx)
	return s, stop
}

func (f *fixture) audited() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var lines []string
	for _, e := range f.entries {
		lines = append(lines, fmt.Sprintf("%s %s %s %s", e.User, e.Action, e.Outcome, e.Target))
	}
	return lines
}

func checkOK(context.Context, Operation) (Result, error) { return Result{OK: true}, nil }

func recovery() Kind { return Kind{Name: "recovery", Locks: []Lock{LockTopology}, Check: checkOK} }

func oneStep(step Step) func(context.Context) (Spec, error) {
	if step.Program == "" {
		step.Program = "gprecoverseg"
	}
	return func(context.Context) (Spec, error) {
		return Spec{Title: "Recover", Target: "sdw1", Reason: "disk replaced", User: "alice", Steps: []Step{step}}, nil
	}
}

func waitFor(t *testing.T, s *Service, id string, done func(Operation) bool) Operation {
	t.Helper()
	var op Operation
	require.Eventually(t, func() bool {
		var err error
		op, err = s.Get(id)
		require.NoError(t, err)
		return done(op)
	}, 20*time.Second, 10*time.Millisecond)
	return op
}

func ended(op Operation) bool { return op.State != StateRunning }

func stepRuns(op Operation) bool { return op.Steps[0].State == StateRunning }

func logText(t *testing.T, s *Service, id string) string {
	part, err := s.Log(id, 0)
	require.NoError(t, err)
	return part.Text
}

func TestStepsRunInOrder(t *testing.T) {
	t.Parallel()
	f := newFixture(t, recovery())
	f.utility("gprecoverseg", `echo "first $1|$2 in $COORDINATOR_DATA_DIRECTORY"; cat "$2"`)
	f.utility("gpinitstandby", `echo second`)
	s, _ := f.service()
	op, err := s.Start(t.Context(), "recovery", func(context.Context) (Spec, error) {
		return Spec{Title: "Recover", User: "alice", Files: map[string]string{"hosts.conf": "a|b\n"}, Steps: []Step{
			// Nothing here goes through a shell.
			{Title: "One", Program: "gprecoverseg", Args: []string{"$(id); x", "{dir}/hosts.conf"}},
			{Title: "Two", Program: "gpinitstandby"},
		}}, nil
	})
	require.NoError(t, err)
	op = waitFor(t, s, op.ID, ended)
	assert.Equal(t, StateSucceeded, op.State)
	assert.Equal(t, 0, *op.Steps[1].ExitCode)
	text := logText(t, s, op.ID)
	assert.Contains(t, text, "first $(id); x|"+s.dir(op.ID)+"/hosts.conf in /data\na|b\n")
	assert.Less(t, strings.Index(text, "a|b"), strings.Index(text, "second"))

	for _, name := range []string{operationFile, runFile, logFile, "hosts.conf"} {
		info, err := os.Stat(filepath.Join(s.dir(op.ID), name))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), name)
	}
	assert.Len(t, f.audited(), 2)
	assert.Contains(t, f.audited()[1], "alice operation.finished success recovery")
}

func TestFailedStepEndsTheOperation(t *testing.T) {
	t.Parallel()
	f := newFixture(t, recovery())
	f.utility("gprecoverseg", `exit 3`)
	f.utility("gpinitstandby", `echo second`)
	s, _ := f.service()
	for _, goOn := range []bool{false, true} {
		op, err := s.Start(t.Context(), "recovery", func(context.Context) (Spec, error) {
			return Spec{Steps: []Step{{Program: "gprecoverseg", ContinueOnError: goOn}, {Program: "gpinitstandby"}}}, nil
		})
		require.NoError(t, err)
		op = waitFor(t, s, op.ID, ended)
		assert.Equal(t, 3, *op.Steps[0].ExitCode)
		if goOn {
			assert.Equal(t, StateSucceeded, op.State)
		} else {
			assert.Equal(t, StateFailed, op.State)
			assert.Equal(t, StatePending, op.Steps[1].State)
		}
	}
}

// gprecoverseg ends with code 0 when another one holds its lock.
func TestExitCodeZeroIsNotEnough(t *testing.T) {
	t.Parallel()
	kind := recovery()
	kind.Check = func(context.Context, Operation) (Result, error) {
		return Result{Message: "2 segments are still down", NextSteps: []string{"Look at the log."}}, nil
	}
	f := newFixture(t, kind)
	f.utility("gprecoverseg", `exit 0`)
	s, _ := f.service()
	op, err := s.Start(t.Context(), "recovery", oneStep(Step{}))
	require.NoError(t, err)
	op = waitFor(t, s, op.ID, ended)
	assert.Equal(t, StateFailed, op.State)
	assert.Equal(t, "2 segments are still down", op.Message)
	assert.Equal(t, []string{"Look at the log."}, op.NextSteps)
	assert.Contains(t, f.audited()[1], "operation.finished failure")
}

func TestUnknownWhenTheClusterCannotBeChecked(t *testing.T) {
	t.Parallel()
	kind := recovery()
	kind.Check = func(context.Context, Operation) (Result, error) { return Result{}, errors.New("connection refused") }
	f := newFixture(t, kind)
	f.utility("gprecoverseg", `exit 0`)
	s, _ := f.service()
	op, err := s.Start(t.Context(), "recovery", oneStep(Step{}))
	require.NoError(t, err)
	op = waitFor(t, s, op.ID, ended)
	assert.Equal(t, StateInterrupted, op.State)
	assert.Contains(t, op.Message, "connection refused")
}

func TestOperationSurvivesARestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, recovery())
	release := filepath.Join(t.TempDir(), "release")
	f.utility("gprecoverseg", `echo started; while [ ! -e `+release+` ]; do sleep 0.05; done; echo done; exit 4`)
	first, stop := f.service()
	op, err := first.Start(t.Context(), "recovery", oneStep(Step{}))
	require.NoError(t, err)
	waitFor(t, first, op.ID, stepRuns)
	stop()

	// It runs in the next life too, and still holds its lock.
	second, stop := f.service()
	assert.Equal(t, StateRunning, waitFor(t, second, op.ID, stepRuns).State)
	_, err = second.Start(t.Context(), "recovery", oneStep(Step{}))
	var busy BusyError
	require.ErrorAs(t, err, &busy)
	assert.Contains(t, busy.Error(), "alice")
	stop()

	// It ends while Command Center is down.
	require.NoError(t, os.WriteFile(release, nil, 0o600))
	require.Eventually(t, func() bool {
		running, err := alive(first.dir(op.ID))
		return err == nil && !running
	}, 20*time.Second, 10*time.Millisecond)
	third, _ := f.service()
	got := waitFor(t, third, op.ID, ended)
	assert.Equal(t, StateFailed, got.State)
	assert.Equal(t, 4, *got.Steps[0].ExitCode)
	assert.Contains(t, logText(t, third, op.ID), "done")
}

func TestKilledSupervisorIsNotASuccess(t *testing.T) {
	t.Parallel()
	f := newFixture(t, recovery())
	f.utility("gprecoverseg", `exec sleep 2`)
	s, _ := f.service()
	op, err := s.Start(t.Context(), "recovery", oneStep(Step{}))
	require.NoError(t, err)
	waitFor(t, s, op.ID, stepRuns)
	var state run
	require.NoError(t, readJSON(filepath.Join(s.dir(op.ID), runFile), &state))
	require.NoError(t, syscall.Kill(state.PID, syscall.SIGKILL))
	assert.Equal(t, StateInterrupted, waitFor(t, s, op.ID, ended).State)
}

func TestSupervisorOutlivesATermSignal(t *testing.T) {
	t.Parallel()
	f := newFixture(t, recovery())
	f.utility("gprecoverseg", `sleep 1; echo done`)
	s, _ := f.service()
	op, err := s.Start(t.Context(), "recovery", oneStep(Step{}))
	require.NoError(t, err)
	waitFor(t, s, op.ID, stepRuns)
	var state run
	require.NoError(t, readJSON(filepath.Join(s.dir(op.ID), runFile), &state))
	require.NoError(t, syscall.Kill(state.PID, syscall.SIGTERM))
	assert.Equal(t, StateSucceeded, waitFor(t, s, op.ID, ended).State)
}

func TestCancel(t *testing.T) {
	t.Parallel()
	f := newFixture(t, recovery())
	f.utility("gprecoverseg", `trap 'echo stopping; exit 1' TERM; echo ready; while :; do sleep 0.05; done`)
	s, _ := f.service()
	op, err := s.Start(t.Context(), "recovery", oneStep(Step{}))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return strings.Contains(logText(t, s, op.ID), "ready") }, 20*time.Second, 10*time.Millisecond)
	_, err = s.Cancel(op.ID, "bob")
	require.NoError(t, err)
	op = waitFor(t, s, op.ID, ended)
	assert.Equal(t, StateCanceled, op.State)
	assert.Equal(t, "bob", op.CanceledBy)
	assert.Contains(t, logText(t, s, op.ID), "stopping")
	_, err = s.Cancel(op.ID, "bob")
	assert.ErrorContains(t, err, "already ended")
}

func TestCancelIsRefusedWhenItIsNotSafe(t *testing.T) {
	t.Parallel()
	f := newFixture(t, recovery())
	f.utility("gprecoverseg", `sleep 0.5`)
	s, _ := f.service()
	op, err := s.Start(t.Context(), "recovery", oneStep(Step{NoCancel: "The segments are being switched."}))
	require.NoError(t, err)
	waitFor(t, s, op.ID, stepRuns)
	_, err = s.Cancel(op.ID, "bob")
	assert.Equal(t, InvalidError("The segments are being switched."), err)
	assert.Equal(t, StateSucceeded, waitFor(t, s, op.ID, ended).State)
}

func TestLocks(t *testing.T) {
	t.Parallel()
	backup := Kind{Name: "backup", Locks: []Lock{LockBackup}, Check: checkOK}
	expand := Kind{Name: "expand", Locks: []Lock{LockTopology, LockBackup}, Check: checkOK}
	f := newFixture(t, recovery(), backup, expand)
	f.utility("gprecoverseg", `sleep 0.3`)
	f.utility("gpbackup", `sleep 0.3`)
	s, _ := f.service()

	// Of many starts at the same time, one wins.
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for range cap(results) {
		wg.Go(func() {
			_, err := s.Start(context.Background(), "recovery", oneStep(Step{}))
			results <- err
		})
	}
	wg.Wait()
	close(results)
	started := 0
	for err := range results {
		var busy BusyError
		if err == nil {
			started++
		} else {
			assert.ErrorAs(t, err, &busy)
		}
	}
	assert.Equal(t, 1, started)

	op, err := s.Start(t.Context(), "backup", oneStep(Step{Program: "gpbackup"}))
	require.NoError(t, err, "a backup does not block a recovery, or the other way round")
	assert.NotEmpty(t, s.Busy("expand"))
	waitFor(t, s, op.ID, ended)
	waitFor(t, s, s.List()[1].ID, ended)
	assert.Empty(t, s.Busy("expand"))

	s.runningUtility = func([]Lock) string { return "gpexpand (process 12)" }
	_, err = s.Start(t.Context(), "recovery", oneStep(Step{}))
	assert.ErrorContains(t, err, "gpexpand (process 12)")
}

func TestStartIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t, recovery())
	f.utility("gprecoverseg", `true`)
	s, _ := f.service()
	_, err := s.Start(t.Context(), "recovery", func(context.Context) (Spec, error) { return Spec{}, ErrChanged })
	assert.ErrorIs(t, err, ErrChanged)
	_, err = s.Start(t.Context(), "recovery", oneStep(Step{Program: "rm"}))
	assert.ErrorContains(t, err, "may run")
	_, err = s.Start(t.Context(), "recovery", oneStep(Step{Program: "gpexpand"}))
	assert.ErrorIs(t, err, os.ErrNotExist)
	assert.Empty(t, s.List())
	left, err := os.ReadDir(f.stateDir)
	require.NoError(t, err)
	assert.Empty(t, left)

	f.enabled = false
	s, _ = f.service()
	_, err = s.Start(t.Context(), "recovery", oneStep(Step{}))
	assert.ErrorIs(t, err, ErrDisabled)
}

func TestUnreadableStateBlocksAStart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, recovery())
	f.utility("gprecoverseg", `true`)
	require.NoError(t, os.MkdirAll(filepath.Join(f.stateDir, "x"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(f.stateDir, "x", operationFile), []byte("{"), 0o600))
	s, _ := f.service()
	_, err := s.Start(t.Context(), "recovery", oneStep(Step{}))
	var unavailable UnavailableError
	assert.ErrorAs(t, err, &unavailable)
}

func TestProgressLinesAreNotInTheLog(t *testing.T) {
	t.Parallel()
	kind := recovery()
	kind.Progress = func(_ context.Context, op Operation, lines []string) []Item {
		var name string
		_ = json.Unmarshal(op.Params, &name)
		var items []Item
		for _, line := range lines {
			items = append(items, Item{Name: name, Detail: line})
		}
		return items
	}
	f := newFixture(t, kind)
	f.utility("gprecoverseg", `for i in 10 20 30; do echo "sdw1 (dbid 5): $i%"; echo "sdw2 (dbid 6): $i%"; done; echo end`)
	s, _ := f.service()
	op, err := s.Start(t.Context(), "recovery", func(context.Context) (Spec, error) {
		return Spec{Params: json.RawMessage(`"segment"`), Steps: []Step{{Program: "gprecoverseg", Progress: `\(dbid (\d+)\)`}}}, nil
	})
	require.NoError(t, err)
	op = waitFor(t, s, op.ID, ended)
	assert.Equal(t, []Item{{Name: "segment", Detail: "sdw1 (dbid 5): 30%"}, {Name: "segment", Detail: "sdw2 (dbid 6): 30%"}}, op.Items)
	text := logText(t, s, op.ID)
	assert.NotContains(t, text, "dbid")
	assert.Contains(t, text, "end\n")
}

func TestLogHidesSecretsAndStaysSmall(t *testing.T) {
	t.Parallel()
	f := newFixture(t, recovery())
	f.utility("gprecoverseg", `echo "aws_secret_access_key: abc123"; echo "password='abc123'"; echo "http://me:abc123@host/"
head -c 7000000 /dev/zero | tr '\0' 'x' | fold -w 4000; echo; echo "the last error"`)
	s, _ := f.service()
	op, err := s.Start(t.Context(), "recovery", oneStep(Step{Args: []string{"--password=abc123"}}))
	require.NoError(t, err)
	op = waitFor(t, s, op.ID, ended)
	assert.NotContains(t, op.Steps[0].Command, "abc123")
	assert.NotContains(t, logText(t, s, op.ID), "abc123")
	end, err := s.Log(op.ID, -1)
	require.NoError(t, err)
	assert.Contains(t, end.Text, "the last error")
	assert.Less(t, end.Size, int64(maxLogBytes+3*logTailBytes))
	assert.Equal(t, end.Size, end.Next)

	// Parts fit together.
	var size, offset int64
	for {
		part, err := s.Log(op.ID, offset)
		require.NoError(t, err)
		if part.Text == "" {
			break
		}
		size, offset = size+int64(len(part.Text)), part.Next
	}
	assert.Equal(t, end.Size, size)
}

func TestOldOperationsAreRemoved(t *testing.T) {
	t.Parallel()
	f := newFixture(t, recovery())
	f.utility("gprecoverseg", `true`)
	for i := range maxOperations {
		dir := filepath.Join(f.stateDir, fmt.Sprintf("2020-%03d", i))
		require.NoError(t, os.MkdirAll(dir, 0o700))
		require.NoError(t, writeJSON(filepath.Join(dir, operationFile), record{Operation: Operation{ID: filepath.Base(dir), State: StateFailed}}))
	}
	s, _ := f.service()
	op, err := s.Start(t.Context(), "recovery", oneStep(Step{}))
	require.NoError(t, err)
	list := s.List()
	assert.Len(t, list, maxOperations)
	assert.Equal(t, op.ID, list[0].ID)
	assert.NoDirExists(t, filepath.Join(f.stateDir, "2020-000"))
	waitFor(t, s, op.ID, ended)
}

func TestCheckValue(t *testing.T) {
	t.Parallel()
	assert.NoError(t, CheckValue("host", "sdw1"))
	for _, value := range []string{"", "-F", "--full", "a\nb", "a\x00", "{dir}/x"} {
		assert.Error(t, CheckValue("host", value), "%q", value)
	}
}

func TestPreviewCheck(t *testing.T) {
	t.Parallel()
	preview := Preview{Hash: "a", Confirm: "sdw1"}
	assert.NoError(t, preview.Check("a", "sdw1"))
	assert.ErrorIs(t, preview.Check("b", "sdw1"), ErrChanged)
	assert.Error(t, preview.Check("a", ""))
	preview.Blockers = []string{"no mirrors"}
	assert.Equal(t, InvalidError("no mirrors"), preview.Check("a", "sdw1"))
}

func TestCommandIsQuoted(t *testing.T) {
	t.Parallel()
	assert.Equal(t, `gpbackup --dbname 'my db' 'it'\''s'`, Step{Program: "gpbackup", Args: []string{"--dbname", "my db", "it's"}}.Command())
}

func TestLocalCoordinator(t *testing.T) {
	t.Parallel()
	proc, data := t.TempDir(), t.TempDir()
	_, err := localCoordinator(proc, data, 7)
	assert.Error(t, err, "no server")
	require.NoError(t, os.Mkdir(filepath.Join(data, "global"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(data, "global", "pg_control"), binary.NativeEndian.AppendUint64(nil, 7), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(data, "postmaster.pid"), []byte("42\n/data\n"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(proc, "42"), 0o700))
	require.NoError(t, os.Symlink("/usr/local/cloudberry/bin/postgres (deleted)", filepath.Join(proc, "42", "exe")))
	home, err := localCoordinator(proc, data, 7)
	require.NoError(t, err)
	assert.Equal(t, "/usr/local/cloudberry", home)
	_, err = localCoordinator(proc, data, 8)
	assert.ErrorContains(t, err, "another cluster")
	require.NoError(t, os.WriteFile(filepath.Join(data, "standby.signal"), nil, 0o600))
	_, err = localCoordinator(proc, data, 7)
	assert.ErrorContains(t, err, "standby")
}

func TestRunningUtility(t *testing.T) {
	t.Parallel()
	proc := t.TempDir()
	for pid, cmdline := range map[string]string{
		"1": "vi\x00gprecoverseg\x00",
		"2": "/usr/bin/python3\x00/usr/local/bin/gpinitstandby\x00-a\x00",
		"3": "/usr/local/bin/gpbackup\x00--dbname\x00x\x00",
	} {
		require.NoError(t, os.Mkdir(filepath.Join(proc, pid), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(proc, pid, "cmdline"), []byte(cmdline), 0o600))
	}
	assert.Equal(t, "gpinitstandby (process 2)", runningUtility(proc, []Lock{LockTopology}))
	assert.Equal(t, "gpbackup (process 3)", runningUtility(proc, []Lock{LockBackup}))
	assert.Empty(t, runningUtility(t.TempDir(), []Lock{LockBackup}))
}

func TestUtilityEnvHasNoSecrets(t *testing.T) {
	if _, err := exec.Command("env", "-0").Output(); err != nil {
		t.Skip("env has no -0 here")
	}
	t.Setenv("CLOUDBERRY_COMMAND_CENTER_CH_PASSWORD", "abc123")
	home := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(home, "cloudberry-env.sh"), []byte("echo noise\nexport GPHOME=/x\n"), 0o600))
	env, err := utilityEnv(t.Context(), home)
	require.NoError(t, err)
	assert.Contains(t, env, "GPHOME=/x")
	assert.NotContains(t, strings.Join(env, "\n"), "abc123")
}
