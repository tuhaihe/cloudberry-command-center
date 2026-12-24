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
