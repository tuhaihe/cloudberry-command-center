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

import { useEffect, useMemo, useState, type ReactNode } from "react";
import { Link } from "react-router-dom";
import { Card, Empty, Input, Pagination, Space, Spin, Tooltip, Typography } from "antd";
import {
  ClusterOutlined,
  LockOutlined,
} from "@ant-design/icons";
import type {
  LocksResponse,
  MetricsTrendFrame,
  MetricsTrendHostPoint,
  SegmentInfo,
  SessionStat,
} from "../api/client";
import ErrorAlert from "./ErrorAlert";
import SegmentHostTrends from "./SegmentHostTrends";
import { useTheme } from "../contexts/ThemeContext";
import { getColors } from "../theme";
import { formatPercent } from "../format";
import { hostMemoryUsage, memorySourceHint } from "../hostMemory";

const { Text } = Typography;
const SMALL_CLUSTER_HOST_LIMIT = 8;
const LARGE_CLUSTER_PAGE_SIZE = 30;

interface HostGroup {
  hostname: string;
  segments: SegmentInfo[];
  down: number;
  notSync: number;
}

interface DashboardFlowProps {
  segments: SegmentInfo[];
  frames: MetricsTrendFrame[];
  sessionStats: SessionStat[];
  hiddenOwnSessions: number;
  locks?: LocksResponse | null;
  queueWaiters?: number | null;
  loading?: boolean;
  error?: Error | null;
}

function roleCode(role: string): string {
  return role === "p" ? "P" : "M";
}

function roleLabel(role: string): string {
  return role === "p" ? "Primary" : "Mirror";
}

function statusLabel(status: string): string {
  return status === "u" ? "Up" : "Down";
}

function normalizeState(state: string): string {
  return state
    .toLowerCase()
    .replace(/session_status_/i, "")
    .replace(/_/g, " ");
}

function prettyState(state: string): string {
  if (!state) return "Unknown";
  return state.charAt(0).toUpperCase() + state.slice(1);
}

function SegmentTile({ segment }: { segment: SegmentInfo }) {
  const { mode } = useTheme();
  const colors = getColors(mode);
  const down = segment.status !== "u";
  const notSync = segment.content >= 0 && segment.mode !== "s";
  const unhealthy = down || notSync;
  const roleAccent = segment.role === "p" ? colors.textPrimary : colors.mirror;
  const tone = down ? colors.red : notSync ? colors.yellow : roleAccent;
  const tint = down
    ? `${colors.red}14`
    : notSync
      ? colors.alertWarningBg
      : colors.bgCard;
  const status = statusLabel(segment.status);
  const sync = segment.content < 0 ? "" : segment.mode === "s" ? "synchronized" : "not in sync";
  const detail = `content ${segment.content} · ${roleLabel(segment.role)} · ${status} · ${segment.hostname}:${segment.port}${sync ? ` · ${sync}` : ""}`;

  return (
    <Tooltip title={detail}>
      <div
        className="dashboard-segment"
        style={{
          minWidth: 0,
          display: "flex",
          alignItems: "center",
          gap: 5,
          padding: "3px 6px 3px 4px",
          borderRadius: 5,
          border: `1px solid ${unhealthy ? tone : colors.border}`,
          background: tint,
        }}
      >
        <span
          className="dashboard-role-mark"
          style={{ background: `${roleAccent}1f`, color: roleAccent }}
        >
          {roleCode(segment.role)}
        </span>
        <span
          className="mono"
          style={{ fontSize: 12, fontWeight: 600, lineHeight: "16px", color: unhealthy ? tone : colors.textPrimary }}
        >
          {segment.content}
        </span>
        {unhealthy && (
          <span style={{ marginLeft: "auto", color: tone, fontSize: 10, fontWeight: 600, whiteSpace: "nowrap" }}>
            {down ? "down" : "not sync"}
          </span>
        )}
      </div>
    </Tooltip>
  );
}

