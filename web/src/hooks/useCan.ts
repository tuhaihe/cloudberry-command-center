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


import type { AuthRole } from "../api/auth";
import { useAuth } from "../contexts/AuthContext";

/** What a role may do. Mirrors the backend role checks. */
export type Capability = "viewAll" | "cancel" | "operate" | "admin";

const ROLE_RANK: Record<AuthRole, number> = { self: 0, basic: 1, operator: 2, admin: 3 };
const REQUIRED_RANK: Record<Capability, number> = { viewAll: 1, cancel: 0, operate: 2, admin: 3 };

/** True when `role` grants `capability`. With auth disabled everything is allowed. */
export function roleCan(
  role: AuthRole | null | undefined,
  capability: Capability,
  authEnabled = true,
): boolean {
  if (!authEnabled) return true;
  if (!role) return false;
  return (ROLE_RANK[role] ?? -1) >= REQUIRED_RANK[capability];
}

/**
 * True when the signed-in user may perform `capability`:
 * "viewAll" (every page that is not about the user's own work) needs basic;
 * "cancel" is for every role, but see useCanCancelQueryOf;
 * "operate" (terminate, acknowledge, other actions) needs operator or
 * admin; "admin" (settings, audit log, users & roles) needs admin.
 */
export function useCan(capability: Capability): boolean {
  const { enabled, user } = useAuth();
  return roleCan(user?.role, capability, enabled);
}

/** Operators cancel any query; the other roles only the queries of their own user. */
export function canCancelQueryOf(
  owner: string | null | undefined,
  user: { username: string; role: AuthRole } | null | undefined,
  authEnabled = true,
): boolean {
  if (roleCan(user?.role, "operate", authEnabled)) return true;
  return roleCan(user?.role, "cancel", authEnabled) && Boolean(owner) && owner === user?.username;
}

/** Returns a check whether the signed-in user may cancel a query of `owner`. */
export function useCanCancelQueryOf(): (owner: string | null | undefined) => boolean {
  const { enabled, user } = useAuth();
  return (owner) => canCancelQueryOf(owner, user, enabled);
}
