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

import { useMemo } from "react";
import { Link } from "react-router-dom";
import { Button, Card, Space, Typography } from "antd";
import {
  DatabaseOutlined,
  ReloadOutlined,
  SafetyCertificateOutlined,
  WarningFilled,
} from "@ant-design/icons";
import { useApi } from "../hooks/useApi";
import { useLiveRefresh } from "../hooks/useLiveRefresh";
import { useTimeRange } from "../contexts/TimeRangeContext";
import { useTheme } from "../contexts/ThemeContext";
import {
  getAlerts,
  getClusterHealth,
  getClusterInfo,
  getClusterXIDAge,
  getLocks,
  getLiveMetrics,
  getSessionStats,
  getResourceGroups,
  getWorkloadQueues,
  getWorkloadRules,
  type AlertsResponse,
  type ResourceGroupsResponse,
  type WorkloadQueuesResponse,
  type WorkloadRulesResponse,
  type XIDAgeResponse,
} from "../api/client";
import ErrorAlert from "../components/ErrorAlert";
import DashboardFlow from "../components/DashboardFlow";
import { queuedQueries } from "../resourceGroups";
import { getColors } from "../theme";

const { Title } = Typography;

type StatusLevel = "healthy" | "warning" | "critical" | "unknown";

interface AttentionItem {
  key: string;
  title: string;
  value: string;
  detail: string;
  to: string;
  issue: string;
}

function plural(count: number, singular: string): string {
  return `${count} ${singular}${count === 1 ? "" : "s"}`;
}

function GuardrailCard({
  to,
  title,
  value,
  detail,
  tone,
}: {
  to: string;
  title: string;
  value: string;
  detail: string;
  tone: string;
}) {
  return (
    <Link to={to} className="dashboard-guardrail">
      <div className="dashboard-guardrail-title">{title}</div>
      <div className="dashboard-guardrail-value" style={{ color: tone }}>{value}</div>
      <div className="dashboard-guardrail-detail">{detail}</div>
    </Link>
  );
}

function DashboardGuardrails({
  alerts,
  rules,
  queues,
  groups,
  xidAge,
}: {
  alerts?: AlertsResponse | null;
  rules?: WorkloadRulesResponse | null;
  queues?: WorkloadQueuesResponse | null;
  groups?: ResourceGroupsResponse | null;
  xidAge?: XIDAgeResponse | null;
}) {
  const { mode } = useTheme();
  const colors = getColors(mode);
  const alertSummary = alerts?.summary;
  const ruleSummary = rules?.summary;
  const queueWaiters = queues?.supported
    ? queues.queues.reduce((total, queue) => total + (queue.usage?.waiters ?? 0), 0)
    : null;

  const alertTone = alertSummary?.critical
    ? colors.red
    : alertSummary?.warning
      ? colors.yellow
      : alertSummary
        ? colors.green
        : colors.textSecondary;
  const alertValue = alertSummary ? `${alertSummary.active} active` : "—";
  const alertDetail = alerts
    ? alerts.enabled
      ? `${plural(alerts.rules.length, "rule")} · ${alertSummary?.acknowledged ?? 0} acknowledged`
      : "Alerting is disabled"
    : "Loading alert state";

  const ruleTone = ruleSummary
    ? ruleSummary.errors > 0
      ? colors.yellow
      : ruleSummary.enabled > 0
        ? colors.green
        : colors.textSecondary
    : colors.textSecondary;
  const ruleValue = ruleSummary ? plural(ruleSummary.enabled, "rule") + " enabled" : "—";
  const ruleDetail = ruleSummary
    ? `${ruleSummary.dryRun} dry-run · ${ruleSummary.enforce} enforce${ruleSummary.errors > 0 ? ` · ${ruleSummary.errors} errors` : ""}`
    : "Loading workload rules";
  const queueTone = queueWaiters !== null && queueWaiters > 0 ? colors.yellow : queues?.supported ? colors.green : colors.textSecondary;
  const queueValue = queues?.supported
    ? plural(queues.queues.length, "queue")
    : queues
      ? "Not available"
      : "—";
  const queueDetail = queues?.supported
    ? `${queues.mode} mode · ${queueWaiters ?? 0} waiters`
    : queues?.message ?? "Resource queue information is unavailable";
  const waitingInGroups = groups ? queuedQueries(groups) : null;
  const xidPercent = xidAge?.maxWraparoundPercent;
  const xidTone = xidPercent === undefined
    ? colors.textSecondary
    : xidPercent >= 50
      ? colors.red
      : xidPercent >= 25
        ? colors.yellow
        : colors.green;
  const xidValue = xidPercent === undefined
    ? "—"
    : xidPercent === 0
      ? "0%"
      : xidPercent < 0.001
        ? `${xidPercent.toFixed(6)}%`
        : `${xidPercent.toFixed(2)}%`;
  const xidDetail = xidAge
    ? `max XID ${xidAge.maxXidAge.toLocaleString()} · max MXID ${xidAge.maxMxidAge.toLocaleString()} · ${plural(xidAge.databases.length, "database")}`
    : "Loading transaction ID age";

  return (
    <Card
      size="small"
      title={<Space size={8}><SafetyCertificateOutlined style={{ color: colors.textSecondary }} />Guardrails</Space>}
      extra={<span style={{ fontSize: 11, color: colors.textSecondary }}>Alerts · workload rules · resource management · XID/MXID</span>}
    >
      <div className="dashboard-guardrails-grid">
        <GuardrailCard to="/alerts" title="Alerts" value={alertValue} detail={alertDetail} tone={alertTone} />
        <GuardrailCard to="/workload-rules" title="Workload rules" value={ruleValue} detail={ruleDetail} tone={ruleTone} />
        {groups?.supported ? (
          <GuardrailCard
            to="/resource-groups"
            title="Resource groups"
            value={plural(groups.groups.length, "group")}
            detail={`${groups.mode} mode · ${waitingInGroups === null ? "queued queries unknown" : `${waitingInGroups} queued`}`}
            tone={waitingInGroups === null ? colors.textSecondary : waitingInGroups > 0 ? colors.yellow : colors.green}
          />
        ) : <GuardrailCard to="/resource-groups" title="Resource queues" value={queueValue} detail={queueDetail} tone={queueTone} />}
        <GuardrailCard to="/cluster?tab=xid" title="Transaction ID age" value={xidValue} detail={xidDetail} tone={xidTone} />
      </div>
    </Card>
  );
}

