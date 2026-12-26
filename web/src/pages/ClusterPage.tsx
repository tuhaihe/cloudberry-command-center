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

import type { ReactNode } from "react";
import { Link, useSearchParams } from "react-router-dom";
import { Table, Card, Typography, Button, Space, Tag, Tabs } from "antd";
import { ReloadOutlined } from "@ant-design/icons";
import { useApi } from "../hooks/useApi";
import { useLiveRefresh } from "../hooks/useLiveRefresh";
import {
  getClusterHealth,
  getClusterReplication,
  getClusterXIDAge,
  type SegmentInfo,
  type ReplicationStream,
  type XIDAgeDatabase,
} from "../api/client";
import ErrorAlert from "../components/ErrorAlert";
import FailoverHistoryTab from "./FailoverHistoryTab";
import ProbesTab from "./ProbesTab";
import ResizeTab from "./ResizeTab";

const { Title, Text } = Typography;

function formatNumber(value: number | null | undefined): string {
  return value === null || value === undefined ? "—" : value.toLocaleString();
}

function formatPercent(value: number | null | undefined): string {
  if (value === null || value === undefined) return "—";
  if (value === 0) return "0%";
  if (value < 0.001) return `${value.toFixed(6)}%`;
  if (value < 1) return `${value.toFixed(4)}%`;
  return `${value.toFixed(2)}%`;
}

function formatLag(seconds: number | null | undefined): string {
  if (seconds === null || seconds === undefined) return "—";
  if (seconds < 1) return `${(seconds * 1000).toFixed(2)} ms`;
  if (seconds < 60) return `${seconds.toFixed(2)} s`;
  return `${(seconds / 60).toFixed(1)} min`;
}

function xidTone(percent: number | null | undefined): string {
  if (percent === null || percent === undefined) return "var(--cc-text-secondary)";
  if (percent >= 50) return "var(--cc-red)";
  if (percent >= 25) return "var(--cc-yellow)";
  return "var(--cc-green)";
}

function SummaryItem({
  label,
  value,
  color,
}: {
  label: string;
  value: ReactNode;
  color?: string;
}) {
  return (
    <div>
      <div style={{ fontSize: 12, color: "var(--cc-text-secondary)" }}>{label}</div>
      <div style={{ fontSize: 24, fontWeight: "bold", color }}>{value}</div>
    </div>
  );
}

