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

package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/apache/cloudberry-command-center/internal/operations"
)

const gb = 1 << 30

// fakeCluster is a cluster and its hosts.
type fakeCluster struct {
	segments []Segment
	streams  map[int]Stream
	sessions []Session
	sizeErr  error
	busy     string
	// changed replaces the segments after they were read once.
	changed []Segment
	help    string
	hosts   map[string]hostReport
}

func (f *fakeCluster) Segments(context.Context) ([]Segment, error) {
	segments := slices.Clone(f.segments)
	if f.changed != nil {
		f.segments = f.changed
	}
	return segments, nil
}
func (f *fakeCluster) Streams(context.Context) (map[int]Stream, error) { return f.streams, nil }
func (f *fakeCluster) Sessions(context.Context) ([]Session, error)     { return f.sessions, nil }
func (f *fakeCluster) Probe(context.Context)                           {}
func (f *fakeCluster) Close()                                          {}
func (f *fakeCluster) Home(context.Context) (string, error)            { return "/opt/db", nil }
func (f *fakeCluster) Busy(string) string                              { return f.busy }

func (f *fakeCluster) Sizes(context.Context) (map[int]int64, error) {
	return map[int]int64{0: 10 * gb, 1: 10 * gb}, f.sizeErr
}

func (f *fakeCluster) service() *Service {
	return &Service{
		runner:  f,
		connect: func(context.Context) (database, error) { return f, nil },
		inspect: func(_ context.Context, host, _ string, _ []string) hostReport {
			report, ok := f.hosts[host]
			if !ok {
				return hostReport{Error: "No route to host"}
			}
			return report
		},
		help:   func(string) string { return f.help },
		settle: 20 * time.Millisecond, interval: time.Millisecond,
	}
}

// newCluster has two segments on two hosts, a standby and a spare host.
func newCluster() *fakeCluster {
	data := directory{Kind: "data", Writable: true, Filesystem: "/dev/sda", Free: 100 * gb, Used: 10 * gb}
	missing := func(parent string) directory {
		return directory{Kind: "missing", Parent: parent, Writable: true, Filesystem: "/dev/sda", Free: 100 * gb}
	}
	return &fakeCluster{
		segments: []Segment{
			{1, -1, "p", "p", "u", "n", "cdw", "cdw", 5432, "/data/c/gpseg-1"},
			{6, -1, "m", "m", "u", "s", "scdw", "scdw", 5432, "/data/c/gpseg-1"},
			{2, 0, "p", "p", "u", "s", "sdw1", "sdw1-1", 6000, "/data/p/gpseg0"},
			{4, 0, "m", "m", "u", "s", "sdw2", "sdw2-1", 7000, "/data/m/gpseg0"},
			{3, 1, "p", "p", "u", "s", "sdw2", "sdw2-1", 6000, "/data/p/gpseg1"},
			{5, 1, "m", "m", "u", "s", "sdw1", "sdw1-1", 7000, "/data/m/gpseg1"},
		},
		streams: map[int]Stream{-1: {State: "streaming", Sync: "sync"}},
		hosts: map[string]hostReport{
			"cdw":  {Software: true, Directories: map[string]directory{"/data/c/gpseg-1": data}},
			"scdw": {Software: true, Directories: map[string]directory{"/data/c/gpseg-1": data}},
			"sdw1": {Software: true, Directories: map[string]directory{"/data/p/gpseg0": data, "/data/m/gpseg1": data}},
			"sdw2": {Software: true, Directories: map[string]directory{"/data/p/gpseg1": data, "/data/m/gpseg0": data}},
			"sdw3": {Software: true, Directories: map[string]directory{
				"/data/p/gpseg1": missing("/data/p"), "/data/m/gpseg0": missing("/data/m"), "/data/c/gpseg-1": missing("/data/c"),
			}},
		},
	}
}

func (f *fakeCluster) set(dbid int, change func(*Segment)) {
	i := slices.IndexFunc(f.segments, func(s Segment) bool { return s.DBID == dbid })
	change(&f.segments[i])
}

// failHost is what FTS does after sdw2 is lost.
func (f *fakeCluster) failHost() {
	f.set(4, func(s *Segment) { s.Status, s.Mode = "d", "n" })
	f.set(3, func(s *Segment) { s.Role, s.Status, s.Mode = "m", "d", "n" })
	f.set(5, func(s *Segment) { s.Role, s.Mode = "p", "n" })
	f.set(2, func(s *Segment) { s.Mode = "n" })
}

