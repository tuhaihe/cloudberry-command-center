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

export interface WorkloadRuleView {
  id: string;
  name: string;
  enabled: boolean;
  condition: string;
  threshold: number;
  thresholdUnit: string;
  forSeconds: number;
  role?: string;
  database?: string;
  resourceGroup?: string;
  action: string;
  targetResourceGroup?: string;
  enforce: boolean;
  mode: "dry-run" | "enforce";
}

export interface WorkloadRuleEvent {
  id: string;
  time: string;
  ruleId: string;
  ruleName: string;
  condition: string;
  value: number;
  threshold: number;
  unit: string;
  sessId?: number;
  tmId?: number;
  ssid?: number;
  ccnt?: number;
  user?: string;
  database?: string;
  resourceGroup?: string;
  queryText?: string;
  action: string;
  dryRun: boolean;
  result: string;
  error?: string;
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
  stateFile: string;
  rules: WorkloadRuleView[];
  history: WorkloadRuleEvent[];
  summary: WorkloadRuleSummary;
}

export function getWorkloadRules(options: RequestOptions = {}) {
  return get<WorkloadRulesResponse>("/api/workload/rules", options);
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
