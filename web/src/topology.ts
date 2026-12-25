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

import type { MetricsTrendHostPoint, SegmentInfo } from "./api/client";

export type NodeKind = "coordinator" | "standby" | "interconnect" | "host";
export type NodeHealth = "ok" | "warning" | "down";

export interface TopologyNode {
  id: string;
  kind: NodeKind;
  hostname: string;
  /** Sorted by content; the coordinator or standby itself for those nodes. */
  segments: SegmentInfo[];
  health: NodeHealth;
  /** What is wrong, or "Up". */
  statusText: string;
  metric?: MetricsTrendHostPoint;
}

/** Primaries on one host that have their mirror on another host. */
export interface MirrorLink {
  from: string;
  to: string;
  contents: number[];
  healthy: boolean;
}

export interface Topology {
  nodes: TopologyNode[];
  mirrors: MirrorLink[];
}

export interface Point {
  x: number;
  y: number;
}

/** Screen position = position * scale + offset. */
export interface View extends Point {
  scale: number;
}

export interface Size {
  width: number;
  height: number;
}

export const INTERCONNECT_ID = "interconnect";
export const NODE_WIDTH = 224;
export const SEGMENTS_PER_ROW = 8;
/** Slots drawn on a host; the details list all segments. */
export const MAX_SLOTS = SEGMENTS_PER_ROW * 4;
export const MIN_SCALE = 0.02;
export const MAX_SCALE = 3;

const HEADER_HEIGHT = 74;
const SLOT_ROW_HEIGHT = 22;
const GAP_X = 36;
const GAP_Y = 56;
const SCREEN_RATIO = 1.8;
const SWITCH: Size = { width: 300, height: 54 };

export function segmentProblem(segment: SegmentInfo): string | null {
  if (segment.status !== "u") return "down";
  if (segment.mode !== "s" && segment.content >= 0) return "not in sync";
  if (segment.role !== segment.preferredRole) return "not in preferred role";
  return null;
}

function describe(segments: SegmentInfo[]): Pick<TopologyNode, "health" | "statusText"> {
  const down = segments.filter((segment) => segment.status !== "u").length;
  if (down > 0) {
    return { health: "down", statusText: segments.length === 1 ? "Down" : `${down} of ${segments.length} down` };
  }
  const notSync = segments.filter((segment) => segmentProblem(segment) === "not in sync").length;
  if (notSync > 0) return { health: "warning", statusText: `${notSync} not in sync` };
  const switched = segments.filter((segment) => segmentProblem(segment)).length;
  if (switched > 0) {
    return { health: "warning", statusText: segments.length === 1 ? "Role switched" : `${switched} switched role` };
  }
  return { health: "ok", statusText: "Up" };
}

export function buildTopology(segments: SegmentInfo[], metrics: MetricsTrendHostPoint[]): Topology {
  if (segments.length === 0) return { nodes: [], mirrors: [] };
  const metricOf = new Map(metrics.map((metric) => [metric.hostName, metric]));
  const nodes: TopologyNode[] = [];
  const hosts = new Map<string, SegmentInfo[]>();
  for (const segment of segments) {
    if (segment.content >= 0) {
      const list = hosts.get(segment.hostname) ?? [];
      list.push(segment);
      hosts.set(segment.hostname, list);
      continue;
    }
    const kind = segment.role === "p" ? "coordinator" : "standby";
    nodes.push({
      id: kind,
      kind,
      hostname: segment.hostname,
      segments: [segment],
      metric: metricOf.get(segment.hostname),
      ...describe([segment]),
    });
  }
  nodes.sort((a, b) => a.kind.localeCompare(b.kind)); // coordinator, then standby
  nodes.push({
    id: INTERCONNECT_ID,
    kind: "interconnect",
    hostname: "Interconnect",
    segments: [],
    health: "ok",
    statusText: "",
  });
  for (const hostname of [...hosts.keys()].sort((a, b) => a.localeCompare(b, undefined, { numeric: true }))) {
    const list = (hosts.get(hostname) ?? []).sort((a, b) => a.content - b.content || b.role.localeCompare(a.role));
    nodes.push({
      id: hostId(hostname),
      kind: "host",
      hostname,
      segments: list,
      metric: metricOf.get(hostname),
      ...describe(list),
    });
  }

  const links = new Map<string, MirrorLink>();
  const mirrorOf = new Map(segments.filter((s) => s.content >= 0 && s.role === "m").map((s) => [s.content, s]));
  for (const primary of segments) {
    const mirror = primary.role === "p" ? mirrorOf.get(primary.content) : undefined;
    if (primary.content < 0 || !mirror || mirror.hostname === primary.hostname) continue;
    const from = hostId(primary.hostname);
    const to = hostId(mirror.hostname);
    const link = links.get(`${from}\n${to}`) ?? { from, to, contents: [], healthy: true };
    link.contents.push(primary.content);
    link.healthy &&= primary.status === "u" && mirror.status === "u" && primary.mode === "s";
    links.set(`${from}\n${to}`, link);
  }
  return { nodes, mirrors: [...links.values()] };
}