func prepare(t *testing.T, f *fakeCluster, req Request) (Preview, operations.Spec) {
	t.Helper()
	preview, spec, err := f.service().Prepare(t.Context(), req)
	require.NoError(t, err)
	return preview, spec
}

func refused(t *testing.T, f *fakeCluster, req Request, text string) {
	t.Helper()
	_, _, err := f.service().Prepare(t.Context(), req)
	var invalid operations.InvalidError
	require.ErrorAs(t, err, &invalid)
	assert.Contains(t, err.Error(), text)
}

func TestRecoverInPlace(t *testing.T) {
	f := newCluster()
	f.failHost()
	req := Request{Action: ActionRecover, DBIDs: []int{4}, Mode: ModeIncremental}
	preview, _ := prepare(t, f, req)
	assert.Empty(t, preview.Blockers)
	assert.Empty(t, preview.Confirm)
	assert.Equal(t, []string{"gprecoverseg -a -i {dir}/segments.conf"}, preview.Commands)
	assert.Equal(t, "sdw2-1|7000|/data/m/gpseg0\n", preview.Files["segments.conf"])
	assert.Equal(t, "sdw1:6000", preview.Segments[0].Peer)
	assert.Contains(t, strings.Join(preview.Warnings, " "), "1 other failed segment stays down.")

	req.DBIDs, req.Mode = []int{3, 4}, ModeFull
	preview, spec := prepare(t, f, req)
	assert.Empty(t, preview.Blockers)
	assert.Equal(t, "sdw2", preview.Confirm)
	assert.Equal(t, []string{"gprecoverseg -a -i {dir}/segments.conf -F"}, preview.Commands)
	assert.Contains(t, strings.Join(preview.Warnings, " "), "Rebalance")
	assert.Empty(t, spec.Steps[0].NoCancel)

	refused(t, f, Request{Action: ActionRecover, Mode: ModeFull}, "at least one")
	refused(t, f, Request{Action: ActionRecover, Mode: ModeFull, DBIDs: []int{2}}, "not down any more")
	refused(t, f, Request{Action: ActionRecover, Mode: ModeFull, DBIDs: []int{99}}, "does not exist")
	refused(t, f, Request{Action: ActionRecover, Mode: ModeDifferential, DBIDs: []int{4}}, "no differential")
	refused(t, f, Request{Action: "drop"}, "no such action")
	f.help = "[--differential]"
	preview, _ = prepare(t, f, Request{Action: ActionRecover, Mode: ModeDifferential, DBIDs: []int{4}})
	assert.Equal(t, []string{"gprecoverseg -a -i {dir}/segments.conf --differential"}, preview.Commands)
}

func TestRecoverIsBlocked(t *testing.T) {
	for name, test := range map[string]struct {
		mode   string
		change func(*fakeCluster)
		want   string
	}{
		"host is down":   {ModeFull, func(f *fakeCluster) { delete(f.hosts, "sdw2") }, "No route to host"},
		"peer host down": {ModeFull, func(f *fakeCluster) { delete(f.hosts, "sdw1") }, "peer host sdw1"},
		"peer is down":   {ModeFull, func(f *fakeCluster) { f.set(2, func(s *Segment) { s.Status = "d" }) }, "peer is down too"},
		"data is lost": {ModeIncremental, func(f *fakeCluster) {
			f.hosts["sdw2"].Directories["/data/m/gpseg0"] = directory{Kind: "missing", Writable: true}
		}, "Only a full recovery"},
		"no software": {ModeFull, func(f *fakeCluster) {
			report := f.hosts["sdw2"]
			report.Software = false
			f.hosts["sdw2"] = report
		}, "no database software"},
		"not writable": {ModeFull, func(f *fakeCluster) {
			f.hosts["sdw2"].Directories["/data/m/gpseg0"] = directory{Kind: "missing", Parent: "/data/m"}
		}, "/data/m on sdw2 cannot be written"},
		"disk is full": {ModeFull, func(f *fakeCluster) {
			f.hosts["sdw2"].Directories["/data/m/gpseg0"] = directory{Kind: "missing", Writable: true, Filesystem: "/dev/sda", Free: gb}
		}, "about 10.0 GB is needed, 1.0 GB is free"},
		"other utility": {ModeFull, func(f *fakeCluster) { f.busy = "gpstop runs" }, "gpstop runs"},
		"odd directory": {ModeFull, func(f *fakeCluster) { f.set(4, func(s *Segment) { s.DataDir = "/data/m/$(id)" }) }, "cannot handle"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCluster()
			f.set(4, func(s *Segment) { s.Status, s.Mode = "d", "n" })
			test.change(f)
			preview, _ := prepare(t, f, Request{Action: ActionRecover, DBIDs: []int{4}, Mode: test.mode})
			assert.Contains(t, strings.Join(preview.Blockers, " ")+preview.Segments[0].Problem, test.want)
			assert.Error(t, preview.Check(preview.Hash, preview.Confirm))
		})
	}
}

