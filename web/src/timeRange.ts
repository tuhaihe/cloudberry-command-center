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

export type TimeRangePreset = "30m" | "1h" | "6h" | "24h" | "3d" | "7d" | "30d" | "custom";

export interface TimeRangeSelection {
  preset: TimeRangePreset;
  from?: string;
  to?: string;
}

export interface ResolvedTimeRange {
  preset: TimeRangePreset;
  from: string;
  to: string;
  label: string;
}

export const DEFAULT_TIME_RANGE: TimeRangePreset = "24h";
export const TIME_RANGE_PARAM = "timeRange";
/** The history that the service keeps in memory. */
export const LIVE_RANGE_MS = 30 * 60 * 1000;

const durationMs: Record<Exclude<TimeRangePreset, "custom">, number> = {
  "30m": 30 * 60 * 1000,
  "1h": 60 * 60 * 1000,
  "6h": 6 * 60 * 60 * 1000,
  "24h": 24 * 60 * 60 * 1000,
  "3d": 3 * 24 * 60 * 60 * 1000,
  "7d": 7 * 24 * 60 * 60 * 1000,
  "30d": 30 * 24 * 60 * 60 * 1000,
};

export const timeRangeOptions = [
  { label: "Live (last 30 min)", value: "30m" },
  { label: "Last 1 hour", value: "1h" },
  { label: "Last 6 hours", value: "6h" },
  { label: "Last 24 hours", value: "24h" },
  { label: "Last 3 days", value: "3d" },
  { label: "Last 7 days", value: "7d" },
  { label: "Last 30 days", value: "30d" },
  { label: "Custom range", value: "custom" },
] as const;

const presetLabels: Record<TimeRangePreset, string> = {
  "30m": "Live (last 30 min)",
  "1h": "Last 1 hour",
  "6h": "Last 6 hours",
  "24h": "Last 24 hours",
  "3d": "Last 3 days",
  "7d": "Last 7 days",
  "30d": "Last 30 days",
  custom: "Custom range",
};

const validPresets = new Set<TimeRangePreset>([
  "30m",
  "1h",
  "6h",
  "24h",
  "3d",
  "7d",
  "30d",
  "custom",
]);

export function isTimeRangePreset(value: string | null): value is TimeRangePreset {
  return value !== null && validPresets.has(value as TimeRangePreset);
}

export function parseTimeRangeParams(params: URLSearchParams): TimeRangeSelection {
  // "live" is the name of the shortest range in older bookmarks.
  const param = params.get("timeRange");
  const rawPreset = param === "live" ? "30m" : param;
  if (!isTimeRangePreset(rawPreset)) {
    return { preset: DEFAULT_TIME_RANGE };
  }
  if (rawPreset !== "custom") {
    return { preset: rawPreset };
  }

  const rawFrom = params.get("from");
  const rawTo = params.get("to");
  if (!rawFrom || !rawTo) {
    return { preset: DEFAULT_TIME_RANGE };
  }
  const from = new Date(rawFrom);
  const to = new Date(rawTo);
  if (Number.isNaN(from.getTime()) || Number.isNaN(to.getTime()) || from.getTime() >= to.getTime()) {
    return { preset: DEFAULT_TIME_RANGE };
  }
  return { preset: "custom", from: from.toISOString(), to: to.toISOString() };
}

export function hasTimeRangeParams(params: URLSearchParams): boolean {
  return params.has("timeRange");
}

export function writeTimeRangeParams(params: URLSearchParams, selection: TimeRangeSelection): void {
  params.set("timeRange", selection.preset);
  if (selection.preset === "custom" && selection.from && selection.to) {
    params.set("from", selection.from);
    params.set("to", selection.to);
  } else {
    params.delete("from");
    params.delete("to");
  }
}

export function sameTimeRangeSelection(left: TimeRangeSelection, right: TimeRangeSelection): boolean {
  return left.preset === right.preset && left.from === right.from && left.to === right.to;
}

export function resolveTimeRange(selection: TimeRangeSelection, now = Date.now()): ResolvedTimeRange {
  if (selection.preset === "custom" && selection.from && selection.to) {
    return {
      preset: "custom",
      from: selection.from,
      to: selection.to,
      label: "Custom range",
    };
  }
  const preset: Exclude<TimeRangePreset, "custom"> =
    selection.preset === "custom" ? "24h" : selection.preset;
  const duration = durationMs[preset];
  return {
    preset,
    from: new Date(now - duration).toISOString(),
    to: new Date(now).toISOString(),
    label: presetLabels[preset],
  };
}

/** Whether a selection needs more than the in-memory history, which holds memoryMs. */
export function needsLongHistory(
  selection: TimeRangeSelection,
  now = Date.now(),
  memoryMs = LIVE_RANGE_MS,
): boolean {
  // The minute covers the time between picking a range and using it.
  return now - Date.parse(resolveTimeRange(selection, now).from) > memoryMs + 60_000;
}

/** The longest preset that the in-memory history covers. */
export function longestLivePreset(memoryMs = LIVE_RANGE_MS): Exclude<TimeRangePreset, "custom"> {
  const presets = Object.keys(durationMs) as Exclude<TimeRangePreset, "custom">[];
  return presets.filter((preset) => durationMs[preset] <= memoryMs).pop() ?? "30m";
}

export function formatTimeRangeWindow(from: string, to: string): string {
  const fromDate = new Date(from);
  const toDate = new Date(to);
  if (Number.isNaN(fromDate.getTime()) || Number.isNaN(toDate.getTime())) {
    return "—";
  }
  const formatter = new Intl.DateTimeFormat(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
  return `${formatter.format(fromDate)} → ${formatter.format(toDate)}`;
}
