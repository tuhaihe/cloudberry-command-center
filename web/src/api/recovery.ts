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
import type { Operation, OperationPreview, OperationStart } from "./operations";

/** A row of gp_segment_configuration. Content -1 is the coordinator and its standby. */
export interface RecoverySegment {
  dbid: number;
  content: number;
  role: string; // 'p' for primary, 'm' for mirror
  preferredRole: string;
  status: string; // 'u' for up, 'd' for down
  mode: string; // 's' for in sync, 'n' for not in sync
  host: string;
  address: string;
  port: number;
  dataDir: string;
}

export interface RecoveryState {
  mirrored: boolean;
  /** Primaries and mirrors. */
  segments: number;
  down: RecoverySegment[];
  notInSync: RecoverySegment[];
  /** Acting primaries that prefer to be a mirror. */
  switched: RecoverySegment[];
  coordinator: RecoverySegment | null;
  standby: RecoverySegment | null;
  /** Null when the standby does not receive changes. */
  standbyStream: { state: string; syncState: string; lagBytes: number | null } | null;
}

export type RecoveryMode = "incremental" | "differential" | "full";

export interface RecoveryRequest {
  action: "recover" | "rebalance" | "standby-start" | "standby-create";
  dbids?: number[];
  mode?: RecoveryMode;
  /** The new host of each failed host; empty when the segments stay. */
  newHosts?: Record<string, string>;
  standbyHost?: string;
  standbyPort?: number;
  standbyDataDir?: string;
}

export interface SegmentPlan extends RecoverySegment {
  peer: string;
  newHost: string;
  newPort: number;
  /** Size of the databases of the segment; null when it is not known. */
  bytes: number | null;
  problem: string;
}

export interface InterruptedSession {
  id: number;
  user: string;
  database: string;
  state: string;
  seconds: number;
  query: string;
}

export interface RecoveryPreview extends OperationPreview {
  /** Set when gprecoverseg can do a differential recovery. */
  differential: boolean;
  segments: SegmentPlan[];
  sessions: InterruptedSession[];
}

export function getRecovery(options: RequestOptions = {}) {
  return get<RecoveryState>("/api/cluster/recovery", options);
}

export function previewRecovery(request: RecoveryRequest, options: RequestOptions = {}) {
  return post<RecoveryPreview>("/api/cluster/recovery/preview", request, options);
}

export function startRecovery(request: RecoveryRequest & OperationStart) {
  return post<Operation>("/api/cluster/recovery/start", request);
}
