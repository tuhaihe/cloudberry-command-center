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
	"time"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
)

type NodeStatus string

const (
	NodeUnknown  NodeStatus = "unknown"  // no process has reported this node
	NodeNoOutput NodeStatus = "noOutput" // no row returned yet; it may already read its input
	NodeRunning  NodeStatus = "running"
	NodeFinished NodeStatus = "finished"
	NodeEnded    NodeStatus = "ended" // some or all processes stopped reporting; the values are the last ones seen
)

// Node is the progress of one plan node, summed over the processes that run it.
type Node struct {
	ID            int32      `json:"id"`
	ParentID      int32      `json:"parentId"`
	SliceID       int32      `json:"sliceId"`
	Name          string     `json:"name"`
	Relation      string     `json:"relation"`
	Status        NodeStatus `json:"status"`
	Rows          float64    `json:"rows"`
	EstimatedRows float64    `json:"estimatedRows"` // planner estimate for one loop on all segments, 0 when not known
	Loops         float64    `json:"loops"`
	RowsPerSecond float64    `json:"rowsPerSecond"`
	Processes     int        `json:"processes"`         // processes seen so far
	Expected      int        `json:"expectedProcesses"` // 0 when not known
	MaxRows       float64    `json:"maxRows"`
	MaxSegment    int32      `json:"maxSegment"`
	Spilled       bool       `json:"spilled"`
	LastSeen      time.Time  `json:"lastSeen,omitzero"`
}

type processKey struct{ slice, segindex, pid int32 }

type processSample struct {
	node *pb.NodeSample
	at   time.Time
}

// samples holds the last known values: node id -> process -> sample.
type samples map[int32]map[processKey]processSample

// add stores the values of one process. coordinatorPID is the process that
// runs slice 0. Any other process starts its batch with the root of its slice.
func (s samples) add(batch *pb.NodeSampleBatch, coordinatorPID int32, at time.Time) {
	first := batch.GetNodes()[0]
	key := processKey{first.GetSliceId(), batch.GetSegmentKey().GetSegindex(), first.GetPid()}
	if key.pid == coordinatorPID && key.segindex == coordinatorSegindex {
		key.slice = 0
	}
	for _, node := range batch.GetNodes() {
		if s[node.GetPlanNodeId()] == nil {
			s[node.GetPlanNodeId()] = make(map[processKey]processSample)
		}
		s[node.GetPlanNodeId()][key] = processSample{node, at}
	}
}

func buildNodes(plan []planNode, values samples, sampledAt time.Time) []Node {
	nodes := make([]Node, 0, len(plan))
	for _, planned := range plan {
		node := Node{
			ID: planned.id, ParentID: planned.parentID, SliceID: planned.sliceID,
			Name: planned.name, Relation: planned.relation,
			Status: NodeUnknown, Expected: planned.segments,
		}
		// INSERT, UPDATE and DELETE run slice 0 on the segments.
		writes := false
		if planned.runner == 0 {
			writes = planned.segments > 0
			for key := range values[planned.id] {
				writes = writes || key.slice == 0 && key.segindex >= 0
			}
		}
		var unfinished, finished int
		for key, value := range values[planned.id] {
			// Every process also reports nodes that other slices run, with 0
			// rows. So does the coordinator process when segments run slice 0.
			if key.slice != planned.runner || writes && key.segindex < 0 {
				continue
			}
			rows := value.node.GetNtuples()
			if node.Processes == 0 || rows > node.MaxRows || (rows == node.MaxRows && key.segindex < node.MaxSegment) {
				node.MaxRows, node.MaxSegment = rows, key.segindex
			}
			node.Processes++
			node.Rows += rows
			node.Loops = max(node.Loops, value.node.GetNloops())
			node.Spilled = node.Spilled || value.node.GetWorkfileCreated()
			if value.at.After(node.LastSeen) {
				node.LastSeen = value.at
			}
			isFinished := value.node.GetNodeStatus() == pb.PlanNodeStatus_PLAN_NODE_STATUS_FINISHED
			if isFinished {
				finished++
			}
			if !value.at.Equal(sampledAt) {
				continue
			}
			node.RowsPerSecond += value.node.GetTuplesPerSec()
			if !isFinished {
				unfinished++
			}
		}
		// For these statements GPORCA gives estimates for the whole cluster and
		// the Postgres planner gives them per segment, so there is no safe value.
		if !writes {
			node.EstimatedRows = planned.estimate * float64(max(node.Expected, node.Processes, 1))
		}
		switch {
		case node.Processes == 0:
		case finished == node.Processes && finished >= node.Expected:
			node.Status = NodeFinished
		case unfinished == 0:
			node.Status = NodeEnded
		case node.Rows == 0:
			node.Status = NodeNoOutput
		default:
			node.Status = NodeRunning
		}
		nodes = append(nodes, node)
	}
	return nodes
}
