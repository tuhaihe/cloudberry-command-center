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

package logerrors

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
	"github.com/apache/cloudberry-command-center/internal/config"
)

// testHost is a host with one instance and a fake /proc.
type testHost struct {
	t       *testing.T
	proc    string
	dataDir string
	cfg     config.LogErrorsConfig
	now     time.Time
	files   int
}

func newTestHost(t *testing.T) *testHost {
	root := t.TempDir()
	h := &testHost{t: t, proc: filepath.Join(root, "proc"), dataDir: filepath.Join(root, "gpseg0"), now: time.Now()}
	h.cfg = config.DefaultLogErrorsConfig()
	h.cfg.StateFile = filepath.Join(root, "state.json")
	h.write("postgresql.conf", "#log_filename = 'x'\nport=6000\nlog_timezone = 'UTC'\t\t# comment\ngp_contentid=0\n")
	h.write("internal.auto.conf", "gp_dbid=2\n")
	h.write("postmaster.pid", "100\n/x\n1000\n6000\n")
	h.addProcess("100", "/usr/local/cloudberry-db/bin/postgres\x00-D\x00"+h.dataDir+"\x00-c\x00gp_role=execute\x00")
	h.addProcess("101", "postgres:  6000, logger process\x00\x00\x00")
	h.addProcess("102", "psql\x00-D\x00/nowhere\x00")
	return h
}

func (h *testHost) addProcess(pid, cmdline string) {
	dir := filepath.Join(h.proc, pid)
	require.NoError(h.t, os.MkdirAll(dir, 0o700))
	require.NoError(h.t, os.WriteFile(filepath.Join(dir, "cmdline"), []byte(cmdline), 0o600))
}

