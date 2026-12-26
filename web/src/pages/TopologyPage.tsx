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

import {
  memo,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type PointerEvent as ReactPointerEvent,
} from "react";
import { Link } from "react-router-dom";
import {
  Button,
  Card,
  Descriptions,
  Drawer,
  Empty,
  Input,
  Space,
  Spin,
  Switch,
  Table,
  Tag,
  Tooltip,
  Typography,
  message,
} from "antd";
import {
  CompressOutlined,
  FullscreenExitOutlined,
  FullscreenOutlined,
  MinusOutlined,
  PlusOutlined,
  UndoOutlined,
} from "@ant-design/icons";
import { getClusterHealth, getLiveMetrics, type SegmentInfo } from "../api/client";
import ErrorAlert from "../components/ErrorAlert";
import { useTheme } from "../contexts/ThemeContext";
import { formatBytes, formatPercent } from "../format";
import { hostMemoryUsage, memorySourceHint } from "../hostMemory";
import { useApi } from "../hooks/useApi";
import { useLiveRefresh } from "../hooks/useLiveRefresh";
import { getColors, type ThemeColors } from "../theme";
import {
  buildTopology,
  fitView,
  INTERCONNECT_ID,
  layoutTopology,
  linkPath,
  matchNodes,
  mirrorPath,
  nodeSize,
  NODE_WIDTH,
  segmentProblem,
  SEGMENTS_PER_ROW,
  visibleSlots,
  zoomAt,
  type NodeHealth,
  type Point,
  type Size,
  type TopologyNode,
  type View,
} from "../topology";

const { Title, Text } = Typography;
const LAYOUT_KEY = "cc.topology.layout";
/** Pointer movement in pixels that makes a click a drag. */
const DRAG_THRESHOLD = 4;

function loadMoved(): Record<string, Point> {
  try {
    const saved: unknown = JSON.parse(localStorage.getItem(LAYOUT_KEY) ?? "{}");
    if (typeof saved !== "object" || saved === null) return {};
    return Object.fromEntries(
      Object.entries(saved as Record<string, Point>).filter(
        ([, point]) => Number.isFinite(point?.x) && Number.isFinite(point?.y),
      ),
    );
  } catch {
    return {};
  }
}

function saveMoved(moved: Record<string, Point>) {
  try {
    localStorage.setItem(LAYOUT_KEY, JSON.stringify(moved));
  } catch {
    // Without storage the positions last until the page is closed.
  }
}

function healthColor(health: NodeHealth, colors: ThemeColors): string {
  return health === "down" ? colors.red : health === "warning" ? colors.yellow : colors.green;
}

function kindLabel(node: TopologyNode): string {
  if (node.kind === "coordinator") return "Coordinator";
  if (node.kind === "standby") return "Standby coordinator";
  return "Segment host";
}

function UsageBar({ y, label, percent, colors }: { y: number; label: string; percent: number | null; colors: ThemeColors }) {
  const width = 112;
  const value = percent === null ? 0 : Math.min(100, Math.max(0, percent));
  const tone = value >= 90 ? colors.red : value >= 75 ? colors.yellow : colors.green;
  return (
    <g transform={`translate(12 ${y})`}>
      <text y={8} fontSize={10} fill={colors.textSecondary}>{label}</text>
      <rect x={32} y={2} width={width} height={6} rx={3} fill={colors.border} />
      <rect x={32} y={2} width={(width * value) / 100} height={6} rx={3} fill={tone} />
      <text x={NODE_WIDTH - 24} y={8} fontSize={10} textAnchor="end" className="mono" fill={colors.textPrimary}>
        {percent === null ? "–" : formatPercent(percent, 0)}
      </text>
    </g>
  );
}

