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

import { get, type RequestOptions } from "./http";
import type { RecommendationItem } from "./types";

// ---------------------------------------------------------------------------
// Cluster Health
// ---------------------------------------------------------------------------

export interface SegmentInfo {
  dbid: number;
  content: number;
  role: string; // 'p' for primary, 'm' for mirror
  preferredRole: string;
  mode: string; // 'c' for synchronized, 'r' for not in sync
  status: string; // 'u' for up, 'd' for down
  port: number;
  hostname: string;
  address: string;
  datadir: string;
}

export interface ClusterHealthResponse {
  segments: SegmentInfo[];
}

export function getClusterHealth(options: RequestOptions = {}) {
  return get<ClusterHealthResponse>("/api/cluster/health", options);
}

export interface DatabaseInfo {
  system: string;
  version: string;
  postgresVersion: string;
  build?: string;
  platform?: string;
  raw: string;
}

export function getClusterInfo(options: RequestOptions = {}) {
  return get<DatabaseInfo>("/api/cluster/info", options);
}

export interface XIDAgeDatabase {
  database: string;
  xidAge: number;
  mxidAge: number;
  xidWraparoundPercent: number;
  mxidWraparoundPercent: number;
  wraparoundPercent: number;
  remaining: number;
}

export interface XIDAgeResponse {
  generatedAt: string;
  wraparoundLimit: number;
  maxXidAge: number;
  maxMxidAge: number;
  maxXidWraparoundPercent: number;
  maxMxidWraparoundPercent: number;
  maxWraparoundPercent: number;
  databases: XIDAgeDatabase[];
}

export function getClusterXIDAge(options: RequestOptions = {}) {
  return get<XIDAgeResponse>("/api/cluster/xid-age", options);
}

export interface ReplicationStream {
  content: number;
  primaryHost: string;
  mirrorHost: string;
  state: string;
  syncState: string;
  syncError: string;
  writeLagSeconds: number | null;
  flushLagSeconds: number | null;
  replayLagSeconds: number | null;
  sentLsn: string;
  writeLsn: string;
  flushLsn: string;
  replayLsn: string;
}

export interface ReplicationSummary {
  streams: number;
  streaming: number;
  synchronized: number;
  notSynchronized: number;
  maxReplayLagSeconds: number;
}

export interface ReplicationResponse {
  generatedAt: string;
  summary: ReplicationSummary;
  streams: ReplicationStream[];
}

export function getClusterReplication(options: RequestOptions = {}) {
  return get<ReplicationResponse>("/api/cluster/replication", options);
}

export interface FailoverEvent {
  time: string;
  dbid: number;
  content: number | null;
  hostname: string;
  port: number;
  event?: string;
  state?: { role: string; status: string; mode: string };
  description: string;
}

export interface FailoverHistoryResponse {
  current: { down: number; notPreferredRole: number };
  events: FailoverEvent[];
  total: number;
  page: number;
  pageSize: number;
}

export function getFailoverHistory(
  params: { from?: string; to?: string; page: number; pageSize: number },
  options: RequestOptions = {},
) {
  const q = new URLSearchParams({
    page: String(params.page),
    page_size: String(params.pageSize),
  });
  if (params.from) q.set("from", params.from);
  if (params.to) q.set("to", params.to);
  return get<FailoverHistoryResponse>(`/api/cluster/failover-history?${q}`, options);
}

export interface VacuumProgressInfo {
  segmentId: number;
  pid: number;
  database: string;
  relation: string;
  phase: string;
  heapBlocksTotal: number;
  heapBlocksScanned: number;
  heapBlocksVacuumed: number;
  indexVacuumCount: number;
  maxDeadTuples: number;
  numDeadTuples: number;
}

export interface ClusterVacuumResponse {
  generatedAt: string;
  inProgress: number;
  autovacuumWorkers: number;
  progress: VacuumProgressInfo[];
  backlog: RecommendationItem[];
  backlogTotal: number;
  backlogFromCache: boolean;
  backlogError?: string;
}

export function getClusterVacuum(refresh = false, options: RequestOptions = {}) {
  return get<ClusterVacuumResponse>(
    `/api/cluster/vacuum${refresh ? "?refresh=true" : ""}`,
    options,
  );
}

// ---------------------------------------------------------------------------
// Configuration (pg_settings)
// ---------------------------------------------------------------------------

export interface GpSetting {
  name: string;
  setting: string;
  unit: string;
  category: string;
  short_desc: string;
  default_setting: string;
  source: string;
}

export interface ConfigurationResponse {
  settings: GpSetting[];
}

export function getConfiguration(options: RequestOptions = {}) {
  return get<ConfigurationResponse>("/api/configuration", options);
}
