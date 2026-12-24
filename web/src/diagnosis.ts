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

import type {
  QueryHistoryDetail,
  QueryInfo,
  QueryRuntimeReplayResponse,
  SegmentMetricsInfo,
} from "./api/client";
import { parsePlan, type ParsedPlan, type PlanNode } from "./planChecker";
import { tableBrowserPath } from "./tableLinks";
import { formatBytes, formatFractionAsPercent } from "./format";

export type DiagnosisSeverity = "critical" | "warning" | "info";

export interface DiagnosisLink {
  label: string;
  to: string;
}

export interface DiagnosisFinding {
  id: string;
  category: "spill" | "skew" | "wait" | "motion" | "cpu" | "estimate";
  severity: DiagnosisSeverity;
  title: string;
  summary: string;
  evidence: string[];
  suggestion: string;
  links: DiagnosisLink[];
}

export interface ReplayHotspot {
  sliceId: number;
  label: string;
  cpuTicks: number;
  sharePercent: number;
}

export interface DiagnosisReport {
  findings: DiagnosisFinding[];
  hotspots: ReplayHotspot[];
  frameTime?: string;
  expectedSegments: number | null;
  observedSegments: number[];
  notEvaluated: string[];
}

export interface QueryDiagnosisSource {
  queryText: string;
  database: string;
  planText: string;
  analyzeText: string;
  status: string;
  durationSeconds: number;
  userSeconds: number;
  kernelSeconds: number;
  spillBytes: number;
  spillFiles: number;
  totalTupleCount: number;
  totalNtuples: number;
  totalNloops: number;
  querySlices: number;
  networkSentBytes: number;
  blockedBySessId: number;
  waitMode: string;
  waitEventType: string;
  waitEvent: string;
  rsgName: string;
  segmentMetrics: SegmentMetricsInfo[];
}

function numberOrZero(value: unknown): number {
  return typeof value === "number" && Number.isFinite(value) ? value : 0;
}

export function diagnosisSourceFromQuery(query: QueryInfo): QueryDiagnosisSource {
  const metrics = query.metrics;
  const systemStat = metrics?.systemStat;
  const instrumentation = metrics?.instrumentation;
  let spillBytes = numberOrZero(metrics?.spill?.totalBytes);
  let spillFiles = numberOrZero(metrics?.spill?.fileCount);
  const segments = query.segmentMetrics ?? [];
  if (spillBytes === 0) {
    for (const segment of segments) {
      spillBytes += numberOrZero(segment.metrics?.spill?.totalBytes);
      spillFiles += numberOrZero(segment.metrics?.spill?.fileCount);
    }
  }
  return {
    queryText: query.queryText ?? "",
    database: query.database ?? "",
    planText: query.queryInfo?.planText ?? "",
    analyzeText: query.queryInfo?.analyzeText ?? "",
    status: query.status ?? "",
    durationSeconds: numberOrZero(query.queryDurationSeconds),
    userSeconds: numberOrZero(systemStat?.userTimeSeconds ?? instrumentation?.total),
    kernelSeconds: numberOrZero(systemStat?.kernelTimeSeconds),
    spillBytes,
    spillFiles,
    totalTupleCount: numberOrZero(instrumentation?.tuplecount),
    totalNtuples: numberOrZero(instrumentation?.ntuples),
    totalNloops: numberOrZero(instrumentation?.nloops),
    querySlices: numberOrZero(query.slices),
    networkSentBytes: numberOrZero(metrics?.networkSent ?? instrumentation?.sent?.totalBytes),
    blockedBySessId: numberOrZero(query.blockedBySessId),
    waitMode: query.waitMode ?? "",
    waitEventType: query.waitEventType ?? "",
    waitEvent: query.waitEvent ?? "",
    rsgName: query.rsgName ?? "",
    segmentMetrics: segments,
  };
}

