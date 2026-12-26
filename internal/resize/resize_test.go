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

package resize

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/operations"
)

func TestStateOfAnExpansion(t *testing.T) {
	const began = "UNINITIALIZED:None\nEXPANSION_PREPARE_STARTED:/ops/1/segments\nBUILD_SEGMENT_TEMPLATE_STARTED:/tmp/x\n"
	for name, test := range map[string]struct {
		raw   rawState
		phase Phase
		built bool
	}{
		"nothing":           {rawState{}, PhaseNone, false},
		"template":          {rawState{File: began}, PhaseSetupFailed, false},
		"segments":          {rawState{File: began + "BUILD_SEGMENT_TEMPLATE_DONE:None\nBUILD_SEGMENTS_STARTED:x.tar\n"}, PhaseSetupFailed, true},
		"catalog changed":   {rawState{File: began + "BUILD_SEGMENTS_STARTED:x\nUPDATE_CATALOG_DONE:None\n", Schema: true, Status: "SETUP DONE"}, PhaseSetupHalf, true},
		"ready":             {rawState{Schema: true, Status: "SETUP DONE"}, PhaseReady, false},
		"moving":            {rawState{Schema: true, Status: "EXPANSION STARTED"}, PhaseStarted, false},
		"stopped":           {rawState{Schema: true, Status: "EXPANSION STOPPED"}, PhaseStopped, false},
		"complete":          {rawState{Schema: true, Status: "EXPANSION COMPLETE"}, PhaseComplete, false},
		"schema only":       {rawState{Schema: true}, PhaseUnknown, false},
		"unreadable status": {rawState{Schema: true, Error: "cannot access"}, PhaseUnknown, false},
	} {
		state := test.raw.state("gpexpand")
		assert.Equal(t, test.phase, state.Phase, name)
		assert.Equal(t, test.built, state.built, name)
		assert.Equal(t, test.phase == PhaseUnknown, state.Problem != "", name)
	}
	assert.Equal(t, "/ops/1/segments", rawState{File: began}.inputFile())
}

func TestStateOfAShrink(t *testing.T) {
	const setup = "UNINITIALIZED:None\nSHRINK_PREPARE_STARTED:/ops/1/segments\nUPDATE_CATALOG_DONE:None\n"
	const moved = setup + "SHRINK_TABLE_DONE:None\n"
	for name, test := range map[string]struct {
		raw      rawState
		phase    Phase
		recorded bool
	}{
		"no records yet":        {rawState{File: setup}, PhaseSetupFailed, false},
		"ready":                 {rawState{File: setup, Schema: true, Status: "SETUP DONE"}, PhaseReady, false},
		"stopped":               {rawState{File: setup, Schema: true, Status: "SHRINK STOPPED"}, PhaseStopped, false},
		"killed before removal": {rawState{File: moved, Schema: true, Status: "SHRINK COMPLETE"}, PhaseStarted, true},
		"killed in removal":     {rawState{File: moved + "SHRINK_CATALOG_STARTED:None\n", Schema: true, Status: "SHRINK COMPLETE"}, PhaseUnknown, false},
		"complete":              {rawState{File: moved + "SHRINK_CATALOG_STARTED:None\nSHRINK_CATALOG_DONE:None\n", Schema: true, Status: "SHRINK COMPLETE"}, PhaseComplete, false},
	} {
		state := test.raw.state("gpshrink")
		assert.Equal(t, test.phase, state.Phase, name)
		assert.Equal(t, test.recorded, state.recorded, name)
	}
}

func TestProgressEstimate(t *testing.T) {
	p := Progress{Tables: 4, TablesDone: 1, Bytes: 400, BytesDone: 100}
	p.estimate(0, 0)
	assert.Nil(t, p.RemainingSeconds, "nothing moved yet")
	p.estimate(50, 10)
	require.NotNil(t, p.RemainingSeconds)
	assert.EqualValues(t, 60, *p.RemainingSeconds)
	assert.InDelta(t, 25, p.percent(), 0.1)
	assert.InDelta(t, 50, (&Progress{Tables: 2, TablesDone: 1}).percent(), 0.1, "empty tables")
}

