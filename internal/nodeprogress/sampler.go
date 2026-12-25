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

package nodeprogress

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"sync"
	"time"

	"go.uber.org/zap"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

const (
	// minInterval limits how often one query is sampled, however many users
	// watch it.
	minInterval = 2 * time.Second
	// maxConcurrent limits how many queries are sampled at the same time.
	maxConcurrent = 4
	// keepUnused is how long the last values of a query stay after the last request.
	keepUnused = 5 * time.Minute

	coordinatorSegindex = -1
)

type Status string

const (
	StatusDisabled    Status = "disabled"    // switched off in the Command Center configuration
	StatusUnsupported Status = "unsupported" // the database cannot report progress
	StatusNoData      Status = "noData"      // the query runs, but the database reports nothing for it
	StatusRunning     Status = "running"
	StatusEnded       Status = "ended" // the query no longer runs; Nodes has the last values seen
)

type Progress struct {
	Status      Status    `json:"status"`
	SampledAt   time.Time `json:"sampledAt,omitzero"`
	FailedHosts int       `json:"failedHosts"` // hosts whose agent did not answer the last sample
	Nodes       []Node    `json:"nodes"`
}

// ErrNotFound means that the session does not exist or belongs to another user.
var ErrNotFound = errors.New("query not found")

// session is what is known about one database session. The database cannot
// handle two samples of a session at once, so mu is held while sampling.
type session struct {
	mu       sync.Mutex
	lastUsed time.Time // guarded by Sampler.mu

	user      string
	pid       int32
	status    Status // of the session at checkedAt
	checkedAt time.Time

	// The last two queries that were sampled. A page may still show the
	// previous one when the session goes on with the next.
	current, previous query
}

type query struct {
	ccnt        int32
	plan        []planNode
	named       bool // the plan document has arrived
	values      samples
	nodes       []Node
	sampledAt   time.Time
	failedHosts int
}

// Sampler samples a query when someone asks for its progress. It does nothing
// in the background.
type Sampler struct {
	log   *zap.SugaredLogger
	store *Store
	slots chan struct{}

	mu       sync.Mutex
	sessions map[int32]*session

	// Tests replace these.
	getBackend    func(ctx context.Context, ssid int32) (*gp.QueryStateBackend, error)
	listProcesses func(ctx context.Context, pid int32) ([]gp.QueryStateProcess, error)
	request       func(ctx context.Context, pid int32, traceID []byte) error
	fetch         func(ctx context.Context, hostname string, traceID []byte, pids []int32) ([]*pb.NodeSampleBatch, error)
	now           func() time.Time
}

// NewSampler returns a sampler. store has the samples of the local host; fetch
// gets those of a segment host.
func NewSampler(log *zap.SugaredLogger, store *Store, fetch func(ctx context.Context, hostname string, traceID []byte, pids []int32) ([]*pb.NodeSampleBatch, error)) *Sampler {
	return &Sampler{
		log:           log,
		store:         store,
		slots:         make(chan struct{}, maxConcurrent),
		sessions:      make(map[int32]*session),
		getBackend:    gp.GetQueryStateBackend,
		listProcesses: gp.ListQueryStateProcesses,
		request:       gp.RequestQueryState,
		fetch:         fetch,
		now:           time.Now,
	}
}

// Sample returns the progress of a query. When owner is not empty, a query of
// another user gives ErrNotFound.
func (s *Sampler) Sample(ctx context.Context, ssid, ccnt int32, owner string) (*Progress, error) {
	state := s.session(ssid)
	state.mu.Lock()
	defer state.mu.Unlock()

	fresh := s.now().Sub(state.checkedAt) < minInterval
	if !fresh {
		if err := s.refresh(ctx, state, ssid, ccnt, owner); err != nil {
			return nil, err
		}
	}
	if owner != "" && owner != state.user {
		return nil, ErrNotFound
	}
	progress := state.progress(ccnt)
	if fresh && progress.Status == StatusEnded && len(progress.Nodes) == 0 {
		progress.Status = StatusNoData // the query may have started since the last check
	}
	return progress, nil
}

func (s *Sampler) session(ssid int32) *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for id, state := range s.sessions {
		if now.Sub(state.lastUsed) > keepUnused {
			delete(s.sessions, id)
		}
	}
	state := s.sessions[ssid]
	if state == nil {
		state = &session{}
		s.sessions[ssid] = state
	}
	state.lastUsed = now
	return state
}