func TestRecoverToAnotherHost(t *testing.T) {
	f := newCluster()
	f.failHost()
	delete(f.hosts, "sdw2")
	req := Request{Action: ActionRecover, DBIDs: []int{3, 4}, Mode: ModeFull, NewHosts: map[string]string{"sdw2": "sdw3"}}
	preview, spec := prepare(t, f, req)
	assert.Empty(t, preview.Blockers)
	assert.Equal(t, []string{"gprecoverseg -a -p sdw3"}, preview.Commands)
	assert.Equal(t, "sdw2", preview.Confirm)
	assert.Equal(t, []int{6000, 6001}, []int{preview.Segments[0].NewPort, preview.Segments[1].NewPort})
	var p params
	require.NoError(t, json.Unmarshal(spec.Params, &p))
	assert.Equal(t, "sdw3", p.Segments[0].Host)

	// Another segment fails while the hosts are checked.
	f.changed = slices.Clone(f.segments)
	f.changed[5].Status = "d"
	before := slices.Clone(f.segments)
	_, _, err := f.service().Prepare(t.Context(), req)
	assert.ErrorIs(t, err, operations.ErrChanged)
	f.segments, f.changed = before, nil

	// Both copies would be on one host.
	req.NewHosts = map[string]string{"sdw2": "sdw1"}
	preview, _ = prepare(t, f, req)
	assert.Equal(t, []string{"2 of 2 segments cannot be recovered this way. The list below says why."}, preview.Blockers)
	assert.Contains(t, preview.Segments[0].Problem, "has the other copy already")

	req.NewHosts = map[string]string{"sdw2": "sdw3;id"}
	refused(t, f, req, "name of the new host")
	req.NewHosts = map[string]string{"sdw2": "sdw2"}
	refused(t, f, req, "another host")
	req.NewHosts = map[string]string{"sdw9": "sdw3"}
	refused(t, f, req, "each failed host")
	req.NewHosts, req.DBIDs = map[string]string{"sdw2": "sdw3"}, []int{4}
	refused(t, f, req, "all failed segments at once")
	req.Mode = ModeIncremental
	refused(t, f, req, "Only a full recovery")
}

// The hash changes with the plan, but not with numbers that always change.
func TestHash(t *testing.T) {
	f := newCluster()
	f.failHost()
	req := Request{Action: ActionRecover, DBIDs: []int{4}, Mode: ModeIncremental}
	first, _ := prepare(t, f, req)
	f.sizeErr = errors.New("canceled")
	f.busy = "gpstop runs"
	second, _ := prepare(t, f, req)
	assert.Equal(t, first.Hash, second.Hash)
	f.hosts["sdw2"].Directories["/data/m/gpseg0"] = directory{Kind: "missing", Writable: true}
	second, _ = prepare(t, f, req)
	assert.ErrorIs(t, second.Check(first.Hash, ""), operations.ErrChanged)
}

func TestRebalance(t *testing.T) {
	f := newCluster()
	preview, _ := prepare(t, f, Request{Action: ActionRebalance})
	assert.Contains(t, preview.Blockers[0], "preferred role already")

	f.set(3, func(s *Segment) { s.Role = "m" })
	f.set(5, func(s *Segment) { s.Role = "p" })
	f.sessions = []Session{{ID: 7}}
	preview, spec := prepare(t, f, Request{Action: ActionRebalance})
	assert.Empty(t, preview.Blockers)
	assert.Len(t, preview.Sessions, 1)
	assert.Equal(t, []string{"gprecoverseg -a -r"}, preview.Commands)
	assert.NotEmpty(t, spec.Steps[0].NoCancel)

	f.set(4, func(s *Segment) { s.Mode = "n" })
	preview, _ = prepare(t, f, Request{Action: ActionRebalance})
	assert.Contains(t, strings.Join(preview.Blockers, " "), "1 mirror is not in sync yet.")
	f.set(4, func(s *Segment) { s.Status = "d" })
	delete(f.hosts, "sdw2")
	preview, _ = prepare(t, f, Request{Action: ActionRebalance})
	assert.Contains(t, strings.Join(preview.Blockers, " "), "1 segment is down. Recover first.")
	assert.Contains(t, strings.Join(preview.Blockers, " "), "sdw2 does not answer")
}

