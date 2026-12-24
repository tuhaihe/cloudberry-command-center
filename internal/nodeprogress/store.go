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

// Package nodeprogress shows how many rows each plan node of a running query
// has returned so far. The data comes from pg_query_state in gp_stats_collector.
package nodeprogress

import (
	"context"
	"slices"
	"sync"
	"time"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
)

const (
	maxCollections = 64
	maxPlans       = 64

	// A process that has finished its slice never answers, so waiting for all
	// of them has to end early: waitQuiet after the last batch, or waitMax when
	// nothing arrives.
	waitQuiet = 300 * time.Millisecond
	waitMax   = time.Second
)

type planKey struct{ ssid, ccnt int32 }

// Store keeps the messages that the local database processes send, until the
// sampler collects them. Only the newest collections and plans are kept.
type Store struct {
	mu          sync.Mutex
	changed     chan struct{} // closed and replaced on every new message
	batches     map[string][]*pb.NodeSampleBatch
	collections []string // keys of batches, oldest first
	plans       map[planKey]*pb.QueryPlanDoc
	planKeys    []planKey // keys of plans, oldest first
}

func NewStore() *Store {
	return &Store{
		changed: make(chan struct{}),
		batches: make(map[string][]*pb.NodeSampleBatch),
		plans:   make(map[planKey]*pb.QueryPlanDoc),
	}
}

func (s *Store) AddBatch(batch *pb.NodeSampleBatch) {
	if len(batch.GetNodes()) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := string(batch.GetTraceId())
	if _, ok := s.batches[id]; !ok {
		if len(s.collections) == maxCollections {
			delete(s.batches, s.collections[0])
			s.collections = s.collections[1:]
		}
		s.collections = append(s.collections, id)
	}
	s.batches[id] = append(s.batches[id], batch)
	s.notify()
}

func (s *Store) SetPlan(doc *pb.QueryPlanDoc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := planKey{doc.GetQueryKey().GetSsid(), doc.GetQueryKey().GetCcnt()}
	if _, ok := s.plans[key]; !ok {
		if len(s.planKeys) == maxPlans {
			delete(s.plans, s.planKeys[0])
			s.planKeys = s.planKeys[1:]
		}
		s.planKeys = append(s.planKeys, key)
	}
	s.plans[key] = doc
	s.notify()
}

func (s *Store) notify() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// Wait returns the batches of one collection. It returns early when every
// process in pids has answered.
func (s *Store) Wait(ctx context.Context, traceID []byte, pids []int32) []*pb.NodeSampleBatch {
	var batches []*pb.NodeSampleBatch
	timer := time.NewTimer(waitMax)
	defer timer.Stop()
	for {
		s.mu.Lock()
		current := s.batches[string(traceID)]
		changed := s.changed
		s.mu.Unlock()
		if len(current) > len(batches) {
			batches = slices.Clone(current)
			timer.Reset(waitQuiet)
		}
		if allAnswered(batches, pids) {
			return batches
		}
		select {
		case <-changed:
		case <-timer.C:
			return batches
		case <-ctx.Done():
			return batches
		}
	}
}

func allAnswered(batches []*pb.NodeSampleBatch, pids []int32) bool {
	answered := make(map[int32]bool, len(batches))
	for _, batch := range batches {
		answered[batch.GetNodes()[0].GetPid()] = true
	}
	for _, pid := range pids {
		if !answered[pid] {
			return false
		}
	}
	return true
}

// WaitPlan returns the plan of a query, or nil when it does not arrive in time.
func (s *Store) WaitPlan(ctx context.Context, ssid, ccnt int32) *pb.QueryPlanDoc {
	timer := time.NewTimer(waitQuiet)
	defer timer.Stop()
	for {
		s.mu.Lock()
		doc := s.plans[planKey{ssid, ccnt}]
		changed := s.changed
		s.mu.Unlock()
		if doc != nil {
			return doc
		}
		select {
		case <-changed:
		case <-timer.C:
			return nil
		case <-ctx.Done():
			return nil
		}
	}
}