function SegmentSlot({ segment, index, colors }: { segment: SegmentInfo; index: number; colors: ThemeColors }) {
  const problem = segmentProblem(segment);
  const down = segment.status !== "u";
  const primary = segment.role === "p";
  const tone = down ? colors.red : problem ? colors.yellow : primary ? colors.textPrimary : colors.mirror;
  const x = 12 + (index % SEGMENTS_PER_ROW) * 25.4;
  const y = 74 + Math.floor(index / SEGMENTS_PER_ROW) * 22;
  return (
    <g transform={`translate(${x} ${y})`}>
      <title>
        {`Segment ${segment.content}, ${primary ? "primary" : "mirror"}, port ${segment.port}: ${problem ?? "up"}`}
      </title>
      <rect
        width={23}
        height={18}
        rx={3}
        fill={down || primary ? `${tone}26` : colors.bgCard}
        stroke={tone}
        strokeDasharray={primary ? undefined : "3 2"}
      />
      <text x={11.5} y={12.5} fontSize={segment.content > 99 ? 8 : 9.5} fontWeight={600} textAnchor="middle" className="mono" fill={tone}>
        {down ? `✕${segment.content}` : problem ? `!${segment.content}` : segment.content}
      </text>
    </g>
  );
}

interface NodeProps {
  node: TopologyNode;
  position: Point;
  selected: boolean;
  dimmed: boolean;
  colors: ThemeColors;
  onPointerDown: (event: ReactPointerEvent, id: string) => void;
  onOpen: (id: string) => void;
}

const DeviceNode = memo(function DeviceNode({ node, position, selected, dimmed, colors, onPointerDown, onOpen }: NodeProps) {
  const size = nodeSize(node);
  const common = {
    transform: `translate(${position.x} ${position.y})`,
    className: "topology-node",
    opacity: dimmed ? 0.25 : 1,
    onPointerDown: (event: ReactPointerEvent) => onPointerDown(event, node.id),
  };

  if (node.kind === "interconnect") {
    return (
      <g {...common}>
        <title>Interconnect: the network between the coordinator and the segment hosts</title>
        <rect width={size.width} height={size.height} rx={8} fill={colors.bgElevated} stroke={colors.textSecondary} strokeWidth={1.5} />
        <path
          d="M18 20h20m-5-4 5 4-5 4M38 34H18m5-4-5 4 5 4"
          fill="none"
          stroke={colors.primary}
          strokeWidth={1.8}
          strokeLinecap="round"
          strokeLinejoin="round"
        />
        <text x={54} y={24} fontSize={13} fontWeight={650} fill={colors.textHeading}>Interconnect</text>
        <text x={54} y={40} fontSize={10.5} fill={colors.textSecondary}>Logical cluster network</text>
        {Array.from({ length: 12 }, (_, index) => (
          <rect
            key={index}
            x={194 + (index % 6) * 15}
            y={index < 6 ? 15 : 30}
            width={10}
            height={9}
            rx={1.5}
            fill={colors.bgCode}
            stroke={colors.borderActive}
          />
        ))}
      </g>
    );
  }

  const tone = healthColor(node.health, colors);
  const memory = hostMemoryUsage(node.metric);
  const slots = node.kind === "host" ? visibleSlots(node.segments) : [];
  const hidden = node.kind === "host" ? node.segments.length - slots.length : 0;
  const name = node.hostname.length > 19 ? `${node.hostname.slice(0, 18)}…` : node.hostname;
  return (
    <g
      {...common}
      role="button"
      tabIndex={0}
      aria-label={`${kindLabel(node)} ${node.hostname}: ${node.statusText}`}
      onKeyDown={(event) => {
        if (event.key !== "Enter" && event.key !== " ") return;
        event.preventDefault();
        onOpen(node.id);
      }}
    >
      <rect
        className="topology-chassis"
        width={size.width}
        height={size.height}
        rx={8}
        fill={colors.bgCard}
        stroke={selected ? colors.primary : node.health === "ok" ? colors.borderActive : tone}
        strokeWidth={selected ? 2.5 : 1.2}
      />
      <path d={`M0 8a8 8 0 0 1 8-8h${size.width - 16}a8 8 0 0 1 8 8v26H0z`} fill={colors.bgCode} />
      <rect x={10} y={9} width={16} height={6} rx={1.5} fill="none" stroke={colors.textSecondary} />
      <rect x={10} y={18} width={16} height={6} rx={1.5} fill="none" stroke={colors.textSecondary} />
      <circle cx={22.5} cy={12} r={1.3} fill={tone} />
      <circle cx={22.5} cy={21} r={1.3} fill={tone} />
      <text x={34} y={21} fontSize={13} fontWeight={650} className="mono" fill={colors.textHeading}>
        <title>{node.hostname}</title>
        {name}
      </text>
      <circle cx={size.width - 14} cy={17} r={5} fill={tone} />
      <UsageBar y={41} label="CPU" percent={node.metric ? node.metric.cpuUsage * 100 : null} colors={colors} />
      <UsageBar y={55} label={memory?.source === "query-rss" ? "RSS" : "MEM"} percent={memory?.percent ?? null} colors={colors} />
      {slots.map((segment, index) => <SegmentSlot key={segment.dbid} segment={segment} index={index} colors={colors} />)}
      {hidden > 0 && (
        <text x={12} y={size.height - 7} fontSize={10} fill={colors.textSecondary}>{`+${hidden} more in the details`}</text>
      )}
      {node.kind !== "host" && (
        <text x={12} y={88} fontSize={11} fontWeight={600} fill={node.health === "ok" ? colors.textPrimary : tone}>
          {node.kind === "standby" ? "Standby coordinator" : "Coordinator"}
          {node.health !== "ok" && ` · ${node.statusText}`}
        </text>
      )}
    </g>
  );
});

