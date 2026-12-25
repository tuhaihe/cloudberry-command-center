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
	"cmp"
	"context"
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
	"google.golang.org/protobuf/proto"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
	"github.com/apache/cloudberry-command-center/internal/config"
)

const (
	discoveryInterval = time.Minute
	saveInterval      = 30 * time.Second
	readChunk         = 256 << 10
	// turnBytes is how much one instance reads before the next one has its
	// turn.
	turnBytes = 1 << 20
	// maxBacklogCycles is how many cycles of unread log an instance may have
	// before the oldest part is skipped.
	maxBacklogCycles = 4
	// maxResponseBytes keeps a response far below the message limits of gRPC.
	maxResponseBytes = 2 << 20
)

// Collector reads the logs of the instances on this host.
type Collector struct {
	cfg      config.LogErrorsConfig
	logger   *zap.SugaredLogger
	procRoot string
	epoch    string
	minRank  int

	// Only used by the reading goroutine.
	instances    []*instance
	firstTurn    int // the instance that reads first in the next cycle
	lastDiscover time.Time
	lastSave     time.Time
	saved        bool // the last save worked; a failure is logged once
	buf          []byte

	mu      sync.Mutex
	groups  *groups
	sources []*pb.LogErrorSource
	err     string
}

func NewCollector(cfg config.LogErrorsConfig, logger *zap.SugaredLogger) *Collector {
	return &Collector{
		cfg:      cfg,
		logger:   logger,
		procRoot: "/proc",
		epoch:    fmt.Sprintf("%d-%d", time.Now().UnixNano(), os.Getpid()),
		minRank:  severityRank(strings.ToUpper(cfg.MinLevel)),
		buf:      make([]byte, readChunk),
		saved:    true,
		groups:   newGroups(cfg.MaxGroups, cfg.MaxSamples),
		err:      "the first read of the server logs is not finished",
	}
}