func TestStartStandby(t *testing.T) {
	f := newCluster()
	preview, _ := prepare(t, f, Request{Action: ActionStandbyStart})
	assert.Contains(t, preview.Blockers[0], "receives changes already")
	f.streams = nil
	preview, _ = prepare(t, f, Request{Action: ActionStandbyStart})
	assert.Empty(t, preview.Blockers)
	assert.Equal(t, []string{"gpinitstandby -a -n"}, preview.Commands)
	f.hosts["scdw"].Directories["/data/c/gpseg-1"] = directory{Kind: "missing"}
	preview, _ = prepare(t, f, Request{Action: ActionStandbyStart})
	assert.Contains(t, preview.Blockers[0], "is lost")
	f.segments = slices.Delete(f.segments, 1, 2)
	refused(t, f, Request{Action: ActionStandbyStart}, "no standby coordinator")
}

func TestCreateStandby(t *testing.T) {
	f := newCluster()
	req := Request{Action: ActionStandbyCreate, StandbyHost: "scdw", StandbyPort: 5432, StandbyDataDir: "/data/c/gpseg-1"}
	f.hosts["scdw"].Directories["/data/c/gpseg-1"] = directory{Kind: "data", Parent: "/data/c", Writable: true, Used: 10 * gb}
	preview, spec := prepare(t, f, req)
	assert.Empty(t, preview.Blockers)
	assert.Equal(t, "scdw", preview.Confirm)
	assert.Equal(t, []string{"gpinitstandby -a -r", "gpinitstandby -a -s scdw -S /data/c/gpseg-1 -P 5432"}, preview.Commands)
	assert.False(t, spec.Steps[0].ContinueOnError)

	// The old host is lost, so its part may fail.
	delete(f.hosts, "scdw")
	preview, _ = prepare(t, f, req)
	assert.Contains(t, preview.Blockers[0], "scdw does not answer")
	inside := req
	inside.StandbyDataDir = "/data/c/gpseg-1/new"
	f.hosts["scdw"] = hostReport{Software: true}
	preview, _ = prepare(t, f, inside)
	assert.Contains(t, preview.Blockers[0], "inside the data directory")
	delete(f.hosts, "scdw")
	req.StandbyHost = "sdw3"
	preview, spec = prepare(t, f, req)
	assert.Empty(t, preview.Blockers)
	assert.True(t, spec.Steps[0].ContinueOnError)
	assert.Contains(t, strings.Join(preview.Warnings, " "), "stay there")

	// gpinitstandby would refuse after the old standby is gone.
	delete(f.hosts, "sdw1")
	preview, _ = prepare(t, f, req)
	assert.Contains(t, preview.Blockers[0], "sdw1 does not answer")

	f = newCluster()
	f.segments = slices.Delete(f.segments, 1, 2)
	req.StandbyHost = "cdw"
	preview, spec = prepare(t, f, req)
	assert.Len(t, spec.Steps, 1)
	assert.Empty(t, preview.Confirm)
	assert.Contains(t, strings.Join(preview.Blockers, " "), "Port 5432 on cdw is used")
	assert.Contains(t, strings.Join(preview.Blockers, " "), "exists on cdw already")
	req.StandbyHost = "sdw3"
	f.hosts["sdw3"].Directories["/data/c/gpseg-1"] = directory{Kind: "missing", Parent: "/data", Writable: true, Free: 100 * gb}
	preview, _ = prepare(t, f, req)
	assert.Equal(t, []string{"/data/c does not exist on sdw3. Create it first."}, preview.Blockers)

	for _, bad := range []Request{
		{StandbyHost: "-x", StandbyPort: 5432, StandbyDataDir: "/a"},
		{StandbyHost: "a", StandbyPort: 80, StandbyDataDir: "/a"},
		{StandbyHost: "a", StandbyPort: 5432, StandbyDataDir: "/a b"},
		{StandbyHost: "a", StandbyPort: 5432, StandbyDataDir: "/a/../b"},
		{StandbyHost: "a", StandbyPort: 5432, StandbyDataDir: "/a'"},
	} {
		bad.Action = ActionStandbyCreate
		refused(t, f, bad, "")
	}
}

func operation(t *testing.T, p params, state operations.State) operations.Operation {
	t.Helper()
	data, err := json.Marshal(p)
	require.NoError(t, err)
	return operations.Operation{State: state, Params: data}
}