// fakeDB is a cluster without a server.
type fakeDB struct {
	database
	c        *cluster
	state    State
	uses     []tableUse
	largest  []int64
	prepared []string
	dropped  bool
}

func (f *fakeDB) Cluster(context.Context) (*cluster, error) { return f.c, nil }
func (f *fakeDB) State(context.Context) (State, error)      { return f.state, nil }
func (f *fakeDB) Close()                                    {}
func (f *fakeDB) Tables(context.Context, int, bool) ([]tableUse, error) {
	return f.uses, nil
}
func (f *fakeDB) Largest(context.Context, string, int) ([]int64, error) { return f.largest, nil }
func (f *fakeDB) DropRecords(context.Context) error                     { f.dropped = true; return nil }
func (f *fakeDB) MarkStopped(context.Context) error {
	f.prepared = append(f.prepared, "stopped")
	return nil
}
func (f *fakeDB) Prepare(_ context.Context, order string, first []TableRef, size int) error {
	f.prepared = append(f.prepared, fmt.Sprint(order, first, size))
	return nil
}

type fixture struct {
	*Service
	db *fakeDB
	// hosts are the answers of the hosts; a host without one does not answer.
	hosts map[string]string
}

func hostText(name string, lines ...string) string {
	text := `Welcome!
cc.arch=x86_64
cc.os_id=rocky
cc.os_version=9.6
cc.hostname=` + name + `
cc.machine=` + name + `
cc.cpus=8
cc.memory=16000000
cc.time=` + fmt.Sprint(time.Now().Unix()) + `
cc.ports=22
cc.x_version=postgres (Apache Cloudberry) 2.2.0
cc.x_files=a.so b.control
cc.x_reaches=yes
cc.x_setting=open files|524288
cc.x_agent=yes
cc.x_home=/home/gpadmin
cc.x_fs=/home/gpadmin|/|100000000
cc.x_data_kb=1000000
`
	for _, line := range lines {
		text += line + "\n"
	}
	return text + "cc.end=1\n"
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{db: &fakeDB{c: &cluster{Segments: testCluster(2, true), BinDir: "/usr/local/cbdb/bin", Owner: "gpadmin", CanShrink: true}, state: State{Phase: PhaseNone}},
		hosts: map[string]string{}}
	for _, host := range []string{"cdw", "sdw1", "sdw2", "sdw3"} {
		f.hosts[host] = hostText(host, "cc.x_fs=/data/coordinator/gpseg-1|/data|100000000",
			"cc.dir=/data1/primary/gpseg4|missing", "cc.x_fs=/data1/primary/gpseg4|/data1|3000000", "cc.x_fs=/data1/primary/gpseg0|/data1|3000000")
	}
	ops := operations.NewService(config.ClusterOperationsConfig{Enabled: true, StateDir: t.TempDir()}, config.PGConfig{}, zap.NewNop().Sugar(), nil)
	f.Service = NewService(&config.Config{}, ops, nil)
	f.connect = func(context.Context) (database, error) { return f.db, nil }
	f.run = func(_ context.Context, host, script string) (string, error) {
		assert.Contains(t, script, "GPHOME='/usr/local/cbdb'")
		if text, ok := f.hosts[host]; ok {
			return text, nil
		}
		return "", errors.New("Permission denied (publickey).")
	}
	return f
}

func (f *fixture) preview(t *testing.T, r Request) Preview {
	p, err := f.Preview(context.Background(), r)
	require.NoError(t, err)
	return p
}

func addHost() Request {
	return Request{Action: Expand, Expand: ExpandRequest{NewHosts: []string{"sdw3"}, PerNewHost: 1}}
}

func texts(p Preview) string {
	var lines []string
	for _, one := range p.Findings {
		lines = append(lines, one.Level+" "+strings.Join(one.Hosts, ",")+": "+one.Text)
	}
	return strings.Join(lines, "\n")
}

