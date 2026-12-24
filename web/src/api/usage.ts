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

import { get, post, type RequestOptions } from "./http";
import type { ExportFormat } from "./exports";

export type UsageGroupBy = "role" | "role_group" | "database" | "resource_group" | "application";

export interface UsageMetrics {
  queries: number;
  runSeconds: number;
  queueSeconds: number;
  cpuSeconds: number;
  readBytes: number;
  writeBytes: number;
  spillBytes: number;
  errors: number;
  canceled: number;
}

export type UsageMetric = keyof UsageMetrics;

export interface UsageRow {
  name: string;
  /** Set when the row does not stand for one name. */
  kind?: "unknown" | "none" | "rest";
  current: UsageMetrics;
  previous: UsageMetrics;
}

export interface UsageDay extends UsageMetrics {
  date: string;
}

export interface UsageReport {
  from: string;
  to: string;
  previousFrom: string;
  timezone: string;
  groupBy: UsageGroupBy;
  total: UsageMetrics;
  previousTotal: UsageMetrics;
  previousComplete: boolean;
  days: UsageDay[];
  rows: UsageRow[];
  completeUntil: string;
  archiveFrom: string | null;
  legacyQueries: number;
  rowCount: number;
  page: number;
  pageSize: number;
  maxDays: number;
  running: number | null;
}

export type UsageResponse =
  | ({ available: true } & UsageReport)
  | { available: false; message: string; maxDays: number };

/** Exact names. An empty text is a real value; a missing one is no filter. */
export const USAGE_FILTERS = ["role", "role_group", "database", "resource_group", "application"] as const;
export type UsageFilter = Partial<Record<UsageGroupBy, string>>;

export interface UsageParams {
  from: string;
  to: string;
  timezone: string;
  groupBy: UsageGroupBy;
  filter: UsageFilter;
  sort: string;
  order: "asc" | "desc";
  page?: number;
}

function usageSearchParams(params: UsageParams): URLSearchParams {
  const q = new URLSearchParams({
    from: params.from,
    to: params.to,
    timezone: params.timezone,
    group_by: params.groupBy,
    sort: params.sort,
    order: params.order,
  });
  writeUsageFilter(q, params.filter);
  if (params.page) q.set("page", String(params.page));
  return q;
}

export function readUsageFilter(q: URLSearchParams, prefix = ""): UsageFilter {
  const filter: UsageFilter = {};
  for (const name of USAGE_FILTERS) {
    const value = q.get(prefix + name);
    if (value !== null) filter[name] = value;
  }
  return filter;
}

export function writeUsageFilter(q: URLSearchParams, filter: UsageFilter, prefix = "") {
  for (const name of USAGE_FILTERS) {
    const value = filter[name];
    if (value === undefined) q.delete(prefix + name);
    else q.set(prefix + name, value);
  }
}

/** Limit a history search, or a link to it, to the queries behind a number. */
export function writeUsageLink(q: URLSearchParams, filter: UsageFilter) {
  q.set("usage", "true");
  writeUsageFilter(q, filter, "usage_");
}

export function getUsage(params: UsageParams, options: RequestOptions = {}) {
  return get<UsageResponse>(`/api/usage?${usageSearchParams(params).toString()}`, options);
}

export function usageExportUrl(params: UsageParams, format: ExportFormat): string {
  const q = usageSearchParams(params);
  q.delete("page");
  q.set("format", format);
  return `/api/usage/export?${q.toString()}`;
}

export interface UsageReportDefinition {
  id: string;
  version: number;
  name: string;
  enabled: boolean;
  groupBy: UsageGroupBy;
  sortBy: UsageMetric;
  frequency: "daily" | "weekly" | "monthly";
  /** From Sunday = 0, for weekly reports. */
  weekday: number;
  /** 1 to 28, for monthly reports. */
  monthDay: number;
  time: string;
  timezone: string;
  channel: string;
  recipients: string[];
}

export interface UsageReportRun {
  /** Empty for a run started with "Send now". */
  day?: string;
  from: string;
  to: string;
  status: "pending" | "sending" | "sent" | "partial" | "failed" | "unknown";
  attempts: number;
  queuedAt: string;
  nextAt?: string;
  finishedAt?: string;
  error?: string;
}

export interface ScheduledUsageReport extends UsageReportDefinition {
  nextAt: string | null;
  runs: UsageReportRun[];
  problem?: string;
}

export interface UsageReportChannel {
  name: string;
  recipients: string[];
}

export interface UsageReportsResponse {
  available: boolean;
  message?: string;
  channels: UsageReportChannel[];
  reports: ScheduledUsageReport[];
}

export function getUsageReports(options: RequestOptions = {}) {
  return get<UsageReportsResponse>("/api/usage/reports", options);
}

export function saveUsageReport(report: UsageReportDefinition) {
  return post<UsageReportDefinition>("/api/usage/reports/save", report);
}

export function deleteUsageReport(id: string, version: number) {
  return post<{ ok: boolean }>("/api/usage/reports/delete", { id, version });
}

export function sendUsageReport(id: string) {
  return post<UsageReportRun>("/api/usage/reports/send", { id });
}

export function previewUsageReport(report: UsageReportDefinition) {
  return post<{ subject: string; html: string; fileName: string }>("/api/usage/reports/preview", report);
}