function DashboardAttention({
  title,
  items,
  warning,
}: {
  title: string;
  items: AttentionItem[];
  warning: boolean;
}) {
  const { mode } = useTheme();
  const colors = getColors(mode);
  const tone = warning ? colors.yellow : colors.red;

  return (
    <Card
      size="small"
      className={`dashboard-attention${warning ? " dashboard-attention-warning" : ""}`}
      style={{ marginBottom: 12 }}
      title={
        <Space size={8}>
          <WarningFilled style={{ color: tone }} />
          <span style={{ color: tone }}>{title}</span>
        </Space>
      }
      extra={
        <span className="dashboard-attention-extra" style={{ color: tone }}>
          {plural(items.length, "issue")} to review
        </span>
      }
    >
      <div className="dashboard-attention-grid">
        {items.map((item) => (
          <Link key={item.key} to={item.to} className="dashboard-attention-card">
            <div className="dashboard-attention-card-head">
              <WarningFilled className="dashboard-attention-icon" aria-hidden />
              <span className="dashboard-attention-label">{item.title}</span>
            </div>
            <div className="dashboard-attention-count">{item.value}</div>
            <div className="dashboard-attention-detail">{item.detail}</div>
          </Link>
        ))}
      </div>
    </Card>
  );
}

export default function DashboardPage() {
  const { mode } = useTheme();
  const colors = getColors(mode);
  const { refreshWindow } = useTimeRange();
  const healthApi = useApi((signal) => getClusterHealth({ signal }), []);
  // The current state of the hosts; the trend charts load their own range.
  const metricsApi = useApi((signal) => getLiveMetrics({ signal }), []);
  const sessionsApi = useApi((signal) => getSessionStats({ signal }), []);
  const locksApi = useApi((signal) => getLocks({ signal }), []);
  const alertsApi = useApi((signal) => getAlerts({ signal }), []);
  const rulesApi = useApi((signal) => getWorkloadRules({ signal }), []);
  const queuesApi = useApi((signal) => getWorkloadQueues({ signal }), []);
  const usesGroups = queuesApi.data !== null && !queuesApi.data.supported;
  const groupsApi = useApi((signal) => usesGroups ? getResourceGroups({ signal }) : Promise.resolve(null), [usesGroups]);
  const xidAgeApi = useApi((signal) => getClusterXIDAge({ signal }), []);
  const infoApi = useApi((signal) => getClusterInfo({ signal }), []);

  // The trend charts follow the time window, which live updates already move.
  const refreshLive = () => {
    healthApi.refresh();
    metricsApi.refresh();
    sessionsApi.refresh();
    locksApi.refresh();
    alertsApi.refresh();
    rulesApi.refresh();
    queuesApi.refresh();
    groupsApi.refresh();
    xidAgeApi.refresh();
    infoApi.refresh();
  };

  const refreshAll = () => {
    refreshLive();
    refreshWindow();
  };

  useLiveRefresh(refreshLive);

  const segments = healthApi.data?.segments ?? [];
  const frames = metricsApi.data?.frames ?? [];
  const sessionStats = sessionsApi.data?.stats ?? null;
  const locks = locksApi.data;
  const blockedSessions = locks?.summary.blockedSessions ?? null;
  const blockingChains = locks?.summary.blockingChains ?? null;
  const alertsSummary = alertsApi.data?.summary;
  const queueWaiters = queuesApi.data?.supported
    ? queuesApi.data.queues.reduce((total, queue) => total + (queue.usage?.waiters ?? 0), 0)
    : groupsApi.data ? queuedQueries(groupsApi.data) : null;

  const downCount = segments.filter((segment) => segment.status !== "u").length;
  const notSyncCount = segments.filter((segment) => segment.content >= 0 && segment.mode !== "s").length;
  const segmentHostCount = new Set(segments.filter((segment) => segment.content >= 0).map((segment) => segment.hostname)).size;
  const segmentCount = segments.filter((segment) => segment.content >= 0).length;
  const standby = segments.find((segment) => segment.content < 0 && segment.role === "m");
  const standbyHealthy = standby ? standby.status === "u" && standby.mode === "s" : true;

  const statusKnown = Boolean(healthApi.data && alertsApi.data && locksApi.data);
  let level: StatusLevel = "unknown";
  if (statusKnown) {
    if ((alertsSummary?.critical ?? 0) > 0 || downCount > 0) level = "critical";
    else if ((alertsSummary?.warning ?? 0) > 0 || notSyncCount > 0 || !standbyHealthy || (blockedSessions ?? 0) > 0 || (blockingChains ?? 0) > 0) level = "warning";
    else level = "healthy";
  }

  const attentionItems = useMemo<AttentionItem[]>(() => {
    const result: AttentionItem[] = [];
    if ((alertsSummary?.critical ?? 0) > 0) {
      result.push({
        key: "critical-alerts",
        title: "Critical alerts",
        value: String(alertsSummary?.critical ?? 0),
        detail: "Active alerts with critical severity",
        to: "/alerts",
        issue: plural(alertsSummary?.critical ?? 0, "critical alert"),
      });
    }
    if ((alertsSummary?.warning ?? 0) > 0) {
      result.push({
        key: "warning-alerts",
        title: "Warning alerts",
        value: String(alertsSummary?.warning ?? 0),
        detail: "Active alerts with warning severity",
        to: "/alerts",
        issue: plural(alertsSummary?.warning ?? 0, "warning alert"),
      });
    }
    if (downCount > 0) {
      result.push({
        key: "segments-down",
        title: "Segments down",
        value: String(downCount),
        detail: "Segment instances down in Cluster Health",
        to: "/cluster?tab=recovery",
        issue: `${plural(downCount, "segment")} down`,
      });
    }
    if (notSyncCount > 0) {
      result.push({
        key: "segments-not-in-sync",
        title: "Segments not in sync",
        value: String(notSyncCount),
        detail: "Primary/mirror replication is degraded",
        to: "/cluster?tab=recovery",
        issue: `${plural(notSyncCount, "segment")} not in sync`,
      });
    }
    if (standby && !standbyHealthy) {
      result.push({
        key: "standby-coordinator",
        title: "Standby coordinator",
        value: "1",
        detail: "Standby coordinator is not synchronized",
        to: "/cluster?tab=recovery",
        issue: "standby coordinator not synchronized",
      });
    }
    if ((blockedSessions ?? 0) > 0) {
      result.push({
        key: "blocked-sessions",
        title: "Blocked sessions",
        value: String(blockedSessions ?? 0),
        detail: "Sessions waiting on a lock",
        to: "/locks",
        issue: plural(blockedSessions ?? 0, "blocked session"),
      });
    }
    if ((blockingChains ?? 0) > 0) {
      result.push({
        key: "blocking-chains",
        title: "Blocking chains",
        value: String(blockingChains ?? 0),
        detail: "Lock chains blocking other sessions",
        to: "/locks",
        issue: plural(blockingChains ?? 0, "blocking chain"),
      });
    }
    return result;
  }, [alertsSummary, downCount, notSyncCount, standby, standbyHealthy, blockedSessions, blockingChains]);
  const issues = attentionItems.map((item) => item.issue);

  const statusLabel = level === "healthy"
    ? "All systems operational"
    : level === "warning"
      ? "Degraded"
      : level === "critical"
        ? "Attention needed"
        : "Loading cluster status…";
  const statusDetail = level === "healthy"
    ? `${plural(segmentHostCount, "segment host")} healthy · ${plural(segmentCount, "segment")} in sync · no active alerts · no blocked sessions`
    : level === "unknown"
      ? "Waiting for cluster, alert and lock status snapshots."
      : issues.join(" · ");
  const tone = level === "healthy" ? colors.green : level === "warning" ? colors.yellow : level === "critical" ? colors.red : colors.textSecondary;

  const dashboardApis = [healthApi, metricsApi, sessionsApi, locksApi, alertsApi, rulesApi, queuesApi, groupsApi, xidAgeApi, infoApi];
  const initialLoading = dashboardApis.some((api) => api.loading && !api.data);
  const refreshing = dashboardApis.some((api) => api.loading || api.refreshing);
  const error = healthApi.error ?? metricsApi.error ?? sessionsApi.error ?? locksApi.error ?? alertsApi.error ?? rulesApi.error ?? queuesApi.error ?? groupsApi.error ?? xidAgeApi.error ?? infoApi.error;
  const databaseInfo = infoApi.data;
  const databaseMeta = databaseInfo
    ? [
        databaseInfo.postgresVersion ? `PostgreSQL ${databaseInfo.postgresVersion}` : "",
        databaseInfo.build ? `build ${databaseInfo.build}` : "",
        databaseInfo.platform,
      ].filter(Boolean).join(" · ")
    : infoApi.loading
      ? "Reading database version…"
      : "Database version unavailable";

  return (
    <div>
      <div className="dashboard-title-row">
        <Title level={3} style={{ margin: 0 }}>Dashboard</Title>
        <Button icon={<ReloadOutlined />} onClick={refreshAll} loading={refreshing}>
          Refresh
        </Button>
        <div
          className="dashboard-database-info"
          title={databaseInfo?.raw ?? "Database deployment information"}
          aria-label="Database deployment"
        >
          <DatabaseOutlined style={{ color: colors.textSecondary }} />
          <span className="dashboard-database-kicker">Database</span>
          {databaseInfo ? (
            <>
              <span className="dashboard-database-name">{databaseInfo.system || "Database"}</span>
              <span className="dashboard-database-version">{databaseInfo.version || "—"}</span>
              <span className="dashboard-database-meta">{databaseMeta}</span>
            </>
          ) : (
            <span className="dashboard-database-meta">{databaseMeta}</span>
          )}
        </div>
      </div>

      <ErrorAlert error={error} />

      {level === "critical" || level === "warning" ? (
        <DashboardAttention
          title={statusLabel}
          items={attentionItems}
          warning={level === "warning"}
        />
      ) : (
        <section className="dashboard-statusbar" aria-label="Cluster status summary">
          <div className="dashboard-status-main">
            <span className="dashboard-status-dot" style={{ background: tone }} />
            <div>
              <div className="dashboard-status-title">{statusLabel}</div>
              <div className="dashboard-status-detail">{statusDetail}</div>
            </div>
          </div>
        </section>
      )}

      <DashboardFlow
        segments={segments}
        frames={frames}
        sessionStats={sessionStats}
        hiddenOwnSessions={sessionsApi.data?.hiddenOwn ?? 0}
        locks={locks}
        queueWaiters={queueWaiters}
        loading={initialLoading}
        error={null}
      />

      <DashboardGuardrails alerts={alertsApi.data} rules={rulesApi.data} queues={queuesApi.data} groups={groupsApi.data} xidAge={xidAgeApi.data} />

    </div>
  );
}
