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
import dayjs from "dayjs";
import { readUsageFilter, usageExportUrl, writeUsageLink, type UsageMetrics, type UsageRow } from "./api/usage";
import { historyExportUrl } from "./api/queries";
import { calendarRange, changePercent, describeSchedule, formatChange, rowFilter, sharePercent, usageName } from "./usage";

const metrics = (queries: number): UsageMetrics => ({
  queries, runSeconds: 0, queueSeconds: 0, cpuSeconds: 0, readBytes: 0, writeBytes: 0, spillBytes: 0, errors: 0, canceled: 0,
});
const row = (name: string, kind?: UsageRow["kind"]): UsageRow => ({ name, kind, current: metrics(5), previous: metrics(4) });

describe("usage filters", () => {
  it("keep an empty name, which is a value", () => {
    const q = new URLSearchParams();
    writeUsageLink(q, { application: "", role: "a&b" });
    expect(q.toString()).toBe("usage=true&usage_role=a%26b&usage_application=");
    expect(readUsageFilter(q, "usage_")).toEqual({ role: "a&b", application: "" });
    expect(readUsageFilter(q)).toEqual({});
  });

  it("go into the exports", () => {
    const params = { from: "a", to: "b", timezone: "UTC", groupBy: "role" as const, filter: { database: "hr" }, sort: "queries", order: "desc" as const, page: 3 };
    expect(usageExportUrl(params, "csv")).toBe(
      "/api/usage/export?from=a&to=b&timezone=UTC&group_by=role&sort=queries&order=desc&database=hr&format=csv",
    );
    expect(historyExportUrl({ usage: { database: "hr" } }, "json")).toBe("/api/history/export?usage=true&usage_database=hr&format=json");
  });

  it("exist only for rows with an exact name", () => {
    expect(rowFilter("role", row("alice"), { database: "hr" })).toEqual({ database: "hr", role: "alice" });
    expect(rowFilter("application", row("", "unknown"), {})).toBeUndefined();
    expect(rowFilter("role", row("", "rest"), {})).toBeUndefined();
    expect(rowFilter("resource_group", row("", "unknown"), {})).toEqual({ resource_group: "" });
    expect(rowFilter("role_group", row("", "none"), {})).toEqual({ role_group: "" });
  });
});

describe("usage texts", () => {
  it("name every kind of row", () => {
    expect(usageName("application", "")).toBe("No name set");
    expect(usageName("application", "", "unknown")).toBe("Not recorded");
    expect(usageName("role_group", "")).toBe("In no role group");
    expect(usageName("role", "", "rest")).toBe("All others");
    expect(usageName("role", "alice")).toBe("alice");
  });

  it("show no change without a previous value", () => {
    expect(changePercent(5, 0)).toBeNull();
    expect(formatChange(null)).toBe("–");
    expect(formatChange(changePercent(5, 4))).toBe("+25%");
    expect(formatChange(-0.3)).toBe("0%");
    expect(formatChange(changePercent(3, 4))).toBe("-25%");
    expect(sharePercent(row("a"), metrics(20), "queries")).toBe(25);
    expect(sharePercent(row("a"), metrics(0), "queries")).toBeNull();
  });

  it("describe schedules", () => {
    const base = { weekday: 1, monthDay: 3, time: "07:00", timezone: "Europe/Berlin" };
    expect(describeSchedule({ ...base, frequency: "weekly" })).toBe("Every Monday at 07:00 (Europe/Berlin)");
    expect(describeSchedule({ ...base, frequency: "monthly" })).toBe("Day 3 of every month at 07:00 (Europe/Berlin)");
  });
});

describe("calendarRange", () => {
  it("uses whole days and months", () => {
    const now = dayjs("2026-03-15T10:30:00");
    const local = (value: string) => dayjs(value).format("YYYY-MM-DD HH:mm");
    const range = (key: Parameters<typeof calendarRange>[0]) => {
      const { from, to } = calendarRange(key, now);
      return [local(from), local(to)];
    };
    expect(range("today")).toEqual(["2026-03-15 00:00", "2026-03-15 10:30"]);
    expect(range("yesterday")).toEqual(["2026-03-14 00:00", "2026-03-15 00:00"]);
    expect(range("week")).toEqual(["2026-03-08 00:00", "2026-03-15 00:00"]);
    expect(range("lastMonth")).toEqual(["2026-02-01 00:00", "2026-03-01 00:00"]);
  });
});
