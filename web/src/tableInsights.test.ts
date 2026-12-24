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
import type { DiskForecast } from "./api/client";
import {
  dailySizes,
  forecastText,
  formatGrowth,
  measurementValue,
  relaccessSetup,
  urgentForecasts,
  tableUseLabel,
} from "./tableInsights";

const forecast = (change: Partial<DiskForecast>): DiskForecast => ({
  hostname: "sdw1", mountPoint: "/data", status: "filling", days: 90, bytesPerDay: 1024, ...change,
});

describe("relaccessSetup", () => {
  it("gives only the steps that are missing", () => {
    expect(relaccessSetup("active", "sales")).toBeNull();
    expect(relaccessSetup("disabled", "sales")?.steps).toEqual([
      'ALTER DATABASE "sales" SET gp_relaccess_stats.enabled = on;',
    ]);
    expect(relaccessSetup("not_installed", "sales")?.steps).toHaveLength(2);
    expect(relaccessSetup("not_loaded", "sales")?.steps).toHaveLength(5);
    expect(relaccessSetup("not_available", "sales")?.steps).toEqual([]);
  });

  it("quotes the database name", () => {
    expect(relaccessSetup("disabled", 'a"b')?.steps[0]).toContain('"a""b"');
  });
});

describe("tableUseLabel", () => {
  it("does not claim that a table was not read when only counters are known", () => {
    expect(tableUseLabel({ use: "cold", source: "gp_relaccess_stats" })).toBe("Not read");
    expect(tableUseLabel({ use: "cold", source: "counters" })).toBe("No read seen");
    expect(tableUseLabel({ use: "unclear", source: "gp_relaccess_stats" })).toBe("Too early to say");
  });
});

describe("forecasts", () => {
  it("shows the uncertainty", () => {
    const range = forecastText(forecast({ earliest: "2027-03-01T12:00:00Z", latest: "2027-05-01T12:00:00Z" }));
    expect(range).toContain(" – ");
    expect(forecastText(forecast({ earliest: "2027-03-01T12:00:00Z" }))).toContain("at the earliest");
  });

  it("gives no date without enough data", () => {
    expect(forecastText(forecast({ status: "too_short" }))).toBe("Needs 7 days of history");
    expect(forecastText(undefined)).toBe("—");
  });

  it("warns only about disks that fill soon, the most urgent first", () => {
    const now = Date.parse("2027-01-01T00:00:00Z");
    const late = forecast({ hostname: "late", earliest: "2027-09-01T00:00:00Z" });
    const second = forecast({ hostname: "second", earliest: "2027-02-10T00:00:00Z" });
    const first = forecast({ hostname: "first", earliest: "2027-01-10T00:00:00Z" });
    const slow = forecast({ hostname: "slow", status: "slow" });
    expect(urgentForecasts([late, second, slow, first], 60, now).map((item) => item.hostname)).toEqual(["first", "second"]);
  });
});

describe("formatGrowth", () => {
  it("shows the sign and leaves an unknown rate open", () => {
    expect(formatGrowth(2048)).toBe("+2.00 KB/day");
    expect(formatGrowth(-2048)).toBe("-2.00 KB/day");
    expect(formatGrowth(null)).toBe("—");
  });
});

describe("dailySizes", () => {
  it("lines up databases that were scanned at different times", () => {
    const point = (database: string, time: string, tableBytes: number) => ({ database, time, tableBytes, indexBytes: 1 });
    const { times, series } = dailySizes([
      point("small", "2027-01-01T02:00:00", 10),
      point("large", "2027-01-01T01:00:00", 100),
      point("large", "2027-01-02T03:00:00", 300),
      point("large", "2027-01-02T01:00:00", 200),
    ]);
    expect(times).toHaveLength(2);
    expect(series.map(({ name, values }) => ({ name, values }))).toEqual([
      { name: "large", values: [101, 301] },
      { name: "small", values: [11, null] },
    ]);
  });
});

describe("measurementValue", () => {
  it("only rewrites whole time stamps", () => {
    expect(measurementValue("2027-01-01T02:00:00Z")).toBe(new Date("2027-01-01T02:00:00Z").toLocaleString());
    expect(measurementValue("2,000 rows")).toBe("2,000 rows");
  });
});
