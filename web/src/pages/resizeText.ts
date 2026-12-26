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


import type { ExpandRequest, ResizeState } from "../api/client";

/** Host names from a text field: one per line, or with commas or spaces between. */
export function parseHosts(text: string): string[] {
  return text.split(/[\s,;]+/).filter(Boolean);
}

/** Says what is missing in the form, or "" when the check can start. */
export function expandProblem(request: ExpandRequest): string {
  const hosts = request.newHosts.map((host) => host.toLowerCase());
  if (new Set(hosts).size < hosts.length) return "A host is in the list twice.";
  if (hosts.length > 0 && request.perNewHost < 1) return "Enter the number of primaries for each new host.";
  if (hosts.length === 0 && request.perHost < 1) return "Enter new hosts, or a number of primaries to add on the present ones.";
  return "";
}

export interface PhaseNotice {
  type: "info" | "warning" | "error" | "success";
  title: string;
  text: string;
}

/** Tells in words how far an expansion or a shrink got. */
export function phaseNotice(state: ResizeState): PhaseNotice | null {
  const shrink = state.utility === "gpshrink";
  const left = state.progress ? state.progress.tables - state.progress.tablesDone : null;
  const tables = left === null ? "The tables" : left === 1 ? "1 table" : `${left.toLocaleString()} tables`;
  switch (state.phase) {
    case "none":
    case "setup":
      return null;
    case "setup-failed":
      return shrink
        ? { type: "error", title: "The setup of the shrink did not finish", text: "No table was moved. Remove its records, then start again." }
        : { type: "error", title: "The new segments were not added", text: "The cluster runs with its old segments. Roll back before you try again." };
    case "setup-half":
      return {
        type: "error", title: "The setup of the new segments is not complete",
        text: "The new segments are part of the cluster already, so a rollback is not possible any more. Go on with the setup.",
      };
    case "ready":
    case "started":
    case "stopped":
      return shrink
        ? { type: "warning", title: "The shrink is not finished", text: `${tables} still have to move off the segments that go. All segments are still there. You can use all tables meanwhile.` }
        : { type: "warning", title: "Tables have to move to the new segments", text: `${tables} are not on all segments yet. You can use them meanwhile, but some joins are slower.` };
    case "complete":
      return shrink
        ? { type: "success", title: "The shrink is complete", text: "Go through the checks below, then remove its records." }
        : { type: "success", title: "The expansion is complete", text: "All tables are on all segments. Go through the checks below, then finish the expansion." };
    default:
      return { type: "error", title: "Nobody knows how far the utility got", text: state.problem };
  }
}
