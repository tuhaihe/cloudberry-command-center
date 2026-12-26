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

import dayjs from "dayjs";
import type { UsageFilter, UsageGroupBy, UsageMetric, UsageMetrics, UsageReportDefinition, UsageRow } from "./api/usage";
import { formatBytes, formatDuration } from "./format";

export const groupLabels: Record<UsageGroupBy, string> = {
  role: "Role",
  role_group: "Role group",
  database: "Database",
  resource_group: "Resource group",
  application: "Application",
};

export const groupOptions = (Object.keys(groupLabels) as UsageGroupBy[]).map((value) => ({
  value,
  label: groupLabels[value],
}));

interface MetricInfo {
  key: UsageMetric;
  label: string;
  hint: string;
  format: (value: number) => string;
}

const count = (value: number) => value.toLocaleString();
const duration = (value: number) => formatDuration(value);
const bytes = (value: number) => formatBytes(value);

export const usageMetrics: MetricInfo[] = [
  { key: "cpuSeconds", label: "CPU time", hint: "User and system CPU time of all processes, summed over the coordinator and all segments", format: duration },
  { key: "queries", label: "Queries", hint: "Finished statements that clients sent. Queries inside functions count to their statement", format: count },
  { key: "runSeconds", label: "Run time", hint: "Time from start to end, summed over the statements. Parallel statements add up", format: duration },
  { key: "queueSeconds", label: "Queue time", hint: "Time spent waiting for a resource group or queue. Read every 2 seconds, so shorter waits are missing", format: duration },
  { key: "spillBytes", label: "Spill", hint: "Temporary files written because of too little memory, summed over all segments", format: bytes },
  { key: "readBytes", label: "Disk read", hint: "Bytes read from storage, without cached data, summed over all segments", format: bytes },
  { key: "writeBytes", label: "Disk write", hint: "Bytes written to storage, summed over all segments", format: bytes },
  { key: "errors", label: "Failed", hint: "Statements that ended with an error", format: count },
  { key: "canceled", label: "Canceled", hint: "Statements stopped by a user, a timeout or a rule", format: count },
];

export function metricInfo(key: string): MetricInfo | undefined {
  return usageMetrics.find((metric) => metric.key === key);
}

/** The text for a row or a filter value. An empty name is a value of its own. */
export function usageName(groupBy: UsageGroupBy, name: string, kind?: UsageRow["kind"]): string {
  if (kind === "rest") return "All others";
  if (kind === "none" || (groupBy === "role_group" && name === "")) return "In no role group";
  if (kind === "unknown" || (groupBy === "resource_group" && name === "")) return "Not recorded";
  if (name === "") return "No name set";
  return name;
}

/** The filter for one row, or undefined when the row has no exact name. */
export function rowFilter(groupBy: UsageGroupBy, row: UsageRow, filter: UsageFilter): UsageFilter | undefined {
  if (row.kind === "rest" || (row.kind === "unknown" && groupBy !== "resource_group")) return undefined;
  return { ...filter, [groupBy]: row.name };
}

/** Change to the previous period in percent; null when there is nothing to compare. */
export function changePercent(current: number, previous: number): number | null {
  return previous > 0 ? (100 * (current - previous)) / previous : null;
}

export function formatChange(change: number | null): string {
  if (change === null) return "–";
  const rounded = Math.round(change) || 0; // not -0
  return `${rounded > 0 ? "+" : ""}${rounded.toLocaleString()}%`;
}

export function sharePercent(row: UsageRow, total: UsageMetrics, metric: UsageMetric): number | null {
  return total[metric] > 0 ? (100 * row.current[metric]) / total[metric] : null;
}

export type CalendarRange = "today" | "yesterday" | "week" | "month" | "lastMonth";

export const calendarRanges: { key: CalendarRange; label: string }[] = [
  { key: "today", label: "Today" },
  { key: "yesterday", label: "Yesterday" },
  { key: "week", label: "Last 7 days" },
  { key: "month", label: "This month" },
  { key: "lastMonth", label: "Last month" },
];

/** Whole calendar days in the time zone of the browser. */
export function calendarRange(key: CalendarRange, now = dayjs()): { from: string; to: string } {
  const today = now.startOf("day");
  const month = now.startOf("month");
  const bounds = {
    today: [today, now],
    yesterday: [today.subtract(1, "day"), today],
    week: [today.subtract(7, "day"), today],
    month: [month, now],
    lastMonth: [month.subtract(1, "month"), month],
  }[key];
  return { from: bounds[0]!.toISOString(), to: bounds[1]!.toISOString() };
}

export const browserTimezone = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";

// The TypeScript library of this project does not know the function yet.
const allTimezones = (Intl as unknown as { supportedValuesOf(key: "timeZone"): string[] }).supportedValuesOf("timeZone");
export const timezones = Array.from(new Set(["UTC", browserTimezone, ...allTimezones]))
  .map((value) => ({ value, label: value }));

export const weekdays = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];

export function describeSchedule(report: Pick<UsageReportDefinition, "frequency" | "weekday" | "monthDay" | "time" | "timezone">): string {
  const when = {
    daily: "Every day",
    weekly: `Every ${weekdays[report.weekday] ?? "week"}`,
    monthly: `Day ${report.monthDay} of every month`,
  }[report.frequency];
  return `${when} at ${report.time} (${report.timezone})`;
}

export const reportedPeriod: Record<UsageReportDefinition["frequency"], string> = {
  daily: "the previous day",
  weekly: "the previous 7 days",
  monthly: "the previous calendar month",
};
