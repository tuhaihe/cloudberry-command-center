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
import type { BackupHistoryReport, PXFOverviewResponse } from "./types";

export function getPXFOverview(options: RequestOptions = {}) {
  return get<PXFOverviewResponse>("/api/pxf", options);
}

export function getBackupHistory(options: RequestOptions = {}) {
  return get<BackupHistoryReport>("/api/backups", options);
}

export type OperationState = "pending" | "running" | "succeeded" | "failed" | "canceled" | "interrupted";

export interface OperationStep {
  title: string;
  /** Empty when the user may not see it. */
  command: string;
  /** Why this step cannot be stopped; empty when it can. */
  noCancel: string;
  state: OperationState;
  exitCode: number | null;
  error: string;
  started: string | null;
  finished: string | null;
}

export interface OperationItem {
  name: string;
  state: string;
  detail: string;
  percent: number | null;
}

/** One run of a cluster utility. */
export interface Operation {
  id: string;
  kind: string;
  title: string;
  target: string;
  reason: string;
  /** Empty when Command Center started it itself. */
  user: string;
  state: OperationState;
  started: string;
  finished: string | null;
  steps: OperationStep[] | null;
  items: OperationItem[] | null;
  checking: boolean;
  message: string;
  nextSteps: string[] | null;
  canceledBy: string;
}

export interface OperationsStatus {
  enabled: boolean;
  available: boolean;
  /** Why operations cannot run here. */
  reason: string;
}

export interface OperationPreview {
  changes: string[] | null;
  commands: string[] | null;
  files: Record<string, string> | null;
  warnings: string[] | null;
  /** Reasons why it cannot start. */
  blockers: string[] | null;
  /** A name that the user has to type. */
  confirm: string;
  hash: string;
}

/** What each start request of a feature sends besides its own fields. */
export interface OperationStart {
  hash: string;
  confirm: string;
  reason: string;
}

export interface OperationLogPart {
  text: string;
  offset: number;
  next: number;
  size: number;
}

export function getOperations(options: RequestOptions = {}) {
  return get<OperationsStatus & { operations: Operation[] }>("/api/operations", options);
}

export function getOperation(id: string, options: RequestOptions = {}) {
  return get<Operation>(`/api/operations/detail?id=${encodeURIComponent(id)}`, options);
}

/** Reads the output from `offset`. -1 means the last part. */
export function getOperationLog(id: string, offset: number, options: RequestOptions = {}) {
  return get<OperationLogPart>(`/api/operations/log?id=${encodeURIComponent(id)}&offset=${offset}`, options);
}

export function cancelOperation(id: string) {
  return post<Operation>("/api/operations/cancel", { id });
}
