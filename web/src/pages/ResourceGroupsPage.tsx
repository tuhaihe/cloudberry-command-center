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

import { useState } from "react";
import { Alert, Button, Card, Descriptions, Drawer, Empty, Progress, Space, Spin, Table, Tag, Tooltip, Typography } from "antd";
import { PlusOutlined, ReloadOutlined } from "@ant-design/icons";
import { Link, useSearchParams } from "react-router-dom";
import {
  getResourceGroupHistory,
  getResourceGroupIO,
  getResourceGroups,
  getSessions,
  type ResourceGroupInfo,
  type ResourceGroupIORow,
  type SessionInfo,
} from "../api/client";
import ErrorAlert from "../components/ErrorAlert";
import { MetricLineChart, trendSourceLabel, type ChartDefinition } from "../components/MetricTrendCharts";
import ResourceGroupChangeModal, { type ResourceGroupTarget } from "../components/ResourceGroupChangeModal";
import SessionStateBadge from "../components/SessionStateBadge";
import { useTheme } from "../contexts/ThemeContext";
import { useTimeRange } from "../contexts/TimeRangeContext";
import { formatBytes, formatDuration } from "../format";
import { useApi } from "../hooks/useApi";
import { useCan } from "../hooks/useCan";
import { useLiveRefresh } from "../hooks/useLiveRefresh";
import { highestHost, ioLimitText, isSet, limitText, queuedQueries, waitingGroups } from "../resourceGroups";
import { getColors } from "../theme";
import { maxGapMs, metricSeries, trendAxis, trendRequestWindow } from "../trends";

const { Title, Text } = Typography;

const MEGABYTE = 1024 * 1024;

function cpuText(value: number | null): string {
  return value === null ? "—" : `${value.toFixed(1)}%`;
}

function memoryText(value: number | null): string {
  return value === null ? "—" : formatBytes(value * MEGABYTE);
}

function sessionsLink(group: string): string {
  return `/sessions?${new URLSearchParams({ rsgname: group }).toString()}`;
}

