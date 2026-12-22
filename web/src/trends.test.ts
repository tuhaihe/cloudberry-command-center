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
import type { TrendFrame, TrendResponse } from "./api/client";
import {
  latestValue,
  lineRuns,
  maxGapMs,
  memorySeries,
  metricSeries,
  ratioSeries,
  selectPoints,
  trendAxis,
  trendRequestWindow,
} from "./trends";

const minute = 60_000;

describe("lineRuns", () => {
  it("breaks the line at a missing value", () => {
    const runs = lineRuns([0, 15, 30, 45], [1, null, 0, 2], 100);
    expect(runs).toEqual([[{ time: 0, value: 1 }], [{ time: 30, value: 0 }, { time: 45, value: 2 }]]);
  });

  it("breaks the line where a frame is missing, but not at a late sample", () => {
    const gap = maxGapMs(15);
    expect(lineRuns([0, 15_000, 45_000], [1, 1, 1], gap)).toHaveLength(2);
    expect(lineRuns([0, 15_000, 32_000], [1, 1, 1], gap)).toHaveLength(1);
  });

  it("returns nothing without values", () => {
    expect(lineRuns([0, 1], [null, null], 10)).toEqual([]);
  });
});

describe("trendRequestWindow", () => {
  it("keeps a live range and moves a long one in steps", () => {
    const live = { from: "2026-06-01T11:30:07.000Z", to: "2026-06-01T12:00:07.000Z" };
    expect(trendRequestWindow(live)).toEqual(live);
    const day = (to: string) => ({ from: new Date(Date.parse(to) - 24 * 60 * minute).toISOString(), to });
    const first = trendRequestWindow(day("2026-06-01T12:00:10.000Z"));
    expect(trendRequestWindow(day("2026-06-01T12:00:25.000Z"))).toEqual(first);
    expect(Date.parse(first.to) - Date.parse(first.from)).toBe(24 * 60 * minute);
  });
});

describe("trendAxis", () => {
  const requested = { from: "2026-06-01T00:00:00Z", to: "2026-06-01T12:00:00Z" };
  it("shows the whole range from ClickHouse and 30 minutes from memory", () => {
    const to = Date.parse(requested.to);
    expect(trendAxis({ source: "clickhouse" } as TrendResponse, requested).from).toBe(Date.parse(requested.from));
    expect(trendAxis({ source: "memory" } as TrendResponse, requested)).toEqual({ from: to - 30 * minute, to });
  });
});

describe("series", () => {
  const frames: TrendFrame[] = [
    {
      time: "a",
      cluster: { metrics: { cpuUser: 0.5, swapUsedBytes: 0, swapTotalBytes: 0 }, max: { cpuUser: 0.75 } },
      hosts: [{ hostName: "sdw1", metrics: { memoryTotalBytes: 200, memoryUsedBytes: 50, queryMemoryBytes: 10 } }],
    },
    {
      time: "b",
      cluster: { metrics: {} },
      hosts: [{ hostName: "sdw1", metrics: { memoryTotalBytes: 200, queryMemoryBytes: 10 } }],
    },
    { time: "c", cluster: { metrics: { cpuUser: 0 } }, hosts: [] },
  ];

  it("keeps unknown and zero apart", () => {
    expect(metricSeries(selectPoints(frames), "user", "cpuUser", 100)).toEqual({
      name: "user", values: [50, null, 0], peaks: [75, null, null],
    });
    expect(ratioSeries(selectPoints(frames), "swap", "swapUsedBytes", "swapTotalBytes").values).toEqual([0, null, null]);
    expect(latestValue([1, null])).toBeNull();
  });

  it("falls back to query memory for older agents and says so", () => {
    const { series, source } = memorySeries(selectPoints(frames, "sdw1"));
    expect(series.values).toEqual([25, 5, null]);
    expect(source).toBe("mixed");
  });
});
