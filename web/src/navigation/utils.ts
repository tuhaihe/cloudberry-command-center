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

import { navigationConfig } from "./config";
import type { NavigationGroup, NavigationItem } from "./types";

// Detail pages do not share their list route's prefix (e.g. /query/:ssid/:ccnt
// belongs to /queries). Keep the detail-root to navigation-key mapping here.
const DETAIL_ROUTE_KEYS: Record<string, string> = {
  query: "queries",
  session: "sessions",
  // Per-process details are opened from a host's running queries.
  procfs: "hosts",
};

// The only pages for a user who may see nothing but their own work.
const OWN_WORK_KEYS = new Set(["queries", "sessions"]);

/**
 * Get the navigation groups for the user's rights, without empty groups
 */
export function getVisibleGroups(rights: { viewAll: boolean; admin: boolean }): NavigationGroup[] {
  return navigationConfig.groups
    .filter((group) => group.key !== "admin" || rights.admin)
    .map((group) => ({
      ...group,
      items: group.items.filter((item) => rights.viewAll || OWN_WORK_KEYS.has(item.key)),
    }))
    .filter((group) => group.items.length > 0);
}

/**
 * Get all navigation items in a flat list
 */
export function getAllNavigationItems(): NavigationItem[] {
  return navigationConfig.groups.flatMap((group) => group.items);
}

/**
 * Find a navigation item by its path
 */
export function findNavItemByPath(path: string): NavigationItem | undefined {
  return getAllNavigationItems().find((item) => item.path === path);
}

/**
 * Find a navigation item by its key
 */
export function findNavItemByKey(key: string): NavigationItem | undefined {
  return getAllNavigationItems().find((item) => item.key === key);
}

/**
 * Find the active navigation item based on current pathname
 */
export function getActiveNavItem(pathname: string): NavigationItem | undefined {
  const path = (pathname.split(/[?#]/)[0] ?? "").replace(/\/+$/, "") || "/";

  // Exact match first
  const exactMatch = findNavItemByPath(path);
  if (exactMatch) return exactMatch;

  // A detail route such as /query/123/456 or /session/789 belongs to its
  // list navigation item even though the path prefixes differ.
  const detailKey = DETAIL_ROUTE_KEYS[path.split("/")[1] ?? ""];
  if (detailKey) {
    const detailItem = findNavItemByKey(detailKey);
    if (detailItem) return detailItem;
  }

  // Prefix match for nested routes on the same path segment boundary.
  const allItems = getAllNavigationItems();
  for (const item of allItems) {
    if (item.path !== "/" && (path === item.path || path.startsWith(`${item.path}/`))) {
      return item;
    }
  }

  // Default to dashboard
  return findNavItemByPath("/");
}

/**
 * Get the group containing a navigation item
 */
export function getNavGroupForItem(itemKey: string) {
  for (const group of navigationConfig.groups) {
    if (group.items.some((item) => item.key === itemKey)) {
      return group;
    }
  }
  return null;
}

/**
 * Convert navigation items to Ant Design Menu format
 */
export function convertToAntMenuItems() {
  return navigationConfig.groups.map((group) => ({
    type: "group" as const,
    label: group.label,
    children: group.items.map((item) => ({
      key: item.key,
      icon: item.icon,
      label: item.label,
      disabled: item.planned === true,
      title: item.planned
        ? `${item.label} - planned, not implemented yet`
        : undefined,
      path: item.path,
    })),
  }));
}