function HostNode({ host, metric }: { host: HostGroup; metric?: MetricsTrendHostPoint }) {
  const { mode } = useTheme();
  const colors = getColors(mode);
  const hasDown = host.down > 0;
  const hasNotSync = host.notSync > 0;
  const healthy = !hasDown && !hasNotSync;
  const tone = hasDown ? colors.red : hasNotSync ? colors.yellow : colors.green;
  const statusText = hasDown ? `${host.down} down` : hasNotSync ? `${host.notSync} not in sync` : "Up";
  const memory = hostMemoryUsage(metric);

  return (
    <div
      className="dashboard-host"
      style={{
        minWidth: 0,
        border: `1px solid ${healthy ? colors.border : tone}`,
        borderRadius: 7,
        padding: "7px 9px",
        background: hasDown ? `${colors.red}14` : hasNotSync ? colors.alertWarningBg : colors.bgCode,
        boxShadow: healthy ? undefined : `inset 3px 0 0 ${tone}`,
      }}
    >
      <div className="dashboard-host-head">
        <span className="mono" style={{ fontSize: 13, fontWeight: 650, lineHeight: "18px", color: colors.textHeading }}>
          {host.hostname}
        </span>
        <span className="dashboard-host-metrics">
          {metric ? (
            <>
              <span title="CPU usage">CPU <b>{formatPercent(metric.cpuUsage * 100)}</b></span>
              <span title={memory ? memorySourceHint(memory.source) : "Memory usage not reported"}>
                {memory?.source === "query-rss" ? "RSS" : "MEM"} <b>{memory ? formatPercent(memory.percent) : "—"}</b>
              </span>
              <span title="Active queries">Q <b>{Math.round(metric.activeQueries).toLocaleString()}</b></span>
            </>
          ) : (
            <span title="No host metrics">—</span>
          )}
        </span>
        <span className="dashboard-host-state" style={{ color: healthy ? colors.textSecondary : tone }}>
          <span style={{ width: 7, height: 7, borderRadius: 7, background: tone, flexShrink: 0 }} />
          {statusText}
        </span>
      </div>
      <div className="dashboard-host-segments">
        {host.segments.map((segment) => <SegmentTile key={segment.dbid} segment={segment} />)}
      </div>
    </div>
  );
}

function CoordinatorNode({ segment, standby, metric }: { segment: SegmentInfo; standby?: boolean; metric?: MetricsTrendHostPoint }) {
  const { mode } = useTheme();
  const colors = getColors(mode);
  const up = segment.status === "u";
  const roleAccent = standby ? colors.textSecondary : colors.textPrimary;
  const tone = up ? roleAccent : colors.red;
  const memory = hostMemoryUsage(metric);

  return (
    <div
      style={{
        minWidth: 0,
        padding: "7px 9px",
        border: `1px solid ${up ? colors.border : colors.red}`,
        borderLeft: `3px solid ${tone}`,
        borderRadius: 7,
        background: up ? colors.bgCode : `${colors.red}14`,
      }}
    >
      <div className="dashboard-host-head">
        <span className="dashboard-role-mark" style={{ background: `${roleAccent}1f`, color: roleAccent }}>
          {standby ? "S" : "C"}
        </span>
        <span className="mono" style={{ fontSize: 13, fontWeight: 650, lineHeight: "18px", color: colors.textHeading }}>
          {segment.hostname}
        </span>
        <span className="dashboard-host-metrics">
          {metric ? (
            <>
              <span title="CPU usage">CPU <b>{formatPercent(metric.cpuUsage * 100)}</b></span>
              <span title={memory ? memorySourceHint(memory.source) : "Memory usage not reported"}>
                {memory?.source === "query-rss" ? "RSS" : "MEM"} <b>{memory ? formatPercent(memory.percent) : "—"}</b>
              </span>
              <span title="Active queries">Q <b>{Math.round(metric.activeQueries).toLocaleString()}</b></span>
            </>
          ) : (
            <span title="No host metrics">—</span>
          )}
        </span>
        <span className="dashboard-host-state" style={{ color: up ? colors.textSecondary : colors.red }}>
          <span style={{ width: 7, height: 7, borderRadius: 7, background: up ? colors.green : colors.red, flexShrink: 0 }} />
          {statusLabel(segment.status)}
        </span>
      </div>
      <div className="dashboard-coord-meta">
        <span style={{ color: tone, fontWeight: 600 }}>
          {standby ? "Standby coordinator" : "Primary coordinator"}
        </span>
        <span>port {segment.port}</span>
        {standby && <span>{segment.mode === "s" ? "synchronized" : "not in sync"}</span>}
      </div>
    </div>
  );
}

function LegendDot({ color }: { color: string }) {
  return <span style={{ width: 7, height: 7, borderRadius: 7, background: color, display: "inline-block" }} />;
}

function LayerHeader({
  title,
  subtitle,
  links,
}: {
  title: string;
  subtitle: string;
  links: ReactNode;
}) {
  return (
    <div className="dashboard-layer-head">
      <div style={{ minWidth: 0 }}>
        <span className="dashboard-layer-title">{title}</span>
        <span className="dashboard-layer-subtitle">{subtitle}</span>
      </div>
      <Space size={12} className="dashboard-layer-links">{links}</Space>
    </div>
  );
}

