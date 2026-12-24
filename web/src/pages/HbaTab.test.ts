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
import type { HbaRule } from "../api/client";
import { describeMatch } from "./HbaMatchForm";
import { copyCommands, filterRules } from "./HbaTab";

const rule = (changes: Partial<HbaRule>): HbaRule => ({
  line: 3, type: "host", databases: ["sales"], users: ["bob", "+staff"], address: "10.0.0.0/8", method: "md5", ...changes,
});

describe("describeMatch", () => {
  it("tells the outcomes apart", () => {
    const titles = [null, rule({ method: "reject" }), rule({ method: "trust" }), rule({})]
      .map((found) => describeMatch({ rule: found, knownUser: true }).title);
    expect(titles).toEqual(["Refused: no rule matches", "Refused by line 3", "Allowed without a password by line 3", "Line 3 asks for md5"]);
  });

  it("says when the user does not exist", () => {
    expect(describeMatch({ rule: rule({}), knownUser: false }).detail).toContain("does not exist");
    expect(describeMatch({ rule: rule({}), knownUser: true }).detail).toBe("host sales bob,+staff 10.0.0.0/8 md5.");
  });
});

describe("filterRules", () => {
  it("needs every word, in any column", () => {
    const rules = [rule({}), rule({ line: 4, comment: "Reporting tool" })];
    expect(filterRules(rules, "BOB report").map((item) => item.line)).toEqual([4]);
    expect(filterRules(rules, " ")).toHaveLength(2);
  });
});

describe("copyCommands", () => {
  it("copies from the coordinator to the standby", () => {
    const standby = { configured: true, sameRules: false, host: "smdw", path: "/standby/pg_hba.conf", dataDir: "/standby" };
    expect(copyCommands("/coordinator/pg_hba.conf", standby)).toEqual([
      "scp /coordinator/pg_hba.conf smdw:/standby/pg_hba.conf",
      'ssh smdw "$GPHOME/bin/pg_ctl reload -D /standby"',
    ]);
  });
});
