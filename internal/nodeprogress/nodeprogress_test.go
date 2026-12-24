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
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

const (
	initialized = pb.PlanNodeStatus_PLAN_NODE_STATUS_INITIALIZED
	executing   = pb.PlanNodeStatus_PLAN_NODE_STATUS_EXECUTING
	finished    = pb.PlanNodeStatus_PLAN_NODE_STATUS_FINISHED
)

const testPlan = `[{"Plan": {"Node Type": "Gather Motion", "Plan Rows": 200, "Segments": 2,
  "Plans": [{"Node Type": "Seq Scan", "Relation Name": "fact", "Plan Rows": 100, "Segments": 2}]}}]`

func sampleNode(pid, id, parent, slice int32, estimate, rows float64, status pb.PlanNodeStatus) *pb.NodeSample {
	return &pb.NodeSample{Pid: pid, PlanNodeId: id, ParentPlanNodeId: parent, SliceId: slice, PlanRows: estimate, Ntuples: rows, NodeStatus: status, Ccnt: 7}
}

func batch(segindex int32, nodes ...*pb.NodeSample) *pb.NodeSampleBatch {
	return &pb.NodeSampleBatch{SegmentKey: &pbc.SegmentKey{Segindex: segindex}, Nodes: nodes}
}

func plan(document string) *pb.QueryPlanDoc {
	return &pb.QueryPlanDoc{QueryKey: &pbc.QueryKey{Ssid: 5, Ccnt: 7}, PlanDoc: document, Format: explainFormatJSON}
}

// fakeCluster is a session 5 that runs query 7: slice 0 on the coordinator, and
// slice 1 on two segments.
type fakeCluster struct {
	backend  *gp.QueryStateBackend
	rows     [2]float64
	silent   [2]bool // the segment process does not answer
	ccnt     int32
	failHost bool
	requests int
	now      time.Time
}

func newTestSampler(t *testing.T) (*Sampler, *fakeCluster) {
	t.Helper()
	cluster := &fakeCluster{
		backend: &gp.QueryStateBackend{PID: 100, User: "ann", Active: true, Supported: true, Enabled: true},
		rows:    [2]float64{90, 10}, ccnt: 7, now: time.Unix(1000, 0),
	}
	storage.SetHostnameForSegindex(0, "seg-a")
	storage.SetHostnameForSegindex(1, "seg-b")
	store := NewStore()
	store.SetPlan(plan(testPlan))
	sampler := NewSampler(zap.NewNop().Sugar(), store, func(_ context.Context, hostname string, _ []byte, _ []int32) ([]*pb.NodeSampleBatch, error) {
		segindex := map[string]int32{"seg-a": 0, "seg-b": 1}[hostname]
		if cluster.failHost && segindex == 1 {
			return nil, errors.New("connection refused")
		}
		if cluster.silent[segindex] {
			return nil, nil
		}
		pid := 200 + segindex
		return []*pb.NodeSampleBatch{batch(segindex,
			sampleNode(pid, 1, -1, 1, 200, 0, initialized),
			sampleNode(pid, 2, 1, 1, 100, cluster.rows[segindex], executing))}, nil
	})
	sampler.now = func() time.Time { return cluster.now }
	sampler.getBackend = func(context.Context, int32) (*gp.QueryStateBackend, error) { return cluster.backend, nil }
	sampler.listProcesses = func(context.Context, int32) ([]gp.QueryStateProcess, error) {
		return []gp.QueryStateProcess{{Segindex: 0, PID: 200}, {Segindex: 1, PID: 201}}, nil
	}
	sampler.request = func(_ context.Context, _ int32, traceID []byte) error {
		cluster.requests++
		root := sampleNode(100, 1, -1, 1, 200, 60, executing)
		root.Ccnt = cluster.ccnt
		coordinator := batch(-1, root, sampleNode(100, 2, 1, 1, 100, 0, initialized))
		coordinator.TraceId = traceID
		store.AddBatch(coordinator)
		return nil
	}
	return sampler, cluster
}