function hostId(hostname: string): string {
  return `host:${hostname}`;
}

/** The slots to draw: all segments, or the ones with a problem first. */
export function visibleSlots(segments: SegmentInfo[]): SegmentInfo[] {
  if (segments.length <= MAX_SLOTS) return segments;
  const problems = segments.filter(segmentProblem);
  const others = segments.filter((segment) => !segmentProblem(segment));
  return [...problems, ...others].slice(0, MAX_SLOTS);
}

export function nodeSize(node: TopologyNode): Size {
  if (node.kind === "interconnect") return SWITCH;
  const rows = node.kind === "host" ? Math.ceil(visibleSlots(node.segments).length / SEGMENTS_PER_ROW) : 1;
  const more = node.segments.length > MAX_SLOTS ? 14 : 0;
  return { width: NODE_WIDTH, height: HEADER_HEIGHT + rows * SLOT_ROW_HEIGHT + more + 8 };
}

/**
 * Default positions (top left corner): coordinators, the interconnect below
 * them, then the hosts in rows that make the map about as wide as a screen.
 */
export function layoutTopology(nodes: TopologyNode[]): Map<string, Point> {
  const positions = new Map<string, Point>();
  const coordinators = nodes.filter((node) => node.kind === "coordinator" || node.kind === "standby");
  const hosts = nodes.filter((node) => node.kind === "host");
  const place = (row: TopologyNode[], y: number) => {
    const width = row.length * NODE_WIDTH + (row.length - 1) * GAP_X;
    row.forEach((node, index) => positions.set(node.id, { x: index * (NODE_WIDTH + GAP_X) - width / 2, y }));
    return y + Math.max(0, ...row.map((node) => nodeSize(node).height));
  };

  let y = place(coordinators, 0) + GAP_Y;
  positions.set(INTERCONNECT_ID, { x: -SWITCH.width / 2, y });
  y += SWITCH.height + GAP_Y;

  const columns = hostColumns(hosts, y);
  for (let start = 0; start < hosts.length; start += columns) {
    const row = hosts.slice(start, start + columns);
    // Keep the last, shorter row in the same columns.
    const width = columns * NODE_WIDTH + (columns - 1) * GAP_X;
    row.forEach((node, index) => positions.set(node.id, { x: index * (NODE_WIDTH + GAP_X) - width / 2, y }));
    y += Math.max(...row.map((node) => nodeSize(node).height)) + GAP_Y;
  }
  return positions;
}

/** The number of columns that shows the nodes largest on a wide screen. */
function hostColumns(hosts: TopologyNode[], top: number): number {
  const rowHeight = Math.max(0, ...hosts.map((node) => nodeSize(node).height)) + GAP_Y;
  const extent = (columns: number) =>
    Math.max((columns * (NODE_WIDTH + GAP_X)) / SCREEN_RATIO, top + Math.ceil(hosts.length / columns) * rowHeight);
  let best = hosts.length;
  // With several rows, an even number leaves the middle free for the line down.
  for (let columns = 2; columns < hosts.length; columns += 2) {
    if (extent(columns) < extent(best)) best = columns;
  }
  return best;
}

