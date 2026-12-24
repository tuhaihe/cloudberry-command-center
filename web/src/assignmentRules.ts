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

import type { AssignmentCheck, AssignmentRule } from "./api/workload";

/** The conditions of a rule in words. */
export function describeConditions(rule: Pick<AssignmentRule, "role" | "database" | "application" | "tags">): string {
  const parts = [
    rule.role && `role ${rule.role}`,
    rule.database && `database ${rule.database}`,
    rule.application && `application ${rule.application}`,
    ...splitTags(rule.tags).map((tag) => `tag ${tag}`),
  ].filter(Boolean);
  return parts.length ? parts.join(" and ") : "every session, except superusers";
}

export function splitTags(tags: string): string[] {
  return tags.split(";").map((tag) => tag.trim()).filter(Boolean);
}

/** A problem with the tags that a user typed, or undefined. */
export function tagsProblem(tags: string): string | undefined {
  const wrong = splitTags(tags).find((tag) => !/^[^=]+=.+$/.test(tag));
  return wrong && `"${wrong}" is not name=value`;
}

/** Replaces the rule `name`, or adds the new one at the end. */
export function withRule(rules: AssignmentRule[], name: string | null, rule: AssignmentRule): AssignmentRule[] {
  return rules.some((item) => item.name === name)
    ? rules.map((item) => (item.name === name ? rule : item))
    : [...rules, rule];
}

export function sameRule(a: AssignmentRule, b: AssignmentRule | undefined): boolean {
  return b !== undefined && (Object.keys(a) as (keyof AssignmentRule)[]).every((key) => a[key] === b[key]);
}

/** Moves the rule at `index` one place up (-1) or down (1). */
export function moveRule(rules: AssignmentRule[], index: number, step: -1 | 1): AssignmentRule[] {
  const target = index + step;
  if (target < 0 || target >= rules.length) return rules;
  const moved = [...rules];
  moved.splice(target, 0, ...moved.splice(index, 1));
  return moved;
}

export function describeCheck(check: AssignmentCheck): string {
  if (!check.rule) return "No rule matches. This is the normal group of the role.";
  if (check.fallback) {
    return `Rule "${check.rule}" matches, but its resource group cannot be used. This is the normal group of the role.`;
  }
  return `Chosen by rule "${check.rule}". The normal group of the role is ${check.roleGroup}.`;
}