func TestExpandPreview(t *testing.T) {
	f := newFixture(t)
	f.hosts["sdw3"] = strings.Replace(f.hosts["sdw3"], "cc.ports=22", "cc.ports=22 6000", 1)
	p := f.preview(t, addHost())
	assert.Empty(t, p.Blockers)
	assert.Empty(t, texts(p))
	assert.Equal(t, []string{"gpexpand -i {dir}/segments"}, p.Commands)
	assert.Equal(t, "sdw3|sdw3|6001|/data1/primary/gpseg4|11|4|p\nsdw1|sdw1-nic|7002|/data1/mirror/gpseg4|12|4|m\n", p.Files["segments"], "a used port is skipped")

	spec, err := f.Plan(context.Background(), addHost(), p.Hash, "")
	require.NoError(t, err)
	assert.NotEmpty(t, spec.Steps[0].NoCancel)
	assert.Contains(t, string(spec.Params), "gpseg4")

	f.db.c.Segments[3].Status = "d"
	_, err = f.Plan(context.Background(), addHost(), p.Hash, "")
	assert.ErrorIs(t, err, operations.ErrChanged)
}

func TestExpandIsBlocked(t *testing.T) {
	for want, change := range map[string]func(f *fixture){
		"not finished":           func(f *fixture) { f.db.state = State{Utility: "gpexpand", Phase: PhaseStopped} },
		"content 0 on sdw1":      func(f *fixture) { f.db.c.Segments[2].Status = "d" },
		"content -1 on scdw":     func(f *fixture) { f.db.c.Segments[1].Status = "d" },
		"preferred role":         func(f *fixture) { f.db.c.Segments[2].Role, f.db.c.Segments[3].Role = "m", "p" },
		"not in sync":            func(f *fixture) { f.db.c.Segments[2].Mode = "n" },
		"tablespaces of its own": func(f *fixture) { f.db.c.Tablespaces = []string{"fast"} },
		"proxy":                  func(f *fixture) { f.db.c.Interconnect = "proxy" },
		"found errors":           func(f *fixture) { delete(f.hosts, "sdw3") },
	} {
		f := newFixture(t)
		change(f)
		assert.Contains(t, strings.Join(f.preview(t, addHost()).Blockers, "\n"), want)
	}
}

func TestHostChecks(t *testing.T) {
	for want, change := range map[string][2]string{
		"error sdw3: Runs el8":                                                                 {"os_version=9.6", "os_version=8.10"},
		"error sdw3: Cloudberry is not installed":                                              {"cc.x_version=postgres (Apache Cloudberry) 2.2.0", ""},
		"error sdw3: Has postgres (Apache Cloudberry) 2.1.0":                                   {"2.2.0", "2.1.0"},
		"error sdw3: Misses files of extensions or libraries: b.control":                       {" b.control", ""},
		"error sdw3: Cannot reach":                                                             {"cc.x_reaches=yes", ""},
		"error sdw3: Does not know these hosts: sdw1":                                          {"cc.x_home", "cc.x_unknown_host=sdw1\ncc.x_home"},
		"error sdw3: Misses locales":                                                           {"cc.x_home", "cc.x_no_locale=en_US.UTF-8\ncc.x_home"},
		"error sdw3: Misses commands: rsync":                                                   {"cc.x_home", "cc.x_no_tool=rsync\ncc.x_home"},
		"error sdw3: This is the same machine as sdw1":                                         {"cc.hostname=sdw3\ncc.machine=sdw3", "cc.hostname=sdw1\ncc.machine=sdw1"},
		"error sdw3: /data1/primary/gpseg4 is not empty":                                       {"gpseg4|missing", "gpseg4|used"},
		"error sdw3: The directory for /data1/primary/gpseg4 cannot":                           {"cc.x_home", "cc.x_read_only=/data1/primary/gpseg4\ncc.x_home"},
		"error sdw3: Not enough free space on /data1: 977 MB needed":                           {"|/data1|3000000", "|/data1|900000"},
		"warning sdw3: The Command Center agent does not run":                                  {"cc.x_agent=yes", ""},
		"warning sdw3: System settings differ from sdw1: open files is 1024 instead of 524288": {"524288", "1024"},
		"warning sdw3: Is smaller than sdw1":                                                   {"cpus=8", "cpus=4"},
		"warning sdw3: The host calls itself node7":                                            {"cc.hostname=sdw3", "cc.hostname=node7"},
	} {
		f := newFixture(t)
		require.Contains(t, f.hosts["sdw3"], change[0])
		f.hosts["sdw3"] = strings.ReplaceAll(f.hosts["sdw3"], change[0], change[1])
		p := f.preview(t, addHost())
		assert.Contains(t, texts(p), want)
		assert.Equal(t, strings.HasPrefix(want, "error"), len(p.Blockers) > 0, want)
	}
}