func (h *testHost) write(name, content string) {
	path := filepath.Join(h.dataDir, name)
	require.NoError(h.t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(h.t, os.WriteFile(path, []byte(content), 0o600))
}

// rotate makes the server write to a new file and returns its name.
func (h *testHost) rotate() string {
	h.files++
	name := fmt.Sprintf("log/gpdb-2026-12-24_%06d.csv", h.files)
	h.write(name, "")
	h.write("current_logfiles", "stderr "+name+"\n")
	return name
}

// log appends to a file. The modification times follow the order of the calls.
func (h *testHost) log(name, text string) {
	path := filepath.Join(h.dataDir, name)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(h.t, err)
	_, err = f.WriteString(text)
	require.NoError(h.t, err)
	require.NoError(h.t, f.Close())
	h.now = h.now.Add(time.Second)
	require.NoError(h.t, os.Chtimes(path, h.now, h.now))
}

func (h *testHost) start() *Collector {
	c := NewCollector(h.cfg, zap.NewNop().Sugar())
	c.procRoot = h.proc
	require.NoError(h.t, c.load())
	return c
}

func (h *testHost) cycle(c *Collector) *pb.GetLogErrorsResponse {
	h.now = h.now.Add(saveInterval)
	c.cycle(context.Background(), h.now)
	return c.Fetch(&pb.GetLogErrorsReq{})
}

func (h *testHost) error(query string) string {
	return line(h.now.UTC(), query, "ERROR", "22012", "division by zero")
}

func total(response *pb.GetLogErrorsResponse) (n int64) {
	for _, g := range response.Groups {
		n += g.Count
	}
	return n
}

func TestCollectorGroups(t *testing.T) {
	h := newTestHost(t)
	file := h.rotate()
	h.log(file, h.error("con16,cmd2")+h.error("con16,cmd2")+h.error("con16,cmd3")+
		line(h.now.UTC(), "con17,", "FATAL", "28P01", "password authentication failed for user \"bob\"")+
		line(h.now.UTC(), "con18,", "FATAL", "28P01", "password authentication failed for user \"eve\""))
	response := h.cycle(h.start())

	require.Empty(t, response.Error)
	require.Len(t, response.Groups, 3)
	query := response.Groups[0]
	assert.EqualValues(t, 16, query.Ssid)
	assert.EqualValues(t, 2, query.Ccnt)
	assert.EqualValues(t, 2, query.Count)
	assert.EqualValues(t, 2, query.Dbid)
	assert.EqualValues(t, 1000, query.PostmasterStart)
	require.Len(t, query.Samples, 1, "equal messages are kept once")
	assert.Equal(t, "alice", query.Samples[0].User)
	assert.Empty(t, query.Samples[0].Detail+query.Samples[0].Context+query.Samples[0].Statement, "SQL text needs capture_statement")

	logins := response.Groups[2]
	assert.Zero(t, logins.Ssid, "a failed login is a server event")
	assert.EqualValues(t, 2, logins.Count)
	assert.Len(t, logins.Samples, 2)

	require.Len(t, response.Sources, 1)
	assert.Equal(t, filepath.Join(h.dataDir, file), response.Sources[0].LogFile)
	assert.Empty(t, response.Sources[0].Error)
}

func TestCollectorCapturesStatementOnRequest(t *testing.T) {
	h := newTestHost(t)
	h.cfg.CaptureStatement = true
	h.log(h.rotate(), h.error("con16,cmd2"))
	sample := h.cycle(h.start()).Groups[0].Samples[0]
	assert.Contains(t, sample.Statement, "select 1/a")
	assert.Equal(t, "some detail", sample.Detail)

	h.cfg.CaptureStatement = false
	sample = h.start().Fetch(&pb.GetLogErrorsReq{}).Groups[0].Samples[0]
	assert.Empty(t, sample.Statement+sample.Detail, "turning it off also removes what was saved")
}

func TestCollectorMinLevel(t *testing.T) {
	h := newTestHost(t)
	h.cfg.MinLevel = "fatal"
	h.log(h.rotate(), h.error("con1,cmd1")+line(h.now.UTC(), ",", "PANIC", "XX000", "boom"))
	response := h.cycle(h.start())
	require.Len(t, response.Groups, 1)
	assert.Equal(t, "PANIC", response.Groups[0].Severity)
}

func TestCollectorSeparatesQueriesOfAnotherServerStart(t *testing.T) {
	h := newTestHost(t)
	file := h.rotate()
	h.log(file, h.error("con16,cmd2"))
	c := h.start()
	h.cycle(c)
	h.write("postmaster.pid", "100\n/x\n2000\n6000\n")
	h.log(file, h.error("con16,cmd2"))
	assert.Len(t, h.cycle(c).Groups, 2)
}

func TestCollectorFollowsRotation(t *testing.T) {
	h := newTestHost(t)
	first := h.rotate()
	h.log(first, h.error("con1,cmd1"))
	c := h.start()
	assert.EqualValues(t, 1, total(h.cycle(c)))

	// The rest of the old file, two rotations between two reads, and a CSV file
	// of somebody else.
	h.log(first, h.error("con1,cmd1"))
	h.log(h.rotate(), h.error("con1,cmd1"))
	third := h.rotate()
	h.log(third, h.error("con1,cmd1"))
	h.write("log/export.csv", "")
	h.log("log/export.csv", h.error("con9,cmd9"))
	assert.EqualValues(t, 4, total(h.cycle(c)))

	h.log(third, h.error("con1,cmd1"))
	assert.EqualValues(t, 5, total(h.cycle(c)))

	// Somebody renames the file while the server goes on writing to it.
	renamed := "log/gpdb-renamed.csv"
	require.NoError(t, os.Rename(filepath.Join(h.dataDir, third), filepath.Join(h.dataDir, renamed)))
	h.log(renamed, h.error("con1,cmd1"))
	assert.EqualValues(t, 6, total(h.cycle(c)))
	require.NoError(t, os.Rename(filepath.Join(h.dataDir, renamed), filepath.Join(h.dataDir, third)))
	assert.EqualValues(t, 6, total(h.cycle(c)))

	// log_truncate_on_rotation writes to the same file again.
	require.NoError(t, os.Truncate(filepath.Join(h.dataDir, third), 0))
	h.log(third, line(h.now.UTC(), "con2,cmd1", "ERROR", "22012", "x"))
	assert.EqualValues(t, 7, total(h.cycle(c)))

	// The same, but the file is longer than before at the next read.
	require.NoError(t, os.Truncate(filepath.Join(h.dataDir, third), 0))
	h.log(third, h.error("con1,cmd1")+h.error("con1,cmd1")+h.error("con1,cmd1"))
	assert.EqualValues(t, 10, total(h.cycle(c)))

	// The file is removed, the next one follows. It can get the same inode.
	require.NoError(t, os.Remove(filepath.Join(h.dataDir, third)))
	h.log(h.rotate(), h.error("con1,cmd1"))
	response := h.cycle(c)
	assert.EqualValues(t, 11, total(response))
	assert.Zero(t, response.Sources[0].MalformedRecords)
}

func TestCollectorRestartNeitherLosesNorRepeats(t *testing.T) {
	h := newTestHost(t)
	file := h.rotate()
	partial := h.error("con1,cmd2")
	h.log(file, h.error("con1,cmd1")+partial[:100])
	first := h.start()
	before := h.cycle(first) // saves the state

	// Read but not saved: a crash follows.
	h.log(file, partial[100:])
	first.lastSave = h.now.Add(time.Hour)
	assert.EqualValues(t, 2, total(h.cycle(first)))

	h.log(file, h.error("con1,cmd3"))
	h.log(h.rotate(), h.error("con1,cmd4"))
	second := h.start()
	second.epoch += "x" // two starts in one test can get the same clock
	h.cycle(second)
	after := second.Fetch(&pb.GetLogErrorsReq{Epoch: before.Epoch, AfterSeq: 100})
	assert.NotEqual(t, before.Epoch, after.Epoch)
	assert.EqualValues(t, 4, total(after), "a cursor of another epoch returns everything")
	assert.Len(t, after.Groups, 4)

	info, err := os.Stat(h.cfg.StateFile)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestCollectorReadsAfterServerStopped(t *testing.T) {
	h := newTestHost(t)
	file := h.rotate()
	h.log(file, h.error("con1,cmd1"))
	c := h.start()
	h.cycle(c)
	h.log(file, line(h.now.UTC(), ",", "PANIC", "XX000", "out of disk"))
	for _, path := range []string{filepath.Join(h.proc, "100"), filepath.Join(h.dataDir, "current_logfiles"), filepath.Join(h.dataDir, "postmaster.pid")} {
		require.NoError(t, os.RemoveAll(path))
	}
	h.now = h.now.Add(discoveryInterval)
	assert.EqualValues(t, 2, total(h.cycle(c)))
}

func TestCollectorBoundsReadingAndSkips(t *testing.T) {
	h := newTestHost(t)
	h.cfg.MaxReadBytes = 1 << 20
	h.cfg.Retention = 1000 * time.Hour
	file := h.rotate()
	h.log(file, h.error("con1,cmd1"))
	c := h.start()
	h.cycle(c)

	record := h.error("con2,cmd2")
	block := strings.Repeat(record, 1<<20/len(record)+1)
	h.log(file, strings.Repeat(block, 3))
	before := c.instances[0].parser.offset
	response := h.cycle(c)
	assert.EqualValues(t, 1<<20, c.instances[0].parser.offset-before)
	assert.Positive(t, response.Sources[0].BacklogBytes)
	assert.Zero(t, response.Sources[0].SkippedBytes)

	// Far behind, over a rotation: the oldest part is skipped and counted.
	h.log(file, strings.Repeat(block, 3))
	last := h.rotate()
	h.log(last, block)
	for range 5 {
		response = h.cycle(c)
	}
	source := response.Sources[0]
	assert.Zero(t, source.BacklogBytes)
	assert.Positive(t, source.SkippedBytes)
	assert.Zero(t, source.MalformedRecords)
	assert.True(t, strings.HasSuffix(source.LogFile, last))
	written := int64(7 * len(block))
	read := (total(response) - 1) * int64(len(record))
	assert.InDelta(t, written-source.SkippedBytes, read, float64(2*len(record)))
}

func TestCollectorSharesReadingBetweenInstances(t *testing.T) {
	h := newTestHost(t)
	h.cfg.MaxReadBytes = turnBytes // one turn per cycle
	h.log(h.rotate(), strings.Repeat(h.error("con1,cmd1"), 4000))
	busy := h.dataDir
	h.dataDir += "x"
	for _, name := range []string{"postgresql.conf", "postmaster.pid"} {
		raw, err := os.ReadFile(filepath.Join(busy, name))
		require.NoError(t, err)
		h.write(name, string(raw))
	}
	h.addProcess("200", "/bin/postgres\x00-D\x00"+h.dataDir+"\x00")
	h.log(h.rotate(), strings.Repeat(h.error("con2,cmd1"), 4000))
	c := h.start()
	h.cycle(c)
	h.cycle(c)
	for _, in := range c.instances {
		assert.EqualValues(t, turnBytes, in.parser.offset, in.DataDir)
	}
}

func TestCollectorDoesNotBlockOnFIFO(t *testing.T) {
	h := newTestHost(t)
	h.log(h.rotate(), h.error("con1,cmd1"))
	fake := h.dataDir + "-fake"
	require.NoError(t, os.Mkdir(fake, 0o700))
	require.NoError(t, syscall.Mkfifo(filepath.Join(fake, "postgresql.conf"), 0o600))
	h.addProcess("200", "/tmp/postgres\x00-D\x00"+fake+"\x00")
	response := h.cycle(h.start())
	assert.EqualValues(t, 1, total(response))
	assert.Contains(t, response.Sources[1].Error, "not a regular file")
}

func TestCollectorAppliesLowerLimitsAfterRestart(t *testing.T) {
	h := newTestHost(t)
	text := ""
	for i := range 20 {
		text += line(h.now.UTC(), fmt.Sprintf("con1,cmd%d", i/2+1), "ERROR", "22012", fmt.Sprint("message ", i))
	}
	h.log(h.rotate(), text)
	h.cycle(h.start())
	h.cfg.MaxGroups, h.cfg.MaxSamples = 5, 1
	response := h.start().Fetch(&pb.GetLogErrorsReq{})
	require.Len(t, response.Groups, 5)
	assert.Len(t, response.Groups[0].Samples, 1)
	assert.EqualValues(t, 5, response.DroppedGroups)
}

func TestCollectorReportsUnreadableLog(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores permissions")
	}
	h := newTestHost(t)
	h.log(h.rotate(), h.error("con1,cmd1"))
	logDir := filepath.Join(h.dataDir, "log")
	require.NoError(t, os.Chmod(logDir, 0))
	t.Cleanup(func() { _ = os.Chmod(logDir, 0o700) })
	c := h.start()
	assert.Contains(t, h.cycle(c).Sources[0].Error, "permission denied")

	require.NoError(t, os.Chmod(logDir, 0o700))
	response := h.cycle(c)
	assert.Empty(t, response.Sources[0].Error)
	assert.EqualValues(t, 1, total(response))

	require.NoError(t, os.Chmod(h.dataDir, 0))
	t.Cleanup(func() { _ = os.Chmod(h.dataDir, 0o700) })
	assert.Contains(t, h.cycle(h.start()).Sources[0].Error, "permission denied")
}

func TestCollectorReportsMissingInstanceAndLog(t *testing.T) {
	h := newTestHost(t)
	h.cfg.StateFile = "" // a saved instance would be remembered
	assert.Contains(t, h.cycle(h.start()).Sources[0].Error, "no such file")
	require.NoError(t, os.Mkdir(filepath.Join(h.dataDir, "log"), 0o700))
	assert.Contains(t, h.cycle(h.start()).Sources[0].Error, "no CSV log")
	require.NoError(t, os.RemoveAll(filepath.Join(h.proc, "100")))
	assert.Contains(t, h.cycle(h.start()).Error, "no running database instance")
}

func TestCollectorIgnoresPlainPostgres(t *testing.T) {
	h := newTestHost(t)
	h.write("postgresql.conf", "port=5432\n")
	assert.Empty(t, h.cycle(h.start()).Sources)
}

func TestGroupsLimit(t *testing.T) {
	h := newTestHost(t)
	h.cfg.MaxGroups = 10
	text := line(h.now.UTC(), ",", "PANIC", "XX000", "keep me")
	for i := range 30 {
		text += line(h.now.UTC(), fmt.Sprintf("con1,cmd%d", i+1), "WARNING", "01000", "x")
	}
	h.log(h.rotate(), text)
	response := h.cycle(h.start())
	assert.LessOrEqual(t, len(response.Groups), 10)
	assert.EqualValues(t, 31, int(response.DroppedGroups)+len(response.Groups))
	assert.Equal(t, "PANIC", response.Groups[0].Severity)
	assert.EqualValues(t, 30, response.Groups[len(response.Groups)-1].Ccnt)
}

func TestFetchPages(t *testing.T) {
	table := newGroups(100, 1)
	p := newParser()
	in := &instance{DataDir: "/d"}
	for i := range 20 {
		p.feed([]byte(line(testTime, fmt.Sprintf("con1,cmd%d", i+1), "ERROR", "22012", strings.Repeat("x", 900))), func(p *parser) {
			table.add(in, p, testTime, false)
		})
	}
	seen := map[int32]bool{}
	seq, pages := uint64(0), 0
	for more := true; more; pages++ {
		var page []*pb.LogErrorGroup
		page, more = table.after(seq, 5000)
		for _, g := range page {
			seen[g.Ccnt] = true
			seq = g.Seq
		}
	}
	assert.Len(t, seen, 20)
	assert.Greater(t, pages, 2)
}

func TestNilCollectorIsDisabled(t *testing.T) {
	var c *Collector
	assert.False(t, c.Fetch(&pb.GetLogErrorsReq{}).Enabled)
}
