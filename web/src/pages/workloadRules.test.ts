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
import type { WorkloadRuleView } from "../api/client";
import {
  acts,
  allowedActions,
  allowedConditions,
  conditionText,
  copyName,
  exportRules,
  filterTexts,
  moveId,
  parseImport,
} from "./workloadRules";

const rule: WorkloadRuleView = {
  id: "custom-3",
  source: "ui",
  updatedBy: "admin",
  name: "Long ETL",
  enabled: true,
  conditions: [{ type: "query_duration_seconds", threshold: 5400 }],
  forSeconds: 0,
  role: "etl",
  database: "",
  queryPattern: "^insert",
  includeSuperusers: false,
  action: "terminate_query",
  enforce: true,
};

describe("workload rule texts", () => {
  it("shows each threshold in its unit", () => {
    expect(conditionText(rule.conditions[0]!)).toBe("Run time ≥ 1h 30m");
    expect(conditionText({ type: "query_spill_bytes", threshold: 1024 ** 3 })).toBe("Spill files ≥ 1.00 GB");
    expect(conditionText({ type: "query_cpu_skew_percent", threshold: 50 })).toBe("CPU skew ≥ 50%");
    expect(conditionText({ type: "query_slices", threshold: 1200 })).toBe("Plan slices ≥ 1,200");
  });

  it("lists only the filters that are set", () => {
    expect(filterTexts(rule)).toEqual(["role etl", "SQL matches ^insert"]);
  });

  it("knows which rules act", () => {
    expect(acts(rule)).toBe(true);
    expect(acts({ ...rule, enabled: false })).toBe(false);
    expect(acts({ ...rule, action: "log" })).toBe(false);
  });
});

describe("choices of the form", () => {
  it("keeps the idle condition alone", () => {
    expect(allowedConditions(["query_slices"], 0)).toContain("idle_seconds");
    expect(allowedConditions(["query_slices", "query_cpu_seconds"], 1)).not.toContain("idle_seconds");
    expect(allowedActions(["idle_seconds"])).toEqual(["terminate_session", "log"]);
  });

  it("offers each condition once and only one kind of cost", () => {
    const types = allowedConditions(["query_orca_cost", "query_slices"], 1);
    expect(types).toContain("query_slices");
    expect(types).not.toContain("query_orca_cost");
    expect(types).not.toContain("query_postgres_cost");
  });

  it("does not move a waiting query", () => {
    expect(allowedActions(["query_queued_seconds"])).not.toContain("move_resource_group");
  });
});

describe("import and export", () => {
  it("reads back what it wrote, without what belongs to this server", () => {
    const { id: _id, source: _source, updatedBy: _by, database: _db, includeSuperusers: _su, ...expected } = rule;
    expect(parseImport(exportRules([rule]))).toEqual([expected]);
  });

  it("refuses other files", () => {
    expect(() => parseImport("{")).toThrow("not valid JSON");
    expect(() => parseImport("null")).toThrow("not an export");
    expect(() => parseImport('{"rules":[]}')).toThrow("not an export");
    expect(() => parseImport('{"format":"cc-workload-rules","version":2,"rules":[{}]}')).toThrow("newer version");
    expect(() => parseImport('{"format":"cc-workload-rules","version":1,"rules":[]}')).toThrow("no rules");
  });
});

it("moves an id up and down", () => {
  expect(moveId(["a", "b", "c"], "b", -1)).toEqual(["b", "a", "c"]);
  expect(moveId(["a", "b", "c"], "b", 1)).toEqual(["a", "c", "b"]);
});

it("finds a free name for a copy", () => {
  expect(copyName("A", ["A"])).toBe("A (copy)");
  expect(copyName("A", ["A", "a (COPY)"])).toBe("A (copy 2)");
});