func input() string { return inputFile(lastSegments(testCluster(3, true), 4)) }

func TestRollbackSaysWhatItDeletes(t *testing.T) {
	f := newFixture(t)
	_, err := f.Preview(context.Background(), Request{Action: Rollback})
	assert.Error(t, err, "nothing failed")

	f.db.state = State{Utility: "gpexpand", Phase: PhaseSetupFailed, built: true, input: input()}
	assert.NotEmpty(t, f.preview(t, Request{Action: Rollback}).Blockers, "somebody started it by hand")
	started, err := json.Marshal(params{Segments: parseInput(input())})
	require.NoError(t, err)
	f.list = func() []operations.Operation { return []operations.Operation{{Kind: Expand, Params: started}} }
	p := f.preview(t, Request{Action: Rollback})
	assert.Empty(t, p.Blockers)
	assert.Equal(t, "cdw", p.Confirm)
	assert.Len(t, p.Segments, 4)
	assert.Contains(t, strings.Join(p.Changes, "\n"), "deletes the data directories of the 4 new segments")

	f.db.state.input = ""
	assert.NotEmpty(t, f.preview(t, Request{Action: Rollback}).Blockers, "unknown directories")
	f.db.state.input = inputFile(primaries(f.db.c.Segments))
	assert.NotEmpty(t, f.preview(t, Request{Action: Rollback}).Blockers, "directories of the cluster")
}

func TestRedistribute(t *testing.T) {
	f := newFixture(t)
	r := Request{Action: Redistribute, Move: Move{Jobs: 2, Analyze: true, Order: "largest", First: []TableRef{{"shop", 5}}}}
	_, err := f.Preview(context.Background(), r)
	assert.Error(t, err, "there is no expansion")

	f.db.state = State{Utility: "gpexpand", Phase: PhaseStopped, Progress: &Progress{Tables: 5, TablesDone: 2, Bytes: 10 << 30, BytesDone: 4 << 30}}
	f.db.largest = []int64{2 << 30, 1 << 30}
	p := f.preview(t, r)
	assert.Empty(t, p.Blockers)
	assert.Contains(t, p.Changes[0], "Move 3 tables (6.0 GB) to all 4 segments")
	_, err = f.Plan(context.Background(), r, p.Hash, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"largest[{shop 5}] 4"}, f.db.prepared)

	r.Move.Until = time.Now().Add(2 * time.Hour)
	p = f.preview(t, r)
	assert.Equal(t, []string{"gpexpand -n 2 -a -e '" + r.Move.Until.Local().Format("2006-01-02 15:04:05") + "'"}, p.Commands)

	f.db.largest = []int64{40 << 30}
	assert.Contains(t, texts(f.preview(t, r)), "Not enough free space on /data1")

	for _, bad := range []Move{{Jobs: 0, Order: "largest"}, {Jobs: 97, Order: "largest"}, {Jobs: 1, Order: "x"}, {Jobs: 1, Order: "largest", Until: time.Now()}} {
		_, err = f.Preview(context.Background(), Request{Action: Redistribute, Move: bad})
		assert.ErrorAs(t, err, new(InvalidError))
	}
}