func TestCheckRecover(t *testing.T) {
	f := newCluster()
	f.failHost()
	op := operation(t, params{Mode: ModeIncremental, Segments: []Segment{f.segments[3], f.segments[4]}}, operations.StateSucceeded)
	result, err := f.service().checkRecover(t.Context(), op)
	require.NoError(t, err)
	assert.False(t, result.OK)
	assert.Contains(t, result.Message, "2 segments are still down: Segment 0 on sdw2, Segment 1 on sdw2.")
	assert.Contains(t, strings.Join(result.NextSteps, " "), "full recovery")

	f.set(4, func(s *Segment) { s.Status = "u" })
	f.set(3, func(s *Segment) { s.Status, s.Mode = "u", "s" })
	result, err = f.service().checkRecover(t.Context(), op)
	require.NoError(t, err)
	assert.True(t, result.OK)
	assert.Contains(t, result.Message, "1 segment is still catching up: Segment 0 on sdw2.")
	assert.Contains(t, strings.Join(result.NextSteps, " "), "Rebalance")
}

func TestRecoverProgress(t *testing.T) {
	f := newCluster()
	f.failHost()
	lag := int64(2048)
	f.streams[1] = Stream{State: "catchup", LagBytes: &lag}
	f.set(3, func(s *Segment) { s.Status = "u" })
	op := operation(t, params{Segments: []Segment{f.segments[3], f.segments[4]}}, operations.StateRunning)
	items := f.service().recoverProgress(t.Context(), op, []string{"sdw2 (dbid 4): 1234/5678 kB (21%), 0/1 tablespace (.../base/1/2  )"})
	require.Len(t, items, 2)
	assert.Equal(t, "Copying", items[0].State)
	assert.Equal(t, "1234/5678 kB (21%)", items[0].Detail)
	assert.InDelta(t, 21, *items[0].Percent, 0)
	assert.Equal(t, operations.Item{Name: "Segment 1 on sdw2", State: "Catching up", Detail: "2.0 KB to go"}, items[1])
	assert.Equal(t, "Waiting", f.service().recoverProgress(t.Context(), op, nil)[0].State)
}

func TestCheckRebalance(t *testing.T) {
	f := newCluster()
	op := operation(t, params{}, operations.StateSucceeded)
	result, err := f.service().checkRebalance(t.Context(), op)
	require.NoError(t, err)
	assert.True(t, result.OK)
	f.failHost()
	result, err = f.service().checkRebalance(t.Context(), op)
	require.NoError(t, err)
	assert.False(t, result.OK)
	assert.Contains(t, result.Message, "2 segments are down.")
}

func TestCheckStandby(t *testing.T) {
	f := newCluster()
	op := operation(t, params{Host: "scdw", Port: 5432}, operations.StateSucceeded)
	result, err := f.service().checkStandby(t.Context(), op)
	require.NoError(t, err)
	assert.True(t, result.OK)
	f.streams = nil
	result, _ = f.service().checkStandby(t.Context(), op)
	assert.Contains(t, result.Message, "does not receive changes")
	result, _ = f.service().checkStandby(t.Context(), operation(t, params{Host: "sdw3", Port: 5432}, operations.StateFailed))
	assert.Contains(t, result.Message, "still the one on scdw:5432")
	f.segments = slices.Delete(f.segments, 1, 2)
	result, _ = f.service().checkStandby(t.Context(), op)
	assert.False(t, result.OK)
	assert.Contains(t, result.Message, "no standby coordinator now")
}

func TestState(t *testing.T) {
	f := newCluster()
	f.failHost()
	state, err := f.service().State(t.Context())
	require.NoError(t, err)
	assert.True(t, state.Mirrored)
	assert.Equal(t, 4, state.Segments)
	assert.Len(t, state.Down, 2)
	assert.Len(t, state.Switched, 1)
	assert.Equal(t, "scdw", state.Standby.Host)
	assert.NotNil(t, state.StandbyStream)
}

func TestParseReport(t *testing.T) {
	report := parseReport("Welcome!\ncc.software\n" +
		"cc.dir\t/data/a\tdata\t/data/a\tyes\t/dev/sda1\t2048\t10\n" +
		"cc.dir\t/data/b\tmissing\t/data\tno\t/dev/sda1\t2048\t-1\n")
	assert.True(t, report.Software)
	assert.Equal(t, directory{Kind: "data", Parent: "/data/a", Writable: true, Filesystem: "/dev/sda1", Free: 2 << 20, Used: 10240}, report.Directories["/data/a"])
	assert.Equal(t, int64(-1), report.Directories["/data/b"].Used)
	assert.False(t, report.Directories["/data/b"].Writable)
}
