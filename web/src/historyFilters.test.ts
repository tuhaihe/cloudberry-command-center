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
import { parseHistoryFilters, withHistoryFilters, type HistoryFilters } from "./historyFilters";

const all: HistoryFilters = {
  user: "ann",
  database: "sales",
  status: "QUERY_STATUS_ERROR",
  statKind: "SK_PRECISE",
  queryPattern: "^select.*[+&]\\d+$",
  application: "psql",
  errorText: "permission denied",
  resourceGroup: "etl",
  minDurationSec: 1.5,
  maxDurationSec: 60,
  minCpuSec: 0,
  minPeakMemoryKb: 1024,
  minSpillBytes: 1048576,
  minDiskReadBytes: 1,
  minDiskWriteBytes: 2,
  minPlanCost: 3,
  showSystem: true,
};

describe("history filters in the URL", () => {
  it("survive a round trip through the address bar", () => {
    const url = withHistoryFilters(new URLSearchParams("tab=history&timeRange=7d"), all).toString();
    const params = new URLSearchParams(url);
    expect(parseHistoryFilters(params)).toEqual(all);
    expect(params.get("tab")).toBe("history");
    expect(params.get("timeRange")).toBe("7d");
  });

  it("are removed when they are cleared", () => {
    const url = withHistoryFilters(new URLSearchParams("tab=history"), all);
    expect(withHistoryFilters(url, { showSystem: false }).toString()).toBe("tab=history");
  });

  it("ignore values that are not numbers", () => {
    const params = new URLSearchParams("min_spill_bytes=abc&min_cpu_sec=-1&min_duration_sec=");
    expect(parseHistoryFilters(params)).toEqual({ showSystem: false });
  });
});
