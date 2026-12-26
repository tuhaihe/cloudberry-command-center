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

export type ResizePhase =
  | "none" | "setup" | "setup-failed" | "setup-half" | "ready" | "started" | "stopped" | "complete" | "unknown";

export interface ResizeProgress {
  tables: number;
  tablesDone: number;
  bytes: number;
  bytesDone: number;
  running: number;
  /** An estimate; null when there is nothing to base it on. */
  remainingSeconds: number | null;
}

/** How far an expansion or a shrink got, and what the cluster looks like. */
export interface ResizeState {
  utility: "" | "gpexpand" | "gpshrink";
  phase: ResizePhase;
  problem: string;
  progress: ResizeProgress | null;
  primaries: number;
  mirrored: boolean;
  hosts: string[];
  primaryDirs: string[];
  mirrorDirs: string[];
  /** False when gpshrink of this version can lose data. */
  canShrink: boolean;
  /** Why nothing can start now. */
  busy: string;
}

export interface ExpandRequest {
  newHosts: string[];
  perNewHost: number;
  perHost: number;
  mirroring: "group" | "spread";
  primaryDirs: string[];
  mirrorDirs: string[];
}

export interface MoveTableRef {
  database: string;
  oid: number;
}

/** How tables get to their new segments. */
export interface MoveOptions {
  jobs: number;
  analyze: boolean;
  order: "smallest" | "largest";
  /** ISO time; no limit without it. */
  until?: string;
  first?: MoveTableRef[];
}

export type ResizeRequest =
  | { action: "expand"; expand: ExpandRequest }
  | { action: "expand-continue" | "expand-rollback" | "shrink-cleanup" }
  | { action: "redistribute" | "shrink-continue"; move: MoveOptions }
  | { action: "shrink"; target: number; move: MoveOptions };

export interface ResizeSegment {
  dbid: number;
  content: number;
  preferredRole: "p" | "m";
  port: number;
  hostname: string;
  datadir: string;
}

export interface HostFinding {
  level: "error" | "warning";
  hosts: string[];
  text: string;
  fix: string;
}

export interface ResizePreview extends OperationPreview {
  segments: ResizeSegment[];
  findings: HostFinding[];
  space: { host: string; mount: string; need: number; free: number }[];
}

export interface ResizeCheck {
  title: string;
  state: "ok" | "warning" | "unknown" | "info";
  text: string;
}

export type MoveTableStatus = "waiting" | "running" | "done" | "dropped";

export interface MoveTable extends MoveTableRef {
  name: string;
  status: MoveTableStatus;
  bytes: number;
  seconds: number | null;
}

export function getResize(options: RequestOptions = {}) {
  return get<ResizeState>("/api/cluster/resize", options);
}

export function getResizeChecks(options: RequestOptions = {}) {
  return get<{ checks: ResizeCheck[] }>("/api/cluster/resize/checks", options);
}

export function getResizeTables(
  params: { status: string; search: string; page: number; pageSize: number },
  options: RequestOptions = {},
) {
  const query = new URLSearchParams({
    status: params.status, search: params.search, page: String(params.page), pageSize: String(params.pageSize),
  });
  return get<{ tables: MoveTable[]; total: number }>(`/api/cluster/resize/tables?${query}`, options);
}

export function previewResize(request: ResizeRequest, options: RequestOptions = {}) {
  return post<ResizePreview>("/api/cluster/resize/preview", request, options);
}

export function startResize(request: ResizeRequest & OperationStart) {
  return post<Operation>("/api/cluster/resize/start", request);
}

/** Removes the records of a complete expansion. */
export function finishExpansion() {
  return post<{ finished: boolean }>("/api/cluster/resize/finish", {});
}
