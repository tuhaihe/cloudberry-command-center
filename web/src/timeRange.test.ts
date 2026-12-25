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
import {
  DEFAULT_TIME_RANGE,
  formatTimeRangeWindow,
  hasTimeRangeParams,
  isTimeRangePreset,
  longestLivePreset,
  needsLongHistory,
  parseTimeRangeParams,
  resolveTimeRange,
  sameTimeRangeSelection,
  writeTimeRangeParams,
} from "./timeRange";

describe("parseTimeRangeParams", () => {
  it("defaults when the preset is missing or unknown", () => {
    expect(parseTimeRangeParams(new URLSearchParams())).toEqual({ preset: DEFAULT_TIME_RANGE });
    expect(parseTimeRangeParams(new URLSearchParams("timeRange=2w"))).toEqual({ preset: DEFAULT_TIME_RANGE });
  });

  it("reads relative presets", () => {
    expect(parseTimeRangeParams(new URLSearchParams("timeRange=30d"))).toEqual({ preset: "30d" });
    expect(parseTimeRangeParams(new URLSearchParams("timeRange=live"))).toEqual({ preset: "30m" });
    expect(parseTimeRangeParams(new URLSearchParams("timeRange=7d"))).toEqual({ preset: "7d" });
  });

  it("reads a valid custom range and normalises it to ISO strings", () => {
    const parsed = parseTimeRangeParams(
      new URLSearchParams("timeRange=custom&from=2026-01-01T00:00:00Z&to=2026-01-02T00:00:00Z"),
    );
    expect(parsed).toEqual({
      preset: "custom",
      from: "2026-01-01T00:00:00.000Z",
      to: "2026-01-02T00:00:00.000Z",
    });
  });

  it("rejects custom ranges that are incomplete, invalid or reversed", () => {
    for (const query of [
      "timeRange=custom",
      "timeRange=custom&from=2026-01-01T00:00:00Z",
      "timeRange=custom&from=bad&to=2026-01-02T00:00:00Z",
      "timeRange=custom&from=2026-01-02T00:00:00Z&to=2026-01-01T00:00:00Z",
    ]) {
      expect(parseTimeRangeParams(new URLSearchParams(query))).toEqual({ preset: DEFAULT_TIME_RANGE });
    }
  });
});

describe("writeTimeRangeParams", () => {
  it("writes custom bounds and removes them for presets", () => {
    const params = new URLSearchParams("tab=history");
    writeTimeRangeParams(params, { preset: "custom", from: "a", to: "b" });
    expect(params.get("timeRange")).toBe("custom");
    expect(params.get("from")).toBe("a");
    expect(params.get("to")).toBe("b");
    writeTimeRangeParams(params, { preset: "1h" });
    expect(params.get("timeRange")).toBe("1h");
    expect(params.has("from")).toBe(false);
    expect(params.has("to")).toBe(false);
    expect(params.get("tab")).toBe("history");
    expect(hasTimeRangeParams(params)).toBe(true);
  });
});

describe("resolveTimeRange", () => {
  const now = Date.parse("2026-06-01T12:00:00Z");

  it("anchors relative presets at the given time", () => {
    expect(resolveTimeRange({ preset: "30m" }, now)).toMatchObject({
      preset: "30m",
      from: "2026-06-01T11:30:00.000Z",
      to: "2026-06-01T12:00:00.000Z",
    });
    expect(resolveTimeRange({ preset: "24h" }, now).from).toBe("2026-05-31T12:00:00.000Z");
  });

  it("returns custom bounds unchanged", () => {
    const range = resolveTimeRange({ preset: "custom", from: "x", to: "y" }, now);
    expect(range).toMatchObject({ preset: "custom", from: "x", to: "y" });
  });

  it("falls back to 24h for a custom preset without bounds", () => {
    expect(resolveTimeRange({ preset: "custom" }, now).preset).toBe("24h");
  });
});

describe("needsLongHistory", () => {
  const now = Date.parse("2026-06-01T12:00:00Z");
  it("is false only for the last 30 minutes", () => {
    expect(needsLongHistory({ preset: "30m" }, now)).toBe(false);
    expect(needsLongHistory({ preset: "1h" }, now)).toBe(true);
    const recent = { preset: "custom", from: "2026-06-01T11:40:00Z", to: "2026-06-01T11:50:00Z" } as const;
    const old = { preset: "custom", from: "2026-06-01T09:00:00Z", to: "2026-06-01T09:10:00Z" } as const;
    expect(needsLongHistory(recent, now)).toBe(false);
    expect(needsLongHistory(old, now)).toBe(true);
  });
});

describe("helpers", () => {
  it("validates presets", () => {
    expect(isTimeRangePreset("6h")).toBe(true);
    expect(isTimeRangePreset("custom")).toBe(true);
    expect(isTimeRangePreset("bogus")).toBe(false);
    expect(isTimeRangePreset(null)).toBe(false);
  });

  it("compares selections", () => {
    expect(sameTimeRangeSelection({ preset: "1h" }, { preset: "1h" })).toBe(true);
    expect(sameTimeRangeSelection({ preset: "1h" }, { preset: "6h" })).toBe(false);
    expect(
      sameTimeRangeSelection({ preset: "custom", from: "a", to: "b" }, { preset: "custom", from: "a", to: "c" }),
    ).toBe(false);
  });

  it("formats a window and handles invalid dates", () => {
    expect(formatTimeRangeWindow("bad", "2026-01-01T00:00:00Z")).toBe("—");
    expect(formatTimeRangeWindow("2026-01-01T00:00:00Z", "2026-01-02T00:00:00Z")).toContain("→");
  });
});

describe("a history in memory of another length", () => {
  it("limits the presets", () => {
    const day = 24 * 60 * 60 * 1000;
    expect(longestLivePreset()).toBe("30m");
    expect(longestLivePreset(day)).toBe("24h");
    expect(longestLivePreset(60_000)).toBe("30m");
    expect(needsLongHistory({ preset: "24h" }, Date.now(), day)).toBe(false);
    expect(needsLongHistory({ preset: "3d" }, Date.now(), day)).toBe(true);
  });
});
