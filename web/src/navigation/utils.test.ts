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
import {
  convertToAntMenuItems,
  findNavItemByKey,
  findNavItemByPath,
  getActiveNavItem,
  getAllNavigationItems,
  getVisibleGroups,
  getNavGroupForItem,
} from "./utils";

describe("navigation config", () => {
  it("lists every implemented page as available", () => {
    const items = getAllNavigationItems();
    const keys = items.map((item) => item.key);
    for (const key of [
      "dashboard",
      "topology",
      "queries",
      "sessions",
      "locks",
      "hosts",
      "errors",
      "alerts",
      "storage",
      "databases",
      "sql-editor",
      "resource-groups",
      "workload-rules",
      "recommendations",
      "config-advisor",
      "cluster",
      "maintenance",
      "configuration",
      "backups",
      "pxf",
      "components",
      "users",
      "audit-log",
      "settings",
    ]) {
      expect(keys).toContain(key);
      expect(findNavItemByKey(key)?.planned).toBeFalsy();
    }
  });

  it("uses unique keys and paths", () => {
    const items = getAllNavigationItems();
    expect(new Set(items.map((item) => item.key)).size).toBe(items.length);
    expect(new Set(items.map((item) => item.path)).size).toBe(items.length);
  });

  it("builds one antd menu group per navigation group", () => {
    const menu = convertToAntMenuItems();
    expect(menu.length).toBeGreaterThan(0);
    expect(menu.every((group) => group.type === "group" && group.children.length > 0)).toBe(true);
  });
});

describe("findNavItemByPath / findNavItemByKey", () => {
  it("finds items by path", () => {
    expect(findNavItemByPath("/")?.key).toBe("dashboard");
    expect(findNavItemByPath("/queries")?.key).toBe("queries");
    expect(findNavItemByPath("/nonexistent")).toBeUndefined();
  });

  it("finds items by key", () => {
    expect(findNavItemByKey("sessions")?.path).toBe("/sessions");
    expect(findNavItemByKey("nonexistent")).toBeUndefined();
  });
});

describe("getActiveNavItem", () => {
  it("matches exact paths and ignores trailing slashes and query strings", () => {
    expect(getActiveNavItem("/")?.key).toBe("dashboard");
    expect(getActiveNavItem("/queries")?.key).toBe("queries");
    expect(getActiveNavItem("/queries/")?.key).toBe("queries");
    expect(getActiveNavItem("/queries?tab=history")?.key).toBe("queries");
  });

  it("maps detail pages to their list item", () => {
    expect(getActiveNavItem("/query/123/456")?.key).toBe("queries");
    expect(getActiveNavItem("/session/789")?.key).toBe("sessions");
    expect(getActiveNavItem("/procfs/pid-proc-info")?.key).toBe("hosts");
  });

  it("only prefix-matches on a path segment boundary", () => {
    expect(getActiveNavItem("/queries-extra")?.key).toBe("dashboard");
  });

  it("falls back to the dashboard for unknown paths", () => {
    expect(getActiveNavItem("/unknown")?.key).toBe("dashboard");
  });
});

describe("getNavGroupForItem", () => {
  it("returns the group that holds an item", () => {
    expect(getNavGroupForItem("queries")?.key).toBe("monitoring");
    expect(getNavGroupForItem("dashboard")?.key).toBe("overview");
    expect(getNavGroupForItem("settings")?.key).toBe("admin");
    expect(getNavGroupForItem("nonexistent")).toBeNull();
  });
});

describe("getVisibleGroups", () => {
  const keys = (rights: { viewAll: boolean; admin: boolean }) =>
    getVisibleGroups(rights).flatMap((group) => group.items.map((item) => item.key));

  it("shows only own work to a user who may not view everything", () => {
    expect(keys({ viewAll: false, admin: false })).toEqual(["queries", "sessions"]);
    expect(getVisibleGroups({ viewAll: false, admin: false })).toHaveLength(1);
  });

  it("keeps the admin group for admins", () => {
    expect(keys({ viewAll: true, admin: true })).toHaveLength(getAllNavigationItems().length);
    expect(keys({ viewAll: true, admin: false })).not.toContain("audit-log");
    expect(keys({ viewAll: true, admin: false })).toContain("dashboard");
  });
});