export default function ResourceGroupsPage() {
  const isAdmin = useCan("admin");
  const colors = getColors(useTheme().mode);
  const { data, loading, refreshing, error, refresh } = useApi((signal) => getResourceGroups({ signal }), []);
  useLiveRefresh(refresh);
  const [searchParams, setSearchParams] = useSearchParams();
  const [target, setTarget] = useState<ResourceGroupTarget | null>(null);
  const groups = data?.groups ?? [];
  const selected = groups.find((group) => group.name === searchParams.get("group"));
  const waiting = waitingGroups(groups);
  const canEdit = isAdmin && Boolean(data?.edit.available);

  const select = (name?: string) => {
    const next = new URLSearchParams(searchParams);
    if (name) next.set("group", name);
    else next.delete("group");
    setSearchParams(next, { replace: true });
  };

  const columns = [
    {
      title: "Group",
      key: "name",
      render: (_: unknown, group: ResourceGroupInfo) => (
        <Space>
          <Button type="link" className="mono" style={{ padding: 0 }} onClick={() => select(group.name)}>{group.name}</Button>
          {group.builtIn && <Tag>built-in</Tag>}
        </Space>
      ),
    },
    {
      title: "Running / concurrency",
      key: "running",
      width: 200,
      render: (_: unknown, group: ResourceGroupInfo) => (
        <div>
          <span className="mono">{group.running ?? "—"} / {group.concurrency}</span>
          <Progress
            percent={group.concurrency > 0 ? Math.min(100, ((group.running ?? 0) / group.concurrency) * 100) : 0}
            size="small"
            showInfo={false}
            strokeColor={(group.running ?? 0) >= group.concurrency ? colors.yellow : colors.green}
          />
        </div>
      ),
    },
    {
      title: "Queued",
      dataIndex: "queueing",
      width: 90,
      sorter: (a: ResourceGroupInfo, b: ResourceGroupInfo) => (a.queueing ?? 0) - (b.queueing ?? 0),
      render: (value: number | null) => value === null ? "—" : <Tag color={value > 0 ? "orange" : "default"}>{value}</Tag>,
    },
    {
      title: <Tooltip title="Share of all CPU cores, on the host with the highest value">CPU / limit</Tooltip>,
      key: "cpu",
      width: 160,
      render: (_: unknown, group: ResourceGroupInfo) => (
        <span className="mono">
          {cpuText(highestHost(group, "cpuPercent"))} / {isSet(group.cpuset) ? `cpuset ${group.cpuset}` : limitText(group.cpuMaxPercent, "%")}
        </span>
      ),
    },
    {
      title: <Tooltip title="On the host with the highest value">Memory</Tooltip>,
      key: "memory",
      width: 110,
      render: (_: unknown, group: ResourceGroupInfo) => <span className="mono">{memoryText(highestHost(group, "memoryMb"))}</span>,
    },
    { title: "Memory quota", dataIndex: "memoryQuotaMb", width: 120, render: (value: number) => value < 0 ? "not set" : `${value} MB` },
    { title: "Roles", key: "roles", width: 70, render: (_: unknown, group: ResourceGroupInfo) => group.roles.length },
    { title: "Sessions", key: "sessions", width: 90, render: (_: unknown, group: ResourceGroupInfo) => <Link to={sessionsLink(group.name)}>View →</Link> },
  ];

  return (
    <div>
      <Space align="center" wrap style={{ marginBottom: 16 }}>
        <Title level={3} style={{ margin: 0 }}>Resource Groups</Title>
        <Button icon={<ReloadOutlined />} loading={loading || refreshing} onClick={refresh}>Refresh</Button>
        {canEdit && (
          <Button type="primary" icon={<PlusOutlined />} onClick={() => setTarget({ action: "create" })}>Create group</Button>
        )}
        {data && <Tag color="blue">resource manager: {data.mode}</Tag>}
        {data?.usageAt && <Text type="secondary">usage measured at {new Date(data.usageAt).toLocaleTimeString()}</Text>}
      </Space>
      <ErrorAlert error={error} />
      {isAdmin && data?.edit.reason && (
        <Alert type="info" showIcon style={{ marginBottom: 16 }} message="Read-only" description={data.edit.reason} />
      )}
      {data?.usageError && <Alert type="warning" showIcon style={{ marginBottom: 16 }} message={data.usageError} />}
      {waiting.length > 0 && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message="Queries are waiting for a free slot"
          description={(
            <>
              {waiting.map((group) => (
                <div key={group.oid}>
                  <Button type="link" style={{ padding: 0 }} onClick={() => select(group.name)}>{group.name}</Button>
                  : {group.queueing} queued, {group.running} running, concurrency {group.concurrency}
                </div>
              ))}
              A query starts when another one of its group ends. Open the group to see what runs.
            </>
          )}
        />
      )}
      {data && queuedQueries(data) === 0 && (
        <div><Text type="secondary">No queries were waiting in a resource group.</Text></div>
      )}
      <Card style={{ marginTop: 8 }}>
        <Table<ResourceGroupInfo>
          size="small"
          rowKey="oid"
          loading={loading}
          dataSource={groups}
          columns={columns}
          pagination={false}
          scroll={{ x: 1000 }}
        />
      </Card>
      <Drawer
        open={selected !== undefined}
        width="min(960px, 100vw)"
        title={selected?.name}
        onClose={() => select()}
        extra={canEdit && selected && selected.name !== "system_group" && (
          <Space>
            <Button onClick={() => setTarget({ action: "alter", group: selected })}>Edit</Button>
            {selected.name !== "admin_group" && (
              <Button onClick={() => setTarget({ action: "assign-role", group: selected })}>Assign role</Button>
            )}
            {!selected.builtIn && <Button danger onClick={() => setTarget({ action: "drop", group: selected })}>Drop</Button>}
          </Space>
        )}
      >
        {selected && (
          <GroupDetail
            key={selected.oid}
            group={selected}
            onMoveRole={canEdit ? (role) => setTarget({ action: "assign-role", group: selected, role }) : undefined}
          />
        )}
      </Drawer>
      {target && data && (
        <ResourceGroupChangeModal
          target={target}
          groups={groups}
          maxConnections={data.maxConnections}
          tablespaces={data.tablespaces}
          ioLimitSupported={data.ioLimitSupported}
          onClose={() => {
            setTarget(null);
            refresh();
          }}
        />
      )}
    </div>
  );
}