function Metric({
  label,
  value,
  hint,
  tone,
}: {
  label: string;
  value: string;
  hint?: string;
  tone?: string;
}) {
  return (
    <div className="dashboard-kpi">
      <div className="dashboard-kpi-label">{label}</div>
      <div className="dashboard-kpi-value" style={{ color: tone }}>{value}</div>
      {hint && <div className="dashboard-kpi-hint">{hint}</div>}
    </div>
  );
}

function SessionStateMix({ stats }: { stats: SessionStat[] }) {
  const { mode } = useTheme();
  const colors = getColors(mode);
  const merged = new Map<string, number>();
  for (const stat of stats) {
    const state = normalizeState(stat.state ?? "");
    merged.set(state, (merged.get(state) ?? 0) + (stat.count ?? 0));
  }
  const order = ["active", "blocked", "idle in transaction", "idle in transaction (aborted)", "idle", "background"];
  const states = Array.from(merged.entries())
    .map(([state, count]) => ({ state, count }))
    .sort((left, right) => {
      const leftIndex = order.indexOf(left.state);
      const rightIndex = order.indexOf(right.state);
      return (leftIndex < 0 ? 99 : leftIndex) - (rightIndex < 0 ? 99 : rightIndex);
    });
  const total = states.reduce((sum, item) => sum + item.count, 0);
  const toneFor = (state: string) => {
    if (state === "active") return colors.green;
    if (state === "blocked") return colors.red;
    if (state.startsWith("idle in transaction")) return colors.yellow;
    if (state === "idle") return colors.textSecondary;
    if (state === "background") return colors.mirror;
    return colors.borderActive;
  };

  if (total === 0) {
    return <div className="dashboard-session-empty">No sessions reported in the current snapshot.</div>;
  }

  return (
    <div className="dashboard-session-mix">
      <div className="dashboard-session-head">
        <span>Session states</span>
        <span className="dashboard-session-total">{total} sessions</span>
      </div>
      <div className="dashboard-session-bar" aria-label="Session state distribution">
        {states.filter((item) => item.count > 0).map((item) => (
          <span
            key={item.state}
            title={`${prettyState(item.state)}: ${item.count}`}
            style={{ flexGrow: item.count, background: toneFor(item.state) }}
          />
        ))}
      </div>
      <div className="dashboard-session-legend">
        {states.filter((item) => item.count > 0).map((item) => (
          <span key={item.state} className="dashboard-session-legend-item">
            <span style={{ width: 6, height: 6, borderRadius: 6, background: toneFor(item.state), display: "inline-block" }} />
            {prettyState(item.state)} <b>{item.count}</b>
          </span>
        ))}
      </div>
    </div>
  );
}

