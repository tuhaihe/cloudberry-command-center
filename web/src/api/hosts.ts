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

import { encodePathSegment, get, type RequestOptions } from "./http";
import type { DataQuality, QueryKey, RuntimeMetrics, SkewInfo } from "./types";

// ---------------------------------------------------------------------------
// Hosts running queries
// ---------------------------------------------------------------------------

export interface RunningHostInfo {
  hostName: string;
  segindex: number[];
  activeQueries: number;
  activeSlices: number;
  cpuUsage: number;
  memoryUsage: number;
  diskUsage: number;
  spillBytes: number;
  skew: SkewInfo | null;
  dataQuality: DataQuality | null;
  avg5: number;
  diskReads: number;
  diskWrites: number;
  totalSessions: number;
}

export interface HostsRunningQueriesResponse {
  hosts: RunningHostInfo[];
}

export interface HostRunningQueryInfo {
  queryKey: QueryKey | null;
  userName: string;
  dbName: string;
  queryText: string;
  runtimeMetrics: RuntimeMetrics | null;
  skew: SkewInfo | null;
  dataQuality: DataQuality | null;
  state: string;
  isIdle: boolean;
}

export interface HostRunningQueriesResponse {
  hostName: string;
  segindex: number[];
  queries: HostRunningQueryInfo[];
  dataQuality: DataQuality | null;
  nextPageToken: string;
}

export function getHostsRunningQueries(options: RequestOptions = {}) {
  return get<HostsRunningQueriesResponse>("/api/hosts/running-queries", options);
}

/**
 * Trend metrics by name. A missing name means the value is not known: an older
 * agent, a host reboot or a missed sample. It never means 0. CPU values are
 * fractions from 0 to 1.
 */
export type MetricName =
  | "cpuUsage" | "cpuUser" | "cpuSystem" | "cpuIowait" | "cpuSteal"
  | "load1" | "load5" | "load15"
  | "memoryUsedBytes" | "memoryTotalBytes" | "swapUsedBytes" | "swapTotalBytes"
  | "committedBytes" | "commitLimitBytes"
  | "netRxBytesPerSec" | "netTxBytesPerSec"
  | "hostReadBytesPerSec" | "hostWriteBytesPerSec"
  | "queryReadBytesPerSec" | "queryWriteBytesPerSec" | "queryMemoryBytes"
  | "spillBytes" | "activeQueries"
  | "runningQueries" | "queuedQueries" | "blockedQueries" | "sessions" | "maxConnections";

export type MetricValues = Partial<Record<MetricName, number>>;

export interface TrendPoint {
  metrics: MetricValues;
  /** Highest value in the step; only when a frame covers several samples. */
  max?: MetricValues;
}

/** The part of a frame that every source has. */
export interface TrendFrame {
  time: string;
  cluster: TrendPoint;
  hosts: Array<TrendPoint & { hostName: string }>;
}

export interface MetricsTrendClusterPoint extends TrendPoint {
  cpuUsageAvg: number;
  cpuUsageMax: number;
  memoryUsedBytes: number;
  memoryTotalBytes: number;
  activeQueries: number;
  spillBytes: number;
  diskReadBytes: number;
  diskWriteBytes: number;
  hostCount: number;
}

export interface MetricsTrendHostPoint extends TrendPoint {
  hostName: string;
  segindex: number[];
  cpuUsage: number;
  avg5: number;
  /** Summed RSS of query processes on the host, not host memory usage. */
  memoryUsage: number;
  memoryTotalBytes: number;
  /** Host MemAvailable; 0 (or absent) when the agent does not report it. */
  memoryAvailableBytes?: number;
  activeQueries: number;
  activeSlices: number;
  spillBytes: number;
  diskReadBytes: number;
  diskWriteBytes: number;
}

export interface MetricsTrendFrame {
  time: string;
  cluster: MetricsTrendClusterPoint;
  hosts: MetricsTrendHostPoint[];
}

export interface TrendLongRange {
  available: boolean;
  reason?: string;
  maxDays: number;
}

export interface TrendResponse<Frame extends TrendFrame = TrendFrame> {
  generatedAt: string;
  from: string;
  to: string;
  frames: Frame[];
  hostNames: string[];
  source: "memory" | "clickhouse";
  stepSeconds: number;
  longRange: TrendLongRange;
}

export interface TrendParams {
  from?: string;
  to?: string;
  /** Limits the host series to one host. */
  host?: string;
  /** "segments" leaves the coordinator host out of the cluster values. */
  scope?: "all" | "segments";
}

export function getMetricsTrend(params: TrendParams = {}, options: RequestOptions = {}) {
  const q = new URLSearchParams();
  for (const [name, value] of Object.entries(params)) {
    if (value) q.set(name, value);
  }
  const qs = q.toString();
  return get<TrendResponse>(`/api/metrics/trends${qs ? `?${qs}` : ""}`, options);
}

/** Frames of the last minutes. They come from memory and have every field. */
export function getLiveMetrics(options: RequestOptions = {}) {
  const from = new Date(Date.now() - 5 * 60 * 1000).toISOString();
  return get<TrendResponse<MetricsTrendFrame>>(`/api/metrics/trends?${new URLSearchParams({ from })}`, options);
}

export function getHostRunningQueries(
  hostName: string,
  params: { pageSize?: number; pageToken?: string } = {},
  options: RequestOptions = {},
) {
  const q = new URLSearchParams();
  if (params.pageSize) q.set("page_size", String(params.pageSize));
  if (params.pageToken) q.set("page_token", params.pageToken);
  const qs = q.toString();
  return get<HostRunningQueriesResponse>(
    `/api/hosts/${encodePathSegment(hostName)}/running-queries${qs ? `?${qs}` : ""}`,
    options,
  );
}
