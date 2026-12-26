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

import { ApiError } from "./api/client";
import type { BackupOptions, BackupRecord, BackupRun, BackupSchedule, BackupTable, RestoreOptions } from "./api/client";
import { browserTimezone, weekdays } from "./usage";

/** Looks like the refusal of the server, so that a form shows a hint and not a failure. */
const incomplete = (text: string) => new ApiError(400, text);

/** What the forms hold. `scope` and `place` say which of the fields count. */
export interface BackupForm extends Omit<BackupOptions, "schemas" | "tables"> {
  scope: "all" | "schemas" | "tables";
  schemas: string[];
  tables: BackupTable[];
  place: "directory" | "plugin" | "segments";
}

export function newBackupForm(last?: BackupRecord): BackupForm {
  return {
    database: last?.database ?? "", type: "full", scope: "all", schemas: [], tables: [], leafPartitionData: false,
    compression: "gzip", compressionLevel: 1, jobs: 1, place: "directory", backupDir: last?.backupDir ?? "", pluginConfig: "", withStats: false,
  };
}

export function backupForm(options: BackupOptions): BackupForm {
  return {
    ...newBackupForm(), ...options,
    schemas: options.schemas ?? [], tables: options.tables ?? [],
    scope: options.schemas?.length ? "schemas" : options.tables?.length ? "tables" : "all",
    place: options.pluginConfig ? "plugin" : options.backupDir ? "directory" : "segments",
  };
}

/** Turns the form into a request. Throws what the user still has to enter. */
export function backupOptions(form: BackupForm): BackupOptions {
  const { scope, place, schemas, tables, backupDir, pluginConfig, compressionLevel, ...rest } = form;
  if (!form.database) throw incomplete("Choose a database.");
  if (scope === "schemas" && schemas.length === 0) throw incomplete("Choose at least one schema.");
  if (scope === "tables" && tables.length === 0) throw incomplete("Choose at least one table.");
  if (place === "directory" && !backupDir?.trim()) throw incomplete("Enter the backup directory.");
  if (place === "plugin" && !pluginConfig?.trim()) throw incomplete("Enter the path of the plugin configuration file.");
  return {
    ...rest,
    leafPartitionData: form.type === "incremental" || form.leafPartitionData,
    ...(scope === "schemas" ? { schemas } : {}),
    ...(scope === "tables" ? { tables } : {}),
    ...(place === "directory" ? { backupDir: backupDir?.trim() } : {}),
    ...(place === "plugin" ? { pluginConfig: pluginConfig?.trim() } : {}),
    ...(form.compression === "none" ? {} : { compressionLevel }),
  };
}

export interface RestoreForm {
  scope: "all" | "schemas" | "tables";
  schemas: string[];
  tables: BackupTable[];
  target: "new" | "existing";
  newDatabase: string;
  existingDatabase: string;
  replaceRows: boolean;
  jobs: number;
  pluginConfig: string;
  analyze: boolean;
}

/** The proposed name must not be the one of a database that exists. */
export function newRestoreForm(backup: BackupRecord, databases: string[] = []): RestoreForm {
  const base = `${backup.database}_restored`;
  let name = base;
  for (let n = 2; databases.includes(name); n++) name = `${base}_${n}`;
  return {
    scope: "all", schemas: [], tables: [], target: "new", newDatabase: name, existingDatabase: "", replaceRows: false, jobs: 1,
    pluginConfig: "", analyze: true,
  };
}

export function restoreOptions(backup: BackupRecord, form: RestoreForm): RestoreOptions {
  const database = form.target === "new" ? form.newDatabase.trim() : form.existingDatabase;
  if (!database) throw incomplete(form.target === "new" ? "Enter a name for the new database." : "Choose the database.");
  if (form.scope === "schemas" && form.schemas.length === 0) throw incomplete("Choose at least one schema.");
  if (form.scope === "tables" && form.tables.length === 0) throw incomplete("Choose at least one table.");
  if (backup.plugin && !form.pluginConfig.trim()) throw incomplete("Enter the path of the plugin configuration file.");
  return {
    timestamp: backup.timestamp, database, replaceRows: form.target === "existing" && form.replaceRows, jobs: form.jobs, analyze: form.analyze,
    ...(form.scope === "schemas" ? { schemas: form.schemas } : {}),
    ...(form.scope === "tables" ? { tables: form.tables } : {}),
    ...(backup.plugin ? { pluginConfig: form.pluginConfig.trim() } : {}),
  };
}

export function newSchedule(): BackupSchedule {
  return {
    id: "", version: 0, name: "", enabled: true, frequency: "daily", weekdays: [0], monthDay: 1, time: "02:00", timezone: browserTimezone,
    lateMinutes: 60, fullEveryDays: 7, retention: { enabled: false, keepDays: 30, keepFull: 2 },
    options: { database: "", type: "full", leafPartitionData: false, compression: "gzip", jobs: 1, withStats: false },
  };
}

type When = Pick<BackupSchedule, "frequency" | "weekdays" | "monthDay" | "time" | "timezone">;

export function describeBackupSchedule({ frequency, weekdays: days = [], monthDay, time, timezone }: When): string {
  const when = {
    daily: "Every day",
    weekly: `Every ${days.map((day) => weekdays[day]).join(", ")}`,
    monthly: `Day ${monthDay} of every month`,
  }[frequency];
  return `${when} at ${time} (${timezone})`;
}

/** A time in a time zone, with the name of the zone. */
export function formatInZone(value: string | null | undefined, timezone: string): string {
  if (!value) return "–";
  const text = new Intl.DateTimeFormat("sv-SE", {
    timeZone: timezone, year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit",
  }).format(new Date(value));
  return `${text} ${timezone}`;
}

export const runLabels: Record<BackupRun["state"], { label: string; color?: string }> = {
  pending: { label: "Waiting", color: "blue" },
  waiting: { label: "Waiting", color: "blue" },
  starting: { label: "Starting", color: "blue" },
  running: { label: "Running", color: "blue" },
  succeeded: { label: "Succeeded", color: "green" },
  failed: { label: "Failed", color: "red" },
  canceled: { label: "Canceled", color: "orange" },
  interrupted: { label: "Unknown", color: "orange" },
  missed: { label: "Missed", color: "red" },
};

/** Why a backup cannot be restored, or "" when it can. */
export function restoreBlocker(backup: BackupRecord): string {
  if (backup.deleted) return "The backup was deleted.";
  if (backup.dateDeleted) return "The backup was deleted in part.";
  if (backup.status.toLowerCase() !== "success") return "The backup is not complete.";
  return "";
}

/** What a backup has, in a few words. */
export function describeScope(backup: BackupRecord): string {
  const parts: string[] = [];
  const add = (names: string[] | undefined, one: string, prefix = "") => {
    if (names?.length) parts.push(`${prefix}${names.length} ${one}${names.length === 1 ? "" : "s"}`);
  };
  add(backup.includeSchemas, "schema");
  add(backup.includeTables, "table");
  add(backup.excludeSchemas, "schema", "without ");
  add(backup.excludeTables, "table", "without ");
  return parts.join(", ") || "Whole database";
}

/** Waits before it calls load, so that typing does not send a request for each letter. */
export function afterPause<T>(signal: AbortSignal, load: () => Promise<T>, milliseconds = 400): Promise<T> {
  return new Promise((resolve, reject) => {
    const timer = window.setTimeout(() => load().then(resolve, reject), milliseconds);
    signal.addEventListener("abort", () => {
      window.clearTimeout(timer);
      reject(new DOMException("aborted", "AbortError"));
    });
  });
}
