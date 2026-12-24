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

import { get, post, type RequestOptions } from "./http";

export type AuthRole = "self" | "basic" | "operator" | "admin";

export interface AuthUser {
  username: string;
  role: AuthRole;
  expiresAt?: string;
}

export interface AuthStatusResponse {
  enabled: boolean;
  authenticated: boolean;
  user?: AuthUser;
  /** False when only single sign-on is left. */
  databaseLogin: boolean;
  providers: AuthProviderInfo[];
}

export interface AuthProviderInfo {
  name: string;
  displayName: string;
}

export function getAuthMe(options: RequestOptions = {}) {
  return get<AuthStatusResponse>("/api/auth/me", options);
}

export function loginUser(username: string, password: string, options: RequestOptions = {}) {
  return post<AuthStatusResponse>("/api/auth/login", { username, password }, options);
}

export function logoutUser(options: RequestOptions = {}) {
  return post<{ ok: boolean }>("/api/auth/logout", {}, options);
}

export interface AuditLogEntry {
  id: string;
  time: string;
  user: string;
  role: string;
  action: string;
  target: string;
  outcome: string;
  status: number;
  clientIp: string;
}

export interface AuditLogResponse {
  entries: AuditLogEntry[];
}

export function getAuditLog(limit = 200, options: RequestOptions = {}) {
  return get<AuditLogResponse>(`/api/audit-log?limit=${limit}`, options);
}

export interface DatabaseRoleInfo {
  name: string;
  canLogin: boolean;
  superuser: boolean;
  createDb: boolean;
  createRole: boolean;
  inherit: boolean;
  validUntil?: string;
  effectiveRole: AuthRole;
  roleSource: string;
  memberOf: string[];
}

export interface RolesResponse {
  roles: DatabaseRoleInfo[];
  adminRoles: string[];
  operatorRoles: string[];
  defaultRole: string;
  basicRoles: string[] | null;
}

export function getRoles(options: RequestOptions = {}) {
  return get<RolesResponse>("/api/roles", options);
}
