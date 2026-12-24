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

import type { ResourceGroupChangeResult, ResourceGroupInfo, ResourceGroupIOLimit, ResourceGroupsResponse } from "./api/client";

/** The settings that can be changed, by their name in the DDL. */
export const GROUP_SETTINGS = [
  { name: "concurrency", label: "Concurrency", min: 0, initial: 20, hint: "Queries that run at the same time. With 0, new queries wait." },
  { name: "cpu_max_percent", label: "CPU limit (%)", min: -1, max: 100, initial: undefined, hint: "Share of all CPU cores of a host, 1 to 100. -1 means no limit." },
  { name: "cpu_weight", label: "CPU weight", min: 1, max: 500, initial: 100, hint: "Priority when groups compete for the CPU, 1 to 500." },
  { name: "memory_quota", label: "Memory quota (MB)", min: -1, initial: -1, hint: "-1 means that statement_mem decides." },
  { name: "min_cost", label: "Minimum cost", min: 0, initial: 0, hint: "Queries with a lower planner cost do not count against the concurrency." },
] as const;

export function groupSettings(group: ResourceGroupInfo): Record<string, number> {
  return {
    concurrency: group.concurrency,
    cpu_max_percent: group.cpuMaxPercent,
    cpu_weight: group.cpuWeight,
    memory_quota: group.memoryQuotaMb,
    min_cost: group.minCost,
  };
}

export function limitText(value: number, unit = ""): string {
  return value < 0 ? "no limit" : `${value}${unit}`;
}

/** The limits of one tablespace; the values are per host. */
export const IO_LIMITS = [
  { name: "readMBps", label: "Read", unit: "MB/s" },
  { name: "writeMBps", label: "Write", unit: "MB/s" },
  { name: "readIOPS", label: "Read", unit: "IOPS" },
  { name: "writeIOPS", label: "Write", unit: "IOPS" },
] as const;

export function ioLimitText(limit: ResourceGroupIOLimit): string {
  const limits = IO_LIMITS
    .filter(({ name }) => limit[name] !== null)
    .map(({ name, label, unit }) => `${label.toLowerCase()} ${limit[name]} ${unit}`);
  return `${limit.tablespace === "*" ? "all tablespaces" : limit.tablespace}: ${limits.join(", ")}`;
}

/** Groups with waiting queries, the longest queue first. */
export function waitingGroups(groups: ResourceGroupInfo[]): ResourceGroupInfo[] {
  return groups
    .filter((group) => (group.queueing ?? 0) > 0)
    .sort((a, b) => (b.queueing ?? 0) - (a.queueing ?? 0));
}

/** All queued queries, or null when they are not known for every group. */
export function queuedQueries(response: ResourceGroupsResponse): number | null {
  if (!response.usageAt || response.groups.some((group) => group.queueing === null)) return null;
  return response.groups.reduce((total, group) => total + (group.queueing ?? 0), 0);
}

/** cpuset and io_limit are "-1" when they are not set. */
export function isSet(value: string): boolean {
  return value !== "" && value !== "-1";
}

/** The highest value over the hosts; null when no host has one. */
export function highestHost(group: ResourceGroupInfo, field: "cpuPercent" | "memoryMb"): number | null {
  const values = group.hosts.map((host) => host[field]).filter((value): value is number => value !== null);
  return values.length > 0 ? Math.max(...values) : null;
}

/** Says plainly how much of a change took effect. */
export function describeOutcome(result: ResourceGroupChangeResult): { type: "success" | "warning" | "error"; text: string } {
  const applied = result.results.filter((item) => item.status === "applied").length;
  const total = result.results.length;
  switch (result.outcome) {
    case "applied":
      return { type: "success", text: "The change was applied." };
    case "partial":
      return {
        type: "warning",
        text: `Only ${applied} of ${total} statements were applied. They stay in effect; nothing was rolled back.`,
      };
    case "unknown":
      return {
        type: "warning",
        text: "The connection broke before the database answered. The marked statement may or may not have taken effect; compare the current settings.",
      };
    default:
      return { type: "error", text: "Nothing was changed." };
  }
}
