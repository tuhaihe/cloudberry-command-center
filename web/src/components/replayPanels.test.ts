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


import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../api/http";
import type { QueryDiagnosisSource } from "../diagnosis";
import PlanReplayPanel from "./PlanReplayPanel";
import QueryDiagnosisPanel from "./QueryDiagnosisPanel";

const { useApi } = vi.hoisted(() => ({ useApi: vi.fn() }));
vi.mock("../hooks/useApi", () => ({ useApi }));
vi.mock("../hooks/useCan", () => ({ useCan: () => false }));

const source: QueryDiagnosisSource = {
  queryText: "select 1",
  database: "postgres",
  planText: "",
  analyzeText: "",
  status: "QUERY_STATUS_START",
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
};

const cell = {
  sliceId: 1,
  segindex: 0,
  runtimeMetrics: { utime: 900, stime: 100, vmPeak: 0, vmRss: 0, state: "R", procIo: null, procSpill: null },
};
const replay = {
  available: true,
  frames: [
    {
      time: "2026-12-24T10:00:00Z",
      cells: [cell],
      total: { cpuTicks: 1000, rssBytes: 0, spillBytes: 0, readBytes: 0, writeBytes: 0, cellCount: 1 },
    },
  ],
};

function render(error: Error | null): string {
  // What the hook returns when a request fails after a successful one.
  useApi.mockReturnValue({ data: replay, loading: false, refreshing: false, error, refresh: () => {} });
  return (
    renderToStaticMarkup(createElement(PlanReplayPanel, { ssid: 1, ccnt: 1 })) +
    renderToStaticMarkup(createElement(QueryDiagnosisPanel, { source, ssid: 1, ccnt: 1 }))
  );
}

describe("replay panels", () => {
  beforeEach(() => useApi.mockReset());

  it("drop the last snapshots when the query is not found any more", () => {
    const html = render(new ApiError(404, "query not found"));
    expect(html).toContain("No replay data available");
    expect(html).toContain("Replay snapshots are not retained");
    expect(html).not.toContain("Frame 1");
    expect(html).not.toContain("Replay CPU hotspots");
  });

  it("keep them after an error that can pass", () => {
    const html = render(new ApiError(503, "unavailable"));
    expect(html).toContain("Frame 1");
    expect(html).toContain("Replay CPU hotspots");
  });
});
