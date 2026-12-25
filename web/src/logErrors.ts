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

import type { LogErrorHost, LogErrorsQuery, LogErrorsResponse } from "./api/errors";
import { formatBytes } from "./format";

export function segmentName(segindex: number): string {
  return segindex === -1 ? "coordinator" : `segment ${segindex}`;
}

function hostProblems(host: LogErrorHost): string[] {
  const problems: string[] = [];
  if (host.state === "disabled") {
    problems.push("collection is disabled in the configuration of this agent");
  } else if (host.message) {
    problems.push(host.message);
  }
  for (const source of host.sources) {
    const where = `${segmentName(source.segindex)} (${source.dataDir})`;
    if (source.error) problems.push(`${where}: ${source.error}`);
    if (source.skippedBytes > 0) {
      problems.push(`${where}: ${formatBytes(source.skippedBytes)} of the log were skipped, because the agent was too far behind`);
    }
    if (source.backlogBytes > 0) {
      problems.push(`${where}: ${formatBytes(source.backlogBytes)} of the log are not read yet`);
    }
    if (source.malformedRecords > 0) {
      problems.push(`${where}: ${source.malformedRecords} damaged records were left out`);
    }
  }
  if (host.droppedGroups > 0) {
    problems.push(`${host.droppedGroups} groups were removed because of max_groups`);
  }
  // A user who sees only own queries gets the state without the reason.
  if (host.state !== "ok" && problems.length === 0) {
    problems.push("errors of this host can be missing; ask an administrator");
  }
  return problems.map((problem) => `${host.host}: ${problem}`);
}

/** Why the list of errors can be incomplete. Empty when it is complete. */
export function logErrorProblems(data: LogErrorsResponse): string[] {
  const problems = data.hosts.flatMap(hostProblems);
  if (data.enabled && data.hosts.length === 0) {
    problems.push("no host has been asked for its errors yet");
  }
  if (data.droppedGroups > 0) {
    problems.push(`coordinator: ${data.droppedGroups} groups were removed because of max_cluster_groups`);
  }
  return problems;
}

export function logErrorsSourceLabel(source: LogErrorsResponse["source"]): string {
  return source === "archive" ? "From the ClickHouse archive" : "From memory";
}

/** The filters of the Errors page. They are kept in the URL. */
export const LOG_ERROR_FILTERS = ["host", "segment", "severity", "sqlstate", "scope"] as const;

export const LOG_ERRORS_PAGE_SIZE = 20;

function positive(value: string | null): number | undefined {
  const n = Number(value);
  return Number.isInteger(n) && n > 0 ? n : undefined;
}

export function logErrorsQueryFromUrl(params: URLSearchParams): LogErrorsQuery {
  const query: LogErrorsQuery = {
    sort: params.get("sort") ?? undefined,
    page: positive(params.get("page")) ?? 1,
    // The server returns at most 200 rows.
    page_size: Math.min(positive(params.get("pageSize")) ?? LOG_ERRORS_PAGE_SIZE, 200),
  };
  for (const name of LOG_ERROR_FILTERS) query[name] = params.get(name) ?? undefined;
  return query;
}

/** Other rows start again at page 1; a change of the page itself does not. */
export function changeUrl(old: URLSearchParams, change: Record<string, string | undefined>): URLSearchParams {
  const params = new URLSearchParams(old);
  params.delete("page");
  for (const [name, value] of Object.entries(change)) {
    if (value) params.set(name, value);
    else params.delete(name);
  }
  return params;
}