function GroupDetail({ group, onMoveRole }: { group: ResourceGroupInfo; onMoveRole?: (role: string) => void }) {
  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      <Descriptions
        size="small"
        bordered
        column={2}
        items={[
          { key: "concurrency", label: "concurrency", children: group.concurrency },
          { key: "cpu", label: "cpu_max_percent", children: limitText(group.cpuMaxPercent, "%") },
          { key: "weight", label: "cpu_weight", children: group.cpuWeight },
          { key: "cpuset", label: "cpuset", children: isSet(group.cpuset) ? group.cpuset : "not set" },
          { key: "memory", label: "memory_quota", children: group.memoryQuotaMb < 0 ? "not set" : `${group.memoryQuotaMb} MB` },
          { key: "cost", label: "min_cost", children: group.minCost },
          { key: "io", label: "io_limit", span: 2, children: group.ioLimits === null
            ? group.ioLimit
            : group.ioLimits.length === 0 ? "not set" : group.ioLimits.map((limit) => <div key={limit.tablespace}>{ioLimitText(limit)}</div>) },
        ]}
      />
      <GroupSessions group={group.name} />
      <GroupHistory group={group.name} />
      <Card size="small" title="Usage per host">
        <Table
          size="small"
          rowKey="hostname"
          dataSource={group.hosts}
          pagination={{ pageSize: 20, hideOnSinglePage: true }}
          columns={[
            { title: "Host", dataIndex: "hostname" },
            { title: "CPU", dataIndex: "cpuPercent", render: cpuText },
            { title: "Memory", dataIndex: "memoryMb", render: memoryText },
          ]}
        />
      </Card>
      {isSet(group.ioLimit) && <GroupIO group={group.name} />}
      <Card size="small" title={`Roles (${group.roles.length})`}>
        {group.roles.length === 0 ? <Text type="secondary">No roles use this group</Text> : (
          <Space wrap>
            {group.roles.map((role) => (
              <Tag key={role.name} className="mono">
                {role.name}{role.superuser && " (superuser)"}
                {onMoveRole && !role.superuser && (
                  <Button type="link" size="small" onClick={() => onMoveRole(role.name)}>move</Button>
                )}
              </Tag>
            ))}
          </Space>
        )}
      </Card>
    </Space>
  );
}

function GroupHistory({ group }: { group: string }) {
  const { range } = useTimeRange();
  const requested = trendRequestWindow(range);
  const { data, loading, error } = useApi(
    async (signal) => ({ history: await getResourceGroupHistory(group, requested, { signal }), requested }),
    [group, requested.from, requested.to],
  );
  const history = data?.history;
  // Nothing is known before the first answer or after an error.
  let content = history
    ? <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="No samples in this time range" />
    : <div style={{ minHeight: loading ? 80 : 0 }} />;
  if (history?.available === false) {
    content = <Alert type="info" showIcon message="No history" description={history.reason} />;
  } else if (data && history && history.frames.length > 0) {
    const points = history.frames.map((frame) => frame.cluster);
    const charts: ChartDefinition[] = [
      {
        title: "Queries",
        mode: "number",
        series: [metricSeries(points, "running", "runningQueries"), metricSeries(points, "queued", "queuedQueries")],
      },
      {
        title: "CPU per host",
        hint: "Solid: average of all hosts. Dashed: the highest host.",
        mode: "percent",
        series: [metricSeries(points, "average", "cpuUsage", 100)],
      },
      {
        title: "Memory per host",
        hint: "Solid: average of all hosts. Dashed: the highest host.",
        mode: "bytes",
        series: [metricSeries(points, "average", "memoryUsedBytes")],
      },
    ];
    content = (
      <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(min(380px, 100%), 1fr))", gap: 12 }}>
        {charts.map((chart) => (
          <MetricLineChart
            key={chart.title}
            chart={chart}
            times={history.frames.map((frame) => Date.parse(frame.time))}
            axis={trendAxis(history, data.requested)}
            gapMs={maxGapMs(history.stepSeconds)}
          />
        ))}
      </div>
    );
  }
  return (
    <Card size="small" title="History" extra={history?.available && <Text type="secondary">{trendSourceLabel(history)}</Text>}>
      <ErrorAlert error={error} />
      <Spin spinning={loading}>{content}</Spin>
    </Card>
  );
}

