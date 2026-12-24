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

const ERROR_PARAM = "sso_error";

const ERROR_TEXTS = new Map([
  ["cancelled", "Sign-in was cancelled."],
  ["expired", "This sign-in is no longer valid. Start it again."],
  ["denied", "Your account has no access to Command Center. Ask an administrator for access."],
  ["unavailable", "Single sign-on is not available right now. Try again in a few minutes."],
]);

/** The text for an error code of the server, never the code itself. */
export function ssoErrorText(code: string): string {
  return (
    ERROR_TEXTS.get(code) ??
    "Single sign-on failed. Try again, or ask an administrator to check the server log."
  );
}

/** Split the error code off the query string that the server redirected to. */
export function splitSsoError(search: string): { code: string | null; search: string } {
  const params = new URLSearchParams(search);
  const code = params.get(ERROR_PARAM);
  if (code === null) return { code, search };
  params.delete(ERROR_PARAM);
  const rest = params.toString();
  return { code, search: rest ? `?${rest}` : "" };
}

/** Address that starts a login and comes back to `page`. */
export function ssoLoginUrl(provider: string, page: string): string {
  return `/api/auth/oidc/login?${new URLSearchParams({ provider, return: page }).toString()}`;
}