// Run reads the logs until the context ends.
func (c *Collector) Run(ctx context.Context) {
	if err := c.load(); err != nil {
		c.logger.Warnf("log errors: cannot use the state file, reading the logs of the last %v again: %v", c.cfg.Retention, err)
	}
	ticker := time.NewTicker(c.cfg.Interval)
	defer ticker.Stop()
	for {
		c.cycle(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c *Collector) cycle(ctx context.Context, now time.Time) {
	var discoverErr error
	if now.Sub(c.lastDiscover) >= discoveryInterval || len(c.instances) == 0 {
		c.lastDiscover = now
		discoverErr = c.discover()
	}

	type work struct {
		in    *instance
		files []logFile
	}
	var queue []work
	oldest := now.Add(-c.cfg.Retention)
	// Another instance starts every time, or the last ones would never read when
	// the first ones use up the budget.
	c.firstTurn++
	for i := range c.instances {
		in := c.instances[(c.firstTurn+i)%len(c.instances)]
		if in.settings == nil {
			continue // not readable, see refresh
		}
		in.readStart()
		in.parser.minRank = c.minRank
		if !in.opened {
			in.parser.reset(in.Pos.Offset, true)
			in.opened = true
		}
		isNew := in.Pos.File == ""
		files, err := in.pending(oldest)
		c.setError(in, err)
		in.backlog = 0
		if len(files) == 0 {
			continue
		}
		files, skipped := in.skipBacklog(files, maxBacklogCycles*c.cfg.MaxReadBytes)
		if !isNew { // history before the first start was never promised
			in.Skipped += skipped
		}
		queue = append(queue, work{in, files})
	}

	budget := c.cfg.MaxReadBytes
	for len(queue) > 0 && budget > 0 && ctx.Err() == nil {
		next := queue[:0]
		for _, w := range queue {
			limit := min(turnBytes, budget)
			if limit == 0 {
				next = append(next, w)
				continue
			}
			n, err := w.in.read(w.files, limit, c.buf, func(p *parser) { c.add(w.in, p, now, oldest) })
			budget -= n
			c.setError(w.in, err)
			if err == nil && n == limit {
				at := slices.IndexFunc(w.files, func(f logFile) bool { return f.path == w.in.Pos.File })
				next = append(next, work{w.in, w.files[max(at, 0):]})
			}
		}
		queue = next
	}
	for _, w := range queue {
		w.in.backlog = -w.in.parser.offset
		for _, f := range w.files {
			w.in.backlog += f.size
		}
		w.in.backlog = max(w.in.backlog, 0)
	}

	c.publish(discoverErr, oldest)
	if now.Sub(c.lastSave) >= saveInterval {
		c.lastSave = now
		err := c.save()
		if err != nil && c.saved {
			c.logger.Warnf("log errors: cannot save the state, a restart will read the logs again: %v", err)
		}
		c.saved = err == nil
	}
}

// setError keeps the reading problem of an instance and logs it once.
func (c *Collector) setError(in *instance, err error) {
	if err != nil && (in.err == nil || in.err.Error() != err.Error()) {
		c.logger.Warnf("log errors: cannot read the log of %s: %v", in.DataDir, err)
	}
	in.err = err
}

func (c *Collector) add(in *instance, p *parser, now, oldest time.Time) {
	when, err := p.time(in.loc)
	if err != nil {
		when = now
	}
	if when.Before(oldest) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.groups.add(in, p, when, c.cfg.CaptureStatement)
}

// discover finds new instances and reads the settings of all again. An
// instance that does not run any more stays: its last records say why.
func (c *Collector) discover() error {
	dirs, err := findDataDirs(c.procRoot)
	for _, dir := range dirs {
		if !slices.ContainsFunc(c.instances, func(in *instance) bool { return in.DataDir == dir }) {
			c.instances = append(c.instances, &instance{DataDir: dir})
		}
	}
	c.instances = slices.DeleteFunc(c.instances, func(in *instance) bool { return !in.refresh() })
	return err
}

func (c *Collector) publish(discoverErr error, oldest time.Time) {
	sources := make([]*pb.LogErrorSource, 0, len(c.instances))
	for _, in := range c.instances {
		source := &pb.LogErrorSource{
			DataDir:          in.DataDir,
			Dbid:             in.DBID,
			Segindex:         in.Content,
			LogFile:          in.Pos.File,
			BacklogBytes:     in.backlog,
			SkippedBytes:     in.Skipped,
			MalformedRecords: in.Bad,
		}
		if err := cmp.Or(in.confErr, in.err); err != nil {
			source.Error = err.Error()
		}
		sources = append(sources, source)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sources = sources
	expire(c.groups.byKey, oldest)
	switch {
	case discoverErr != nil:
		c.err = "cannot look for database instances: " + discoverErr.Error()
	case len(sources) == 0:
		c.err = "no running database instance found on this host"
	default:
		c.err = ""
	}
}

// Fetch answers a pull of the coordinator. A nil Collector is a disabled one.
func (c *Collector) Fetch(req *pb.GetLogErrorsReq) *pb.GetLogErrorsResponse {
	if c == nil {
		return &pb.GetLogErrorsResponse{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	after := req.GetAfterSeq()
	if req.GetEpoch() != c.epoch {
		after = 0
	}
	changed, more := c.groups.after(after, maxResponseBytes)
	if len(changed) > 0 {
		after = changed[len(changed)-1].Seq
	}
	return &pb.GetLogErrorsResponse{
		Enabled:       true,
		Epoch:         c.epoch,
		Groups:        changed,
		LastSeq:       after,
		More:          more,
		Sources:       c.sources,
		Error:         c.err,
		DroppedGroups: c.groups.dropped,
	}
}

// savedState is the content of the state file. Positions and counts are saved
// together, so a crash of the agent neither loses nor repeats records: it reads
// again from the saved positions and adds to the saved counts.
type savedState struct {
	Instances []*instance
	Groups    [][]byte // LogErrorGroup messages
	Dropped   uint64
}

func (c *Collector) save() error {
	if c.cfg.StateFile == "" {
		return nil
	}
	state := savedState{Instances: c.instances}
	c.mu.Lock()
	state.Dropped = c.groups.dropped
	for _, g := range c.groups.byKey {
		raw, err := proto.Marshal(g)
		if err != nil {
			c.mu.Unlock()
			return err
		}
		state.Groups = append(state.Groups, raw)
	}
	c.mu.Unlock()
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	// Messages can contain user data: CreateTemp makes the file private.
	tmp, err := os.CreateTemp(filepath.Dir(c.cfg.StateFile), filepath.Base(c.cfg.StateFile)+".tmp")
	if err != nil {
		return err
	}
	_, err = tmp.Write(raw)
	if err = errors.Join(err, tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), c.cfg.StateFile)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

func (c *Collector) load() error {
	if c.cfg.StateFile == "" {
		return nil
	}
	raw, err := os.ReadFile(c.cfg.StateFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var state savedState
	if err := json.Unmarshal(raw, &state); err != nil {
		return err
	}
	table := newGroups(c.cfg.MaxGroups, c.cfg.MaxSamples)
	table.dropped = state.Dropped
	for _, raw := range state.Groups {
		g := &pb.LogErrorGroup{}
		if err := proto.Unmarshal(raw, g); err != nil {
			return err
		}
		// The limits can be lower than in the last run.
		g.Samples = g.Samples[:min(len(g.Samples), c.cfg.MaxSamples)]
		if !c.cfg.CaptureStatement {
			for _, s := range g.Samples {
				s.Detail, s.Context, s.Statement = "", "", ""
			}
		}
		table.byKey[keyOf(g)] = g
		table.lastID = max(table.lastID, g.Id)
		table.lastSeq = max(table.lastSeq, g.Seq)
	}
	table.dropped += uint64(evict(table.byKey, c.cfg.MaxGroups))
	c.mu.Lock()
	c.groups = table
	c.mu.Unlock()
	c.instances = state.Instances
	return nil
}