export function diagnosisSourceFromHistory(detail: QueryHistoryDetail): QueryDiagnosisSource {
  return {
    queryText: detail.queryText ?? "",
    database: detail.database ?? "",
    planText: detail.planText ?? "",
    analyzeText: detail.analyzeJson ?? "",
    status: detail.queryStatus ?? "",
    durationSeconds: numberOrZero(detail.durationSeconds),
    userSeconds: numberOrZero(detail.totalUserSeconds),
    kernelSeconds: numberOrZero(detail.totalKernelSeconds),
    spillBytes: numberOrZero(detail.totalSpillTotalBytes),
    spillFiles: numberOrZero(detail.totalSpillFileCount),
    totalTupleCount: numberOrZero(detail.totalTupleCount),
    totalNtuples: numberOrZero(detail.totalNtuples),
    totalNloops: numberOrZero(detail.totalNloops),
    querySlices: numberOrZero(detail.querySlices),
    networkSentBytes: numberOrZero(detail.totalSentTotalBytes),
    blockedBySessId: 0,
    waitMode: "",
    waitEventType: "",
    waitEvent: "",
    rsgName: detail.rsgName ?? "",
    segmentMetrics: [],
  };
}

/** A pasted plan has no counters of a real query, so only the plan rules find something. */
export function diagnosisSourceFromPlan(plan: ParsedPlan): QueryDiagnosisSource {
  return {
    queryText: "",
    database: "",
    // Only the node lines: a filter can be very long, and it is not evidence.
    planText: plan.nodes.map((node) =>
      `${node.title}${node.slice === null ? "" : `  (slice${node.slice}${node.segments === null ? "" : `; segments: ${node.segments}`})`}`).join("\n"),
    analyzeText: plan.analyzed ? plan.text : "",
    status: "",
    durationSeconds: 0,
    userSeconds: 0,
    kernelSeconds: 0,
    spillBytes: plan.spillBytes,
    spillFiles: 0,
    totalTupleCount: 0,
    totalNtuples: 0,
    totalNloops: 0,
    querySlices: 0,
    networkSentBytes: 0,
    blockedBySessId: 0,
    waitMode: "",
    waitEventType: "",
    waitEvent: "",
    rsgName: "",
    segmentMetrics: [],
  };
}

function cellCPU(cell: { runtimeMetrics: { utime: number; stime: number } | null }): number {
  return numberOrZero(cell.runtimeMetrics?.utime) + numberOrZero(cell.runtimeMetrics?.stime);
}

// A plan lists "segments: N" on every motion and slice. The top Gather Motion
// is usually "1:1 (slice1; segments: 1)", so take the largest value, not the
// first one.
export function parseExpectedSegments(planText: string): number | null {
  let best: number | null = null;
  for (const match of planText.matchAll(/segments:\s*(\d+)/gi)) {
    const value = Number(match[1]);
    if (Number.isFinite(value) && value > 0 && (best === null || value > best)) best = value;
  }
  return best;
}

