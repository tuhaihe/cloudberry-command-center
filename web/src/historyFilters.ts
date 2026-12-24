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

import { historySearchParams, type QueryHistoryParams } from "./api/queries";

/** What the user chooses in the history form. Time range and page are not part of it. */
export type HistoryFilters = Omit<QueryHistoryParams, "from" | "to" | "page" | "pageSize">;

const textNames = {
  user: "user",
  database: "database",
  status: "status",
  statKind: "stat_kind",
  queryText: "q",
  queryPattern: "q_regex",
  application: "application",
  errorText: "error",
  resourceGroup: "rsgname",
} as const satisfies Partial<Record<keyof HistoryFilters, string>>;

const numberNames = {
  minDurationSec: "min_duration_sec",
  maxDurationSec: "max_duration_sec",
  minCpuSec: "min_cpu_sec",
  minPeakMemoryKb: "min_peak_memory_kb",
  minSpillBytes: "min_spill_bytes",
  minDiskReadBytes: "min_disk_read_bytes",
  minDiskWriteBytes: "min_disk_write_bytes",
  minPlanCost: "min_plan_cost",
} as const satisfies Partial<Record<keyof HistoryFilters, string>>;

/** Read the filters from the page URL, which uses the names of the API. */
export function parseHistoryFilters(params: URLSearchParams): HistoryFilters {
  const filters: HistoryFilters = { showSystem: params.get("show_system") === "true" };
  for (const [key, name] of Object.entries(textNames)) {
    const value = params.get(name);
    if (value) filters[key as keyof typeof textNames] = value;
  }
  for (const [key, name] of Object.entries(numberNames)) {
    const text = params.get(name);
    const value = Number(text);
    if (text && Number.isFinite(value) && value >= 0) filters[key as keyof typeof numberNames] = value;
  }
  return filters;
}

/** Return the page URL parameters with these filters; everything else is kept. */
export function withHistoryFilters(params: URLSearchParams, filters: HistoryFilters): URLSearchParams {
  const next = new URLSearchParams(params);
  for (const name of [...Object.values(textNames), ...Object.values(numberNames), "show_system"]) {
    next.delete(name);
  }
  historySearchParams(filters).forEach((value, name) => next.set(name, value));
  return next;
}