func TestSampleAddsUpSegments(t *testing.T) {
	sampler, _ := newTestSampler(t)
	progress, err := sampler.Sample(context.Background(), 5, 7, "")
	require.NoError(t, err)
	assert.Equal(t, StatusRunning, progress.Status)
	require.Len(t, progress.Nodes, 2)
	motion := progress.Nodes[0]
	assert.Equal(t, "Gather Motion", motion.Name)
	assert.Equal(t, 60.0, motion.Rows, "the coordinator receives these rows; the senders report 0")
	assert.Equal(t, 200.0, motion.EstimatedRows)
	assert.Equal(t, 1, motion.Processes)
	scan := progress.Nodes[1]
	assert.Equal(t, "Seq Scan", scan.Name)
	assert.Equal(t, "fact", scan.Relation)
	assert.Equal(t, int32(1), scan.ParentID)
	assert.Equal(t, NodeRunning, scan.Status)
	assert.Equal(t, 100.0, scan.Rows)
	assert.Equal(t, 200.0, scan.EstimatedRows, "the estimate is per segment")
	// The coordinator also reports this node, with 0 rows. It must not count.
	assert.Equal(t, 2, scan.Processes)
	assert.Equal(t, 90.0, scan.MaxRows)
	assert.Equal(t, int32(0), scan.MaxSegment)
}

func TestSampleKeepsValuesOfProcessesThatStopReporting(t *testing.T) {
	sampler, cluster := newTestSampler(t)
	first, err := sampler.Sample(context.Background(), 5, 7, "")
	require.NoError(t, err)

	cluster.now = cluster.now.Add(minInterval)
	cluster.silent[0] = true
	cluster.rows[1] = 15
	progress, err := sampler.Sample(context.Background(), 5, 7, "")
	require.NoError(t, err)
	assert.Equal(t, 105.0, progress.Nodes[1].Rows)
	assert.Equal(t, NodeRunning, progress.Nodes[1].Status)
	assert.Equal(t, 100.0, first.Nodes[1].Rows, "an earlier answer must not change")

	cluster.now = cluster.now.Add(minInterval)
	cluster.silent[1] = true
	progress, err = sampler.Sample(context.Background(), 5, 7, "")
	require.NoError(t, err)
	assert.Equal(t, NodeEnded, progress.Nodes[1].Status)
	assert.Equal(t, 105.0, progress.Nodes[1].Rows)
}

