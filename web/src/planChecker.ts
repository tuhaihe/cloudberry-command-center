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

/**
 * Reads the output of EXPLAIN, in the text or the JSON format, with or without
 * ANALYZE. Everything runs in the browser, so the size of the input is limited
 * and each line is looked at once.
 */

export interface PlanNode {
  id: number;
  depth: number;
  /** As EXPLAIN prints it, for example "Seq Scan on public.orders o". */
  title: string;
  /** "InitPlan 1 (returns $0)", "SubPlan 2" or "CTE x" for the top node of such a part. */
  label: string;
  /** The sending slice of a Motion. */
  slice: number | null;
  segments: number | null;
  totalCost: number;
  /** Planner estimate for one process and one loop. */
  rows: number;
  width: number;
  actual: { totalMs: number | null; rows: number; loops: number } | null;
  neverExecuted: boolean;
}

export interface ParsedPlan {
  format: "text" | "json";
  /** The plan in the text format, without the frame that the client printed. */
  text: string;
  nodes: PlanNode[];
  analyzed: boolean;
  optimizer: string;
  executionMs: number | null;
  /** Largest amount of temporary files of one process, added up over the nodes. */
  spillBytes: number;
  /** What the reader should know about an incomplete input. */
  warnings: string[];
}

export type PlanParseResult = { plan: ParsedPlan } | { error: string; hint: string };

export const MAX_PLAN_LENGTH = 1_000_000;
const MAX_NODES = 5000;
const MAX_DEPTH = 300;

const HOW_TO = "Run EXPLAIN or EXPLAIN ANALYZE in psql and paste the complete output, in the text or the JSON format.";

const NODE_NUMBERS =
  /^\(cost=(\d+(?:\.\d+)?)\.\.(\d+(?:\.\d+)?) rows=(\d+) width=(\d+)\)(?: \((?:actual (?:time=\d+(?:\.\d+)?\.\.(\d+(?:\.\d+)?) )?rows=([\d.]+) loops=(\d+)|(never executed))\))?/;
const SLICE = /\s+\(slice(\d+)(?:; segments: (\d+))?\)\s*$/;

type Failure = { error: string; hint: string };

