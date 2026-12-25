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
	"encoding/json"
	"math"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
)

const explainFormatJSON = 2

type explainNode struct {
	NodeType     string        `json:"Node Type"`
	RelationName string        `json:"Relation Name"`
	PlanRows     float64       `json:"Plan Rows"`
	Segments     int           `json:"Segments"`
	Plans        []explainNode `json:"Plans"`
}

// planNode is one node of the plan. Name is empty when the plan document could
// not be matched.
type planNode struct {
	id, parentID, sliceID int32
	// runner is the slice whose processes count the rows of the node. It differs
	// from sliceID for a Motion: the plan puts it in the sending slice, but only
	// the receiving processes return its rows.
	runner         int32
	estimate       float64 // rows for one process and one loop
	name, relation string
	segments       int // segments that run the runner slice, 0 for the coordinator or when not known
}

// buildPlan combines the nodes that the coordinator process reported with the
// names from the plan document. The document has no node ids, but it lists the
// nodes in the same depth-first order. The node type numbers in the samples are
// not used: their meaning differs between collector versions.
func buildPlan(coordinator *pb.NodeSampleBatch, doc *pb.QueryPlanDoc) []planNode {
	explained := flattenPlan(doc)
	plan := make([]planNode, 0, len(coordinator.GetNodes()))
	index := make(map[int32]int)
	matches := len(explained) == len(coordinator.GetNodes())
	for i, node := range coordinator.GetNodes() {
		index[node.GetPlanNodeId()] = i
		plan = append(plan, planNode{
			id: node.GetPlanNodeId(), parentID: node.GetParentPlanNodeId(),
			sliceID: node.GetSliceId(), estimate: node.GetPlanRows(),
		})
		// EXPLAIN rounds the row estimate.
		matches = matches && math.Abs(explained[i].PlanRows-node.GetPlanRows()) <= 1
	}
	for i := range plan {
		if matches {
			plan[i].name = explained[i].NodeType
			plan[i].relation = explained[i].RelationName
			plan[i].segments = explained[i].Segments
		}
		parent, ok := index[plan[i].parentID]
		switch {
		case !ok: // the root returns its rows to the coordinator
			if plan[i].sliceID != 0 {
				plan[i].segments = 0
			}
		case plan[parent].sliceID != plan[i].sliceID:
			plan[i].runner = plan[parent].sliceID
			plan[i].segments = 0
			if matches {
				plan[i].segments = explained[parent].Segments
			}
		default:
			plan[i].runner = plan[i].sliceID
		}
	}
	return plan
}

func flattenPlan(doc *pb.QueryPlanDoc) []explainNode {
	var queries []struct{ Plan explainNode }
	if doc.GetFormat() != explainFormatJSON || json.Unmarshal([]byte(doc.GetPlanDoc()), &queries) != nil || len(queries) != 1 {
		return nil
	}
	var nodes []explainNode
	var walk func(node explainNode)
	walk = func(node explainNode) {
		nodes = append(nodes, node)
		for _, child := range node.Plans {
			walk(child)
		}
	}
	walk(queries[0].Plan)
	return nodes
}
