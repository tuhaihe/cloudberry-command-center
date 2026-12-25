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
import { copyName, formatRuleValue } from "./AlertRulesTab";

describe("copyName", () => {
  it("finds a free name", () => {
    expect(copyName("Hot", ["Hot"])).toBe("Hot (copy)");
    expect(copyName("Hot", ["Hot", "hot (COPY)"])).toBe("Hot (copy 2)");
  });
  it("stays within 80 characters", () => {
    expect(copyName("x".repeat(80), [])).toHaveLength(80);
  });
});

describe("formatRuleValue", () => {
  it("adds the unit", () => {
    expect(formatRuleValue(42.13, "percent")).toBe("42.1%");
    expect(formatRuleValue(90, "seconds")).toBe("1m 30s");
    expect(formatRuleValue(1024 ** 3, "bytes")).toBe("1.00 GB");
    expect(formatRuleValue(1500, "records")).toBe("1,500 records");
  });
});