func TestShrink(t *testing.T) {
	f := newFixture(t)
	f.db.uses = []tableUse{{Database: "shop", Count: 7, Bytes: 4 << 30, Largest: []int64{1 << 20}}}
	r := Request{Action: Shrink, Target: 2, Move: Move{Jobs: 1}}
	p := f.preview(t, r)
	assert.Empty(t, p.Blockers)
	assert.Equal(t, []string{"gpshrink -i {dir}/segments", "gpshrink -i {dir}/segments -n 1"}, p.Commands)
	assert.Contains(t, strings.Join(p.Changes, "\n"), "Move 7 tables (4.0 GB) to the first 2 of 4 primaries")
	_, err := f.Plan(context.Background(), r, p.Hash, "")
	assert.ErrorAs(t, err, new(operations.InvalidError), "the name must be typed")

	f.db.c.CanShrink = false
	assert.Contains(t, strings.Join(f.preview(t, r).Blockers, "\n"), "can lose data")
	f.db.c.CanShrink = true
	f.db.uses[0].Bytes = 100 << 30
	assert.Contains(t, texts(f.preview(t, r)), "Not enough free space on /data1")
	f.db.uses[0] = tableUse{Database: "shop", Fixed: []string{"files"}}
	assert.Contains(t, strings.Join(f.preview(t, r).Blockers, "\n"), "directory tables: files")

	for _, target := range []int{0, 4, 5} {
		_, err = f.Preview(context.Background(), Request{Action: Shrink, Target: target, Move: Move{Jobs: 1}})
		assert.Error(t, err, target)
	}
}

func TestShrinkGoesOn(t *testing.T) {
	f := newFixture(t)
	f.db.state = State{Utility: "gpshrink", Phase: PhaseStarted, recorded: true, input: inputFile(lastSegments(f.db.c.Segments, 3))}
	r := Request{Action: ContinueOn, Move: Move{Jobs: 1}}
	p := f.preview(t, r)
	assert.Equal(t, []string{"gpshrink -i {dir}/segments -n 1"}, p.Commands)
	assert.Equal(t, f.db.state.input, p.Files["segments"])
	spec, err := f.Plan(context.Background(), r, p.Hash, p.Confirm)
	require.NoError(t, err)
	assert.Contains(t, string(spec.Params), `"target":3`)
	assert.Equal(t, []string{"stopped"}, f.db.prepared, "gpshrink would think that it is done")

	f.db.state.input = strings.Replace(f.db.state.input, "gpseg3", "gpseg9", 1)
	_, err = f.Preview(context.Background(), r)
	assert.ErrorContains(t, err, "does not match")
}

func TestFinish(t *testing.T) {
	f := newFixture(t)
	f.db.state = State{Utility: "gpexpand", Phase: PhaseStopped}
	assert.Error(t, f.Finish(context.Background()))
	assert.False(t, f.db.dropped)
	f.db.state.Phase = PhaseComplete
	assert.NoError(t, f.Finish(context.Background()))
	assert.True(t, f.db.dropped)
}

func TestResultIsNotTheExitCode(t *testing.T) {
	progress := &Progress{Tables: 5, TablesDone: 3}
	assert.False(t, afterMove(State{Phase: PhaseStopped, Progress: progress}, false).OK, "gpexpand ends with 0 when tables failed")
	assert.True(t, afterMove(State{Phase: PhaseStopped, Progress: progress}, true).OK, "the end time was reached")
	assert.True(t, afterMove(State{Phase: PhaseComplete, Progress: progress}, false).OK)

	c := &cluster{Segments: testCluster(3, true)}
	added := params{Segments: lastSegments(c.Segments, 4)}
	assert.True(t, afterSetup(c, State{Phase: PhaseReady}, added).OK)
	assert.False(t, afterSetup(c, State{Phase: PhaseNone}, added).OK)
	assert.False(t, afterSetup(c, State{Phase: PhaseSetupFailed}, added).OK)
	assert.False(t, afterSetup(&cluster{Segments: testCluster(2, true)}, State{Phase: PhaseReady}, added).OK)
	c.Segments[len(c.Segments)-2].Status = "d"
	c.Segments[len(c.Segments)-3].Status = "d"
	assert.False(t, afterSetup(c, State{Phase: PhaseReady}, added).OK, "a primary is down behind a mirror that is down")

	c.Segments = testCluster(2, true)
	assert.True(t, afterShrink(c, State{Phase: PhaseComplete}, params{Target: 4}, false).OK)
	assert.False(t, afterShrink(c, State{Phase: PhaseComplete}, params{Target: 2}, false).OK, "the segments are still there")
	assert.False(t, afterShrink(c, State{Phase: PhaseStopped}, params{Target: 2}, false).OK)
	assert.True(t, afterShrink(c, State{Phase: PhaseStopped}, params{Target: 2}, true).OK)
	assert.True(t, afterShrink(c, State{Phase: PhaseReady}, params{Target: 2}, true).OK, "the time was over after the setup")
}

