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
import type { OperationPreview } from "../api/client";
import { appendLog, operationSeconds } from "./OperationPanel";
import { ApiError } from "../api/http";
import { startBlocker, startIsUnknown } from "./StartOperationModal";

const preview: OperationPreview = {
  changes: [], commands: [], files: null, warnings: [], blockers: null, confirm: "", hash: "h",
};
const on = { enabled: true, available: true, reason: "" };

describe("startBlocker", () => {
  it("allows a start only with a preview that has no blockers", () => {
    expect(startBlocker(preview, on, "")).toBe("");
    expect(startBlocker(null, on, "")).not.toBe("");
    expect(startBlocker({ ...preview, blockers: ["No mirrors."] }, on, "")).toBe("No mirrors.");
  });
  it("needs the feature to be on and available", () => {
    expect(startBlocker(preview, null, "")).not.toBe("");
    expect(startBlocker(preview, { ...on, enabled: false }, "")).toContain("off");
    expect(startBlocker(preview, { ...on, available: false, reason: "a standby" }, "")).toBe("a standby");
  });
  it("needs the typed name", () => {
    expect(startBlocker({ ...preview, confirm: "sdw1" }, on, "sdw")).not.toBe("");
    expect(startBlocker({ ...preview, confirm: "sdw1" }, on, " sdw1 ")).toBe("");
  });
});

describe("startIsUnknown", () => {
  it("tells a refusal from a lost answer", () => {
    expect(startIsUnknown(new ApiError(409, "busy"))).toBe(false);
    expect(startIsUnknown(new ApiError(504, "timeout"))).toBe(true);
    expect(startIsUnknown(new TypeError("Failed to fetch"))).toBe(true);
  });
});

describe("OperationPanel helpers", () => {
  it("measures a finished and a running operation", () => {
    const started = "2026-01-01T00:00:00Z";
    expect(operationSeconds({ started, finished: "2026-01-01T00:01:30Z" })).toBe(90);
    expect(operationSeconds({ started, finished: null }, Date.parse("2026-01-01T00:00:05Z"))).toBe(5);
  });
  it("drops the oldest whole lines of a long log", () => {
    expect(appendLog("a\n", "b\n")).toBe("a\nb\n");
    expect(appendLog("aaaa\nbbbb\n", "cc\n", 9)).toBe("bbbb\ncc\n");
  });
});
