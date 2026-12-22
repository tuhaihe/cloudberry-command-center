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


import { describe, expect, it } from "vitest";
import type { QueryRuntimeReplayResponse, SegmentMetricsInfo } from "./api/client";
import { diagnoseQuery, findTableFromPlan, parseExpectedSegments, type QueryDiagnosisSource } from "./diagnosis";

function source(overrides: Partial<QueryDiagnosisSource> = {}): QueryDiagnosisSource {
  return {
    queryText: "select 1",
    database: "postgres",
    planText: "",
    analyzeText: "",
    status: "QUERY_STATUS_DONE",
    durationSeconds: 1,
    userSeconds: 1,
    kernelSeconds: 0,
    spillBytes: 0,
    spillFiles: 0,
    totalTupleCount: 0,
    totalNtuples: 0,
    totalNloops: 0,
    querySlices: 0,
    networkSentBytes: 0,
    blockedBySessId: 0,
    waitMode: "",
    waitEventType: "",
    waitEvent: "",
    rsgName: "",
    segmentMetrics: [],
    ...overrides,
  };
}

function segment(segindex: number, rows: number): SegmentMetricsInfo {
  return {
    segmentKey: { segindex } as SegmentMetricsInfo["segmentKey"],
    metrics: { instrumentation: { tuplecount: rows } },
  } as unknown as SegmentMetricsInfo;
}

const plan = [
  "Gather Motion 1:1  (slice1; segments: 1)  (cost=0.00..431.00 rows=1 width=8)",
  "  ->  Redistribute Motion 3:3  (slice2; segments: 3)  (cost=0.00..431.00 rows=1 width=8)",
  "        ->  Seq Scan on public.orders  (cost=0.00..431.00 rows=1 width=8)",
].join("\n");

describe("parseExpectedSegments", () => {
  it("does not name a hidden blocking session", () => {
    const report = diagnoseQuery(source({ blockedBySessId: -1 }), null);
    const finding = report.findings.find((item) => item.id === "diagnosis-lock-wait");
    expect(finding?.summary).toBe("The query is blocked by another session.");
    expect(finding?.links).toEqual([]);
  });

  it("takes the largest segment count, not the top Gather Motion", () => {
    expect(parseExpectedSegments(plan)).toBe(3);
  });

  it("returns null when the plan has no segment counts", () => {
    expect(parseExpectedSegments("Result  (cost=0.00..0.01 rows=1 width=4)")).toBeNull();
    expect(parseExpectedSegments("")).toBeNull();
  });
});

describe("segment row skew", () => {
  it("flags all rows on one segment even when the others report zero", () => {
    const report = diagnoseQuery(
      source({ segmentMetrics: [segment(0, 1000), segment(1, 0), segment(2, 0), segment(3, 0)] }),
      null,
    );
    const finding = report.findings.find((item) => item.id === "diagnosis-segment-rows");
    expect(finding).toBeDefined();
    expect(finding?.summary).toContain("Segment 0");
    expect(finding?.summary).toContain("4.0×");
  });

  it("stays quiet for an even distribution", () => {
    const report = diagnoseQuery(source({ segmentMetrics: [segment(0, 100), segment(1, 100), segment(2, 110)] }), null);
    expect(report.findings.some((item) => item.id === "diagnosis-segment-rows")).toBe(false);
  });

  it("ignores the coordinator and needs at least one row", () => {
    const report = diagnoseQuery(source({ segmentMetrics: [segment(-1, 500), segment(0, 0), segment(1, 0)] }), null);
    expect(report.findings.some((item) => item.id === "diagnosis-segment-rows")).toBe(false);
  });
});

describe("replay CPU skew", () => {
  const replay = {
    frames: [
      {
        time: "2026-01-01T00:00:00Z",
        dataQuality: null,
        total: { spillBytes: 0 },
        cells: [
          { sliceId: 2, segindex: 0, runtimeMetrics: { utime: 900, stime: 0 } },
          { sliceId: 2, segindex: 1, runtimeMetrics: { utime: 50, stime: 0 } },
        ],
      },
    ],
  } as unknown as QueryRuntimeReplayResponse;

  it("uses the plan's segment count as the denominator", () => {
    const report = diagnoseQuery(source({ planText: plan }), replay);
    expect(report.expectedSegments).toBe(3);
    expect(report.observedSegments).toEqual([0, 1]);
    const finding = report.findings.find((item) => item.id === "diagnosis-segment-cpu-skew");
    expect(finding?.summary).toContain("3-segment average");
    expect(finding?.summary).toContain("94.7%");
  });
});

describe("other findings", () => {
  it("reports spill with a readable size", () => {
    const report = diagnoseQuery(source({ spillBytes: 2 * 1024 ** 3, spillFiles: 3 }), null);
    const finding = report.findings[0];
    expect(finding?.id).toBe("diagnosis-spill");
    expect(finding?.severity).toBe("critical");
    expect(finding?.summary).toContain("2.00 GB");
  });

  it("reports mostly non-CPU time as a fraction", () => {
    const report = diagnoseQuery(source({ durationSeconds: 100, userSeconds: 1, kernelSeconds: 0 }), null);
    expect(report.findings.find((item) => item.id === "diagnosis-low-cpu")?.summary).toContain("(1.0%)");
  });

  it("finds the scanned table in a plan", () => {
    expect(findTableFromPlan(plan)).toEqual({ schema: "public", table: "orders" });
  });
});
