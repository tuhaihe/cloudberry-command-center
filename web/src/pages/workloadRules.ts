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

import type { WorkloadRuleCondition, WorkloadRuleInput, WorkloadRuleResult } from "../api/client";
import { formatBytes, formatDuration } from "../format";

export type ConditionUnit = "seconds" | "bytes" | "percent" | "count";

interface ConditionInfo {
  label: string;
  unit: ConditionUnit;
  /** The threshold of a new condition. */
  initial: number;
  help: string;
}

export const IDLE = "idle_seconds";
const QUEUED = "query_queued_seconds";
const ORCA_COST = "query_orca_cost";
const POSTGRES_COST = "query_postgres_cost";

const GB = 1024 ** 3;

export const CONDITIONS: Record<string, ConditionInfo> = {
  query_duration_seconds: {
    label: "Run time", unit: "seconds", initial: 3600,
    help: "Time since the query was sent. Waiting in a queue counts.",
  },
  [QUEUED]: {
    label: "Wait in queue", unit: "seconds", initial: 600,
    help: "Time that the query has waited for its resource queue or resource group.",
  },
  query_cpu_seconds: {
    label: "CPU time", unit: "seconds", initial: 3600,
    help: "All processes of the query on all hosts. Counted from the first sample that shows the query, so it can be a little too low.",
  },
  query_cpu_skew_percent: {
    label: "CPU skew", unit: "percent", initial: 50,
    help: "0% when all segments use the same CPU time, near 100% when one does all the work. Known once the busiest segment has used 10 seconds.",
  },
  query_memory_bytes: {
    label: "Memory", unit: "bytes", initial: 10 * GB,
    help: "Private memory of the query on all hosts now, without shared buffers.",
  },
  query_spill_bytes: {
    label: "Spill files", unit: "bytes", initial: 10 * GB,
    help: "Size of the temporary files of the query on all hosts now.",
  },
  query_disk_io_bytes: {
    label: "Disk I/O", unit: "bytes", initial: 100 * GB,
    help: "Bytes read from and written to disk on all hosts. Data from the page cache does not count.",
  },
  query_slices: {
    label: "Plan slices", unit: "count", initial: 50,
    help: "Slices in the plan. Known once the query runs.",
  },
  [ORCA_COST]: {
    label: "ORCA cost", unit: "count", initial: 1e9,
    help: "Cost estimate of a plan made by ORCA. Queries planned by the Postgres planner never match: its costs have another scale.",
  },
  [POSTGRES_COST]: {
    label: "Postgres planner cost", unit: "count", initial: 1e9,
    help: "Cost estimate of a plan made by the Postgres planner. Queries planned by ORCA never match: its costs have another scale.",
  },
  [IDLE]: {
    label: "Session idle", unit: "seconds", initial: 3600,
    help: "Time since the last statement of the session ended.",
  },
};

export const ACTIONS: Record<string, string> = {
  terminate_query: "Cancel query",
  terminate_session: "End session",
  move_resource_group: "Move to resource group",
  log: "Record only",
};

export const RESULTS: Record<WorkloadRuleResult, { label: string; color: string }> = {
  success: { label: "Done", color: "green" },
  error: { label: "Failed", color: "red" },
  skipped: { label: "Skipped", color: "default" },
  dry_run: { label: "Dry run", color: "blue" },
  logged: { label: "Recorded", color: "blue" },
};

export function formatConditionValue(type: string, value: number): string {
  switch (CONDITIONS[type]?.unit) {
    case "seconds": return formatDuration(value);
    case "bytes": return formatBytes(value);
    case "percent": return `${Number(value.toFixed(1))}%`;
    default: return value.toLocaleString("en-US", { maximumFractionDigits: 2 });
  }
}

export function conditionText(condition: WorkloadRuleCondition): string {
  return `${CONDITIONS[condition.type]?.label ?? condition.type} ≥ ${formatConditionValue(condition.type, condition.threshold)}`;
}

export function actionText(rule: { action: string; targetResourceGroup?: string }): string {
  const label = ACTIONS[rule.action] ?? rule.action;
  return rule.targetResourceGroup ? `${label} ${rule.targetResourceGroup}` : label;
}

