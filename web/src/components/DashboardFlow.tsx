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

import { useMemo, type ReactNode } from "react";
import { Link } from "react-router-dom";
import { Card, Space, Spin, Typography } from "antd";
import { ClusterOutlined } from "@ant-design/icons";
import type {
  LocksResponse,
  MetricsTrendFrame,
  SegmentInfo,
  SessionStat,
} from "../api/client";
import ErrorAlert from "./ErrorAlert";
import SegmentHostTrends from "./SegmentHostTrends";
import { useTheme } from "../contexts/ThemeContext";
import { getColors } from "../theme";
import { formatPercent } from "../format";
import { hostMemoryUsage } from "../hostMemory";
import { segmentHostProblems } from "../topology";

const { Text } = Typography;
/** Hosts with problems that the Dashboard names; the topology map shows all. */
const PROBLEM_HOST_LIMIT = 5;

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

/** Without node metrics only the memory of queries is known; do not call that host memory. */
function memoryText(memory: NonNullable<ReturnType<typeof hostMemoryUsage>>): string {
  return `${memory.source === "query-rss" ? "query memory" : "memory"} ${formatPercent(memory.percent)}`;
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

  const { coordinator, standby, hostCount, segmentCount, downCount, notSyncCount } = useMemo(() => {
    const workers = segments.filter((segment) => segment.content >= 0);
    return {
      coordinator: segments.find((segment) => segment.content < 0 && segment.role === "p"),
      standby: segments.find((segment) => segment.content < 0 && segment.role === "m"),
      hostCount: new Set(workers.map((segment) => segment.hostname)).size,
      segmentCount: workers.length,
      downCount: workers.filter((segment) => segment.status !== "u").length,
      notSyncCount: workers.filter((segment) => segment.status === "u" && segment.mode !== "s").length,
    };
  }, [segments]);
  const problems = useMemo(() => segmentHostProblems(segments), [segments]);

  const latestFrame = frames[frames.length - 1];
  const activeQueries = latestFrame?.cluster.activeQueries ?? null;
  const totalSessions = sessionStats.reduce((sum, stat) => sum + (stat.count ?? 0), 0);
  const activeSessions = sessionStats.find((stat) => normalizeState(stat.state ?? "") === "active")?.count ?? null;
  const blockedSessions = locks?.summary.blockedSessions ?? null;
  const waitingLocks = locks?.summary.waitingLocks ?? null;
  const blockingChains = locks?.summary.blockingChains ?? null;
  const lockHint = blockedSessions || waitingLocks
    ? `${waitingLocks ?? 0} waiting locks, ${blockingChains ?? 0} blocking chains`
    : "no lock blocking";

  const coordinatorMetric = latestFrame?.hosts.find(
    (host) => host.hostName === coordinator?.hostname || host.segindex.some((index) => index < 0),
  );
  const coordinatorMemory = hostMemoryUsage(coordinatorMetric);
  const segmentHostNames = new Set(segments.filter((segment) => segment.content >= 0).map((segment) => segment.hostname));
  const busiestHost = (latestFrame?.hosts ?? [])
    .filter((host) => segmentHostNames.has(host.hostName))
    .reduce<MetricsTrendFrame["hosts"][number] | null>((top, host) => (!top || host.cpuUsage > top.cpuUsage ? host : top), null);
  const busiestMemory = hostMemoryUsage(busiestHost ?? undefined);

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
            {hostCount} segment host{hostCount === 1 ? "" : "s"} · {segmentCount} segment{segmentCount === 1 ? "" : "s"}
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
                    <Link to="/locks">Locks →</Link>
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
                  hint={lockHint}
                  tone={blockedSessions && blockedSessions > 0 ? colors.red : undefined}
                />
                <Metric
                  label="Queue waiters"
                  value={queueWaiters === null || queueWaiters === undefined ? "—" : queueWaiters.toLocaleString()}
                  hint="in resource queues or groups"
                />
              </div>
              <SessionStateMix stats={sessionStats} />
            </div>
          </section>

          <section className="dashboard-flow-step">
            <div className="dashboard-flow-content">
              <LayerHeader
                title="Cluster"
                subtitle="Coordinators and segment hosts"
                links={
                  <>
                    <Link to="/topology">Topology map →</Link>
                    <Link to="/cluster">Cluster details →</Link>
                    <Link to="/hosts">Hosts →</Link>
                  </>
                }
              />
              <div className="dashboard-kpi-grid">
                <Metric
                  label="Coordinator"
                  value={!coordinator ? "—" : coordinator.status === "u" ? "Up" : "Down"}
                  hint={!coordinator ? "not reported" : [
                    coordinator.hostname,
                    coordinatorMetric && `CPU ${formatPercent(coordinatorMetric.cpuUsage * 100)}`,
                    coordinatorMemory && memoryText(coordinatorMemory),
                  ].filter(Boolean).join(" · ")}
                  tone={coordinator && coordinator.status !== "u" ? colors.red : undefined}
                />
                <Metric
                  label="Standby coordinator"
                  value={!standby ? "None" : standby.status !== "u" ? "Down" : standby.mode === "s" ? "In sync" : "Not in sync"}
                  hint={standby?.hostname ?? "no standby reported"}
                  tone={!standby ? undefined : standby.status !== "u" ? colors.red : standby.mode !== "s" ? colors.yellow : undefined}
                />
                <Metric
                  label="Segments up"
                  value={segmentCount === 0 ? "—" : `${segmentCount - downCount} / ${segmentCount}`}
                  hint={segmentCount === 0 ? "not reported" : notSyncCount > 0 ? `${notSyncCount} not in sync` : downCount > 0 ? `${downCount} down` : "all in sync"}
                  tone={downCount > 0 ? colors.red : notSyncCount > 0 ? colors.yellow : undefined}
                />
                <Metric
                  label="Highest segment host CPU"
                  value={busiestHost ? formatPercent(busiestHost.cpuUsage * 100) : "—"}
                  hint={!busiestHost ? "no host metrics" : [
                    busiestHost.hostName,
                    busiestMemory && memoryText(busiestMemory),
                  ].filter(Boolean).join(" · ")}
                />
              </div>
              {problems.length > 0 && (
                <ul className="dashboard-problem-hosts" aria-label="Segment hosts with problems">
                  {problems.slice(0, PROBLEM_HOST_LIMIT).map((host) => (
                    <li key={host.hostname} style={{ borderLeftColor: host.down ? colors.red : colors.yellow }}>
                      <b className="mono">{host.hostname}</b>
                      <span>{host.text}</span>
                    </li>
                  ))}
                  {problems.length > PROBLEM_HOST_LIMIT && (
                    <li style={{ borderLeftColor: "transparent" }}>
                      <Link to="/topology">{problems.length - PROBLEM_HOST_LIMIT} more on the topology map →</Link>
                    </li>
                  )}
                </ul>
              )}
              <div style={{ marginTop: 12 }}>
                <SegmentHostTrends />
              </div>
            </div>
          </section>
        </div>
      </Spin>
    </Card>
  );
}