func TestSampleOfEndedQueryKeepsLastValues(t *testing.T) {
	sampler, cluster := newTestSampler(t)
	_, err := sampler.Sample(context.Background(), 5, 7, "")
	require.NoError(t, err)

	cluster.now = cluster.now.Add(minInterval)
	cluster.backend = nil // the session has gone
	progress, err := sampler.Sample(context.Background(), 5, 7, "ann")
	require.NoError(t, err)
	assert.Equal(t, StatusEnded, progress.Status)
	assert.Equal(t, 100.0, progress.Nodes[1].Rows)
	assert.Equal(t, 1, cluster.requests)

	_, err = sampler.Sample(context.Background(), 5, 7, "bob")
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestSampleNeverShowsAnotherQuery(t *testing.T) {
	sampler, _ := newTestSampler(t)
	// A wrong number must not hide the query that really runs.
	progress, err := sampler.Sample(context.Background(), 5, 999, "")
	require.NoError(t, err)
	assert.Equal(t, StatusEnded, progress.Status)
	assert.Empty(t, progress.Nodes)

	progress, err = sampler.Sample(context.Background(), 5, 7, "")
	require.NoError(t, err)
	assert.Equal(t, StatusRunning, progress.Status)
}

func TestSampleKeepsPreviousQuery(t *testing.T) {
	sampler, cluster := newTestSampler(t)
	_, err := sampler.Sample(context.Background(), 5, 7, "")
	require.NoError(t, err)

	cluster.now = cluster.now.Add(minInterval)
	cluster.ccnt = 8 // the session goes on with its next query
	cluster.rows = [2]float64{1, 1}
	for range 2 { // the second time without a new sample
		progress, err := sampler.Sample(context.Background(), 5, 7, "")
		require.NoError(t, err)
		assert.Equal(t, StatusEnded, progress.Status)
		require.Len(t, progress.Nodes, 2)
		assert.Equal(t, 100.0, progress.Nodes[1].Rows)
	}
	progress, err := sampler.Sample(context.Background(), 5, 8, "")
	require.NoError(t, err)
	assert.Equal(t, StatusRunning, progress.Status)
	assert.Equal(t, 2.0, progress.Nodes[1].Rows)
	assert.Equal(t, 2, cluster.requests)
}

func TestSampleOfQueryThatJustStarted(t *testing.T) {
	sampler, cluster := newTestSampler(t)
	cluster.backend.Active = false
	progress, err := sampler.Sample(context.Background(), 5, 7, "")
	require.NoError(t, err)
	assert.Equal(t, StatusEnded, progress.Status)

	cluster.backend.Active = true
	progress, err = sampler.Sample(context.Background(), 5, 7, "")
	require.NoError(t, err)
	assert.Equal(t, StatusNoData, progress.Status, "the last check may be too old to say that it has ended")
}

func TestSampleChecksOwner(t *testing.T) {
	sampler, cluster := newTestSampler(t)
	_, err := sampler.Sample(context.Background(), 5, 7, "bob")
	require.ErrorIs(t, err, ErrNotFound)
	assert.Zero(t, cluster.requests, "the query of another user must not be sampled")

	_, err = sampler.Sample(context.Background(), 5, 7, "ann")
	require.NoError(t, err)
	_, err = sampler.Sample(context.Background(), 5, 7, "bob")
	assert.ErrorIs(t, err, ErrNotFound, "also when the answer is still fresh")
}

func TestSampleLimitsRate(t *testing.T) {
	sampler, cluster := newTestSampler(t)
	for _, ccnt := range []int32{7, 8, 7} {
		_, err := sampler.Sample(context.Background(), 5, ccnt, "")
		require.NoError(t, err)
	}
	assert.Equal(t, 1, cluster.requests)
	cluster.now = cluster.now.Add(minInterval)
	_, err := sampler.Sample(context.Background(), 5, 7, "")
	require.NoError(t, err)
	assert.Equal(t, 2, cluster.requests)
}

func TestSampleWithoutData(t *testing.T) {
	sampler, cluster := newTestSampler(t)
	sampler.listProcesses = func(context.Context, int32) ([]gp.QueryStateProcess, error) { return nil, nil }
	progress, err := sampler.Sample(context.Background(), 5, 7, "")
	require.NoError(t, err)
	assert.Equal(t, StatusNoData, progress.Status)
	assert.Zero(t, cluster.requests)

	cluster.now = cluster.now.Add(minInterval)
	cluster.backend.Supported = false
	progress, err = sampler.Sample(context.Background(), 5, 7, "")
	require.NoError(t, err)
	assert.Equal(t, StatusUnsupported, progress.Status)
}

func TestSampleReportsFailedHosts(t *testing.T) {
	sampler, cluster := newTestSampler(t)
	cluster.failHost = true
	progress, err := sampler.Sample(context.Background(), 5, 7, "")
	require.NoError(t, err)
	assert.Equal(t, 1, progress.FailedHosts)
	assert.Equal(t, 1, progress.Nodes[1].Processes)
	assert.Equal(t, 2, progress.Nodes[1].Expected)
}

func TestNodeIsFinishedOnlyWhenAllProcessesAre(t *testing.T) {
	first, second := time.Unix(1000, 0), time.Unix(1002, 0)
	plan := []planNode{{id: 1, sliceID: 1, runner: 1, segments: 2}}
	status := func(values samples) NodeStatus { return buildNodes(plan, values, second)[0].Status }

	values := samples{}
	values.add(batch(0, sampleNode(200, 1, -1, 1, 50, 50, finished)), 100, second)
	assert.Equal(t, NodeEnded, status(values), "segment 1 never reported")
	values.add(batch(1, sampleNode(201, 1, -1, 1, 50, 20, executing)), 100, first)
	assert.Equal(t, NodeEnded, status(values), "segment 1 no longer reports")
	values.add(batch(1, sampleNode(201, 1, -1, 1, 50, 20, executing)), 100, second)
	assert.Equal(t, NodeRunning, status(values))
	values.add(batch(1, sampleNode(201, 1, -1, 1, 50, 50, finished)), 100, first)
	assert.Equal(t, NodeFinished, status(values))
}

func TestSessionsAreForgotten(t *testing.T) {
	sampler, cluster := newTestSampler(t)
	_, err := sampler.Sample(context.Background(), 5, 7, "")
	require.NoError(t, err)
	cluster.now = cluster.now.Add(keepUnused + time.Second)
	sampler.session(6)
	assert.NotContains(t, sampler.sessions, int32(5))
}

func TestBuildPlanWithoutMatchingDocument(t *testing.T) {
	coordinator := batch(-1, sampleNode(100, 1, -1, 0, 30, 0, initialized), sampleNode(100, 2, 1, 1, 100, 0, initialized))
	for name, doc := range map[string]*pb.QueryPlanDoc{
		"missing":        nil,
		"invalid JSON":   plan(`[{"Plan": `),
		"other plan":     plan(`[{"Plan": {"Node Type": "Result", "Plan Rows": 1}}]`),
		"other estimate": plan(`[{"Plan": {"Node Type": "Limit", "Plan Rows": 5, "Plans": [{"Node Type": "Result", "Plan Rows": 100}]}}]`),
	} {
		t.Run(name, func(t *testing.T) {
			built := buildPlan(coordinator, doc)
			require.Len(t, built, 2)
			assert.Empty(t, built[0].name)
			assert.Empty(t, built[1].name)
			assert.Equal(t, int32(2), built[1].id)
		})
	}
}

func TestInsertRunsRootSliceOnSegments(t *testing.T) {
	now := time.Unix(1000, 0)
	coordinator := batch(-1,
		sampleNode(100, 7, -1, 0, 50, 0, initialized),
		sampleNode(100, 1, 7, 0, 100, 0, initialized),
		sampleNode(100, 2, 1, 1, 40, 0, initialized),
		sampleNode(100, 3, 2, 1, 10, 0, initialized))
	values := samples{}
	values.add(coordinator, 100, now)
	for segindex := range int32(2) {
		values.add(batch(segindex,
			sampleNode(200+segindex, 7, -1, 0, 50, 0, initialized),
			sampleNode(200+segindex, 1, 7, 0, 100, 25, executing),
			sampleNode(200+segindex, 2, 1, 1, 40, 40, finished)), 100, now)
	}
	nodes := buildNodes(buildPlan(coordinator, nil), values, now)
	assert.Equal(t, 50.0, nodes[1].Rows)
	assert.Equal(t, 2, nodes[1].Processes)
	assert.Zero(t, nodes[1].EstimatedRows, "the estimate may be per segment or for all")
	assert.Equal(t, 80.0, nodes[2].Rows, "a Motion counts at its receivers")
	assert.Equal(t, NodeFinished, nodes[2].Status)
	assert.Equal(t, NodeUnknown, nodes[3].Status, "nobody of slice 1 reported")
}

func TestStoreWaitsForAllProcesses(t *testing.T) {
	store := NewStore()
	go func() {
		for _, pid := range []int32{1, 2} {
			time.Sleep(10 * time.Millisecond)
			b := batch(0, sampleNode(pid, 1, -1, 0, 1, 1, executing))
			b.TraceId = []byte("a")
			store.AddBatch(b)
		}
	}()
	start := time.Now()
	assert.Len(t, store.Wait(context.Background(), []byte("a"), []int32{1, 2}), 2)
	assert.Less(t, time.Since(start), waitQuiet)
	assert.Len(t, store.Wait(context.Background(), []byte("a"), []int32{1, 2, 3}), 2, "returns what is there when a process stays silent")
}

func TestStoreIsBounded(t *testing.T) {
	store := NewStore()
	for i := range int32(200) {
		b := batch(0, sampleNode(1, 1, -1, 0, 1, 1, executing))
		b.TraceId = []byte{byte(i)}
		store.AddBatch(b)
		store.SetPlan(&pb.QueryPlanDoc{QueryKey: &pbc.QueryKey{Ssid: i}})
	}
	assert.Len(t, store.batches, maxCollections)
	assert.Len(t, store.plans, maxPlans)
	assert.Contains(t, store.batches, string([]byte{199}))
}
