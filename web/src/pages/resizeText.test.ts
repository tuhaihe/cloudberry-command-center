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
import type { ExpandRequest, ResizePhase, ResizeState } from "../api/client";
import { expandProblem, parseHosts, phaseNotice } from "./resizeText";

const request: ExpandRequest = { newHosts: [], perNewHost: 0, perHost: 0, mirroring: "group", primaryDirs: [], mirrorDirs: [] };
const state: ResizeState = {
  utility: "gpexpand", phase: "none", problem: "", progress: null, primaries: 4, mirrored: true, hosts: ["sdw1"],
  primaryDirs: [], mirrorDirs: [], canShrink: true, busy: "",
};

describe("expandProblem", () => {
  it("needs new hosts or more segments per host", () => {
    expect(expandProblem(request)).not.toBe("");
    expect(expandProblem({ ...request, perHost: 1 })).toBe("");
    expect(expandProblem({ ...request, newHosts: ["sdw3"] })).toContain("each new host");
    expect(expandProblem({ ...request, newHosts: ["sdw3"], perNewHost: 2 })).toBe("");
    expect(expandProblem({ ...request, newHosts: ["sdw3", "SDW3"], perNewHost: 2 })).toContain("twice");
  });
  it("reads hosts with any separator", () => {
    expect(parseHosts(" sdw3, sdw4\nsdw5;\n")).toEqual(["sdw3", "sdw4", "sdw5"]);
  });
});

describe("phaseNotice", () => {
  it("has a text for each phase but none", () => {
    expect(phaseNotice(state)).toBeNull();
    const phases: ResizePhase[] = ["setup-failed", "setup-half", "ready", "started", "stopped", "complete"];
    for (const utility of ["gpexpand", "gpshrink"] as const) {
      for (const phase of phases) expect(phaseNotice({ ...state, utility, phase })?.text).toBeTruthy();
    }
    expect(phaseNotice({ ...state, phase: "unknown", problem: "Broken." })?.text).toBe("Broken.");
  });
  it("counts the tables that are left", () => {
    const progress = { tables: 5, tablesDone: 2, bytes: 0, bytesDone: 0, running: 0, remainingSeconds: null };
    expect(phaseNotice({ ...state, phase: "stopped", progress })?.text).toContain("3 tables");
    expect(phaseNotice({ ...state, phase: "stopped" })?.text).not.toContain("null");
  });
});
