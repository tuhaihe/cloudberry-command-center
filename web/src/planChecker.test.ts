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
import { diagnoseQuery, diagnosisSourceFromPlan } from "./diagnosis";
import { MAX_PLAN_LENGTH, parsePlan, type ParsedPlan } from "./planChecker";

function plan(input: string): ParsedPlan {
  const result = parsePlan(input);
  if (!("plan" in result)) throw new Error(`${result.error}: ${result.hint}`);
  return result.plan;
}

function failure(input: string): string {
  const result = parsePlan(input);
  return "plan" in result ? "" : result.error;
}

function outline(parsed: ParsedPlan): string[] {
  return parsed.nodes.map((node) =>
    `${node.depth} ${node.label ? `[${node.label}] ` : ""}${node.title}${node.slice === null ? "" : ` s${node.slice}/${node.segments}`}`);
}

// EXPLAIN ANALYZE of the Postgres planner, shortened.
const plannerText = `Limit  (cost=183.41..183.48 rows=5 width=35) (actual time=4.000..4.000 rows=5 loops=1)
  InitPlan 1 (returns $0)  (slice4)
    ->  Finalize Aggregate  (cost=103.40..103.41 rows=1 width=32) (actual time=2.000..2.000 rows=1 loops=1)
          ->  Gather Motion 3:1  (slice5; segments: 3)  (cost=103.34..103.39 rows=3 width=32) (actual time=2.000..2.000 rows=3 loops=1)
  ->  Gather Motion 3:1  (slice1; segments: 3)  (cost=183.41..183.63 rows=15 width=35) (actual time=4.000..4.000 rows=5 loops=1)
        Merge Key: (sum(o.amount))
        ->  Hash Left Join  (cost=1.00..2.00 rows=10 width=4) (actual time=1.000..3.500 rows=5000 loops=1)
              Hash Cond: (o.id = p.id)
              ->  Seq Scan on public.orders o  (cost=0.00..1.00 rows=10 width=4) (actual time=0.000..1.000 rows=5000 loops=2)
              ->  Broadcast Motion 3:3  (slice2; segments: 3)  (cost=0.00..1.00 rows=5 width=4) (never executed)
                    ->  Sort  (cost=0.00..1.00 rows=5 width=4) (actual time=0.000..0.000 rows=5 loops=1)
                          Sort Method:  external merge  Disk: 20480kB
Planning Time: 0.541 ms
Optimizer: Postgres query optimizer
Execution Time: 12.903 ms`;

const numbers = (rows: number) => ({ "Startup Cost": 0, "Total Cost": 1, "Plan Rows": rows, "Plan Width": 4 });
const plannerJson = JSON.stringify([{
  Plan: {
    "Node Type": "Limit", ...numbers(5), "Actual Startup Time": 4, "Actual Total Time": 4, "Actual Rows": 5, "Actual Loops": 1,
    Plans: [
      { "Node Type": "Aggregate", Strategy: "Plain", "Partial Mode": "Finalize", "Subplan Name": "InitPlan 1 (returns $0)", ...numbers(1),
        Plans: [{ "Node Type": "Gather Motion", Senders: 3, Receivers: 1, Slice: 5, Segments: 3, ...numbers(3) }] },
      { "Node Type": "Gather Motion", Senders: 3, Receivers: 1, Slice: 1, Segments: 3, ...numbers(15),
        Plans: [{ "Node Type": "Hash Join", "Join Type": "Left", "Hash Cond": "(o.id = p.id)", ...numbers(10),
          "Actual Startup Time": 1, "Actual Total Time": 3.5, "Actual Rows": 5000, "Actual Loops": 1,
          Plans: [
            { "Node Type": "Seq Scan", Schema: "public", "Relation Name": "orders", Alias: "o", ...numbers(10),
              "Actual Startup Time": 0, "Actual Total Time": 1, "Actual Rows": 5000, "Actual Loops": 2 },
            { "Node Type": "Broadcast Motion", Senders: 3, Receivers: 3, Slice: 2, Segments: 3, ...numbers(5),
              "Actual Startup Time": 0, "Actual Total Time": 0, "Actual Rows": 0, "Actual Loops": 0,
              Plans: [{ "Node Type": "Sort", "Sort Method": "external merge", "Sort Space Used": 20480, "Sort Space Type": "Disk", ...numbers(5) }] },
          ] }] },
    ],
  },
  Settings: { Optimizer: "Postgres query optimizer" },
  "Execution Time": 12.903,
}], null, 2);

