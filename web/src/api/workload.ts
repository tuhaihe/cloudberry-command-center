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
import type { TrendResponse } from "./hosts";

export interface ResourceQueueAttribute {
  name: string;
  value: string;
  typeId?: number;
}

export interface ResourceQueueUsage {
  countValue: number;
  costValue: number;
  memoryLimit: number;
  memoryValue: number;
  waiters: number;
  holders: number;
}

export interface ResourceQueueInfo {
  oid: number;
  name: string;
  countLimit: number;
  costLimit: number;
  overcommit: boolean;
  ignoreCostLimit: number;
  usage: ResourceQueueUsage;
  roles: string[];
  attributes: ResourceQueueAttribute[];
}

export interface WorkloadQueuesResponse {
  mode: string;
  supported: boolean;
  queues: ResourceQueueInfo[];
  generatedAt: string;
  message?: string;
}

export function getWorkloadQueues(options: RequestOptions = {}) {
  return get<WorkloadQueuesResponse>("/api/workload/queues", options);
}

export interface ResourceGroupHostUsage {
  hostname: string;
  /** Share of all CPU cores of the host. */
  cpuPercent: number | null;
  memoryMb: number | null;
}

/** Disk limits per host for one tablespace, or "*" for all. null means no limit. */
export interface ResourceGroupIOLimit {
  tablespace: string;
  readMBps: number | null;
  writeMBps: number | null;
  readIOPS: number | null;
  writeIOPS: number | null;
}

export interface ResourceGroupInfo {
  oid: number;
  name: string;
  builtIn: boolean;
  concurrency: number;
  /** -1 means no limit, also for the memory quota. */
  cpuMaxPercent: number;
  cpuWeight: number;
  cpuset: string;
  memoryQuotaMb: number;
  minCost: number;
  ioLimit: string;
  /** null when the server does not understand ioLimit. */
  ioLimits: ResourceGroupIOLimit[] | null;
  fingerprint: string;
  roles: { name: string; superuser: boolean }[];
  running: number | null;
  queueing: number | null;
  hosts: ResourceGroupHostUsage[];
}

export interface ResourceGroupsResponse {
  mode: string;
  supported: boolean;
  groups: ResourceGroupInfo[];
  maxConnections: number;
  tablespaces: string[];
  ioLimitSupported: boolean;
  edit: { available: boolean; reason?: string };
  usageAt: string | null;
  usageError?: string;
}

export function getResourceGroups(options: RequestOptions = {}) {
  return get<ResourceGroupsResponse>("/api/workload/groups", options);
}

export type ResourceGroupHistory =
  | ({ available: true } & Omit<TrendResponse, "longRange">)
  | { available: false; reason: string };

export function getResourceGroupHistory(group: string, range: { from: string; to: string }, options: RequestOptions = {}) {
  const query = new URLSearchParams({ group, ...range });
  return get<ResourceGroupHistory>(`/api/workload/groups/history?${query.toString()}`, options);
}

export interface ResourceGroupIORow {
  group: string;
  hostname: string;
  tablespace: string;
  readBytesPerSec: number;
  writeBytesPerSec: number;
  readOpsPerSec: number;
  writeOpsPerSec: number;
}

/** Measures for at least a second on every segment; only for a click, never for polling. */
export function getResourceGroupIO(options: RequestOptions = {}) {
  return get<{ rows: ResourceGroupIORow[] }>("/api/workload/groups/io", options);
}

export type ResourceGroupAction = "create" | "alter" | "drop" | "assign-role";

export interface ResourceGroupChange {
  group: string;
  /** Values by their name in the DDL, for create and alter. */
  settings?: Record<string, number>;
  /** Replaces all I/O limits; leave it out to keep them. */
  ioLimits?: ResourceGroupIOLimit[];
  /** The fingerprint of the group as shown to the user, for alter and drop. */
  fingerprint?: string;
  role?: string;
  currentGroup?: string;
  /** The warnings of the preview that the user accepted. */
  confirmedWarnings?: string[];
}

export interface ResourceGroupPlan {
  statements: string[];
  changes: { name: string; from?: string; to: string }[];
  warnings: string[];
}

export interface ResourceGroupChangeResult {
  outcome: "applied" | "partial" | "failed" | "unknown";
  results: {
    sql: string;
    status: "applied" | "failed" | "unknown" | "not_run";
    error?: string;
    warnings?: string[];
  }[];
  group: ResourceGroupInfo | null;
  readError?: string;
}

export function previewResourceGroupChange(action: ResourceGroupAction, change: ResourceGroupChange) {
  return post<ResourceGroupPlan>("/api/workload/groups/preview", { action, ...change });
}

/** Resolves also when statements failed; check the outcome. */
export function applyResourceGroupChange(action: ResourceGroupAction, change: ResourceGroupChange) {
  return post<ResourceGroupChangeResult>(`/api/workload/groups/${action}`, change);
}

export interface WorkloadRuleCondition {
  type: string;
  threshold: number;
}

