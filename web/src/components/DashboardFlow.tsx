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
  /** null until the sessions are known. */
  sessionStats: SessionStat[] | null;
  hiddenOwnSessions: number;
  locks?: LocksResponse | null;
  queueWaiters?: number | null;
  loading?: boolean;
  error?: Error | null;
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
  hint?: ReactNode;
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
  const countSessions = (matches: (state: string) => boolean) =>
    (sessionStats ?? []).reduce((sum, stat) => sum + (matches(stat.state) ? stat.count : 0), 0);
  const totalSessions = countSessions(() => true);
  const activeSessions = sessionStats && countSessions((state) => state === "active");
  // Such a session keeps its locks and holds back VACUUM.
  const idleInTransaction = countSessions((state) => state.startsWith("idle in transaction"));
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
                  hint={
                    <>
                      {totalSessions.toLocaleString()} total sessions
                      {idleInTransaction > 0 && (
                        <span style={{ color: colors.yellow }}> · {idleInTransaction.toLocaleString()} idle in transaction</span>
                      )}
                      {hiddenOwnSessions > 0 && ` · ${hiddenOwnSessions} of Command Center hidden`}
                    </>
                  }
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
                      <Link to="/cluster?tab=recovery">Repair →</Link>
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
