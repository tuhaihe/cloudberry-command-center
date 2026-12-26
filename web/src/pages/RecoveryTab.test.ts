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
import type { RecoverySegment, RecoveryState } from "../api/client";
import { copySize, failedHosts } from "./RecoveryModals";
import { segmentVerdict, standbyHealth } from "./RecoveryTab";

const segment = (changes: Partial<RecoverySegment>): RecoverySegment => ({
  dbid: 2, content: 0, role: "m", preferredRole: "m", status: "u", mode: "s", host: "sdw1", address: "sdw1", port: 7000, dataDir: "/data/m0", ...changes,
});

const state = (changes: Partial<RecoveryState>): RecoveryState => ({
  mirrored: true, segments: 4, down: [], notInSync: [], switched: [], coordinator: null, standby: null, standbyStream: null, ...changes,
});

describe("segmentVerdict", () => {
  it("offers the next step only", () => {
    const down = [segment({ status: "d" })];
    const switched = [segment({ role: "p" })];
    expect(segmentVerdict(state({ down, switched, notInSync: down })).action).toBe("recover");
    expect(segmentVerdict(state({ switched, notInSync: [segment({ mode: "n" })] })).action).toBeUndefined();
    expect(segmentVerdict(state({ switched })).action).toBe("rebalance");
    expect(segmentVerdict(state({})).type).toBe("success");
  });

  it("does not call a cluster without mirrors healthy", () => {
    expect(segmentVerdict(state({ mirrored: false })).title).toBe("This cluster has no mirrors");
  });
});

describe("standbyHealth", () => {
  it("needs a stream", () => {
    const standby = segment({ content: -1 });
    expect(standbyHealth(state({}))).toBe("none");
    expect(standbyHealth(state({ standby }))).toBe("stopped");
    expect(standbyHealth(state({ standby, standbyStream: { state: "catchup", syncState: "async", lagBytes: 5 } }))).toBe("catching-up");
    expect(standbyHealth(state({ standby, standbyStream: { state: "streaming", syncState: "sync", lagBytes: 0 } }))).toBe("receiving");
  });
});

describe("the recovery form", () => {
  it("names each failed host once", () => {
    expect(failedHosts([segment({ host: "sdw2" }), segment({ host: "sdw1" }), segment({ host: "sdw2" })])).toEqual(["sdw1", "sdw2"]);
  });

  it("does not promise a size that nobody knows", () => {
    expect(copySize(null, "full")).toBe("Not known");
    expect(copySize(1024, "incremental")).toMatch(/^Up to /);
    expect(copySize(1024, "full")).toMatch(/^About /);
  });
});
