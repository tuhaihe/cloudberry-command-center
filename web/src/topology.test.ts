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
import type { SegmentInfo } from "./api/client";
import {
  buildTopology,
  fitView,
  layoutTopology,
  matchNodes,
  MAX_SCALE,
  MAX_SLOTS,
  nodeSize,
  segmentHostProblems,
  visibleSlots,
  zoomAt,
} from "./topology";

function segment(content: number, role: "p" | "m", hostname: string, change: Partial<SegmentInfo> = {}): SegmentInfo {
  return {
    dbid: content * 2 + (role === "p" ? 2 : 3),
    content,
    role,
    preferredRole: role,
    mode: content < 0 && role === "p" ? "n" : "s",
    status: "u",
    port: 6000 + content,
    hostname,
    address: hostname,
    datadir: "/data",
    ...change,
  };
}

/** Each host has one primary and the mirror of the host before it. */
function cluster(hosts: number, change: (s: SegmentInfo) => Partial<SegmentInfo> = () => ({})): SegmentInfo[] {
  const list = [segment(-1, "p", "cdw"), segment(-1, "m", "scdw")];
  for (let i = 0; i < hosts; i++) {
    list.push(segment(i, "p", `sdw${i + 1}`), segment(i, "m", `sdw${((i + 1) % hosts) + 1}`));
  }
  return list.map((s) => ({ ...s, ...change(s) }));
}

describe("buildTopology", () => {
  it("has the coordinators, the interconnect and the hosts in natural order", () => {
    const { nodes } = buildTopology(cluster(11), []);
    expect(nodes.map((node) => node.hostname)).toEqual([
      "cdw", "scdw", "Interconnect", ...Array.from({ length: 11 }, (_, i) => `sdw${i + 1}`),
    ]);
    expect(nodes.every((node) => node.health === "ok")).toBe(true);
  });

  it("is empty without a configuration", () => {
    expect(buildTopology([], [])).toEqual({ nodes: [], mirrors: [] });
  });

  it("shows the worst problem of a host", () => {
    const { nodes } = buildTopology(
      cluster(3, (s) => {
        if (s.hostname === "sdw1") return { status: "d", mode: "n" };
        if (s.hostname === "sdw2") return { mode: "n" };
        return s.hostname === "sdw3" && s.role === "p" ? { preferredRole: "m" } : {};
      }),
      [],
    );
    const state = Object.fromEntries(nodes.map((node) => [node.hostname, [node.health, node.statusText]]));
    expect(state.sdw1).toEqual(["down", "2 of 2 down"]);
    expect(state.sdw2).toEqual(["warning", "2 not in sync"]);
    expect(state.sdw3).toEqual(["warning", "1 switched role"]);
  });

  it("links a primary host to its mirror host, but not to itself", () => {
    const list = cluster(2, (s) => (s.content === 1 && s.role === "m" ? { status: "d" } : {}));
    list.push(segment(2, "p", "sdw1"), segment(2, "m", "sdw1"));
    expect(buildTopology(list, []).mirrors).toEqual([
      { from: "host:sdw1", to: "host:sdw2", contents: [0], healthy: true },
      { from: "host:sdw2", to: "host:sdw1", contents: [1], healthy: false },
    ]);
  });
});

describe("visibleSlots", () => {
  it("never hides a segment with a problem", () => {
    const list = Array.from({ length: MAX_SLOTS + 10 }, (_, i) => segment(i, "p", "sdw1"));
    list[list.length - 1]!.status = "d";
    const slots = visibleSlots(list);
    expect(slots).toHaveLength(MAX_SLOTS);
    expect(slots[0]!.status).toBe("d");
  });
});

describe("layoutTopology", () => {
  it.each([1, 3, 7, 50, 200])("places %i hosts without overlap", (count) => {
    const { nodes } = buildTopology(cluster(count), []);
    const positions = layoutTopology(nodes);
    const boxes = nodes.map((node) => ({ ...positions.get(node.id)!, ...nodeSize(node) }));
    for (let i = 0; i < boxes.length; i++) {
      for (let j = i + 1; j < boxes.length; j++) {
        const a = boxes[i]!;
        const b = boxes[j]!;
        const apart = a.x + a.width <= b.x || b.x + b.width <= a.x || a.y + a.height <= b.y || b.y + b.height <= a.y;
        expect(apart).toBe(true);
      }
    }
  });
});

describe("view", () => {
  it("keeps the point under the pointer when zooming", () => {
    const view = { x: 30, y: -20, scale: 0.8 };
    const at = { x: 400, y: 250 };
    const next = zoomAt(view, 1.5, at);
    expect((at.x - next.x) / next.scale).toBeCloseTo((at.x - view.x) / view.scale);
    expect((at.y - next.y) / next.scale).toBeCloseTo((at.y - view.y) / view.scale);
  });

  it("stops at the largest zoom without moving", () => {
    const view = { x: 5, y: 6, scale: MAX_SCALE };
    expect(zoomAt(view, 2, { x: 100, y: 100 })).toEqual(view);
  });

  it("shows every node", () => {
    const { nodes } = buildTopology(cluster(50), []);
    const positions = layoutTopology(nodes);
    const area = { width: 1200, height: 700 };
    const view = fitView(nodes, positions, area);
    for (const node of nodes) {
      const { x, y } = positions.get(node.id)!;
      const size = nodeSize(node);
      expect(x * view.scale + view.x).toBeGreaterThanOrEqual(0);
      expect(y * view.scale + view.y).toBeGreaterThanOrEqual(0);
      expect((x + size.width) * view.scale + view.x).toBeLessThanOrEqual(area.width);
      expect((y + size.height) * view.scale + view.y).toBeLessThanOrEqual(area.height);
    }
  });
});

describe("matchNodes", () => {
  const { nodes } = buildTopology(cluster(12), []);

  it("finds hosts and exact segments", () => {
    expect([...matchNodes(nodes, " SDW12 ")]).toEqual(["host:sdw12"]);
    expect([...matchNodes(nodes, "P1")]).toEqual(["host:sdw2"]);
    expect([...matchNodes(nodes, "m1")]).toEqual(["host:sdw3"]);
    expect(matchNodes(nodes, "").size).toBe(0);
  });
});

describe("segmentHostProblems", () => {
  it("is empty for a healthy cluster", () => {
    expect(segmentHostProblems(cluster(3))).toEqual([]);
  });

  it("groups the segments of a host and lists failed ones first", () => {
    const segments = cluster(4, (s) => {
      if (s.content < 0) return { status: "d" };
      if (s.hostname === "sdw3") return { status: "d", mode: "n" };
      if (s.hostname === "sdw2" && s.role === "p") return { mode: "n" };
      return {};
    });
    expect(segmentHostProblems(segments)).toEqual([
      { hostname: "sdw3", down: true, text: "M1, P2 down" },
      { hostname: "sdw2", down: false, text: "P1 not in sync" },
    ]);
  });
});
