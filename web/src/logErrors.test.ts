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
import type { LogErrorHost, LogErrorsResponse } from "./api/errors";
import { changeUrl, logErrorProblems, logErrorsQueryFromUrl } from "./logErrors";

const source = {
  segindex: 0,
  dbid: 2,
  dataDir: "/data/gpseg0",
  logFile: "/data/gpseg0/log/gpdb-1.csv",
  backlogBytes: 0,
  skippedBytes: 0,
  malformedRecords: 0,
};
const host: LogErrorHost = { host: "sdw1", state: "ok", droppedGroups: 0, sources: [source] };

function response(hosts: LogErrorHost[], extra: Partial<LogErrorsResponse> = {}): LogErrorsResponse {
  const longRange = { available: false, memorySeconds: 86400 };
  return { generatedAt: "", enabled: true, source: "memory", longRange, counts: {}, totalGroups: 0, groups: [], droppedGroups: 0, hosts, ...extra };
}

describe("logErrorProblems", () => {
  it("is empty when every log is read", () => {
    expect(logErrorProblems(response([host]))).toEqual([]);
  });

  it("names the segment whose log cannot be read", () => {
    const denied = { ...source, error: "permission denied" };
    expect(logErrorProblems(response([{ ...host, state: "problem", sources: [denied] }]))).toEqual([
      "sdw1: segment 0 (/data/gpseg0): permission denied",
    ]);
  });

  it("reports hosts without data", () => {
    const problems = logErrorProblems(
      response([
        { host: "sdw1", state: "disabled", droppedGroups: 0, sources: [] },
        { host: "sdw2", state: "unsupported", message: "upgrade it", droppedGroups: 0, sources: [] },
      ]),
    );
    expect(problems).toEqual([
      "sdw1: collection is disabled in the configuration of this agent",
      "sdw2: upgrade it",
    ]);
    expect(logErrorProblems(response([]))).toHaveLength(1);
  });

  it("reports a state without its reason", () => {
    expect(logErrorProblems(response([{ host: "sdw1", state: "unreachable", droppedGroups: 0, sources: [] }]))).toEqual([
      "sdw1: errors of this host can be missing; ask an administrator",
    ]);
  });

  it("reports skipped and late data", () => {
    const late = { ...source, segindex: -1, skippedBytes: 1024, backlogBytes: 2048 };
    const problems = logErrorProblems(response([{ ...host, sources: [late] }]));
    expect(problems).toHaveLength(2);
    expect(problems[0]).toContain("coordinator (/data/gpseg0): 1.00 KB");
  });
});

describe("the filters in the URL", () => {
  it("are read, with defaults for the page", () => {
    expect(logErrorsQueryFromUrl(new URLSearchParams("host=sdw1&segment=-1&page=3&timeRange=1h"))).toMatchObject({
      host: "sdw1",
      segment: "-1",
      page: 3,
      page_size: 20,
    });
    expect(logErrorsQueryFromUrl(new URLSearchParams("page=-1.5&pageSize=500"))).toMatchObject({ page: 1, page_size: 200 });
  });

  it("keep the time range and go back to page 1", () => {
    const old = new URLSearchParams("timeRange=1h&host=sdw1&page=3");
    expect(changeUrl(old, { severity: "FATAL", host: undefined }).toString()).toBe("timeRange=1h&severity=FATAL");
    expect(changeUrl(old, { page: "4" }).get("page")).toBe("4");
  });
});