function NodeDetails({ node, topologyNodes, onSelect }: {
  node: TopologyNode;
  topologyNodes: TopologyNode[];
  onSelect: (id: string) => void;
}) {
  const memory = hostMemoryUsage(node.metric);
  const counterparts = useMemo(() => {
    const result = new Map<number, TopologyNode>();
    const contents = new Map(node.segments.map((segment) => [segment.content, segment.role]));
    for (const other of topologyNodes) {
      for (const segment of other.segments) {
        const role = contents.get(segment.content);
        if (role && role !== segment.role) result.set(segment.content, other);
      }
    }
    return result;
  }, [node, topologyNodes]);

  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      <Descriptions
        size="small"
        column={1}
        bordered
        items={[
          { key: "type", label: "Type", children: kindLabel(node) },
          {
            key: "status",
            label: "Status",
            children: (
              <Tag color={node.health === "ok" ? "green" : node.health === "down" ? "red" : "orange"}>{node.statusText}</Tag>
            ),
          },
          { key: "cpu", label: "CPU", children: node.metric ? formatPercent(node.metric.cpuUsage * 100) : "Not reported" },
          {
            key: "memory",
            label: memory?.source === "query-rss" ? "Query memory" : "Memory",
            children: memory ? (
              <Tooltip title={memorySourceHint(memory.source)}>
                {formatBytes(memory.usedBytes)} of {formatBytes(memory.totalBytes)} ({formatPercent(memory.percent)})
              </Tooltip>
            ) : "Not reported",
          },
          { key: "queries", label: "Active queries", children: node.metric ? Math.round(node.metric.activeQueries) : "Not reported" },
        ]}
      />
      <Table
        size="small"
        rowKey="dbid"
        pagination={node.segments.length > 20 ? { pageSize: 20, showSizeChanger: false } : false}
        dataSource={node.segments}
        columns={[
          { title: "Content", dataIndex: "content", width: 76 },
          { title: "Role", dataIndex: "role", width: 80, render: (role: string) => (role === "p" ? "Primary" : "Mirror") },
          { title: "Port", dataIndex: "port", width: 64 },
          {
            title: "Status",
            key: "status",
            render: (_, segment) => {
              const problem = segmentProblem(segment);
              return <Tag color={!problem ? "green" : problem === "down" ? "red" : "orange"}>{problem ?? "up"}</Tag>;
            },
          },
          {
            title: "Other copy on",
            key: "peer",
            render: (_, segment) => {
              const peer = counterparts.get(segment.content);
              if (!peer) return "None";
              return (
                <Button type="link" size="small" style={{ padding: 0 }} onClick={() => onSelect(peer.id)}>
                  {peer.hostname}
                </Button>
              );
            },
          },
        ]}
      />
      <Space size={16}>
        <Link to="/hosts">Host metrics</Link>
        <Link to="/cluster">Cluster details</Link>
        <Link to="/cluster?tab=replication">Replication</Link>
        {node.health !== "ok" && <Link to="/cluster?tab=recovery">Repair</Link>}
      </Space>
    </Space>
  );
}

interface Drag {
  pointerId: number;
  id: string | null; // null moves the map
  startX: number;
  startY: number;
  origin: Point;
  moved: boolean;
}

