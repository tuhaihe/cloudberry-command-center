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
import { splitSsoError, ssoErrorText, ssoLoginUrl } from "./sso";

describe("single sign-on", () => {
  it("takes the error out of the query and keeps the filters", () => {
    expect(splitSsoError("?user=bob&sso_error=denied")).toEqual({ code: "denied", search: "?user=bob" });
    expect(splitSsoError("?sso_error=expired")).toEqual({ code: "expired", search: "" });
    expect(splitSsoError("?user=bob")).toEqual({ code: null, search: "?user=bob" });
  });

  it("never shows a code from the address as text", () => {
    expect(ssoErrorText("denied")).toContain("no access");
    for (const code of ["", "call 555-0100", "toString"]) {
      expect(ssoErrorText(code)).toMatch(/^Single sign-on failed/);
    }
  });

  it("keeps the page of the user in the login address", () => {
    const url = new URL(ssoLoginUrl("corp", "/queries?user=a&b=1"), "http://localhost");
    expect(url.pathname).toBe("/api/auth/oidc/login");
    expect(url.searchParams.get("provider")).toBe("corp");
    expect(url.searchParams.get("return")).toBe("/queries?user=a&b=1");
  });
});