export function parsePlan(input: string): PlanParseResult {
  if (input.trim() === "") return { error: "There is no plan to check", hint: HOW_TO };
  if (input.length > MAX_PLAN_LENGTH) return tooLarge();
  const lines = unwrapLines(input);
  if (lines.some((line) => line.includes("(cost="))) return parseText(lines);
  const start = lines.findIndex((line) => /^\s*[[{]/.test(line));
  if (start >= 0) return parseJson(lines.slice(start).join("\n"));
  return unknownInput(lines);
}

export function tooLarge(): Failure {
  return {
    error: "The plan is too large",
    hint: `The limit is ${MAX_PLAN_LENGTH.toLocaleString("en-US")} characters. Leave out VERBOSE, or check a part of the plan.`,
  };
}

function noCosts(): Failure {
  return { error: "The plan has no costs", hint: "Run EXPLAIN again without COSTS OFF." };
}

function unknownInput(lines: string[]): Failure {
  const text = lines.join("\n").trim();
  if (/^<|^- Plan:/.test(text)) {
    return { error: "This format is not supported", hint: "Run EXPLAIN again with FORMAT TEXT or FORMAT JSON." };
  }
  if (/^(explain|select|with|insert|update|delete|create)\b/i.test(text)) {
    return { error: "This is a statement, not a plan", hint: "Run it with EXPLAIN in front, for example in the SQL Editor, and paste the output." };
  }
  if (lines.some((line) => /^\s*->\s/.test(line))) {
    return noCosts();
  }
  return { error: "This does not look like a plan of Cloudberry, Greenplum or PostgreSQL", hint: HOW_TO };
}

/** Remove what psql, pgAdmin or a chat tool put around the plan. */
function unwrapLines(input: string): string[] {
  let lines = input.replace(/^\ufeff/, "").split(/\r\n?|\n/).filter((line) => !line.startsWith("```"));
  const most = (test: (line: string) => boolean) => {
    const used = lines.filter((line) => line.trim() !== "");
    return used.filter(test).length > used.length / 2;
  };
  // A table with a border on both sides.
  if (most((line) => /^\|.*\|\s*$/.test(line))) {
    lines = lines.filter((line) => line.startsWith("|")).map((line) => line.slice(1, line.lastIndexOf("|")));
  }
  lines = lines.map((line) => line.trimEnd()).filter((line) => !/^\s*(QUERY PLAN|-{3,}|\(\d+ rows?\))$/.test(line));
  // psql marks a value with several lines, such as a JSON plan.
  if (most((line) => line.endsWith("+"))) lines = lines.map((line) => line.replace(/\+$/, "").trimEnd());
  if (most((line) => line.length > 1 && line.startsWith('"') && line.endsWith('"') && !line.includes('": '))) {
    lines = lines.map((line) => line.slice(1, -1).replace(/""/g, '"'));
  }
  const text = lines.join("\n").trim();
  if (/^"\s*[[{]/.test(text) && text.endsWith('"')) lines = text.slice(1, -1).replace(/""/g, '"').split("\n");
  return lines;
}

function parseText(lines: string[]): PlanParseResult {
  const nodes: PlanNode[] = [];
  const stack: { indent: number; node: PlanNode; arrow: boolean }[] = [];
  const kept: string[] = [];
  let label = "";
  let unreadable = 0;
  let flat = false;
  let optimizer = "";
  let executionMs: number | null = null;
  let spillBytes = 0;

  for (const raw of lines) {
    const line = raw.replace(/\t/g, "        ");
    const content = line.trimStart();
    const indent = line.length - content.length;
    const arrow = content.startsWith("->");
    const at = content.indexOf("(cost=");
    const numbers = at > 0 ? NODE_NUMBERS.exec(content.slice(at)) : null;

    if (!numbers) {
      if (nodes.length > 0) kept.push(line);
      if (arrow || at > 0) unreadable++;
      else if (/^(InitPlan|SubPlan|CTE) /.test(content)) {
        while (stack.length > 1 && (stack[stack.length - 1]?.indent ?? 0) >= indent) stack.pop();
        label = content.replace(SLICE, "").slice(0, 200);
      } else {
        spillBytes += spillOfLine(content);
        optimizer ||= /^Optimizer: (.+)/.exec(content)?.[1] ?? "";
        executionMs ??= Number(/^(?:Execution Time|Total runtime): ([\d.]+) ms/.exec(content)?.[1] ?? NaN) || null;
      }
      continue;
    }

    if (arrow) {
      while (stack.length > 1 && (stack[stack.length - 1]?.indent ?? 0) >= indent) stack.pop();
      if ((stack[0]?.indent ?? -1) >= indent) {
        if (stack[0]?.arrow) stack.pop();
        else flat = true;
      }
    } else {
      stack.length = 0;
    }
    const depth = (stack[stack.length - 1]?.node.depth ?? -1) + 1;
    if (nodes.length >= MAX_NODES || depth > MAX_DEPTH) return tooManyNodes();
    let title = content.slice(arrow ? 2 : 0, at).trim();
    const slice = SLICE.exec(title);
    if (slice) title = title.slice(0, slice.index);
    const node: PlanNode = {
      id: nodes.length,
      depth,
      title: title.slice(0, 500),
      label,
      slice: slice ? Number(slice[1]) : null,
      segments: slice?.[2] ? Number(slice[2]) : null,
      totalCost: Number(numbers[2]),
      rows: Number(numbers[3]),
      width: Number(numbers[4]),
      actual: numbers[6] !== undefined
        ? { totalMs: numbers[5] === undefined ? null : Number(numbers[5]), rows: Number(numbers[6]), loops: Number(numbers[7]) }
        : null,
      neverExecuted: numbers[8] !== undefined,
    };
    label = "";
    nodes.push(node);
    stack.push({ indent, node, arrow });
    kept.push(line);
  }

  if (nodes.length === 0) {
    return { error: "The plan is damaged", hint: `No line has complete numbers such as "(cost=0.00..431.00 rows=1 width=8)". ${HOW_TO}` };
  }
  const warnings: string[] = [];
  if (unreadable > 0) {
    warnings.push(`${unreadable} plan ${unreadable === 1 ? "line" : "lines"} could not be read. The text may be cut off or wrapped.`);
  }
  if (flat) warnings.push("The indentation of the plan is lost, so the tree does not show which node belongs to which.");
  if (nodes.filter((node) => node.depth === 0).length > 1) warnings.push("The input has more than one plan. The findings are for all of them together.");
  return {
    plan: {
      format: "text",
      text: kept.join("\n").trimEnd(),
      nodes,
      analyzed: nodes.some((node) => node.actual !== null || node.neverExecuted),
      optimizer,
      executionMs,
      spillBytes,
      warnings,
    },
  };
}

function tooManyNodes(): Failure {
  return { error: "The plan is too large", hint: `The limit is ${MAX_NODES} nodes and ${MAX_DEPTH} levels. Check a part of the plan.` };
}

function spillOfLine(content: string): number {
  if (!/^(Sort Method|Batches|Disk Usage)\b/.test(content)) return 0;
  return Number(/\bDisk(?: Usage)?: (\d+)kB/.exec(content)?.[1] ?? 0) * 1024;
}

type JsonObject = Record<string, unknown>;

function isObject(value: unknown): value is JsonObject {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

/** Print a JSON plan as text and read that, so both formats give the same tree. */
function parseJson(source: string): PlanParseResult {
  let document: unknown;
  try {
    // Cloudberry 2.x writes "}_" instead of "}," after a slice whose workers were not dispatched.
    document = JSON.parse(source.replace(/^([ \t]*\})_$/gm, "$1,"));
  } catch (err) {
    return {
      error: "The JSON is not complete or not valid",
      hint: `Copy the whole output, from the first to the last bracket. ${err instanceof Error ? err.message.slice(0, 200) : ""}`.trim(),
    };
  }
  const queries = (Array.isArray(document) ? document : [document]).filter(isObject);
  const roots = queries.flatMap((query) => (isObject(query.Plan) ? [query.Plan] : typeof query["Node Type"] === "string" ? [query] : []));
  if (roots.length === 0) {
    return { error: "This JSON is not a plan of Cloudberry, Greenplum or PostgreSQL", hint: "Run EXPLAIN (FORMAT JSON) and paste the complete output." };
  }

  const lines: string[] = [];
  const pending = roots.map((node) => ({ node, depth: 0 })).reverse();
  let count = 0;
  for (let item = pending.pop(); item; item = pending.pop()) {
    const { node, depth } = item;
    if (++count > MAX_NODES || depth > MAX_DEPTH) return tooManyNodes();
    if (typeof node["Total Cost"] !== "number" || typeof node["Plan Rows"] !== "number") return noCosts();
    printNode(lines, node, depth);
    const children = Array.isArray(node.Plans) ? node.Plans.filter(isObject) : [];
    for (const child of children.reverse()) pending.push({ node: child, depth: depth + 1 });
  }
  for (const query of queries) {
    const settings = isObject(query.Settings) ? query.Settings : {};
    if (settings.Optimizer) lines.push(`Optimizer: ${scalar(settings.Optimizer)}`);
    if (typeof query["Planning Time"] === "number") lines.push(`Planning Time: ${query["Planning Time"]} ms`);
    if (typeof query["Execution Time"] === "number") lines.push(`Execution Time: ${query["Execution Time"]} ms`);
  }
  // Long texts of the nodes are cut, but the indentation can make it larger.
  if (lines.reduce((sum, line) => sum + line.length + 1, 0) > 4 * MAX_PLAN_LENGTH) return tooLarge();
  const result = parseText(lines);
  return "plan" in result ? { plan: { ...result.plan, format: "json" } } : result;
}

/** Keys that are part of the node line, or say nothing to the reader. */
const HEADER_KEYS = new Set([
  "Node Type", "Strategy", "Partial Mode", "Join Type", "Scan Direction", "Index Name", "Schema", "Relation Name", "Alias",
  "Function Name", "CTE Name", "Subplan Name", "Parent Relationship", "Senders", "Receivers", "Slice", "Segments", "Gang Type",
  "Parallel Aware", "Async Capable", "Startup Cost", "Total Cost", "Plan Rows", "Plan Width", "Actual Startup Time",
  "Actual Total Time", "Actual Rows", "Actual Loops", "Plans", "Operation", "Command", "Sort Method", "Sort Space Used",
  "Sort Space Type", "Disk Usage", "Share ID", "Slice ID",
]);

function scalar(value: unknown): string {
  const text = Array.isArray(value) && !value.some((item) => typeof item === "object") ? value.join(", ")
    : typeof value === "object" ? JSON.stringify(value) : String(value);
  return text.replace(/\s+/g, " ").slice(0, 10_000);
}

function fixed(value: unknown, decimals: number): string {
  return typeof value === "number" && Number.isFinite(value) ? Math.max(0, value).toFixed(decimals) : (0).toFixed(decimals);
}

function printNode(lines: string[], node: JsonObject, depth: number): void {
  const text = (key: string) => (typeof node[key] === "string" ? scalar(node[key]) : "");
  const indent = " ".repeat(Math.max(0, depth * 6 - 4));
  const label = text("Subplan Name");
  if (label && depth > 0) lines.push(indent + (/^(InitPlan|SubPlan) /.test(label) ? label : `CTE ${label.replace(/^CTE /, "")}`));

  let header = `${nodeTitle(node, text)}  (cost=${fixed(node["Startup Cost"], 2)}..${fixed(node["Total Cost"], 2)}` +
    ` rows=${fixed(node["Plan Rows"], 0)} width=${fixed(node["Plan Width"], 0)})`;
  if (typeof node["Actual Loops"] === "number") {
    const time = typeof node["Actual Total Time"] === "number"
      ? `time=${fixed(node["Actual Startup Time"], 3)}..${fixed(node["Actual Total Time"], 3)} ` : "";
    header += node["Actual Loops"] === 0
      ? " (never executed)" : ` (actual ${time}rows=${fixed(node["Actual Rows"], 0)} loops=${fixed(node["Actual Loops"], 0)})`;
  }
  // The part under a label starts deeper than the other children, as in the text format.
  lines.push(depth === 0 ? header : `${indent}${label ? "  " : ""}->  ${header}`);

  const detail = " ".repeat(depth * 6 + 2);
  if (text("Sort Method")) {
    lines.push(`${detail}Sort Method:  ${text("Sort Method")}  ${text("Sort Space Type") || "Memory"}: ${fixed(node["Sort Space Used"], 0)}kB`);
  }
  if (typeof node["Disk Usage"] === "number" && node["Disk Usage"] > 0) lines.push(`${detail}Disk Usage: ${fixed(node["Disk Usage"], 0)}kB`);
  for (const [key, value] of Object.entries(node)) {
    if (!HEADER_KEYS.has(key) && value !== null && value !== "") lines.push(`${detail}${scalar(key)}: ${scalar(value)}`);
  }
}

function nodeTitle(node: JsonObject, text: (key: string) => string): string {
  let name = text("Node Type").replace(/\(cost=/g, "") || "Unknown node";
  if (name === "Aggregate") {
    name = { Sorted: "GroupAggregate", Hashed: "HashAggregate", Mixed: "MixedAggregate" }[text("Strategy")] ?? name;
    if (["Partial", "Finalize"].includes(text("Partial Mode"))) name = `${text("Partial Mode")} ${name}`;
  }
  const join = text("Join Type");
  if (join && join !== "Inner") name = name === "Nested Loop" ? `Nested Loop ${join} Join` : name.replace(/ Join$/, ` ${join} Join`);
  if (name === "ModifyTable") name = text("Operation") || name;
  if (text("Index Name")) name += `${text("Scan Direction") === "Backward" ? " Backward" : ""}${text("Relation Name") ? " using" : " on"} ${text("Index Name")}`;
  const target = text("Relation Name") || text("Function Name") || text("CTE Name");
  if (target) {
    name += ` on ${text("Schema") ? `${text("Schema")}.` : ""}${target}`;
    if (text("Alias") && text("Alias") !== target) name += ` ${text("Alias")}`;
  } else if (text("Alias")) {
    name += ` on ${text("Alias")}`;
  }
  if (name === "Shared Scan") name += ` (share slice:id ${fixed(node["Slice ID"], 0)}:${fixed(node["Share ID"], 0)})`;
  if (/ Motion$/.test(name)) {
    name += ` ${fixed(node.Senders, 0)}:${fixed(node.Receivers, 0)}`;
    if (typeof node.Slice === "number") {
      name += `  (slice${fixed(node.Slice, 0)}${typeof node.Segments === "number" && node.Segments > 0 ? `; segments: ${fixed(node.Segments, 0)}` : ""})`;
    }
  }
  return name;
}
