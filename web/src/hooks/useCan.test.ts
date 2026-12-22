// Licensed to the Apache Software Foundation (ASF) under one or more
// contributor license agreements. See the NOTICE file distributed
// with this work for additional information regarding copyright
// ownership. The ASF licenses this file to You under the Apache
// License, Version 2.0 (the "License"); you may not use this file
// except in compliance with the License. You may obtain a copy of the
// License at
//
//    http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
// implied. See the License for the specific language governing
// permissions and limitations under the License.


import { describe, expect, it } from "vitest";
import { roleCan } from "./useCan";

describe("roleCan", () => {
  it("lets operators and admins operate", () => {
    expect(roleCan("basic", "operate")).toBe(false);
    expect(roleCan("operator", "operate")).toBe(true);
    expect(roleCan("admin", "operate")).toBe(true);
  });

  it("keeps admin pages for admins", () => {
    expect(roleCan("basic", "admin")).toBe(false);
    expect(roleCan("operator", "admin")).toBe(false);
    expect(roleCan("admin", "admin")).toBe(true);
  });

  it("limits self to its own work", () => {
    expect(roleCan("self", "viewAll")).toBe(false);
    expect(roleCan("self", "cancel")).toBe(true);
    expect(roleCan("self", "operate")).toBe(false);
    expect(roleCan("self", "admin")).toBe(false);
    expect(roleCan("basic", "viewAll")).toBe(true);
    expect(roleCan("basic", "cancel")).toBe(false);
    expect(roleCan("operator", "cancel")).toBe(true);
  });

  it("denies a missing role and allows everything when auth is off", () => {
    expect(roleCan(null, "operate")).toBe(false);
    expect(roleCan(null, "admin", false)).toBe(true);
  });
});
