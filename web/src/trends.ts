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

import type { MetricName, TrendFrame, TrendPoint, TrendResponse } from "./api/client";
import { hostMemoryUsage, seriesMemorySource, type MemorySource } from "./hostMemory";
import { LIVE_RANGE_MS } from "./timeRange";

export interface TimeWindow {
  /** Milliseconds since the epoch. */
  from: number;
  to: number;
}

export interface TrendSeries {
  name: string;
  values: Array<number | null>;
  /** Highest value of each step; null for single samples. */
  peaks: Array<number | null>;
}

/**
 * The window to request. Live updates move the range with every sample. A long
 * range moves in steps of 1/500 of its length (at least a minute), because
 * asking ClickHouse more often would not change the picture.
 */
export function trendRequestWindow(range: { from: string; to: string }): { from: string; to: string } {
  const from = Date.parse(range.from);
  const to = Date.parse(range.to);
  if (to - from <= LIVE_RANGE_MS) return { from: range.from, to: range.to };
  const step = Math.max(60_000, (to - from) / 500);
  const end = Math.floor(to / step) * step;
  return { from: new Date(end - (to - from)).toISOString(), to: new Date(end).toISOString() };
}

/** The time axis that all charts of one response share. */
export function trendAxis(response: Pick<TrendResponse, "source">, requested: { from: string; to: string }): TimeWindow {
  const to = Date.parse(requested.to);
  const from = Date.parse(requested.from);
  // Without long-term history the answer has only the in-memory window.
  if (response.source === "memory") return { from: Math.max(from, to - LIVE_RANGE_MS), to };
  return { from, to };
}

/** Longest distance between two points that are still joined by a line. */
export function maxGapMs(stepSeconds: number): number {
  return stepSeconds > 0 ? stepSeconds * 1000 * 1.9 : Number.POSITIVE_INFINITY;
}

/**
 * Splits a series into runs of points to draw as separate lines. A missing
 * value or a missing frame ends a run, so a gap in the data is visible.
 */
export function lineRuns(
  times: number[],
  values: Array<number | null>,
  gapMs: number,
): Array<Array<{ time: number; value: number }>> {
  const runs: Array<Array<{ time: number; value: number }>> = [];
  let run: Array<{ time: number; value: number }> = [];
  const finish = () => {
    if (run.length > 0) runs.push(run);
    run = [];
  };
  times.forEach((time, index) => {
    const value = values[index];
    if (value === null || value === undefined) {
      finish();
      return;
    }
    const previous = run[run.length - 1];
    if (previous && time - previous.time > gapMs) finish();
    run.push({ time, value });
  });
  finish();
  return runs;
}

export function latestValue(values: Array<number | null>): number | null {
  return values[values.length - 1] ?? null;
}

type Point = TrendPoint | undefined;

/** The points of the cluster, or of one host, in frame order. */
export function selectPoints(frames: TrendFrame[], hostName?: string): Point[] {
  return frames.map((frame) =>
    hostName === undefined ? frame.cluster : frame.hosts.find((host) => host.hostName === hostName),
  );
}

export function metricSeries(points: Point[], name: string, metric: MetricName, factor = 1): TrendSeries {
  const scaled = (value: number | undefined) => (value === undefined ? null : value * factor);
  return {
    name,
    values: points.map((point) => scaled(point?.metrics[metric])),
    peaks: points.map((point) => scaled(point?.max?.[metric])),
  };
}

/** A metric as a percentage of another one; 0 of 0 (no swap) is 0. */
export function ratioSeries(points: Point[], name: string, part: MetricName, whole: MetricName): TrendSeries {
  const percent = (value: number | undefined, total: number | undefined) => {
    if (value === undefined || total === undefined) return null;
    return total > 0 ? (value / total) * 100 : 0;
  };
  return {
    name,
    values: points.map((point) => percent(point?.metrics[part], point?.metrics[whole])),
    peaks: points.map((point) => percent(point?.max?.[part], point?.metrics[whole])),
  };
}

/** Memory in percent. Older agents only give the RSS of query processes. */
export function memorySeries(points: Point[]): { series: TrendSeries; source: MemorySource } {
  const usage = points.map((point) => {
    const total = point?.metrics.memoryTotalBytes;
    if (!point || total === undefined) return null;
    const used = point.metrics.memoryUsedBytes;
    if (used === undefined && point.metrics.queryMemoryBytes === undefined) return null;
    return hostMemoryUsage({
      memoryUsage: point.metrics.queryMemoryBytes ?? 0,
      memoryTotalBytes: total,
      memoryAvailableBytes: used === undefined ? undefined : total - used,
    });
  });
  const series = ratioSeries(points, "used", "memoryUsedBytes", "memoryTotalBytes");
  return {
    series: { ...series, values: usage.map((item) => item?.percent ?? null) },
    source: seriesMemorySource(usage.map((item) => item?.source)),
  };
}