export default function ClusterPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  const tab = searchParams.get("tab");
  const activeTab =
    tab === "replication" || tab === "xid" || tab === "failover" || tab === "probes" || tab === "resize" ? tab : "topology";
  const setActiveTab = (key: string) => {
    const next = new URLSearchParams(searchParams);
    next.set("tab", key);
    setSearchParams(next, { replace: true });
  };
  const clusterHealth = useApi((signal) => getClusterHealth({ signal }), []);
  const xidAge = useApi((signal) => getClusterXIDAge({ signal }), []);
  const replication = useApi((signal) => getClusterReplication({ signal }), []);

  const refreshAll = () => {
    clusterHealth.refresh();
    xidAge.refresh();
    replication.refresh();
  };
  useLiveRefresh(refreshAll);

  const statusColor = (status: string) => {
    return status === "u" ? "green" : "red";
  };

  const statusLabel = (status: string) => {
    return status === "u" ? "Up" : "Down";
  };

  const roleLabel = (role: string) => {
    return role === "p" ? "Primary" : "Mirror";
  };

  // gp_segment_configuration.mode is 's' (synchronized) or 'n' (not in sync).
  const isSynchronizedMode = (mode: string) => mode === "s";

  const modeColor = (mode: string) => {
    return isSynchronizedMode(mode) ? "blue" : "orange";
  };

  const modeLabel = (mode: string) => {
    return isSynchronizedMode(mode) ? "Synchronized" : "Not In Sync";
  };

  const columns = [
    {
      title: "DBID",
      dataIndex: "dbid",
      key: "dbid",
      width: 80,
      sorter: (a: SegmentInfo, b: SegmentInfo) => a.dbid - b.dbid,
    },
    {
      title: "Content",
      dataIndex: "content",
      key: "content",
      width: 100,
      sorter: (a: SegmentInfo, b: SegmentInfo) => a.content - b.content,
    },
    {
      title: "Role",
      dataIndex: "role",
      key: "role",
      width: 100,
      render: (role: string) => roleLabel(role),
    },
    {
      title: "Preferred Role",
      dataIndex: "preferredRole",
      key: "preferredRole",
      width: 120,
      render: (role: string) => roleLabel(role),
    },
    {
      title: "Status",
      dataIndex: "status",
      key: "status",
      width: 100,
      render: (status: string) => (
        <Tag color={statusColor(status)}>{statusLabel(status)}</Tag>
      ),
      sorter: (a: SegmentInfo, b: SegmentInfo) =>
        (b.status === "u" ? 1 : 0) - (a.status === "u" ? 1 : 0),
    },
    {
      title: "Mode",
      dataIndex: "mode",
      key: "mode",
      width: 120,
      render: (mode: string, record: SegmentInfo) =>
        record.content < 0 ? (
          <Tag>N/A</Tag>
        ) : (
          <Tag color={modeColor(mode)}>{modeLabel(mode)}</Tag>
        ),
    },
    {
      title: "Hostname",
      dataIndex: "hostname",
      key: "hostname",
      width: 150,
    },
    {
      title: "Address",
      dataIndex: "address",
      key: "address",
      width: 150,
    },
    {
      title: "Port",
      dataIndex: "port",
      key: "port",
      width: 80,
    },
    {
      title: "Data Directory",
      dataIndex: "datadir",
      key: "datadir",
      width: 200,
    },
  ];

  // Calculate cluster health summary
  const segments = clusterHealth.data?.segments || [];
  const totalSegments = segments.length;
  const downSegments = segments.filter((s) => s.status === "d").length;
  const notInSyncSegments = segments.filter(
    (s) => s.content >= 0 && !isSynchronizedMode(s.mode)
  ).length;
  const unbalanced = segments.filter(
    (s) => s.role !== s.preferredRole
  ).length;

  const replicationColumns = [
    {
      title: "Content",
      dataIndex: "content",
      key: "content",
      width: 120,
      render: (content: number) => (content < 0 ? "Coordinator" : content),
      sorter: (a: ReplicationStream, b: ReplicationStream) => a.content - b.content,
    },
    {
      title: "Primary",
      dataIndex: "primaryHost",
      key: "primaryHost",
      width: 130,
    },
    {
      title: "Mirror",
      dataIndex: "mirrorHost",
      key: "mirrorHost",
      width: 130,
    },
    {
      title: "State",
      dataIndex: "state",
      key: "state",
      width: 120,
      render: (state: string) => (
        <Tag color={state === "streaming" ? "green" : "orange"}>{state || "—"}</Tag>
      ),
    },
    {
      title: "Sync State",
      dataIndex: "syncState",
      key: "syncState",
      width: 110,
      render: (syncState: string) => (
        <Tag color={syncState === "sync" ? "blue" : "orange"}>{syncState || "—"}</Tag>
      ),
    },
    {
      title: "Sync Error",
      dataIndex: "syncError",
      key: "syncError",
      width: 150,
      render: (error: string) => error || "—",
    },
    {
      title: "Write Lag",
      dataIndex: "writeLagSeconds",
      key: "writeLagSeconds",
      width: 110,
      render: (value: number | null) => formatLag(value),
      sorter: (a: ReplicationStream, b: ReplicationStream) =>
        (a.writeLagSeconds ?? -1) - (b.writeLagSeconds ?? -1),
    },
    {
      title: "Flush Lag",
      dataIndex: "flushLagSeconds",
      key: "flushLagSeconds",
      width: 110,
      render: (value: number | null) => formatLag(value),
      sorter: (a: ReplicationStream, b: ReplicationStream) =>
        (a.flushLagSeconds ?? -1) - (b.flushLagSeconds ?? -1),
    },
    {
      title: "Replay Lag",
      dataIndex: "replayLagSeconds",
      key: "replayLagSeconds",
      width: 110,
      render: (value: number | null) => formatLag(value),
      sorter: (a: ReplicationStream, b: ReplicationStream) =>
        (a.replayLagSeconds ?? -1) - (b.replayLagSeconds ?? -1),
    },
    {
      title: "Sent LSN",
      dataIndex: "sentLsn",
      key: "sentLsn",
      width: 120,
    },
    {
      title: "Replay LSN",
      dataIndex: "replayLsn",
      key: "replayLsn",
      width: 120,
    },
  ];

  const xidColumns = [
    {
      title: "Database",
      dataIndex: "database",
      key: "database",
      render: (database: string) => <code>{database}</code>,
    },
    {
      title: "XID Age",
      dataIndex: "xidAge",
      key: "xidAge",
      render: (value: number) => formatNumber(value),
      sorter: (a: XIDAgeDatabase, b: XIDAgeDatabase) => a.xidAge - b.xidAge,
    },
    {
      title: "MXID Age",
      dataIndex: "mxidAge",
      key: "mxidAge",
      render: (value: number) => formatNumber(value),
      sorter: (a: XIDAgeDatabase, b: XIDAgeDatabase) => a.mxidAge - b.mxidAge,
    },
    {
      title: "Wraparound",
      dataIndex: "wraparoundPercent",
      key: "wraparoundPercent",
      render: (value: number) => (
        <span style={{ color: xidTone(value), fontWeight: 600 }}>{formatPercent(value)}</span>
      ),
      sorter: (a: XIDAgeDatabase, b: XIDAgeDatabase) =>
        a.wraparoundPercent - b.wraparoundPercent,
    },
    {
      title: "Remaining Transactions",
      dataIndex: "remaining",
      key: "remaining",
      render: (value: number) => formatNumber(value),
      sorter: (a: XIDAgeDatabase, b: XIDAgeDatabase) => a.remaining - b.remaining,
    },
  ];

  const topologyTab = (
    <>
      <ErrorAlert error={clusterHealth.error} />
      <Card style={{ marginBottom: 16 }}>
        <Space direction="vertical" style={{ width: "100%" }}>
          <div style={{ display: "flex", gap: 32 }}>
            <SummaryItem label="Total Segments" value={totalSegments} />
            <SummaryItem
              label="Down Segments"
              value={downSegments}
              color={downSegments > 0 ? "var(--cc-red)" : "var(--cc-green)"}
            />
            <SummaryItem
              label="Not In Sync"
              value={notInSyncSegments}
              color={notInSyncSegments > 0 ? "var(--cc-yellow)" : "var(--cc-green)"}
            />
            <SummaryItem
              label="Unbalanced"
              value={unbalanced}
              color={unbalanced > 0 ? "var(--cc-yellow)" : "var(--cc-green)"}
            />
          </div>
          <Button
            icon={<ReloadOutlined />}
            onClick={clusterHealth.refresh}
            loading={clusterHealth.loading}
          >
            Refresh
          </Button>
        </Space>
      </Card>

      <Card>
        <Table
          columns={columns}
          dataSource={segments}
          loading={clusterHealth.loading}
          pagination={{ pageSize: 20, showSizeChanger: true }}
          rowKey={(record) => record.dbid}
          scroll={{ x: 1200 }}
          size="small"
        />
      </Card>
    </>
  );

  const replicationSummary = replication.data?.summary;
  const hasReplayLagSample = (replication.data?.streams ?? []).some(
    (stream) => stream.replayLagSeconds !== null
  );
  const replicationTab = (
    <>
      <ErrorAlert error={replication.error} />
      <Card style={{ marginBottom: 16 }}>
        <Space direction="vertical" style={{ width: "100%" }}>
          <div style={{ display: "flex", flexWrap: "wrap", gap: 32 }}>
            <SummaryItem label="WAL Streams" value={replicationSummary?.streams ?? "—"} />
            <SummaryItem
              label="Streaming"
              value={replicationSummary?.streaming ?? "—"}
              color={(replicationSummary?.streaming ?? 0) === (replicationSummary?.streams ?? 0) ? "var(--cc-green)" : "var(--cc-yellow)"}
            />
            <SummaryItem
              label="Synchronized"
              value={replicationSummary?.synchronized ?? "—"}
              color={(replicationSummary?.notSynchronized ?? 0) > 0 ? "var(--cc-yellow)" : "var(--cc-green)"}
            />
            <SummaryItem
              label="Not Synchronized"
              value={replicationSummary?.notSynchronized ?? "—"}
              color={(replicationSummary?.notSynchronized ?? 0) > 0 ? "var(--cc-yellow)" : "var(--cc-green)"}
            />
            <SummaryItem
              label="Max Replay Lag"
              value={hasReplayLagSample ? formatLag(replicationSummary?.maxReplayLagSeconds) : "—"}
              color={(replicationSummary?.maxReplayLagSeconds ?? 0) > 60 ? "var(--cc-yellow)" : undefined}
            />
          </div>
          <Text type="secondary">
            Lag is measured from the latest WAL position acknowledged by each primary or coordinator.
            A dash means no lag sample is available yet.
          </Text>
          <Button
            icon={<ReloadOutlined />}
            onClick={replication.refresh}
            loading={replication.loading}
          >
            Refresh
          </Button>
        </Space>
      </Card>

      <Card>
        <Table
          columns={replicationColumns}
          dataSource={replication.data?.streams || []}
          loading={replication.loading}
          rowKey={(record) => record.content}
          pagination={{ pageSize: 20, showSizeChanger: true }}
          scroll={{ x: 1420 }}
          size="small"
        />
      </Card>
    </>
  );

  const xidTab = (
    <>
      <ErrorAlert error={xidAge.error} />
      <Card style={{ marginBottom: 16 }}>
        <Space direction="vertical" style={{ width: "100%" }}>
          <div style={{ display: "flex", flexWrap: "wrap", gap: 32 }}>
            <SummaryItem
              label="Max XID Age"
              value={formatNumber(xidAge.data?.maxXidAge)}
              color={xidTone(xidAge.data?.maxWraparoundPercent)}
            />
            <SummaryItem
              label="Max MXID Age"
              value={formatNumber(xidAge.data?.maxMxidAge)}
              color={xidTone(xidAge.data?.maxWraparoundPercent)}
            />
            <SummaryItem
              label="Wraparound Budget Used"
              value={formatPercent(xidAge.data?.maxWraparoundPercent)}
              color={xidTone(xidAge.data?.maxWraparoundPercent)}
            />
            <SummaryItem label="Databases" value={xidAge.data?.databases?.length ?? "—"} />
            <SummaryItem
              label="Wraparound Limit"
              value={formatNumber(xidAge.data?.wraparoundLimit)}
            />
          </div>
          <Text type="secondary">
            Worst XID/MXID age per database, computed on each coordinator/segment host. All
            databases are included, including template databases; age is cumulative, not a
            time-window metric. Alerts start at 50% of the wraparound limit unless configured
            otherwise.
          </Text>
          <Button
            icon={<ReloadOutlined />}
            onClick={xidAge.refresh}
            loading={xidAge.loading}
          >
            Refresh
          </Button>
        </Space>
      </Card>

      <Card>
        <Table
          columns={xidColumns}
          dataSource={xidAge.data?.databases || []}
          loading={xidAge.loading}
          rowKey={(record) => record.database}
          pagination={{ pageSize: 20, showSizeChanger: true }}
          size="small"
        />
      </Card>
    </>
  );

  return (
    <div>
      <Title level={3}>Cluster Health</Title>
      <Link to="/config-advisor">Compare settings across hosts in Config Advisor →</Link>

      <Tabs
        activeKey={activeTab}
        onChange={setActiveTab}
        items={[
          { key: "topology", label: "Topology", children: topologyTab },
          { key: "replication", label: "Replication", children: replicationTab },
          { key: "failover", label: "Failover history", children: <FailoverHistoryTab active={activeTab === "failover"} /> },
          { key: "xid", label: "Transaction ID Age", children: xidTab },
          { key: "probes", label: "Probes", children: <ProbesTab /> },
          { key: "resize", label: "Expand and shrink", children: <ResizeTab active={activeTab === "resize"} onChanged={refreshAll} /> },
        ]}
      />
    </div>
  );
}