function planSliceLabels(planText: string): Map<number, string> {
  const labels = new Map<number, string>();
  for (const line of planText.split(/\r?\n/)) {
    const match = line.match(/slice\s*(\d+)/i);
    if (!match?.[1]) continue;
    const sliceId = Number(match[1]);
    if (!Number.isFinite(sliceId) || labels.has(sliceId)) continue;
    const label = line
      .split(/\(slice/i)[0]
      ?.replace(/^\s*(?:->\s*)?/, "")
      .replace(/\(cost=.*$/i, "")
      .trim();
    if (label) labels.set(sliceId, label);
  }
  return labels;
}

export function findTableFromPlan(planText: string): { schema: string; table: string } | null {
  const match = planText.match(
    /(?:Seq Scan|Index Scan|Index Only Scan|Bitmap Heap Scan)[^\n]*?\bon\s+([A-Za-z_"][\w$".]*)/i,
  );
  if (!match?.[1]) return null;
  const parts = match[1].replace(/"/g, "").split(".");
  if (parts.length >= 2) return { schema: parts[0] ?? "public", table: parts[1] ?? "" };
  return { schema: "public", table: parts[0] ?? "" };
}

function tableLink(source: QueryDiagnosisSource, planText: string): DiagnosisLink[] {
  const table = findTableFromPlan(planText);
  if (!table?.table || !source.database) return [];
  return [
    {
      label: `Open table ${table.schema}.${table.table}`,
      to: tableBrowserPath(source.database, table.schema, table.table),
    },
  ];
}

function latestFrame(replay: QueryRuntimeReplayResponse | null | undefined) {
  if (!replay || replay.frames.length === 0) return null;
  return replay.frames[replay.frames.length - 1] ?? null;
}

function replayHotspots(
  replay: QueryRuntimeReplayResponse | null | undefined,
  planText: string,
): ReplayHotspot[] {
  const frame = latestFrame(replay);
  if (!frame) return [];
  const bySlice = new Map<number, number>();
  for (const cell of frame.cells) {
    bySlice.set(cell.sliceId, (bySlice.get(cell.sliceId) ?? 0) + cellCPU(cell));
  }
  const total = Array.from(bySlice.values()).reduce((sum, value) => sum + value, 0);
  if (total <= 0) return [];
  const labels = planSliceLabels(planText);
  return Array.from(bySlice.entries())
    .sort((left, right) => right[1] - left[1])
    .map(([sliceId, cpuTicks]) => ({
      sliceId,
      cpuTicks,
      sharePercent: (cpuTicks / total) * 100,
      label: labels.get(sliceId) ?? `slice ${sliceId}`,
    }));
}

function spillFinding(
  source: QueryDiagnosisSource,
  replay: QueryRuntimeReplayResponse | null | undefined,
): DiagnosisFinding | null {
  const frame = latestFrame(replay);
  const replaySpill = replay?.frames.reduce((max, item) => Math.max(max, item.total.spillBytes), 0) ?? 0;
  const spillBytes = Math.max(source.spillBytes, replaySpill);
  if (spillBytes <= 0) return null;
  const spillFiles = Math.max(source.spillFiles, frame?.cells.reduce((sum, cell) => sum + numberOrZero(cell.runtimeMetrics?.procSpill?.files), 0) ?? 0);
  const severity: DiagnosisSeverity =
    spillBytes >= 1073741824 ? "critical" : spillBytes >= 10485760 ? "warning" : "info";
  return {
    id: "diagnosis-spill",
    category: "spill",
    severity,
    title: "Spill to workfiles detected",
    // A plan has the size but not the number of files.
    summary: `The query spilled ${formatBytes(spillBytes)}${spillFiles > 0 ? ` across ${spillFiles} file${spillFiles === 1 ? "" : "s"}` : ""}.`,
    evidence: [
      `Spill total: ${formatBytes(spillBytes)}${spillFiles > 0 ? ` (${spillFiles} file${spillFiles === 1 ? "" : "s"})` : ""}.`,
      replaySpill > 0
        ? `Peak retained procfs spill: ${formatBytes(replaySpill)}.`
        : spillFiles > 0 ? "Spill is reported by the query metrics." : "Spill is reported without a number of files.",
    ],
    suggestion: "Review statement_mem and the resource group memory limit; inspect the plan for the operator producing the workfiles.",
    links: [
      { label: "Open Configuration", to: "/configuration" },
      { label: "Open Config Advisor", to: "/config-advisor" },
    ],
  };
}

function segmentRowSkewFinding(source: QueryDiagnosisSource): DiagnosisFinding | null {
  if (source.segmentMetrics.length < 2) return null;
  const rows = source.segmentMetrics
    .map((segment) => ({
      segindex: segment.segmentKey?.segindex,
      rows: numberOrZero(segment.metrics?.instrumentation?.tuplecount),
    }))
    // Keep segments that reported zero rows: all rows on one segment and none
    // on the others is the worst skew there is.
    .filter((item): item is { segindex: number; rows: number } => item.segindex !== undefined && item.segindex >= 0);
  if (rows.length < 2) return null;
  const total = rows.reduce((sum, item) => sum + item.rows, 0);
  let max = rows[0];
  if (!max) return null;
  for (const item of rows.slice(1)) {
    if (item.rows > max.rows) max = item;
  }
  if (total <= 0) return null;
  const ratio = max.rows / (total / rows.length);
  if (ratio < 2) return null;
  return {
    id: "diagnosis-segment-rows",
    category: "skew",
    severity: "warning",
    title: "Processing skew across segments",
    summary: `Segment ${max.segindex} processed ${max.rows.toLocaleString()} reported tuples (${ratio.toFixed(1)}× the ${rows.length}-segment average).`,
    evidence: [
      `Segments ${rows.map((item) => item.segindex).join(", ")} reported metrics; ${rows.filter((item) => item.rows === 0).length} of them processed no rows.`,
      `Largest segment: ${max.segindex} with ${max.rows.toLocaleString()} tuples; average ${Math.round(total / rows.length).toLocaleString()}.`,
    ],
    suggestion: "Check the distribution key and data distribution for the tables in this query.",
    links: tableLink(source, source.planText),
  };
}

function replayCPUSkewFinding(
  source: QueryDiagnosisSource,
  replay: QueryRuntimeReplayResponse | null | undefined,
  expectedSegments: number | null,
): DiagnosisFinding | null {
  const frame = latestFrame(replay);
  if (!frame) return null;
  const bySegment = new Map<number, number>();
  for (const cell of frame.cells) {
    if (cell.segindex < 0) continue;
    bySegment.set(cell.segindex, (bySegment.get(cell.segindex) ?? 0) + cellCPU(cell));
  }
  if (bySegment.size === 0) return null;
  const total = Array.from(bySegment.values()).reduce((sum, value) => sum + value, 0);
  if (total <= 0) return null;
  const [segindex, cpuTicks] = Array.from(bySegment.entries()).sort((left, right) => right[1] - left[1])[0] ?? [];
  if (segindex === undefined || cpuTicks === undefined) return null;
  const targetSegments = expectedSegments ?? bySegment.size;
  if (targetSegments < 2) return null;
  const average = total / targetSegments;
  if (average <= 0) return null;
  const ratio = cpuTicks / average;
  if (ratio < 2) return null;
  return {
    id: "diagnosis-segment-cpu-skew",
    category: "skew",
    severity: "warning",
    title: "CPU skew across segments",
    summary: `Segment ${segindex} handled ${formatFractionAsPercent(cpuTicks / total)} of worker CPU (${ratio.toFixed(1)}× the ${targetSegments}-segment average).`,
    evidence: [
      `Observed ${bySegment.size} of ${targetSegments} expected segment${targetSegments === 1 ? "" : "s"} in the latest replay frame.`,
      `segment ${segindex}: ${cpuTicks} CPU ticks; worker total ${total} ticks.`,
    ],
    suggestion: "Check the distribution key and current data distribution for the largest table in this query.",
    links: tableLink(source, source.planText),
  };
}

function waitFinding(source: QueryDiagnosisSource): DiagnosisFinding | null {
  // The server sends -1 when the user may not see the blocking session.
  if (source.blockedBySessId === -1) {
    return {
      id: "diagnosis-lock-wait",
      category: "wait",
      severity: "warning",
      title: "Blocked on a lock",
      summary: "The query is blocked by another session.",
      evidence: [`waitMode=${source.waitMode || "—"}, waitEvent=${source.waitEvent || "—"}`],
      suggestion: "Wait for the other session, or ask an operator to look at the lock.",
      links: [],
    };
  }
  if (source.blockedBySessId > 0) {
    return {
      id: "diagnosis-lock-wait",
      category: "wait",
      severity: "warning",
      title: "Blocked on a lock",
      summary: `The query is blocked by session ${source.blockedBySessId}.`,
      evidence: [
        `blockedBySessId=${source.blockedBySessId}`,
        `waitMode=${source.waitMode || "—"}, waitEvent=${source.waitEvent || "—"}`,
      ],
      suggestion: "Inspect the blocking session and the lock chain before terminating anything.",
      links: [{ label: "Open Locks", to: "/locks" }],
    };
  }
  const parts = [source.waitMode, source.waitEventType, source.waitEvent].filter(Boolean);
  if (parts.length === 0) return null;
  return {
    id: "diagnosis-type-wait",
    category: "wait",
    severity: "info",
    title: "Wait event observed",
    summary: `The query reports ${parts.join(" / ")}.`,
    evidence: parts.map((part) => `wait signal: ${part}`),
    suggestion: "Check whether the query is waiting for a lock, resource group slot, network or client.",
    links: [{ label: "Open Locks", to: "/locks" }],
  };
}

function lowCPUFinding(source: QueryDiagnosisSource): DiagnosisFinding | null {
  if (source.status === "QUERY_STATUS_CANCELED" || source.status === "QUERY_STATUS_ERROR") return null;
  if (source.durationSeconds < 5) return null;
  const cpuSeconds = source.userSeconds + source.kernelSeconds;
  const ratio = cpuSeconds / source.durationSeconds;
  if (ratio >= 0.05) return null;
  return {
    id: "diagnosis-low-cpu",
    category: "cpu",
    severity: "info",
    title: "Most elapsed time was not CPU",
    summary: `CPU time was ${cpuSeconds.toFixed(2)}s over ${source.durationSeconds.toFixed(1)}s elapsed (${formatFractionAsPercent(ratio)}).`,
    evidence: [
      `user=${source.userSeconds.toFixed(2)}s, kernel=${source.kernelSeconds.toFixed(2)}s, elapsed=${source.durationSeconds.toFixed(1)}s.`,
      "A large non-CPU share can come from locks, resource group queueing, network/client waits or intentional sleeps.",
    ],
    suggestion: "Check Locks, resource group queueing, wait events and the query text before blaming the plan.",
    links: [
      { label: "Open Locks", to: "/locks" },
      { label: "Open Queries", to: "/queries" },
    ],
  };
}

function motionFinding(source: QueryDiagnosisSource): DiagnosisFinding | null {
  const line = source.planText
    .split(/\r?\n/)
    .map((value) => value.trim())
    .find((value) => /Broadcast Motion/i.test(value));
  if (!line) return null;
  return {
    id: "diagnosis-broadcast-motion",
    category: "motion",
    severity: "info",
    title: "Broadcast Motion in plan",
    summary: "The plan contains a Broadcast Motion.",
    evidence: [line.length > 400 ? `${line.slice(0, 397)}…` : line],
    suggestion: "Check the build-side size, join order and row statistics; a large broadcast multiplies interconnect traffic.",
    links: [
      { label: "Open Recommendations", to: "/recommendations" },
      ...tableLink(source, source.planText),
    ],
  };
}

const MIN_ESTIMATE_RATIO = 10;
const MIN_ESTIMATE_ROWS = 1000;

// Only too low estimates count. A LIMIT above a node makes it return fewer rows
// than estimated, and that is not a mistake of the planner.
function rowEstimateFinding(nodes: PlanNode[]): DiagnosisFinding | null {
  const wrong = nodes
    .flatMap((node) => (node.actual ? [{ node, actual: node.actual.rows, ratio: node.actual.rows / Math.max(1, node.rows) }] : []))
    .filter((item) => item.actual >= MIN_ESTIMATE_ROWS && item.ratio >= MIN_ESTIMATE_RATIO)
    // The deepest one first: an error is carried up to the nodes above it.
    .sort((left, right) => right.node.depth - left.node.depth || right.ratio - left.ratio);
  if (wrong.length === 0) return null;
  return {
    id: "diagnosis-row-estimate",
    category: "estimate",
    severity: "warning",
    title: "More rows than the planner expected",
    summary: `${wrong.length} plan ${wrong.length === 1 ? "node" : "nodes"} returned at least ${MIN_ESTIMATE_RATIO} times the estimated rows.`,
    evidence: wrong.slice(0, 3).map(({ node, actual, ratio }) =>
      `${node.title}: ${actual.toLocaleString()} rows, estimated ${node.rows.toLocaleString()} (${Math.round(ratio).toLocaleString()}×).`),
    suggestion: "Run ANALYZE on the tables below the first node in this list; wrong estimates lead to a bad join order and too little memory.",
    links: [{ label: "Open Recommendations", to: "/recommendations" }],
  };
}

export function diagnoseQuery(
  source: QueryDiagnosisSource,
  replay: QueryRuntimeReplayResponse | null | undefined,
): DiagnosisReport {
  const expectedSegments = parseExpectedSegments(source.planText);
  const analyzed = source.analyzeText ? parsePlan(source.analyzeText) : null;
  const analyzedNodes = analyzed && "plan" in analyzed && analyzed.plan.analyzed ? analyzed.plan.nodes : [];
  const frame = latestFrame(replay);
  const observedSegments = frame
    ? Array.from(new Set(frame.cells.filter((cell) => cell.segindex >= 0).map((cell) => cell.segindex))).sort(
        (left, right) => left - right,
      )
    : [];
  const findings = [
    spillFinding(source, replay),
    segmentRowSkewFinding(source),
    replayCPUSkewFinding(source, replay, expectedSegments),
    waitFinding(source),
    lowCPUFinding(source),
    motionFinding(source),
    rowEstimateFinding(analyzedNodes),
  ].filter((finding): finding is DiagnosisFinding => finding !== null);
  const order: Record<DiagnosisSeverity, number> = { critical: 0, warning: 1, info: 2 };
  findings.sort((left, right) => order[left.severity] - order[right.severity]);
  const notEvaluated = analyzedNodes.length > 0 ? [] : ["Estimated and actual rows of each node: there is no EXPLAIN ANALYZE output."];
  return {
    findings,
    hotspots: replayHotspots(replay, source.planText),
    frameTime: frame?.time,
    expectedSegments,
    observedSegments,
    notEvaluated,
  };
}
