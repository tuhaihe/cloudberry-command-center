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

export type ProbeStatus = "ok" | "failed" | "skipped";

export interface ProbeResult {
  time: string;
  status: ProbeStatus;
  /** null when the run gave no answer. */
  elapsedMs: number | null;
  error?: string;
}

/** The fields of a probe that an admin can set. */
export interface ProbeInput {
  /** Empty for a new probe. */
  id?: string;
  name: string;
  database: string;
  sql: string;
  intervalSeconds: number;
  timeoutSeconds: number;
  /** 0 uses the threshold of the alert rule. */
  slowSeconds: number;
  enabled: boolean;
}

export interface ProbeView extends ProbeInput {
  id: string;
  source: "built-in" | "ui";
  updatedAt?: string;
  updatedBy?: string;
  /** The latest results, oldest first. */
  recent: ProbeResult[];
}

export interface ProbesResponse {
  enabled: boolean;
  version: number;
  /** Why no probe can be added or changed; missing when it is possible. */
  readOnly?: string;
  customSql: boolean;
  coordinatorDown: boolean;
  probes: ProbeView[];
}

export interface ProbePoint {
  time: string;
  averageMs: number | null;
  maxMs: number | null;
  runs: number;
  failed: number;
  skipped: number;
}

export interface ProbeHistoryResponse {
  source: "memory" | "clickhouse";
  note?: string;
  stepSeconds: number;
  points: ProbePoint[];
  failures: Array<{ time: string; error: string }>;
}

export function getProbes(options: RequestOptions = {}) {
  return get<ProbesResponse>("/api/probes", options);
}

export function getProbeHistory(params: { id: string; from: string; to: string }, options: RequestOptions = {}) {
  return get<ProbeHistoryResponse>(`/api/probes/history?${new URLSearchParams(params).toString()}`, options);
}

export function saveProbe(version: number, probe: ProbeInput) {
  return post<{ id: string }>("/api/probes/save", { version, probe });
}

export function deleteProbe(version: number, id: string) {
  return post<{ id: string }>("/api/probes/delete", { version, id });
}
