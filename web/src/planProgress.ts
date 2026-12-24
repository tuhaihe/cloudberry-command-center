/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements. See the NOTICE file distributed
 * with this work for additional information regarding copyright
 * ownership. The ASF licenses this file to You under the Apache
 * License, Version 2.0 (the "License"); you may not use this file
 * except in compliance with the License. You may obtain a copy of the
 * License at
 *
 *    http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
 * implied. See the License for the specific language governing
 * permissions and limitations under the License.
 */


import type { PlanNodeProgress } from "./api/types";

/**
 * How far a node is, compared with the planner estimate. Null when the estimate
 * says nothing: it is missing or already exceeded, it is for one of several
 * loops, or the node stopped reporting.
 */
export function nodePercent(node: PlanNodeProgress): number | null {
  if (node.status === "finished") return 100;
  if (node.status !== "running" || node.estimatedRows <= 0) return null;
  if (node.loops > 1 || node.rows > node.estimatedRows) return null;
  return Math.min(99, Math.floor((node.rows / node.estimatedRows) * 100));
}

/** Rows of the largest process divided by the average; 1 means no skew. */
export function nodeSkew(node: PlanNodeProgress): number | null {
  if (node.processes < 2 || node.rows <= 0) return null;
  return node.maxRows / (node.rows / node.processes);
}

/** Depth of each node in the tree. Parents come before their children. */
export function nodeDepths(nodes: PlanNodeProgress[]): Map<number, number> {
  const depths = new Map<number, number>();
  for (const node of nodes) {
    depths.set(node.id, (depths.get(node.parentId) ?? -1) + 1);
  }
  return depths;
}