// refresh looks at the session and samples the query it runs, unless that is a
// later one than ccnt.
func (s *Sampler) refresh(ctx context.Context, state *session, ssid, ccnt int32, owner string) error {
	backend, err := s.getBackend(ctx, ssid)
	if err != nil {
		return err
	}
	if backend == nil {
		if state.pid == 0 {
			return ErrNotFound
		}
		// The session has gone, but its last query may still be on a page.
		state.status, state.checkedAt = StatusEnded, s.now()
		return nil
	}
	if owner != "" && owner != backend.User {
		return ErrNotFound
	}
	if state.pid != backend.PID || state.user != backend.User {
		state.pid, state.user = backend.PID, backend.User
		state.current, state.previous = query{}, query{}
	}
	switch {
	case !backend.Supported || !backend.Enabled:
		state.status = StatusUnsupported
	case !backend.Active:
		state.status = StatusEnded
	case ccnt < state.current.ccnt:
		return nil
	default:
		select {
		case s.slots <- struct{}{}:
			defer func() { <-s.slots }()
		case <-ctx.Done():
			return ctx.Err()
		}
		if err := s.sample(ctx, state, ssid); err != nil {
			return err
		}
	}
	state.checkedAt = s.now()
	return nil
}

// progress returns what is known about a query of the session.
func (s *session) progress(ccnt int32) *Progress {
	result := &Progress{Status: StatusEnded, Nodes: []Node{}}
	for _, known := range []*query{&s.previous, &s.current} {
		if known.ccnt == ccnt && known.nodes != nil {
			result.Nodes, result.SampledAt = known.nodes, known.sampledAt
		}
	}
	switch {
	case s.status == StatusUnsupported:
		result.Status = StatusUnsupported
	case ccnt == s.current.ccnt && s.current.nodes != nil && s.status != StatusEnded:
		result.Status, result.FailedHosts = StatusRunning, s.current.failedHosts
	case s.status == StatusNoData && ccnt > s.current.ccnt:
		result.Status = StatusNoData
	}
	return result
}

func (s *Sampler) sample(ctx context.Context, state *session, ssid int32) error {
	batches, failedHosts, err := s.collect(ctx, state.pid)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(batches, func(batch *pb.NodeSampleBatch) bool {
		return batch.GetSegmentKey().GetSegindex() == coordinatorSegindex && batch.GetNodes()[0].GetPid() == state.pid
	})
	if i < 0 {
		state.status = StatusNoData
		return nil
	}

	coordinator := batches[i]
	current := &state.current
	if running := coordinator.GetNodes()[0].GetCcnt(); running != current.ccnt {
		state.previous = *current
		*current = query{ccnt: running, values: samples{}}
	}
	if !current.named {
		doc := s.store.WaitPlan(ctx, ssid, current.ccnt)
		current.plan, current.named = buildPlan(coordinator, doc), doc != nil
	}
	current.sampledAt = s.now()
	for _, batch := range batches {
		current.values.add(batch, state.pid, current.sampledAt)
	}
	current.nodes = buildNodes(current.plan, current.values, current.sampledAt)
	current.failedHosts = failedHosts
	state.status = StatusRunning
	return nil
}

// collect samples all processes of the query that the coordinator process pid
// runs. It returns the batches of the coordinator host from the local store, and
// those of the segment hosts from their agents.
func (s *Sampler) collect(ctx context.Context, pid int32) (batches []*pb.NodeSampleBatch, failedHosts int, err error) {
	processes, err := s.listProcesses(ctx, pid)
	if err != nil || len(processes) == 0 {
		return nil, 0, err
	}
	traceID := make([]byte, 16)
	_, _ = rand.Read(traceID) // never fails
	if err := s.request(ctx, pid, traceID); err != nil {
		return nil, 0, err
	}

	local := []int32{pid}
	hosts := make(map[string][]int32)
	for _, process := range processes {
		if process.Segindex < 0 {
			local = append(local, process.PID)
			continue
		}
		hostname := storage.GetHostnameForSegindex(process.Segindex)
		hosts[hostname] = append(hosts[hostname], process.PID)
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	for hostname, pids := range hosts {
		wg.Go(func() {
			result, err := s.fetch(ctx, hostname, traceID, pids)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failedHosts++
				s.log.Warnf("cannot get plan node samples from host %s: %v", hostname, err)
				return
			}
			batches = append(batches, result...)
		})
	}
	own := s.store.Wait(ctx, traceID, local)
	wg.Wait()
	return append(batches, own...), failedHosts, nil
}