export function filterTexts(rule: WorkloadRuleInput): string[] {
  const texts: string[] = [];
  if (rule.role) texts.push(`role ${rule.role}`);
  if (rule.database) texts.push(`database ${rule.database}`);
  if (rule.resourceGroup) texts.push(`resource group ${rule.resourceGroup}`);
  if (rule.applicationName) texts.push(`application ${rule.applicationName}`);
  if (rule.queryPattern) texts.push(`SQL matches ${rule.queryPattern}`);
  if (rule.excludeIdleInTransaction) texts.push("not in a transaction");
  if (rule.includeSuperusers) texts.push("superusers too");
  return texts;
}

/** True when the rule changes something in the database. */
export function acts(rule: WorkloadRuleInput): boolean {
  return rule.enabled && rule.enforce && rule.action !== "log";
}

/** The condition types that can stand at `index`, next to the others. */
export function allowedConditions(types: string[], index: number): string[] {
  const others = types.filter((_, i) => i !== index);
  return Object.keys(CONDITIONS).filter((type) =>
    !others.includes(type) &&
    !(type === IDLE && others.length > 0) &&
    !(others.includes(IDLE)) &&
    !(type === ORCA_COST && others.includes(POSTGRES_COST)) &&
    !(type === POSTGRES_COST && others.includes(ORCA_COST)));
}

export function allowedActions(types: string[]): string[] {
  if (types.includes(IDLE)) return ["terminate_session", "log"];
  return Object.keys(ACTIONS).filter((action) => !(action === "move_resource_group" && types.includes(QUEUED)));
}

/** Only the fields that a user can set, without the empty ones. */
export function toInput(rule: WorkloadRuleInput): WorkloadRuleInput {
  const input: WorkloadRuleInput = {
    name: rule.name,
    enabled: rule.enabled,
    conditions: rule.conditions.map(({ type, threshold }) => ({ type, threshold })),
    forSeconds: rule.forSeconds,
    action: rule.action,
    enforce: rule.enforce,
  };
  if (rule.id) input.id = rule.id;
  for (const key of ["role", "database", "resourceGroup", "applicationName", "queryPattern", "targetResourceGroup"] as const) {
    if (rule[key]) input[key] = rule[key];
  }
  if (rule.excludeIdleInTransaction) input.excludeIdleInTransaction = true;
  if (rule.includeSuperusers) input.includeSuperusers = true;
  return input;
}

/** "Rule (copy)", "Rule (copy 2)", … */
export function copyName(name: string, taken: string[]): string {
  const used = new Set(taken.map((item) => item.toLowerCase()));
  for (let i = 1; ; i++) {
    const suffix = i === 1 ? " (copy)" : ` (copy ${i})`;
    const candidate = name.slice(0, 100 - suffix.length) + suffix;
    if (!used.has(candidate.toLowerCase())) return candidate;
  }
}

const EXPORT_FORMAT = "cc-workload-rules";

export function exportRules(rules: WorkloadRuleInput[]): string {
  const content = rules.map((rule) => ({ ...toInput(rule), id: undefined }));
  return JSON.stringify({ format: EXPORT_FORMAT, version: 1, rules: content }, null, 2) + "\n";
}

/** Reads a file that exportRules wrote. The server checks each rule. */
export function parseImport(text: string): WorkloadRuleInput[] {
  let content: unknown;
  try {
    content = JSON.parse(text);
  } catch {
    throw new Error("The file is not valid JSON.");
  }
  const file = content as { format?: unknown; version?: unknown; rules?: unknown } | null;
  if (typeof file !== "object" || file?.format !== EXPORT_FORMAT || !Array.isArray(file.rules)) {
    throw new Error("The file is not an export of workload rules.");
  }
  if (file.version !== 1) throw new Error("The file was written by a newer version.");
  if (file.rules.length === 0) throw new Error("The file has no rules.");
  return file.rules as WorkloadRuleInput[];
}

/** The ids after moving one of them by `step` places. */
export function moveId(ids: string[], id: string, step: number): string[] {
  const from = ids.indexOf(id);
  const next = ids.filter((item) => item !== id);
  next.splice(from + step, 0, id);
  return next;
}
