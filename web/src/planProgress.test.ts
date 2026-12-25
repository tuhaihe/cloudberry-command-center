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


import { describe, expect, it } from "vitest";
import { nodeDepths, nodePercent, nodeSkew } from "./planProgress";
import type { PlanNodeProgress } from "./api/types";

function node(values: Partial<PlanNodeProgress>): PlanNodeProgress {
  return {
    id: 1, parentId: -1, sliceId: 1, name: "Seq Scan", relation: "fact", status: "running",
    rows: 50, estimatedRows: 200, loops: 0, rowsPerSecond: 0, processes: 4, expectedProcesses: 4,
    maxRows: 20, maxSegment: 2, spilled: false, ...values,
  };
}

describe("nodePercent", () => {
  it("compares the rows with the estimate", () => {
    expect(nodePercent(node({}))).toBe(25);
    expect(nodePercent(node({ rows: 199.9 }))).toBe(99);
    expect(nodePercent(node({ status: "finished", rows: 10 }))).toBe(100);
  });

  it("is unknown when the estimate says nothing about the rows", () => {
    expect(nodePercent(node({ estimatedRows: 0 }))).toBeNull();
    expect(nodePercent(node({ loops: 3 }))).toBeNull();
    expect(nodePercent(node({ rows: 201 }))).toBeNull();
    expect(nodePercent(node({ status: "unknown", rows: 0, processes: 0 }))).toBeNull();
    expect(nodePercent(node({ status: "noOutput", rows: 0 }))).toBeNull();
    expect(nodePercent(node({ status: "ended" }))).toBeNull();
  });
});

describe("nodeSkew", () => {
  it("divides the largest segment by the average", () => {
    expect(nodeSkew(node({ rows: 100, maxRows: 75 }))).toBe(3);
  });

  it("needs more than one process and some rows", () => {
    expect(nodeSkew(node({ processes: 1 }))).toBeNull();
    expect(nodeSkew(node({ rows: 0, maxRows: 0 }))).toBeNull();
  });
});

describe("nodeDepths", () => {
  it("follows the parents", () => {
    const depths = nodeDepths([node({ id: 7 }), node({ id: 1, parentId: 7 }), node({ id: 3, parentId: 1 }), node({ id: 4, parentId: 7 })]);
    expect([...depths.values()]).toEqual([0, 1, 2, 1]);
  });
});
