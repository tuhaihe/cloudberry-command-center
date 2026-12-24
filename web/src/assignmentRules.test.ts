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
import type { AssignmentRule } from "./api/workload";
import { describeCheck, describeConditions, moveRule, sameRule, tagsProblem, withRule } from "./assignmentRules";

const rule = (name: string, values: Partial<AssignmentRule> = {}): AssignmentRule => ({
  name, group: "batch", role: "", database: "", application: "", tags: "", enabled: true, ...values,
});
const names = (rules: AssignmentRule[]) => rules.map((item) => item.name).join();

describe("assignment rules", () => {
  it("describes the conditions", () => {
    expect(describeConditions(rule("a", { role: "etl", tags: "app=x; run=y;" }))).toBe("role etl and tag app=x and tag run=y");
    expect(describeConditions(rule("a"))).toBe("every session, except superusers");
  });

  it("finds tags that are not name=value", () => {
    expect(tagsProblem("app=etl; run=a=b;")).toBeUndefined();
    expect(tagsProblem("app=etl; nightly")).toBe('"nightly" is not name=value');
    expect(tagsProblem("app=")).toBeDefined();
  });

  it("changes, adds and moves rules without touching the others", () => {
    const rules = [rule("a"), rule("b"), rule("c")];
    expect(names(withRule(rules, "b", rule("x")))).toBe("a,x,c");
    expect(names(withRule(rules, null, rule("x")))).toBe("a,b,c,x");
    expect(names(moveRule(rules, 2, -1))).toBe("a,c,b");
    expect(moveRule(rules, 0, -1)).toBe(rules);
    expect(names(rules)).toBe("a,b,c");
  });

  it("notices a rule that someone else changed or deleted", () => {
    expect(sameRule(rule("a"), rule("a"))).toBe(true);
    expect(sameRule(rule("a"), rule("a", { group: "other" }))).toBe(false);
    expect(sameRule(rule("a"), undefined)).toBe(false);
  });

  it("explains the result of a check", () => {
    const check = { rule: "etl", group: "batch", roleGroup: "default_group", fallback: false };
    expect(describeCheck(check)).toContain('Chosen by rule "etl"');
    expect(describeCheck({ ...check, fallback: true })).toContain("cannot be used");
    expect(describeCheck({ ...check, rule: "" })).toContain("No rule matches");
  });
});