/** An open transaction keeps its slot, so only plain idle sessions are left out. */
const SLOT_STATES = [
  "SESSION_STATUS_ACTIVE",
  "SESSION_STATUS_WAITING",
  "SESSION_STATUS_BLOCKED",
  "SESSION_STATUS_IDLE_IN_TRANSACTION",
  "SESSION_STATUS_IDLE_IN_TRANSACTION_ABORTED",
];

function GroupSessions({ group }: { group: string }) {
  const { data, loading, error, refresh } = useApi(
    (signal) => getSessions({
      pageSize: 20,
      sort: ["TOTAL_RUNNINGTIMESECONDS:DESC"],
      filters: { filter_rsgname: group, filter_state: SLOT_STATES },
    }, { signal }),
    [group],
  );
  useLiveRefresh(refresh);
  return (
    <Card
      size="small"
      title={`Running and queued${data ? ` (${data.sessions.length}${data.nextPageToken ? "+" : ""})` : ""}`}
      extra={<Link to={sessionsLink(group)}>All sessions →</Link>}
    >
      <ErrorAlert error={error} />
      <Table<SessionInfo>
        size="small"
        loading={loading}
        rowKey={(session) => String(session.sessionKey.sessId)}
        dataSource={data?.sessions ?? []}
        pagination={false}
        locale={{ emptyText: error ? "Unknown" : "No session runs or waits in this group." }}
        columns={[
          {
            title: "Session",
            key: "session",
            width: 90,
            render: (_: unknown, { sessionKey }: SessionInfo) => (
              <Link className="mono" to={`/session/${sessionKey.sessId}`}>{sessionKey.sessId}</Link>
            ),
          },
          { title: "User", dataIndex: "user", width: 120, ellipsis: true },
          { title: "State", dataIndex: "state", width: 150, render: (value: string) => <SessionStateBadge state={value ?? ""} /> },
          { title: "Duration", dataIndex: "totalRunningTimeSeconds", width: 100, render: (value: number) => formatDuration(value) },
          { title: "Queued", dataIndex: "queuedSeconds", width: 100, render: (value: number | null) => formatDuration(value) },
          {
            title: "Query",
            dataIndex: "runningQueryText",
            ellipsis: true,
            render: (value: string) => value ? <span className="mono" title={value}>{value}</span> : "—",
          },
        ]}
      />
    </Card>
  );
}

/** Loads only on a click: each measurement keeps every segment busy for a second. */
function GroupIO({ group }: { group: string }) {
  const [rows, setRows] = useState<ResourceGroupIORow[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  const measure = async () => {
    setBusy(true);
    setError(null);
    try {
      setRows((await getResourceGroupIO()).rows.filter((row) => row.group === group));
    } catch (err) {
      setError(err instanceof Error ? err : new Error(String(err)));
    } finally {
      setBusy(false);
    }
  };
  const rate = (value: number) => `${formatBytes(value)}/s`;
  return (
    <Card size="small" title="Disk I/O" extra={<Button size="small" loading={busy} onClick={() => void measure()}>Measure now</Button>}>
      <ErrorAlert error={error} />
      {rows === null && !error && <Text type="secondary">Shows the current throughput per host. The measurement takes about a second.</Text>}
      {rows && (
        <Table
          size="small"
          rowKey={(row) => `${row.hostname}/${row.tablespace}`}
          dataSource={rows}
          pagination={false}
          columns={[
            { title: "Host", dataIndex: "hostname" },
            { title: "Tablespace", dataIndex: "tablespace" },
            { title: "Read", dataIndex: "readBytesPerSec", render: rate },
            { title: "Write", dataIndex: "writeBytesPerSec", render: rate },
            { title: "Reads/s", dataIndex: "readOpsPerSec" },
            { title: "Writes/s", dataIndex: "writeOpsPerSec" },
          ]}
        />
      )}
    </Card>
  );
}
