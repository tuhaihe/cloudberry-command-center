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
import type { ExportFormat } from "./exports";
import { writeUsageLink, type UsageFilter } from "./usage";
import type {
  LocksResponse,
  NodeProgressResponse,
  PidProcInfoResponse,
  QueriesResponse,
  QueryHistoryDetailResponse,
  QueryHistoryResponse,
  QueryResponse,
  QueryRunningMetricsResponse,
  QueryRuntimeReplayResponse,
  SessionResponse,
  SessionStatsResponse,
  SessionsResponse,
} from "./types";

// ─── Read endpoints ──────────────────────────────────────────────

export interface GetSessionsParams {
  showSystem?: boolean;
  showOwn?: boolean;
  showQueryType?: string;
  pageSize?: number;
  pageToken?: string;
  sort?: string[];
  /** A session matches a list when it has one of the values. */
  filters?: Record<string, string | string[]>;
}

function sessionsSearchParams(params: GetSessionsParams): URLSearchParams {
  const q = new URLSearchParams();
  if (params.showSystem) q.set("show_system", "true");
  if (params.showOwn) q.set("show_own", "true");
  if (params.showQueryType) q.set("show_query_type", params.showQueryType);
  if (params.pageSize) q.set("page_size", String(params.pageSize));
  if (params.pageToken) q.set("page_token", params.pageToken);
  params.sort?.forEach((s) => q.append("sort", s));
  if (params.filters) {
    for (const [k, v] of Object.entries(params.filters)) {
      [v].flat().forEach((value) => q.append(k, value));
    }
  }
  return q;
}

export function getSessions(params: GetSessionsParams = {}, options: RequestOptions = {}) {
  const qs = sessionsSearchParams(params).toString();
  return get<SessionsResponse>(`/api/sessions${qs ? "?" + qs : ""}`, options);
}

/** Exports take the filters of a list, but always return every page. */
function exportUrl(path: string, query: URLSearchParams, format: ExportFormat): string {
  for (const name of ["page", "page_size", "page_token"]) query.delete(name);
  query.set("format", format);
  return `${path}?${query.toString()}`;
}

export function sessionsExportUrl(params: GetSessionsParams, format: ExportFormat): string {
  return exportUrl("/api/sessions/export", sessionsSearchParams(params), format);
}

export function queriesExportUrl(params: GetQueriesParams, format: ExportFormat): string {
  return exportUrl("/api/queries/export", queriesSearchParams(params), format);
}

export function historyExportUrl(params: QueryHistoryParams, format: ExportFormat): string {
  return exportUrl("/api/history/export", historySearchParams(params), format);
}

export function getSession(sessId: number, options: RequestOptions = {}) {
  return get<SessionResponse>(`/api/session/${encodePathSegment(sessId)}`, options);
}

export interface GetQueriesParams {
  showOwn?: boolean;
  pageSize?: number;
  pageToken?: string;
  sort?: string[];
  filters?: Record<string, string>;
}

function queriesSearchParams(params: GetQueriesParams): URLSearchParams {
  const q = new URLSearchParams();
  if (params.showOwn) q.set("show_own", "true");
  if (params.pageSize) q.set("page_size", String(params.pageSize));
  if (params.pageToken) q.set("page_token", params.pageToken);
  params.sort?.forEach((s) => q.append("sort", s));
  if (params.filters) {
    for (const [k, v] of Object.entries(params.filters)) {
      q.set(k, v);
    }
  }
  return q;
}

export function getQueries(params: GetQueriesParams = {}, options: RequestOptions = {}) {
  const qs = queriesSearchParams(params).toString();
  return get<QueriesResponse>(`/api/queries${qs ? "?" + qs : ""}`, options);
}

export function getQuery(ssid: number, ccnt: number, options: RequestOptions = {}) {
  return get<QueryResponse>(`/api/query/${encodePathSegment(ssid)}/${encodePathSegment(ccnt)}`, options);
}

export function getQueryRunningMetrics(ssid: number, ccnt: number, options: RequestOptions = {}) {
  return get<QueryRunningMetricsResponse>(`/api/query/${encodePathSegment(ssid)}/${encodePathSegment(ccnt)}/running-metrics`, options);
}

export function getQueryNodeProgress(ssid: number, ccnt: number, options: RequestOptions = {}) {
  return get<NodeProgressResponse>(`/api/query/${encodePathSegment(ssid)}/${encodePathSegment(ccnt)}/node-progress`, options);
}

/**
 * Fetch the plan replay. By default every frame carries its totals and only
 * the newest frame carries cells; pass `at` (a frame time) to get the cells of
 * that frame instead.
 */
export function getQueryRuntimeReplay(ssid: number, ccnt: number, at?: string, options: RequestOptions = {}) {
  const qs = at ? `?at=${encodeURIComponent(at)}` : "";
  return get<QueryRuntimeReplayResponse>(
    `/api/query/${encodePathSegment(ssid)}/${encodePathSegment(ccnt)}/replay${qs}`,
    options,
  );
}

