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
import type { Operation, OperationPreview, OperationStart, OperationState } from "./operations";
import type { BackupRecord } from "./types";

export interface BackupTable {
  schema: string;
  name: string;
}

export interface BackupOptions {
  database: string;
  type: "full" | "incremental";
  schemas?: string[];
  tables?: BackupTable[];
  leafPartitionData: boolean;
  compression: "gzip" | "zstd" | "none";
  compressionLevel?: number;
  jobs: number;
  /** Without a directory and a plugin the files go to the data directories. */
  backupDir?: string;
  pluginConfig?: string;
  withStats: boolean;
}

export interface RestoreOptions {
  timestamp: string;
  database: string;
  replaceRows: boolean;
  schemas?: string[];
  tables?: BackupTable[];
  jobs: number;
  pluginConfig?: string;
  analyze: boolean;
}

export interface BackupRetention {
  enabled: boolean;
  keepDays?: number;
  keepFull?: number;
}

export interface BackupSchedule {
  id: string;
  version: number;
  name: string;
  enabled: boolean;
  frequency: "daily" | "weekly" | "monthly";
  /** 0 is Sunday. */
  weekdays?: number[];
  monthDay?: number;
  time: string;
  timezone: string;
  lateMinutes: number;
  options: BackupOptions;
  fullEveryDays?: number;
  retention: BackupRetention;
  updatedBy?: string;
  updatedAt?: string;
}

export interface BackupRun {
  planned: string;
  state: OperationState | "waiting" | "starting" | "missed";
  message: string;
  operationId?: string;
  timestamp?: string;
  started: string | null;
  finished: string | null;
}

export interface BackupScheduleView extends BackupSchedule {
  nextAt: string | null;
  runs: BackupRun[];
}

/** A full backup with the incremental ones that need it. */
export interface BackupChain {
  full: string;
  incrementals: string[];
  database: string;
  lastAt: string | null;
  delete: boolean;
  reason: string;
}

export interface BackupDetail {
  backup: BackupRecord;
  /** Null when the table of contents cannot be read. */
  contents: { schemas: string[]; tables: BackupTable[] } | null;
  problems: string[];
  unchecked: string;
  neededBy: string[];
  operationId: string;
}

export interface BackupObjects {
  databases: string[];
  schemas: string[];
  tables: BackupTable[];
}

export type SchedulePreview = OperationPreview & { next: string[]; chains: BackupChain[] };
export type CleanupPreview = OperationPreview & { chains: BackupChain[] };

export function getBackup(timestamp: string, options: RequestOptions = {}) {
  return get<BackupDetail>(`/api/backups/detail?timestamp=${encodeURIComponent(timestamp)}`, options);
}

/** What gpbackup wrote about a backup. An empty text was not found. */
export function getBackupOutput(timestamp: string, options: RequestOptions = {}) {
  return get<{ report: string; log: string }>(`/api/backups/output?timestamp=${encodeURIComponent(timestamp)}`, options);
}

export function getBackupObjects(database: string, options: RequestOptions = {}) {
  return get<BackupObjects>(`/api/backups/objects?database=${encodeURIComponent(database)}`, options);
}

export function getBackupSchedules(options: RequestOptions = {}) {
  return get<{ readOnly: string; schedules: BackupScheduleView[] }>("/api/backups/schedules", options);
}

export function previewBackup(body: BackupOptions, options: RequestOptions = {}) {
  return post<OperationPreview>("/api/backups/run/preview", body, options);
}

export function startBackup(options: BackupOptions, start: OperationStart) {
  return post<Operation>("/api/backups/run", { options, ...start });
}

export function previewRestore(body: RestoreOptions, options: RequestOptions = {}) {
  return post<OperationPreview>("/api/backups/restore/preview", body, options);
}

export function startRestore(options: RestoreOptions, start: OperationStart) {
  return post<Operation>("/api/backups/restore", { options, ...start });
}

export function previewSchedule(body: BackupSchedule, options: RequestOptions = {}) {
  return post<SchedulePreview>("/api/backups/schedules/preview", body, options);
}

export function saveBackupSchedule(schedule: BackupSchedule) {
  return post<BackupSchedule>("/api/backups/schedules/save", schedule);
}

export function deleteBackupSchedule(id: string, version: number) {
  return post<{ ok: boolean }>("/api/backups/schedules/delete", { id, version });
}

export function previewBackupCleanup(id: string, options: RequestOptions = {}) {
  return post<CleanupPreview>("/api/backups/cleanup/preview", { id }, options);
}

export function startBackupCleanup(id: string, start: OperationStart) {
  return post<Operation>("/api/backups/cleanup", { id, ...start });
}
