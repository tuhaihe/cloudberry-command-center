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

import type { ProbeHistoryResponse, ProbeInput, ProbeResult, ProbeView } from "./api/probes";

export type ProbeState = "ok" | "failed" | "skipped" | "waiting" | "off" | "blocked";

/** What to show for a probe. customSql is false when own probes do not run. */
export function probeState(probe: ProbeView, customSql: boolean): ProbeState {
  if (probe.source === "ui" && !customSql) return "blocked";
  if (!probe.enabled) return "off";
  return probe.recent[probe.recent.length - 1]?.status ?? "waiting";
}

/** Milliseconds as "4.2 ms" or "1.35 s"; unknown is "—". */
export function formatElapsed(ms: number | null | undefined): string {
  if (ms === null || ms === undefined || !Number.isFinite(ms)) return "—";
  if (ms >= 1000) return `${Number((ms / 1000).toFixed(2))} s`;
  return `${Number(ms.toFixed(ms < 10 ? 2 : 0))} ms`;
}

export function runSummary(results: Array<Pick<ProbeResult, "status">>): string {
  const failed = results.filter((result) => result.status === "failed").length;
  const skipped = results.filter((result) => result.status === "skipped").length;
  const parts = [`${failed} failed`, ...(skipped > 0 ? [`${skipped} not run`] : [])];
  return `${parts.join(", ")} of ${results.length} ${results.length === 1 ? "run" : "runs"}`;
}

export function historySummary(history: ProbeHistoryResponse): { runs: number; failed: number; skipped: number; maxMs: number | null } {
  const sum = { runs: 0, failed: 0, skipped: 0, maxMs: null as number | null };
  for (const point of history.points) {
    sum.runs += point.runs;
    sum.failed += point.failed;
    sum.skipped += point.skipped;
    if (point.maxMs !== null) sum.maxMs = Math.max(sum.maxMs ?? 0, point.maxMs);
  }
  return sum;
}

export const NEW_PROBE: ProbeInput = {
  name: "",
  database: "",
  sql: "",
  intervalSeconds: 60,
  timeoutSeconds: 10,
  slowSeconds: 0,
  enabled: true,
};

export function probeInput(probe: ProbeView): ProbeInput {
  const { id, name, database, sql, intervalSeconds, timeoutSeconds, slowSeconds, enabled } = probe;
  return { id, name, database, sql, intervalSeconds, timeoutSeconds, slowSeconds, enabled };
}
