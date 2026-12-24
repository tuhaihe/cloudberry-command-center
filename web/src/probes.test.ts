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
import type { ProbeView } from "./api/probes";
import { formatElapsed, historySummary, NEW_PROBE, probeInput, probeState, runSummary } from "./probes";

const probe: ProbeView = {
  ...NEW_PROBE, id: "probe-1", source: "ui", name: "Orders", updatedBy: "ann",
  recent: [{ time: "", status: "ok", elapsedMs: 3 }, { time: "", status: "failed", elapsedMs: null, error: "x" }],
};

describe("probes", () => {
  it("show the state of the last run, unless the probe does not run", () => {
    expect(probeState(probe, true)).toBe("failed");
    expect(probeState(probe, false)).toBe("blocked");
    expect(probeState({ ...probe, enabled: false }, true)).toBe("off");
    expect(probeState({ ...probe, recent: [] }, true)).toBe("waiting");
    expect(probeState({ ...probe, source: "built-in" }, false)).toBe("failed");
  });

  it("never show an unknown time as 0", () => {
    expect(formatElapsed(null)).toBe("—");
    expect(formatElapsed(0.123)).toBe("0.12 ms");
    expect(formatElapsed(42.4)).toBe("42 ms");
    expect(formatElapsed(1350)).toBe("1.35 s");
    expect(historySummary({ source: "memory", stepSeconds: 0, failures: [], points: [
      { time: "", averageMs: null, maxMs: null, runs: 2, failed: 1, skipped: 1 },
    ] })).toEqual({ runs: 2, failed: 1, skipped: 1, maxMs: null });
  });

  it("count the runs", () => {
    expect(runSummary(probe.recent)).toBe("1 failed of 2 runs");
    expect(runSummary([{ status: "skipped" }])).toBe("0 failed, 1 not run of 1 run");
  });

  it("send only what the server accepts", () => {
    expect(Object.keys(probeInput(probe)).sort()).toEqual(Object.keys({ ...NEW_PROBE, id: "" }).sort());
  });
});