/** The fields of a rule that a user can set. */
export interface WorkloadRuleInput {
  /** Missing for a new rule. */
  id?: string;
  name: string;
  enabled: boolean;
  conditions: WorkloadRuleCondition[];
  forSeconds: number;
  role?: string;
  database?: string;
  resourceGroup?: string;
  applicationName?: string;
  queryPattern?: string;
  excludeIdleInTransaction?: boolean;
  includeSuperusers?: boolean;
  action: string;
  targetResourceGroup?: string;
  enforce: boolean;
}

export interface WorkloadRuleView extends WorkloadRuleInput {
  id: string;
  /** "file" rules are set in the config file and cannot be changed here. */
  source: "file" | "ui";
  updatedAt?: string;
  updatedBy?: string;
}

export interface WorkloadRuleConditionValue extends WorkloadRuleCondition {
  value: number;
}

export type WorkloadRuleResult = "dry_run" | "logged" | "success" | "skipped" | "error";

export interface WorkloadRuleEvent {
  id: string;
  time: string;
  ruleId: string;
  ruleName: string;
  conditions: WorkloadRuleConditionValue[] | null;
  sessId?: number;
  ssid?: number;
  ccnt?: number;
  user?: string;
  database?: string;
  resourceGroup?: string;
  queryText?: string;
  action: string;
  targetResourceGroup?: string;
  dryRun: boolean;
  result: WorkloadRuleResult;
  error?: string;
}

export interface WorkloadRuleCheck {
  time: string;
  durationMs: number;
  sessions: number;
  /** Actions that wait for the next check because of the limit per check. */
  deferred: number;
  error?: string;
}

export interface WorkloadRulePreview {
  evaluatedAt: string;
  inScope: number;
  /** Sessions that run a statement which the collector did not report. */
  unseen: number;
  protected: number;
  /** Per condition, the sessions in scope whose value is not known. */
  unknown: Record<string, number>;
  total: number;
  matches: Array<{
    sessId: number;
    ssid?: number;
    ccnt?: number;
    user: string;
    database: string;
    queryText?: string;
    conditions: WorkloadRuleConditionValue[];
  }>;
}

export interface WorkloadRuleSummary {
  total: number;
  enabled: number;
  dryRun: number;
  enforce: number;
  events: number;
  errors: number;
}

export interface WorkloadRulesResponse {
  generatedAt: string;
  enabled: boolean;
  evaluationIntervalSeconds: number;
  maxActionsPerCycle: number;
  /** Has to be sent with every change; an old one is refused with 409. */
  version: number;
  readOnlyReason?: string;
  lastCheck?: WorkloadRuleCheck;
  rules: WorkloadRuleView[];
  history: WorkloadRuleEvent[];
  summary: WorkloadRuleSummary;
}

export function getWorkloadRules(options: RequestOptions = {}) {
  return get<WorkloadRulesResponse>("/api/workload/rules", options);
}

export function saveWorkloadRule(version: number, rule: WorkloadRuleInput) {
  return post<WorkloadRulesResponse>("/api/workload/rules/save", { version, rule });
}

export function deleteWorkloadRule(version: number, id: string) {
  return post<WorkloadRulesResponse>("/api/workload/rules/delete", { version, id });
}

export function reorderWorkloadRules(version: number, ids: string[]) {
  return post<WorkloadRulesResponse>("/api/workload/rules/reorder", { version, ids });
}

export function importWorkloadRules(version: number, rules: WorkloadRuleInput[]) {
  return post<WorkloadRulesResponse>("/api/workload/rules/import", { version, rules });
}

export function testWorkloadRule(rule: WorkloadRuleInput, options: RequestOptions = {}) {
  return post<WorkloadRulePreview>("/api/workload/rules/test", { rule }, options);
}

export function getResourceManager(options: RequestOptions = {}) {
  return get<{ resourceManager: string }>("/api/resource-manager", options);
}

export interface AssignmentRule {
  name: string;
  group: string;
  /** Empty conditions match everything. */
  role: string;
  database: string;
  application: string;
  tags: string;
  enabled: boolean;
}

export interface AssignmentResponse {
  mode: string;
  supported: boolean;
  /** The rest is missing when `supported` is false. */
  status?: "ready" | "not_available" | "not_loaded" | "not_created";
  /** Where Command Center looks for the extension. */
  database?: string;
  version?: string;
  rules?: AssignmentRule[];
  enabled?: boolean;
  ruleVersion?: string;
  groups?: string[];
  roles?: string[];
  databases?: string[];
  /** Why the rules cannot be changed here. */
  editReason?: string;
}

export interface AssignmentCheck {
  rule: string;
  group: string;
  roleGroup: string;
  fallback: boolean;
}

export function getAssignment(options: RequestOptions = {}) {
  return get<AssignmentResponse>("/api/workload/assignment", options);
}

export function saveAssignment(rules: AssignmentRule[], enabled: boolean, ruleVersion: string) {
  return post<{ saved: boolean }>("/api/workload/assignment/save", { rules, enabled, ruleVersion });
}

export function checkAssignment(session: { role: string; database?: string; application?: string; tags?: string }) {
  const params = new URLSearchParams();
  for (const [name, value] of Object.entries(session)) {
    if (value) params.set(name, value);
  }
  return get<AssignmentCheck>(`/api/workload/assignment/check?${params}`);
}