/** A line with right angles from the interconnect to a node. */
export function linkPath(hub: Point, node: Point, size: Size): string {
  const centerX = node.x + size.width / 2;
  const hubX = hub.x + SWITCH.width / 2;
  const below = node.y + size.height / 2 > hub.y + SWITCH.height / 2;
  const startY = below ? hub.y + SWITCH.height : hub.y;
  const endY = below ? node.y : node.y + size.height;
  const busY = below ? endY - GAP_Y / 2 : endY + GAP_Y / 2;
  return `M${hubX} ${startY}V${busY}H${centerX}V${endY}`;
}

/** A curve below both hosts, so that it does not run behind other nodes. */
export function mirrorPath(from: Point, fromSize: Size, to: Point, toSize: Size): string {
  const x1 = from.x + fromSize.width / 2 + 12;
  const y1 = from.y + fromSize.height;
  const x2 = to.x + toSize.width / 2 - 12;
  const y2 = to.y + toSize.height;
  const bend = Math.min(90, 30 + Math.abs(x2 - x1) / 12);
  return `M${x1} ${y1}C${x1} ${y1 + bend} ${x2} ${y2 + bend} ${x2} ${y2}`;
}

function clampScale(scale: number): number {
  return Math.min(MAX_SCALE, Math.max(MIN_SCALE, scale));
}

/** Zooms so that the point of the map under `at` (screen) stays there. */
export function zoomAt(view: View, factor: number, at: Point): View {
  const scale = clampScale(view.scale * factor);
  const ratio = scale / view.scale;
  return { scale, x: at.x - (at.x - view.x) * ratio, y: at.y - (at.y - view.y) * ratio };
}

/** The view that shows all nodes, not larger than `maxScale`. */
export function fitView(nodes: TopologyNode[], positions: Map<string, Point>, area: Size, maxScale = 1.4): View {
  if (nodes.length === 0 || area.width <= 0 || area.height <= 0) return { x: 0, y: 0, scale: 1 };
  const margin = 32;
  let left = Infinity;
  let top = Infinity;
  let right = -Infinity;
  let bottom = -Infinity;
  for (const node of nodes) {
    const position = positions.get(node.id);
    if (!position) continue;
    const size = nodeSize(node);
    left = Math.min(left, position.x);
    top = Math.min(top, position.y);
    right = Math.max(right, position.x + size.width);
    bottom = Math.max(bottom, position.y + size.height);
  }
  const scale = clampScale(
    Math.min(maxScale, (area.width - 2 * margin) / (right - left), (area.height - 2 * margin) / (bottom - top)),
  );
  return {
    scale,
    x: area.width / 2 - ((left + right) / 2) * scale,
    y: area.height / 2 - ((top + bottom) / 2) * scale,
  };
}

/** Nodes that match a host name or a segment such as "P3", "m3" or "3". */
export function matchNodes(nodes: TopologyNode[], text: string): Set<string> {
  const query = text.trim().toLowerCase();
  const result = new Set<string>();
  if (!query) return result;
  for (const node of nodes) {
    if (node.kind === "interconnect") continue;
    const segment = node.segments.some(
      (s) => s.content >= 0 && (String(s.content) === query || `${s.role}${s.content}` === query),
    );
    if (segment || node.hostname.toLowerCase().includes(query)) result.add(node.id);
  }
  return result;
}

export interface SegmentHostProblem {
  hostname: string;
  down: boolean;
  /** For example "P0, M3 down; P1 not in sync". */
  text: string;
}

/** Segment hosts with a segment that needs attention, hosts with failed segments first. */
export function segmentHostProblems(segments: SegmentInfo[]): SegmentHostProblem[] {
  const hosts = new Map<string, Map<string, string[]>>();
  for (const segment of [...segments].sort((a, b) => a.content - b.content)) {
    const problem = segment.content >= 0 ? segmentProblem(segment) : null;
    if (!problem) continue;
    const byProblem = hosts.get(segment.hostname) ?? new Map<string, string[]>();
    hosts.set(segment.hostname, byProblem);
    byProblem.set(problem, [...(byProblem.get(problem) ?? []), `${segment.role === "p" ? "P" : "M"}${segment.content}`]);
  }
  return Array.from(hosts, ([hostname, byProblem]) => ({
    hostname,
    down: byProblem.has("down"),
    text: Array.from(byProblem, ([problem, names]) => `${names.join(", ")} ${problem}`).join("; "),
  })).sort((a, b) => Number(b.down) - Number(a.down) || a.hostname.localeCompare(b.hostname));
}