export default function DashboardFlow({
  segments,
  frames,
  sessionStats,
  hiddenOwnSessions,
  locks,
  queueWaiters,
  loading = false,
  error = null,
}: DashboardFlowProps) {
  const { mode } = useTheme();
  const colors = getColors(mode);
  const [hostFilter, setHostFilter] = useState("");
  const [hostPage, setHostPage] = useState(1);

  const { coordinator, standby, hosts, downCount, notSyncCount, segmentCount } = useMemo(() => {
    const coordinator = segments.find((segment) => segment.content < 0 && segment.role === "p");
    const standby = segments.find((segment) => segment.content < 0 && segment.role === "m");
    const byHost = new Map<string, HostGroup>();
    for (const segment of segments) {
      if (segment.content < 0) continue;
      let group = byHost.get(segment.hostname);
      if (!group) {
        group = { hostname: segment.hostname, segments: [], down: 0, notSync: 0 };
        byHost.set(segment.hostname, group);
      }
      group.segments.push(segment);
      if (segment.status !== "u") group.down++;
      if (segment.mode !== "s") group.notSync++;
    }
    const hosts = Array.from(byHost.values());
    for (const host of hosts) {
      host.segments.sort((left, right) => left.content - right.content || left.role.localeCompare(right.role));
    }
    hosts.sort((left, right) => left.hostname.localeCompare(right.hostname));
    return {
      coordinator,
      standby,
      hosts,
      downCount: segments.filter((segment) => segment.status !== "u").length,
      notSyncCount: segments.filter((segment) => segment.content >= 0 && segment.mode !== "s").length,
      segmentCount: segments.filter((segment) => segment.content >= 0).length,
    };
  }, [segments]);

  const latestFrame = frames[frames.length - 1];
  const latestHostMetrics = useMemo(() => {
    const map = new Map<string, MetricsTrendHostPoint>();
    for (const host of latestFrame?.hosts ?? []) map.set(host.hostName, host);
    return map;
  }, [latestFrame]);

  const activeQueries = latestFrame?.cluster.activeQueries ?? null;
  const totalSessions = sessionStats.reduce((sum, stat) => sum + (stat.count ?? 0), 0);
  const activeSessions = sessionStats.find((stat) => normalizeState(stat.state ?? "") === "active")?.count ?? null;
  const blockedSessions = locks?.summary.blockedSessions ?? null;
  const waitingLocks = locks?.summary.waitingLocks ?? null;
  const blockingChains = locks?.summary.blockingChains ?? null;
  const totalLocks = locks?.summary.totalLocks ?? null;
  const lockKnown = blockedSessions !== null && waitingLocks !== null;
  const lockClean = lockKnown && blockedSessions === 0 && waitingLocks === 0;
  const lockStateColor = lockKnown ? (lockClean ? colors.green : colors.yellow) : colors.textSecondary;
  const lockStateText = lockKnown ? (lockClean ? "No contention" : "Inspect locks") : "Waiting for lock data";

  const coordinatorMetric = coordinator
    ? latestHostMetrics.get(coordinator.hostname) ??
      latestFrame?.hosts.find((host) => host.segindex.some((index) => index < 0))
    : latestFrame?.hosts.find((host) => host.segindex.some((index) => index < 0));
  const standbyMetric = standby ? latestHostMetrics.get(standby.hostname) : undefined;

  const isLargeCluster = hosts.length > SMALL_CLUSTER_HOST_LIMIT;
  const hostFilterText = hostFilter.trim().toLowerCase();
  const filteredHosts = useMemo(() => {
    if (!hostFilterText) return hosts;
    return hosts.filter(
      (host) =>
        host.hostname.toLowerCase().includes(hostFilterText) ||
        host.segments.some(
          (segment) =>
            String(segment.content) === hostFilterText ||
            `${roleCode(segment.role)}${segment.content}`.toLowerCase() === hostFilterText,
        ),
    );
  }, [hostFilterText, hosts]);
  const totalPages = Math.max(1, Math.ceil(filteredHosts.length / LARGE_CLUSTER_PAGE_SIZE));
  const safePage = Math.min(hostPage, totalPages);
  const visibleHosts = isLargeCluster
    ? filteredHosts.slice((safePage - 1) * LARGE_CLUSTER_PAGE_SIZE, safePage * LARGE_CLUSTER_PAGE_SIZE)
    : hosts;

  useEffect(() => {
    setHostPage(1);
  }, [hostFilter]);

  return (
    <Card
      className="dashboard-system-flow"
      style={{ marginBottom: 16 }}
      title={
        <Space size={8} align="center">
          <ClusterOutlined style={{ color: colors.primary }} />
          <span>Cluster overview</span>
        </Space>
      }
      extra={
        <Space wrap size={[12, 4]}>
          <Text type="secondary" style={{ fontSize: 12 }}>
            {hosts.length} host{hosts.length === 1 ? "" : "s"} · {segmentCount} segment{segmentCount === 1 ? "" : "s"}
          </Text>
        </Space>
      }
    >
      <ErrorAlert error={error} />
      <Spin spinning={loading}>
        <div className="dashboard-flow">
          <section className="dashboard-flow-step">
            <div className="dashboard-flow-content">
              <LayerHeader
                title="Query requests"
                subtitle="What clients are asking the cluster to do"
                links={
                  <>
                    <Link to="/queries">Queries →</Link>
                    <Link to="/sessions">Sessions →</Link>
                  </>
                }
              />
              <div className="dashboard-kpi-grid">
                <Metric label="Active queries" value={activeQueries === null ? "—" : activeQueries.toLocaleString()} hint="currently executing" />
                <Metric
                  label="Active sessions"
                  value={activeSessions === null ? "—" : activeSessions.toLocaleString()}
                  hint={`${totalSessions.toLocaleString()} total sessions${hiddenOwnSessions > 0 ? `, ${hiddenOwnSessions} of Command Center hidden` : ""}`}
                />
                <Metric
                  label="Blocked sessions"
                  value={blockedSessions === null ? "—" : blockedSessions.toLocaleString()}
                  hint={blockedSessions && blockedSessions > 0 ? "needs attention" : "no lock blocking"}
                  tone={blockedSessions && blockedSessions > 0 ? colors.red : undefined}
                />
                <Metric
                  label="Queue waiters"
                  value={queueWaiters === null || queueWaiters === undefined ? "—" : queueWaiters.toLocaleString()}
                  hint="resource queue waiters"
                />
              </div>
              <SessionStateMix stats={sessionStats} />
            </div>
          </section>

          <section className="dashboard-flow-step">
            <div className="dashboard-flow-content">
              <LayerHeader
                title="Coordinator"
                subtitle="Connection, planning and lock coordination"
                links={
                  <>
                    <Link to="/hosts">Hosts →</Link>
                    <Link to="/locks">Locks →</Link>
                  </>
                }
              />
              <div className="dashboard-coord-grid">
                <div className="dashboard-coord-nodes">
                  {coordinator ? (
                    <CoordinatorNode segment={coordinator} metric={coordinatorMetric} />
                  ) : (
                    <Text type="secondary">No coordinator reported</Text>
                  )}
                  {standby ? (
                    <CoordinatorNode segment={standby} standby metric={standbyMetric} />
                  ) : (
                    <Text type="secondary">No standby coordinator reported</Text>
                  )}
                </div>
                <div className="dashboard-lock-panel">
                  <div className="dashboard-lock-title">
                    <LockOutlined />
                    <span>Lock coordination</span>
                    <span className="dashboard-lock-state" style={{ color: lockStateColor }}>
                      <LegendDot color={lockStateColor} />
                      {lockStateText}
                    </span>
                  </div>
                  <div className="dashboard-lock-grid">
                    <span><b>{blockedSessions === null ? "—" : blockedSessions}</b> blocked</span>
                    <span><b>{blockingChains === null ? "—" : blockingChains}</b> blocking chains</span>
                    <span><b>{waitingLocks === null ? "—" : waitingLocks}</b> waiting locks</span>
                    <span><b>{totalLocks === null ? "—" : totalLocks}</b> total locks</span>
                  </div>
                </div>
              </div>
            </div>
          </section>

          <section className="dashboard-flow-step">
            <div className="dashboard-flow-content">
              <LayerHeader
                title="Segment hosts"
                subtitle="Storage and execution workers"
                links={<><Link to="/cluster">Cluster details →</Link><Link to="/hosts">Hosts →</Link></>}
              />
              {hosts.length === 0 ? (
                <Empty description="No segment host data available" style={{ margin: "16px 0" }} />
              ) : (
                <>
                  <div className="dashboard-host-summary">
                    <span><LegendDot color={downCount > 0 ? colors.red : colors.green} /> {hosts.length - hosts.filter((host) => host.down > 0).length}/{hosts.length} hosts up</span>
                    <span><LegendDot color={notSyncCount > 0 ? colors.yellow : colors.green} /> {notSyncCount} not in sync</span>
                    <span className="dashboard-legend-sep">|</span>
                    <span><LegendDot color={colors.textPrimary} /> Primary</span>
                    <span><LegendDot color={colors.mirror} /> Mirror</span>
                  </div>
                  {isLargeCluster && (
                    <div className="dashboard-large-toolbar">
                      <Input
                        allowClear
                        placeholder="Filter host or segment (e.g. sdw1, P0)"
                        value={hostFilter}
                        onChange={(event) => setHostFilter(event.target.value)}
                        style={{ width: 300 }}
                      />
                      <Text type="secondary" style={{ fontSize: 12 }}>
                        Large-cluster view · {filteredHosts.length} of {hosts.length} hosts · {LARGE_CLUSTER_PAGE_SIZE} per page · topology links hidden
                      </Text>
                    </div>
                  )}
                  <div className={`dashboard-hosts-layout${isLargeCluster ? " dashboard-hosts-layout--large" : ""}`}>
                    <div className="dashboard-hosts-main">
                      {visibleHosts.length === 0 ? (
                        <Empty description="No host or segment matches the filter" style={{ margin: "24px 0" }} />
                      ) : (
                        <div className="dashboard-hosts-grid">
                          {visibleHosts.map((host) => (
                            <HostNode key={host.hostname} host={host} metric={latestHostMetrics.get(host.hostname)} />
                          ))}
                        </div>
                      )}
                      {isLargeCluster && filteredHosts.length > LARGE_CLUSTER_PAGE_SIZE && (
                        <div style={{ display: "flex", justifyContent: "flex-end", marginTop: 12 }}>
                          <Pagination
                            size="small"
                            current={safePage}
                            pageSize={LARGE_CLUSTER_PAGE_SIZE}
                            total={filteredHosts.length}
                            showSizeChanger={false}
                            onChange={setHostPage}
                            showTotal={(total, range) => `${range[0]}-${range[1]} of ${total} hosts`}
                          />
                        </div>
                      )}
                    </div>
                    <SegmentHostTrends frames={frames} />
                  </div>
                </>
              )}
            </div>
          </section>
        </div>
      </Spin>
    </Card>
  );
}