func TestShrinkStoppedItsServers(t *testing.T) {
	done := operations.Result{OK: true}
	assert.True(t, stillRunning(done, nil, true).OK)
	assert.False(t, stillRunning(done, nil, false).OK, "gpshrink failed after it changed the catalog")
	assert.Contains(t, stillRunning(done, []string{"sdw3:/data/gpseg4"}, true).NextSteps[0], "sdw3:/data/gpseg4")
	f := newFixture(t)
	f.dial = func(_ context.Context, host string, _ uint32) error {
		if host == "sdw1" {
			return errors.New("refused")
		}
		return nil
	}
	assert.Equal(t, []string{"sdw2:/b"}, f.answering(context.Background(), []Segment{
		{Hostname: "sdw1", Address: "sdw1", DataDir: "/a"}, {Hostname: "sdw2", Address: "sdw2", DataDir: "/b"}}))
}

func TestFinishNeedsOperations(t *testing.T) {
	f := newFixture(t)
	f.db.state = State{Utility: "gpexpand", Phase: PhaseComplete}
	f.ops = operations.NewService(config.ClusterOperationsConfig{}, config.PGConfig{}, zap.NewNop().Sugar(), nil)
	assert.ErrorIs(t, f.Finish(context.Background()), operations.ErrDisabled)
	assert.False(t, f.db.dropped)
}

func TestEndTimeWasReached(t *testing.T) {
	until := time.Now()
	early, late := until.Add(-time.Minute), until.Add(time.Second)
	assert.True(t, endedAfter(operations.Operation{Steps: []operations.StepRun{{Finished: &late}}}, until))
	assert.False(t, endedAfter(operations.Operation{Steps: []operations.StepRun{{Finished: &early}}}, until))
	assert.False(t, endedAfter(operations.Operation{Steps: []operations.StepRun{{Finished: &late}}}, time.Time{}))
}

func TestChecks(t *testing.T) {
	f := newFixture(t)
	f.db.uses = []tableUse{{Database: "shop", Count: 2, NoStats: 1}}
	f.backups = func(context.Context) (int, bool, error) { return 6, true, nil }
	f.dial = func(_ context.Context, host string, _ uint32) error {
		if host == "sdw2" {
			return errors.New("refused")
		}
		return nil
	}
	checks, err := f.Checks(context.Background())
	require.NoError(t, err)
	found := map[string]Check{}
	for _, one := range checks {
		found[one.Title] = one
	}
	assert.Equal(t, "ok", found["Segments"].State)
	assert.Contains(t, found["Tables"].Text, "2 in shop")
	assert.Contains(t, found["Statistics"].Text, "1 in shop")
	assert.Contains(t, found["Command Center agents"].Text, "sdw2")
	assert.NotContains(t, found["Command Center agents"].Text, "sdw1")
	assert.Contains(t, found["Backups"].Text, "from 6 segments, now there are 4")
}

func TestItemsOfTheSetup(t *testing.T) {
	assert.Less(t, *State{Phase: PhaseSetupFailed, Step: "BUILD_SEGMENTS_DONE"}.items(Expand)[0].Percent, 100.0)
	assert.Equal(t, 100.0, *State{Phase: PhaseReady}.items(Expand)[0].Percent, "gpexpand removed its status file")
}

func TestPreparedPartitionsAreNotDone(t *testing.T) {
	f := newFixture(t)
	f.db.state = State{Utility: "gpexpand", Phase: PhaseStopped, Progress: &Progress{Tables: 14, TablesDone: 7}}
	checks, err := f.Checks(context.Background()) // the catalog has no table with another size
	require.NoError(t, err)
	assert.Contains(t, checks, Check{"Tables", "warning", "7 of 14 tables still have to move to the new segments."})
}