export interface GetPidProcInfoParams {
  hostname?: string;
  ssid: number;
  ccnt?: number;
  segindex?: number;
  sliceId?: number;
  pageSize?: number;
  pageToken?: string;
}

export function getPidProcInfo(params: GetPidProcInfoParams, options: RequestOptions = {}) {
  const q = new URLSearchParams();
  if (params.hostname) q.set("hostname", params.hostname);
  q.set("ssid", String(params.ssid));
  if (params.ccnt !== undefined) q.set("ccnt", String(params.ccnt));
  if (params.segindex !== undefined) q.set("segindex", String(params.segindex));
  if (params.sliceId !== undefined) q.set("slice_id", String(params.sliceId));
  if (params.pageSize) q.set("page_size", String(params.pageSize));
  if (params.pageToken) q.set("page_token", params.pageToken);
  return get<PidProcInfoResponse>(`/api/procfs/pid-proc-info?${q.toString()}`, options);
}

export function getSessionStats(options: RequestOptions = {}) {
  return get<SessionStatsResponse>("/api/stats/sessions", options);
}

export function getLocks(options: RequestOptions = {}) {
  return get<LocksResponse>("/api/locks", options);
}

export interface QueryHistoryParams {
  from?: string;
  to?: string;
  user?: string;
  database?: string;
  status?: string;
  statKind?: string;
  queryText?: string;
  /** RE2 regular expression on the query text. */
  queryPattern?: string;
  application?: string;
  errorText?: string;
  minDurationSec?: number;
  maxDurationSec?: number;
  resourceGroup?: string;
  minCpuSec?: number;
  minPeakMemoryKb?: number;
  minSpillBytes?: number;
  minDiskReadBytes?: number;
  minDiskWriteBytes?: number;
  minPlanCost?: number;
  showSystem?: boolean;
  /** Only the queries behind a number of the Usage page. */
  usage?: UsageFilter;
  page?: number;
  pageSize?: number;
}

export function historySearchParams(params: QueryHistoryParams): URLSearchParams {
  const q = new URLSearchParams();
  if (params.from) q.set("from", params.from);
  if (params.to) q.set("to", params.to);
  if (params.user) q.set("user", params.user);
  if (params.database) q.set("database", params.database);
  if (params.status) q.set("status", params.status);
  if (params.statKind) q.set("stat_kind", params.statKind);
  if (params.queryText) q.set("q", params.queryText);
  if (params.queryPattern) q.set("q_regex", params.queryPattern);
  if (params.application) q.set("application", params.application);
  if (params.errorText) q.set("error", params.errorText);
  if (params.minDurationSec !== undefined) {
    q.set("min_duration_sec", String(params.minDurationSec));
  }
  if (params.maxDurationSec !== undefined) {
    q.set("max_duration_sec", String(params.maxDurationSec));
  }
  if (params.resourceGroup) q.set("rsgname", params.resourceGroup);
  const minimums: Record<string, number | undefined> = {
    min_cpu_sec: params.minCpuSec,
    min_peak_memory_kb: params.minPeakMemoryKb,
    min_spill_bytes: params.minSpillBytes,
    min_disk_read_bytes: params.minDiskReadBytes,
    min_disk_write_bytes: params.minDiskWriteBytes,
    min_plan_cost: params.minPlanCost,
  };
  for (const [name, value] of Object.entries(minimums)) {
    if (value !== undefined) q.set(name, String(value));
  }
  if (params.showSystem) q.set("show_system", "true");
  if (params.usage) writeUsageLink(q, params.usage);
  if (params.page) q.set("page", String(params.page));
  if (params.pageSize) q.set("page_size", String(params.pageSize));
  return q;
}

export function getQueryHistory(params: QueryHistoryParams = {}, options: RequestOptions = {}) {
  const qs = historySearchParams(params).toString();
  return get<QueryHistoryResponse>(`/api/history/queries${qs ? "?" + qs : ""}`, options);
}

export interface QueryHistoryDetailParams {
  ssid: number;
  tmId: number;
  ccnt: number;
  collectTime: string;
  queryId: string;
  planId: string;
  statKind: string;
  aggKey: string;
}

export function getQueryHistoryDetail(params: QueryHistoryDetailParams, options: RequestOptions = {}) {
  const q = new URLSearchParams({
    ssid: String(params.ssid),
    tm_id: String(params.tmId),
    ccnt: String(params.ccnt),
    collect_time: params.collectTime,
    query_id: params.queryId,
    plan_id: params.planId,
  });
  if (params.statKind) q.set("stat_kind", params.statKind);
  if (params.aggKey) q.set("agg_key", params.aggKey);
  return get<QueryHistoryDetailResponse>(`/api/history/query?${q.toString()}`, options);
}