const tree = [
  "0 Limit",
  "1 [InitPlan 1 (returns $0)] Finalize Aggregate",
  "2 Gather Motion 3:1 s5/3",
  "1 Gather Motion 3:1 s1/3",
  "2 Hash Left Join",
  "3 Seq Scan on public.orders o",
  "3 Broadcast Motion 3:3 s2/3",
  "4 Sort",
];

describe("parsePlan", () => {
  it.each([["text", plannerText], ["json", plannerJson]])("reads the %s format", (format, input) => {
    const parsed = plan(input);
    expect(parsed.format).toBe(format);
    expect(outline(parsed)).toEqual(tree);
    expect(parsed.analyzed).toBe(true);
    expect(parsed.optimizer).toBe("Postgres query optimizer");
    expect(parsed.executionMs).toBe(12.903);
    expect(parsed.spillBytes).toBe(20480 * 1024);
    expect(parsed.nodes[5]?.actual).toEqual({ totalMs: 1, rows: 5000, loops: 2 });
    expect(parsed.nodes[6]?.neverExecuted).toBe(true);
    expect(parsed.warnings).toEqual([]);
  });

  it("reads an ORCA plan without ANALYZE", () => {
    const parsed = plan(`Gather Motion 3:1  (slice1; segments: 3)  (cost=0.00..431.00 rows=1 width=8)
  ->  Dynamic Seq Scan on part  (cost=0.00..431.00 rows=1 width=8)
        Number of partitions to scan: 1 (out of 3)
Optimizer: GPORCA`);
    expect(outline(parsed)).toEqual(["0 Gather Motion 3:1 s1/3", "1 Dynamic Seq Scan on part"]);
    expect(parsed.analyzed).toBe(false);
    expect(parsed.optimizer).toBe("GPORCA");
  });

  it("puts a SubPlan below the node that uses it, not below the node before it", () => {
    const parsed = plan(`Seq Scan on a  (cost=0.00..1.00 rows=1 width=8)
  ->  Result  (cost=0.00..1.00 rows=1 width=8)
        ->  Result  (cost=0.00..1.00 rows=1 width=8)
  SubPlan 1
    ->  Seq Scan on b  (cost=0.00..1.00 rows=1 width=8)`);
    expect(outline(parsed)).toEqual(["0 Seq Scan on a", "1 Result", "2 Result", "1 [SubPlan 1] Seq Scan on b"]);
  });

  it("ignores what clients put around the plan", () => {
    const lines = plannerText.split("\n");
    const inputs = [
      ["  QUERY PLAN", "-----------", ...lines.map((line) => ` ${line}`), "(15 rows)", ""].join("\r\n"),
      ["+----+", "| QUERY PLAN |", "+----+", ...lines.map((line) => `| ${line}   |`), "+----+"].join("\n"),
      ["```", ...lines, "```"].join("\n"),
      ['"QUERY PLAN"', ...lines.map((line) => `"${line}"`)].join("\n"),
      ["  QUERY PLAN", "-------", ...plannerJson.split("\n").map((line) => ` ${line}   +`), "(1 row)"].join("\n"),
      `"${plannerJson.replace(/"/g, '""')}"`,
    ];
    for (const input of inputs) expect(outline(plan(input))).toEqual(tree);
  });

  it("accepts an indentation of two spaces", () => {
    const n = "(cost=0.00..1.00 rows=1 width=8)";
    expect(outline(plan(`Limit  ${n}\n  ->  Sort  ${n}\n    ->  Hash  ${n}\n    ->  Hash  ${n}`)))
      .toEqual(["0 Limit", "1 Sort", "2 Hash", "2 Hash"]);
  });

  it("repairs the wrong comma of Cloudberry after a slice that was not dispatched", () => {
    const broken = plannerJson.replace('"Settings"', '"Slice statistics": [\n    {\n      "Slice": 4\n    }_\n    {\n      "Slice": 5\n    }\n  ],\n  "Settings"');
    expect(outline(plan(broken))).toEqual(tree);
  });

  it("says when a part is missing", () => {
    expect(plan("Limit  (cost=0.00..1.00 rows=1 width=8)\n  ->  Seq Scan on a  (cost=0.0").warnings[0]).toContain("cut off");
    expect(plan("Limit  (cost=0.00..1.00 rows=1 width=8)\n->  Sort  (cost=0.00..1.00 rows=1 width=8)").warnings[0]).toContain("indentation");
  });

  it("reads a broken number in a short time", () => {
    const started = performance.now();
    parsePlan(`Limit  (cost=${".".repeat(200_000)}`);
    expect(performance.now() - started).toBeLessThan(2000);
  });

  it("explains input that is not a plan", () => {
    expect(failure(" \n")).toContain("no plan");
    expect(failure("select 1")).toContain("statement");
    expect(failure("<explain/>")).toContain("format");
    expect(failure("Limit\n  ->  Seq Scan on a")).toContain("no costs");
    expect(failure('[{"Plan": {"Node Type": "Result", "Actual Rows": 50000, "Actual Loops": 1}}]')).toContain("no costs");
    expect(failure("Plan hash value: 1")).toContain("does not look like");
    expect(failure('{"query_block": {}}')).toContain("not a plan");
    expect(failure('[{"Plan": {"Node Type": "Li')).toContain("not complete");
    expect(failure('[{"Plan": null}, null, 3]')).toContain("not a plan");
  });

  it("refuses input that would be slow to show", () => {
    const node = "(cost=0.00..1.00 rows=1 width=8)";
    expect(failure("x".repeat(MAX_PLAN_LENGTH + 1))).toContain("too large");
    expect(failure(`Append  ${node}\n${`  ->  A  ${node}\n`.repeat(5000)}`)).toContain("too large");
    expect(failure(`{"Plan":${'{"Node Type":"A","Total Cost":1,"Plan Rows":1,"Plans":['.repeat(400)}${"]}".repeat(400)}}`)).toContain("too large");
  });
});

