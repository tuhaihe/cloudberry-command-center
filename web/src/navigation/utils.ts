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
import { NavigationItem } from "./types";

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
  // Exact match first
  const exactMatch = findNavItemByPath(pathname);
  if (exactMatch) return exactMatch;

  // Partial match for detail pages (e.g., /query/123 -> queries)
  const allItems = getAllNavigationItems();
  for (const item of allItems) {
    if (pathname.startsWith(item.path) && item.path !== "/") {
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
      path: item.path,
    })),
  }));
}
