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

import { describe, expect, it } from "vitest";
import type { BackupRecord } from "./api/client";
import {
  backupForm, backupOptions, describeBackupSchedule, describeScope, formatInZone, newBackupForm, newRestoreForm, restoreBlocker, restoreOptions,
} from "./backups";

const record = (changes: Partial<BackupRecord> = {}) =>
  ({ timestamp: "20260101000000", database: "sales", status: "Success", plugin: "", backupDir: "/backup", dateDeleted: "", deleted: false, ...changes }) as BackupRecord;

describe("backupOptions", () => {
  it("sends only the fields that count", () => {
    const form = { ...newBackupForm(record()), schemas: ["app"], pluginConfig: "/etc/s3.yaml" };
    expect(backupOptions(form)).toEqual({
      database: "sales", type: "full", leafPartitionData: false, compression: "gzip", compressionLevel: 1, jobs: 1, backupDir: "/backup", withStats: false,
    });
    expect(backupOptions({ ...form, scope: "schemas", place: "plugin", type: "incremental", compression: "none" })).toEqual({
      database: "sales", type: "incremental", leafPartitionData: true, compression: "none", jobs: 1, schemas: ["app"], pluginConfig: "/etc/s3.yaml", withStats: false,
    });
  });
  it("does not fall back to the data directories when the directory is empty", () => {
    expect(() => backupOptions({ ...newBackupForm(record()), backupDir: " " })).toThrow("directory");
    expect(() => backupOptions({ ...newBackupForm(record()), scope: "tables" })).toThrow("table");
    expect(() => backupOptions(newBackupForm())).toThrow("database");
    expect(() => backupOptions(newBackupForm())).toThrow(expect.objectContaining({ status: 400 }));
  });
  it("comes back from the saved options", () => {
    const form = { ...newBackupForm(record()), scope: "tables" as const, tables: [{ schema: "a.b", name: "c" }], place: "segments" as const };
    expect(backupOptions(backupForm(backupOptions(form)))).toEqual(backupOptions(form));
  });
});

describe("restoreOptions", () => {
  it("goes to a new database unless the user chooses another", () => {
    const form = newRestoreForm(record(), ["sales", "sales_restored"]);
    expect(restoreOptions(record(), { ...form, replaceRows: true })).toMatchObject({ database: "sales_restored_2", replaceRows: false });
    expect(restoreOptions(record(), { ...form, target: "existing", existingDatabase: "sales", replaceRows: true }))
      .toMatchObject({ database: "sales", replaceRows: true });
    expect(() => restoreOptions(record(), { ...form, target: "existing" })).toThrow("Choose the database");
    expect(() => restoreOptions(record({ plugin: "/bin/s3" }), form)).toThrow("plugin");
  });
  it("needs a complete backup", () => {
    expect(restoreBlocker(record())).toBe("");
    expect(restoreBlocker(record({ status: "Failure" }))).not.toBe("");
    expect(restoreBlocker(record({ dateDeleted: "Local Delete Failed" }))).toContain("in part");
  });
});

describe("texts", () => {
  it("describes when a schedule runs", () => {
    const when = { frequency: "weekly" as const, weekdays: [1, 4], time: "02:30", timezone: "UTC" };
    expect(describeBackupSchedule(when)).toBe("Every Monday, Thursday at 02:30 (UTC)");
    expect(describeBackupSchedule({ ...when, frequency: "monthly", monthDay: 3 })).toBe("Day 3 of every month at 02:30 (UTC)");
  });
  it("names the time zone", () => {
    expect(formatInZone("2026-01-01T01:30:00Z", "Europe/Berlin")).toBe("2026-01-01 02:30 Europe/Berlin");
    expect(formatInZone(null, "UTC")).toBe("–");
  });
  it("says what a backup has", () => {
    expect(describeScope(record())).toBe("Whole database");
    expect(describeScope(record({ includeSchemas: ["a"], excludeTables: ["a.b", "a.c"] }))).toBe("1 schema, without 2 tables");
  });
});