describe("diagnosis of a pasted plan", () => {
  it("runs the rules of the query pages", () => {
    const report = diagnoseQuery(diagnosisSourceFromPlan(plan(plannerText)), null);
    expect(report.findings.map((finding) => finding.id).sort())
      .toEqual(["diagnosis-broadcast-motion", "diagnosis-row-estimate", "diagnosis-spill"]);
    expect(report.expectedSegments).toBe(3);
    const estimate = report.findings.find((finding) => finding.id === "diagnosis-row-estimate");
    expect(estimate?.evidence[0]).toContain("Seq Scan on public.orders o");
    expect(report.notEvaluated).toEqual([]);
  });

  it("does not compare rows without ANALYZE, and does not blame a LIMIT", () => {
    const node = "(cost=0.00..1.00 rows=100000 width=8)";
    const report = diagnoseQuery(diagnosisSourceFromPlan(plan(`Seq Scan on a  ${node}`)), null);
    expect(report.findings).toEqual([]);
    expect(report.notEvaluated).toHaveLength(1);
    const limited = plan(`Limit  ${node} (actual time=0.0..0.1 rows=5 loops=1)\n  ->  Seq Scan on a  ${node} (actual rows=5 loops=1)`);
    expect(diagnoseQuery(diagnosisSourceFromPlan(limited), null).findings).toEqual([]);
  });
});
