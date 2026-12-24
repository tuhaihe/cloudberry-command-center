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

import type { DiskForecast, RelaccessState, SizePoint, TableUse } from "./api/client";
import { formatBytes } from "./format";

const DAY_MS = 86_400_000;

/** The largest databases the size chart shows. */
const CHART_DATABASES = 4;

function quoteIdentifier(name: string): string {
  return `"${name.replace(/"/g, '""')}"`;
}

/** What limits the activity data of a database, and the steps to improve it. */
export function relaccessSetup(
  state: RelaccessState,
  database: string,
): { text: string; steps: string[] } | null {
  const enable = `ALTER DATABASE ${quoteIdentifier(database)} SET gp_relaccess_stats.enabled = on;`;
  const install = "CREATE EXTENSION gp_relaccess_stats;";
  switch (state) {
    case "active":
      return null;
    case "disabled":
      return {
        text: "gp_relaccess_stats is installed but does not record. Run this as a superuser; it works for new sessions.",
        steps: [enable],
      };
    case "not_installed":
      return {
        text: "gp_relaccess_stats is loaded but not installed in this database. Run this as a superuser in the database; it works for new sessions.",
        steps: [install, enable],
      };
    case "not_loaded":
      return {
        text: "gp_relaccess_stats is available but not loaded. Loading it needs a restart of the cluster.",
        steps: [
          "gpconfig -s shared_preload_libraries",
          "gpconfig -c shared_preload_libraries -v '<current value>,gp_relaccess_stats'",
          "gpstop -ar",
          install,
          enable,
        ],
      };
    case "not_available":
      return { text: "This Cloudberry installation does not have the extension gp_relaccess_stats.", steps: [] };
    case "failed":
      return { text: "gp_relaccess_stats is active, but it could not be read in the last scan.", steps: [] };
  }
}

export function formatDays(days: number): string {
  if (days < 1) return "less than 1 day";
  const whole = Math.floor(days);
  return `${whole.toLocaleString()} day${whole === 1 ? "" : "s"}`;
}

/** The label of a table's use. Counters show less than gp_relaccess_stats. */
export function tableUseLabel(item: Pick<TableUse, "use" | "source">): string {
  if (item.use === "read") return "Read";
  if (item.use === "unclear") return "Too early to say";
  return item.source === "counters" ? "No read seen" : "Not read";
}

export function formatGrowth(bytesPerDay: number | null | undefined): string {
  if (bytesPerDay === null || bytesPerDay === undefined) return "—";
  return `${bytesPerDay > 0 ? "+" : ""}${formatBytes(bytesPerDay)}/day`;
}

function formatDate(value: string): string {
  return new Date(value).toLocaleDateString([], { year: "numeric", month: "short", day: "numeric" });
}

export function forecastText(forecast: DiskForecast | undefined): string {
  switch (forecast?.status) {
    case "filling":
      if (!forecast.earliest) return "—";
      if (!forecast.latest) return `${formatDate(forecast.earliest)} at the earliest`;
      if (formatDate(forecast.earliest) === formatDate(forecast.latest)) return `About ${formatDate(forecast.earliest)}`;
      return `${formatDate(forecast.earliest)} – ${formatDate(forecast.latest)}`;
    case "slow":
      return "Not within a year";
    case "not_growing":
      return "Not growing";
    case "too_short":
      return "Needs 7 days of history";
    default:
      return "—";
  }
}

/** The disks that may be full within `days`, the most urgent one first. */
export function urgentForecasts(forecasts: DiskForecast[], days: number, now = Date.now()): DiskForecast[] {
  return forecasts
    .filter((item) => item.status === "filling" && item.earliest && Date.parse(item.earliest) - now < days * DAY_MS)
    .sort((a, b) => Date.parse(a.earliest ?? "") - Date.parse(b.earliest ?? ""));
}

/**
 * The size of the largest databases for each day. The databases are scanned at
 * different times, so the last size of a day stands for the day.
 */
export function dailySizes(points: SizePoint[]): {
  times: number[];
  series: Array<{ name: string; values: Array<number | null>; peaks: Array<number | null> }>;
} {
  const byDatabase = new Map<string, Map<number, number>>();
  const days = new Set<number>();
  for (const point of [...points].sort((a, b) => Date.parse(a.time) - Date.parse(b.time))) {
    const day = new Date(point.time).setHours(0, 0, 0, 0);
    days.add(day);
    const name = point.database ?? "";
    const sizes = byDatabase.get(name) ?? new Map<number, number>();
    sizes.set(day, point.tableBytes + point.indexBytes);
    byDatabase.set(name, sizes);
  }
  const times = [...days].sort((a, b) => a - b);
  const last = (sizes: Map<number, number>) => [...sizes.values()].pop() ?? 0;
  const series = [...byDatabase]
    .sort(([, a], [, b]) => last(b) - last(a))
    .slice(0, CHART_DATABASES)
    .map(([name, sizes]) => ({
      name,
      values: times.map((time) => sizes.get(time) ?? null),
      peaks: times.map(() => null),
    }));
  return { times, series };
}

/** Times inside the measurements of a recommendation come as RFC 3339. */
export function measurementValue(value: string): string {
  return /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d/.test(value) && !Number.isNaN(Date.parse(value))
    ? new Date(value).toLocaleString()
    : value;
}