export default function TopologyPage() {
  const { mode } = useTheme();
  const colors = getColors(mode);
  const healthApi = useApi((signal) => getClusterHealth({ signal }), []);
  const metricsApi = useApi((signal) => getLiveMetrics({ signal }), []);
  useLiveRefresh(() => {
    // A new request cancels the one before; a slow server would never answer.
    for (const api of [healthApi, metricsApi]) if (!api.loading && !api.refreshing) api.refresh();
  });

  const segments = healthApi.data?.segments;
  const frames = metricsApi.data?.frames;
  const { nodes, mirrors } = useMemo(
    () => buildTopology(segments ?? [], frames?.[frames.length - 1]?.hosts ?? []),
    [segments, frames],
  );

  const [moved, setMoved] = useState(loadMoved);
  const layout = useMemo(() => layoutTopology(nodes), [nodes]);
  const positions = useMemo(() => {
    const result = new Map(layout);
    for (const id of result.keys()) if (moved[id]) result.set(id, moved[id]);
    return result;
  }, [layout, moved]);

  const [view, setView] = useState<View>({ x: 0, y: 0, scale: 1 });
  const [area, setArea] = useState<Size>({ width: 0, height: 0 });
  const [selected, setSelected] = useState<string | null>(null);
  const [search, setSearch] = useState("");
  const [problemsOnly, setProblemsOnly] = useState(false);
  const [showMirrors, setShowMirrors] = useState(false);
  const [fullscreen, setFullscreen] = useState(false);
  const [dragging, setDragging] = useState(false);
  const frameRef = useRef<HTMLDivElement>(null);
  const svgRef = useRef<SVGSVGElement>(null);
  const dragRef = useRef<Drag | null>(null);
  /** The map follows the window size until the user moves or zooms it. */
  const autoFit = useRef(true);
  const latest = useRef({ view, positions });
  latest.current = { view, positions };

  useEffect(() => {
    if (!dragging) saveMoved(moved);
  }, [dragging, moved]);

  const layoutKey = nodes.map((node) => `${node.id} ${nodeSize(node).height}`).join("\n");
  const fit = () => {
    autoFit.current = true;
    setView(fitView(nodes, positions, area));
  };

  useLayoutEffect(() => {
    const element = svgRef.current;
    if (!element) return;
    const observer = new ResizeObserver(([entry]) => {
      if (entry) setArea({ width: entry.contentRect.width, height: entry.contentRect.height });
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  useLayoutEffect(() => {
    if (autoFit.current) setView(fitView(nodes, positions, area));
    // Moving a node must not move the map.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [area, layoutKey]);

  useEffect(() => {
    const element = svgRef.current;
    if (!element) return;
    // React listens to wheel events passively, so the page would scroll too.
    const onWheel = (event: WheelEvent) => {
      event.preventDefault();
      autoFit.current = false;
      const box = element.getBoundingClientRect();
      const lines = event.deltaMode === WheelEvent.DOM_DELTA_LINE ? 16 : 1;
      const speed = event.ctrlKey ? 0.01 : 0.0015; // a pinch sends small steps with ctrlKey
      const factor = Math.exp(-Math.max(-300, Math.min(300, event.deltaY * lines)) * speed);
      setView((current) => zoomAt(current, factor, { x: event.clientX - box.left, y: event.clientY - box.top }));
    };
    element.addEventListener("wheel", onWheel, { passive: false });
    return () => element.removeEventListener("wheel", onWheel);
  }, []);

  useEffect(() => {
    const onChange = () => setFullscreen(document.fullscreenElement === frameRef.current);
    document.addEventListener("fullscreenchange", onChange);
    return () => document.removeEventListener("fullscreenchange", onChange);
  }, []);

  const zoom = (factor: number) => {
    autoFit.current = false;
    setView((current) => zoomAt(current, factor, { x: area.width / 2, y: area.height / 2 }));
  };

  const startDrag = useCallback((event: ReactPointerEvent, id: string | null) => {
    if (event.button !== 0 || dragRef.current) return;
    event.stopPropagation();
    const { view: currentView, positions: currentPositions } = latest.current;
    const origin = id === null ? currentView : currentPositions.get(id);
    if (!origin) return;
    dragRef.current = { pointerId: event.pointerId, id, startX: event.clientX, startY: event.clientY, origin: { x: origin.x, y: origin.y }, moved: false };
    svgRef.current?.setPointerCapture(event.pointerId);
  }, []);

  const onPointerMove = (event: ReactPointerEvent) => {
    const drag = dragRef.current;
    if (drag?.pointerId !== event.pointerId) return;
    const dx = event.clientX - drag.startX;
    const dy = event.clientY - drag.startY;
    if (!drag.moved && Math.hypot(dx, dy) < DRAG_THRESHOLD) return;
    if (!drag.moved) {
      drag.moved = true;
      autoFit.current = false;
      setDragging(true);
    }
    if (drag.id === null) {
      setView((current) => ({ ...current, x: drag.origin.x + dx, y: drag.origin.y + dy }));
      return;
    }
    const id = drag.id;
    setMoved((current) => ({
      ...current,
      [id]: { x: drag.origin.x + dx / view.scale, y: drag.origin.y + dy / view.scale },
    }));
  };

  const endDrag = (event: ReactPointerEvent) => {
    const drag = dragRef.current;
    if (drag?.pointerId !== event.pointerId) return;
    dragRef.current = null;
    setDragging(false);
    if (!drag.moved && event.type === "pointerup") {
      setSelected(drag.id === INTERCONNECT_ID ? null : drag.id);
    }
  };

  const onKeyDown = (event: KeyboardEvent) => {
    if (event.ctrlKey || event.metaKey || event.altKey) return;
    const pan: Record<string, [number, number]> = {
      ArrowLeft: [60, 0], ArrowRight: [-60, 0], ArrowUp: [0, 60], ArrowDown: [0, -60],
    };
    const step = pan[event.key];
    if (step) {
      const [dx, dy] = step;
      autoFit.current = false;
      setView((current) => ({ ...current, x: current.x + dx, y: current.y + dy }));
    } else if (event.key === "+" || event.key === "=") zoom(1.25);
    else if (event.key === "-") zoom(0.8);
    else if (event.key === "0") fit();
    else return;
    event.preventDefault();
  };

  const resetLayout = () => {
    setMoved({});
    autoFit.current = true;
    setView(fitView(nodes, layout, area));
  };

  const select = useCallback((id: string) => setSelected(id), []);

  const matches = useMemo(() => matchNodes(nodes, search), [nodes, search]);
  const showMatch = () => {
    const first = nodes.find((node) => matches.has(node.id));
    const position = first && positions.get(first.id);
    if (!first || !position) return;
    const size = nodeSize(first);
    autoFit.current = false;
    setView((current) => {
      const scale = Math.max(1, current.scale);
      return {
        scale,
        x: area.width / 2 - (position.x + size.width / 2) * scale,
        y: area.height / 2 - (position.y + size.height / 2) * scale,
      };
    });
    setSelected(first.id);
  };

  const nodeById = useMemo(() => new Map(nodes.map((node) => [node.id, node])), [nodes]);
  const selectedNode = selected === null ? undefined : nodeById.get(selected);
  const searching = search.trim() !== "";
  // Panning and zooming only change the group around this layer.
  const map = useMemo(() => {
    const hub = positions.get(INTERCONNECT_ID);
    const visibleMirrors = mirrors.filter((link) => showMirrors || link.from === selected || link.to === selected);
    const isDimmed = (node: TopologyNode) =>
      node.kind !== "interconnect" && ((searching && !matches.has(node.id)) || (problemsOnly && node.health === "ok"));
    return (
      <>
        {hub && [...nodes].sort((a, b) => Number(a.health !== "ok") - Number(b.health !== "ok")).map((node) => {
          const position = positions.get(node.id);
          if (node.kind === "interconnect" || !position) return null;
          const down = node.segments.every((segment) => segment.status !== "u");
          const active = !down && (node.metric?.activeQueries ?? 0) > 0;
          return (
            <path
              key={node.id}
              d={linkPath(hub, position, nodeSize(node))}
              className={active ? "topology-link topology-link-active" : "topology-link"}
              stroke={down ? colors.red : active ? colors.green : colors.borderActive}
              strokeDasharray={down ? "2 6" : undefined}
              opacity={isDimmed(node) ? 0.25 : 1}
            />
          );
        })}
        {nodes.map((node) => {
          const position = positions.get(node.id);
          return position && (
            <DeviceNode
              key={node.id}
              node={node}
              position={position}
              selected={node.id === selected}
              dimmed={isDimmed(node)}
              colors={colors}
              onPointerDown={startDrag}
              onOpen={select}
            />
          );
        })}
        {visibleMirrors.map((link) => {
          const from = nodeById.get(link.from);
          const to = nodeById.get(link.to);
          const fromAt = positions.get(link.from);
          const toAt = positions.get(link.to);
          if (!from || !to || !fromAt || !toAt) return null;
          return (
            <path
              key={`${link.from}\n${link.to}`}
              d={mirrorPath(fromAt, nodeSize(from), toAt, nodeSize(to))}
              className="topology-link"
              stroke={link.healthy ? colors.mirror : colors.red}
              strokeDasharray="6 4"
              markerEnd={`url(#topology-arrow-${link.healthy ? "ok" : "bad"})`}
            >
              <title>
                {`${from.hostname} is mirrored to ${to.hostname}: segments ${link.contents.join(", ")}${link.healthy ? "" : " (not in sync or down)"}`}
              </title>
            </path>
          );
        })}
      </>
    );
  }, [nodes, nodeById, positions, mirrors, showMirrors, selected, searching, matches, problemsOnly, colors, startDrag, select]);

  const hosts = nodes.filter((node) => node.kind === "host");
  const problems = nodes.filter((node) => node.health !== "ok");
  const popupContainer = () => frameRef.current ?? document.body;

  return (
    <div>
      <Title level={3}>Cluster Topology</Title>
      <ErrorAlert error={healthApi.error} />
      <ErrorAlert error={metricsApi.error} />
      <Card styles={{ body: { padding: 0 } }}>
        <div
          ref={frameRef}
          className="topology-frame"
          style={{ background: colors.bgMain, height: fullscreen ? "100vh" : undefined }}
        >
          <div className="topology-toolbar" style={{ background: colors.bgCard, borderColor: colors.border }}>
            <Space wrap size={[12, 8]}>
              <Tag color={nodes.length === 0 ? "default" : problems.length > 0 ? "red" : "green"}>
                {nodes.length === 0
                  ? "No data"
                  : problems.length > 0
                    ? `${problems.length} ${problems.length === 1 ? "needs" : "need"} attention`
                    : "All nodes up"}
              </Tag>
              {healthApi.error && nodes.length > 0 && (
                <Tooltip title={healthApi.error.message} getPopupContainer={popupContainer}>
                  <Tag color="orange">Not updated, last known state</Tag>
                </Tooltip>
              )}
              <Text type="secondary">
                {hosts.length} segment {hosts.length === 1 ? "host" : "hosts"},{" "}
                {hosts.reduce((sum, host) => sum + host.segments.length, 0)} segments
              </Text>
              <Input.Search
                allowClear
                size="small"
                placeholder="Host or segment (P3)"
                aria-label="Find a host or segment"
                value={search}
                status={searching && matches.size === 0 ? "warning" : undefined}
                onChange={(event) => setSearch(event.target.value)}
                onSearch={(_, __, info) => {
                  if (info?.source === "input") showMatch();
                }}
                style={{ width: 200 }}
              />
              <Space size={6}>
                <Switch size="small" checked={problemsOnly} onChange={setProblemsOnly} aria-label="Highlight problems" />
                <Text>Highlight problems</Text>
              </Space>
              <Space size={6}>
                <Switch size="small" checked={showMirrors} onChange={setShowMirrors} aria-label="Show mirroring" />
                <Text>Mirroring</Text>
              </Space>
            </Space>
            <Space.Compact size="small">
              <Tooltip title="Zoom out" getPopupContainer={popupContainer}>
                <Button aria-label="Zoom out" icon={<MinusOutlined />} onClick={() => zoom(0.8)} />
              </Tooltip>
              <Button style={{ width: 58 }} aria-label="Zoom to 100%" onClick={() => zoom(1 / view.scale)}>
                {Math.round(view.scale * 100)}%
              </Button>
              <Tooltip title="Zoom in" getPopupContainer={popupContainer}>
                <Button aria-label="Zoom in" icon={<PlusOutlined />} onClick={() => zoom(1.25)} />
              </Tooltip>
              <Tooltip title="Show all" getPopupContainer={popupContainer}>
                <Button aria-label="Show all" icon={<CompressOutlined />} onClick={fit} />
              </Tooltip>
              <Tooltip title="Reset the layout" getPopupContainer={popupContainer}>
                <Button
                  aria-label="Reset the layout"
                  icon={<UndoOutlined />}
                  disabled={Object.keys(moved).length === 0}
                  onClick={resetLayout}
                />
              </Tooltip>
              {document.fullscreenEnabled && (
                <Tooltip title={fullscreen ? "Leave full screen" : "Full screen"} getPopupContainer={popupContainer}>
                  <Button
                    aria-label={fullscreen ? "Leave full screen" : "Full screen"}
                    icon={fullscreen ? <FullscreenExitOutlined /> : <FullscreenOutlined />}
                    onClick={() => {
                      const change = fullscreen ? document.exitFullscreen() : frameRef.current?.requestFullscreen();
                      change?.catch(() => message.error("The browser did not allow full screen"));
                    }}
                  />
                </Tooltip>
              )}
            </Space.Compact>
          </div>

          <div className="topology-stage">
          <svg
            ref={svgRef}
            className="topology-canvas"
            style={{ cursor: dragging ? "grabbing" : "grab" }}
            tabIndex={0}
            role="group"
            aria-label="Cluster map. Arrow keys move it, plus and minus zoom, 0 shows all."
            onPointerDown={(event) => startDrag(event, null)}
            onPointerMove={onPointerMove}
            onPointerUp={endDrag}
            onPointerCancel={endDrag}
            onLostPointerCapture={endDrag}
            onKeyDown={onKeyDown}
          >
            <defs>
              <pattern
                id="topology-grid"
                width={24}
                height={24}
                patternUnits="userSpaceOnUse"
                patternTransform={`translate(${view.x} ${view.y}) scale(${view.scale < 0.4 ? view.scale * 4 : view.scale})`}
              >
                <circle cx={1} cy={1} r={1} fill={colors.borderActive} opacity={0.5} />
              </pattern>
            </defs>
            <rect width="100%" height="100%" fill="url(#topology-grid)" />
            <g transform={`translate(${view.x} ${view.y}) scale(${view.scale})`}>
              {map}
            </g>
            <defs>
              {(["ok", "bad"] as const).map((state) => (
                <marker key={state} id={`topology-arrow-${state}`} viewBox="0 0 8 8" refX={7} refY={4} markerWidth={5} markerHeight={5} orient="auto">
                  <path d="M0 0 8 4 0 8z" fill={state === "ok" ? colors.mirror : colors.red} />
                </marker>
              ))}
            </defs>
          </svg>

          {nodes.length === 0 && (
            <div className="topology-message">
              {healthApi.loading ? <Spin size="large" /> : (
                <Empty
                  description={healthApi.error ? "The cluster state could not be loaded" : "No segment configuration available"}
                />
              )}
            </div>
          )}
          <Drawer
            title={selectedNode?.hostname}
            open={Boolean(selectedNode)}
            onClose={() => setSelected(null)}
            mask={false}
            width={460}
            getContainer={false}
            rootStyle={{ position: "absolute" }}
          >
            {selectedNode && <NodeDetails node={selectedNode} topologyNodes={nodes} onSelect={select} />}
          </Drawer>
          </div>
          <div className="topology-legend" style={{ background: colors.bgCard, borderColor: colors.border, color: colors.textSecondary }}>
            <span><i style={{ border: `1px solid ${colors.textPrimary}`, background: `${colors.textPrimary}26` }} />Primary</span>
            <span><i style={{ border: `1px dashed ${colors.mirror}` }} />Mirror</span>
            <span style={{ color: colors.yellow }}>! Not in sync or role switched</span>
            <span style={{ color: colors.red }}>✕ Down</span>
            <span><i style={{ height: 0, borderTop: `2px dashed ${colors.green}` }} />Running queries</span>
            <span>Drag to move, scroll to zoom, click a node for details</span>
          </div>
        </div>
      </Card>
    </div>
  );
}
