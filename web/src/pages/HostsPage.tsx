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

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { Alert, Table, Card, Typography, Button, Space, Tag, Tooltip } from "antd";
import { ReloadOutlined } from "@ant-design/icons";
import { useApi } from "../hooks/useApi";
import { useLiveRefresh } from "../hooks/useLiveRefresh";
import {
  getClusterHealth,
  getHostRunningQueries,
  getHostsRunningQueries,
  type DataQuality,
  type HostRunningQueriesResponse,
  type HostRunningQueryInfo,
} from "../api/client";
import ErrorAlert from "../components/ErrorAlert";
import { HostTrendsPanel } from "../components/MetricTrendCharts";
import { useTheme } from "../contexts/ThemeContext";
import { getColors, FONT_MONO } from "../theme";
import {
  mergeHostInventory,
  type HostAvailability,
  type HostTableRow,
} from "../hostInventory";
import { formatBytes as formatBytesShared } from "../format";

const formatBytes = (value?: number | null) => formatBytesShared(value, { decimals: 1 });

const { Title } = Typography;
const HOST_DETAIL_PAGE_SIZE = 50;

function formatDataQualityTag(dq: DataQuality | null | undefined) {
  if (!dq) return "—";
  const { segmentsReceived, segmentsExpected, freshnessMs } = dq;
  const pct =
    segmentsExpected > 0
      ? Math.round((segmentsReceived / segmentsExpected) * 100)
      : 100;
  const color = pct === 100 ? "green" : pct > 50 ? "orange" : "red";
  const ageSec = Math.round(freshnessMs / 1000);
  return (
    <Tag color={color} title={`${ageSec}s ago`}>
      {segmentsReceived}/{segmentsExpected} ({pct}%, {ageSec}s)
    </Tag>
  );
}

function firstWord(value?: string | null): string {
  const trimmed = (value ?? "").trim();
  if (!trimmed) return "—";
  return trimmed.split(/\s+/, 1)[0] ?? "—";
}

function queryPreview(value?: string | null): string {
  const trimmed = (value ?? "").trim();
  if (!trimmed) return "—";
  return trimmed.length > 100 ? `${trimmed.slice(0, 100)}…` : trimmed;
}

/** Render a color-coded CPU usage badge. */
function CpuUsageBadge({ value }: { value: number }) {
  const { mode } = useTheme();
  const c = getColors(mode);
  const pct = Math.max(0, Math.min(Math.round(value * 100), 100));
  let color = c.green;
  if (pct > 80) color = c.red;
  else if (pct > 50) color = c.yellow;
  return <Tag color={color}>{pct}%</Tag>;
}

function HostQueriesExpandedRow({ hostName }: { hostName: string }) {
  const navigate = useNavigate();
  const [data, setData] = useState<HostRunningQueriesResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  const [page, setPage] = useState(1);
  const [pageTokens, setPageTokens] = useState<string[]>([""]);

  // Only the newest request may update state: when the user pages quickly,
  // an older response must not show its rows under the current page.
  const requestSeq = useRef(0);
  const load = useCallback(() => {
    const pageToken = pageTokens[page - 1] ?? "";
    const seq = ++requestSeq.current;
    setLoading(true);
    setError(null);
    getHostRunningQueries(hostName, {
      pageSize: HOST_DETAIL_PAGE_SIZE,
      pageToken,
    })
      .then((response) => {
        if (seq !== requestSeq.current) return;
        setData(response);
        if (response.nextPageToken) {
          setPageTokens((prev) => {
            if (prev[page] === response.nextPageToken) return prev;
            const next = prev.slice(0, page);
            next[page] = response.nextPageToken;
            return next;
          });
        }
      })
      .catch((err: unknown) => {
        if (seq !== requestSeq.current) return;
        setError(err instanceof Error ? err : new Error(String(err)));
      })
      .finally(() => {
        if (seq === requestSeq.current) setLoading(false);
      });
  }, [hostName, page, pageTokens]);

  useEffect(() => {
    load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hostName, page]);

  const columns = [
    {
      title: "Session",
      dataIndex: ["queryKey", "ssid"],
      width: 110,
      render: (v: number | undefined) =>
        v !== undefined ? (
          <Link to={`/session/${v}`} onClick={(e) => e.stopPropagation()}>
            {v}
          </Link>
        ) : "—",
    },
    {
      title: "CCNT",
      dataIndex: ["queryKey", "ccnt"],
      width: 90,
      render: (_: unknown, row: HostRunningQueryInfo) => {
        const ssid = row.queryKey?.ssid;
        const ccnt = row.queryKey?.ccnt;
        if (ccnt === undefined || ccnt <= 0) return <Tag>Unset</Tag>;
        if (ssid === undefined) return ccnt;
        return (
          <Link to={`/query/${ssid}/${ccnt}`} onClick={(e) => e.stopPropagation()}>
            {ccnt}
          </Link>
        );
      },
    },
    {
      title: "User",
      dataIndex: "userName",
      width: 120,
      render: (v: string) => v || "—",
    },
    {
      title: "State",
      dataIndex: "state",
      width: 120,
      render: (v: string, row: HostRunningQueryInfo) => (
        <Space size={4}>
          {row.isIdle && <Tag color="default">Idle process</Tag>}
          <Tooltip title={v || "—"}>
            <span>{firstWord(v)}</span>
          </Tooltip>
        </Space>
      ),
    },
    {
      title: "Database",
      dataIndex: "dbName",
      width: 120,
      render: (v: string) => v || "—",
    },
    {
      title: "Query",
      dataIndex: "queryText",
      width: 360,
      render: (v: string, row: HostRunningQueryInfo) => {
        if (row.isIdle) return <Typography.Text type="secondary">—</Typography.Text>;
        return (
          <Tooltip title={v || "—"}>
            <Typography.Text style={{ fontFamily: FONT_MONO }}>{queryPreview(v)}</Typography.Text>
          </Tooltip>
        );
      },
    },
    {
      title: "CPU ticks",
      width: 110,
      render: (_: unknown, row: HostRunningQueryInfo) =>
        (row.runtimeMetrics?.utime ?? 0) + (row.runtimeMetrics?.stime ?? 0),
    },
    {
      title: "Memory RSS",
      width: 120,
      render: (_: unknown, row: HostRunningQueryInfo) => formatBytes(row.runtimeMetrics?.vmRss ?? 0),
    },
    {
      title: "Disk R/W",
      width: 150,
      render: (_: unknown, row: HostRunningQueryInfo) => {
        const read = row.runtimeMetrics?.procIo?.readBytes ?? 0;
        const write = row.runtimeMetrics?.procIo?.writeBytes ?? 0;
        return `${formatBytes(read)} / ${formatBytes(write)}`;
      },
    },
    {
      title: "Spill",
      width: 110,
      render: (_: unknown, row: HostRunningQueryInfo) => formatBytes(row.runtimeMetrics?.procSpill?.size ?? 0),
    },
    {
      title: "Skew",
      dataIndex: ["skew", "skew"],
      width: 90,
      render: (v: number | undefined) => (v !== undefined ? v.toFixed(2) : "—"),
    },
    {
      title: "Data Quality",
      dataIndex: "dataQuality",
      width: 160,
      render: (dq: DataQuality | null) => formatDataQualityTag(dq),
    },
  ];

  const hasNext = Boolean(data?.nextPageToken);
  return (
    <div style={{ padding: 16 }}>
      <ErrorAlert error={error} />
      <Space style={{ marginBottom: 12 }}>
        <Button icon={<ReloadOutlined />} onClick={load} loading={loading}>
          Refresh details
        </Button>
        <Typography.Text type="secondary">
          {data?.hostName ?? hostName} · {data?.queries?.length ?? 0} rows
        </Typography.Text>
      </Space>
      <Table
        loading={loading}
        dataSource={data?.queries ?? []}
        columns={columns}
        rowKey={(row) => `${row.queryKey?.ssid ?? ""}-${row.queryKey?.ccnt ?? ""}-${row.isIdle}`}
        size="small"
        pagination={false}
        scroll={{ x: 1500 }}
        onRow={(row) => ({
          onClick: () => {
            const ssid = row.queryKey?.ssid;
            if (ssid === undefined) return;
            const params = new URLSearchParams({ hostname: hostName, ssid: String(ssid) });
            const ccnt = row.queryKey?.ccnt;
            if (ccnt !== undefined && ccnt > 0) params.set("ccnt", String(ccnt));
            navigate(`/procfs/pid-proc-info?${params.toString()}`);
          },
          style: { cursor: row.queryKey?.ssid !== undefined ? "pointer" : "default" },
        })}
      />
      <Space style={{ marginTop: 12 }}>
        <Button
          disabled={page <= 1 || loading}
          onClick={() => setPage((prev) => Math.max(1, prev - 1))}
        >
          Previous
        </Button>
        <Typography.Text>Page {page}</Typography.Text>
        <Button disabled={!hasNext || loading} onClick={() => setPage((prev) => prev + 1)}>
          Next
        </Button>
      </Space>
    </div>
  );
}

export default function HostsPage() {
  const { data, loading, error, refresh } = useApi(
    () => getHostsRunningQueries(),
    [],
  );
  const {
    data: healthData,
    loading: healthLoading,
    error: healthError,
    refresh: refreshHealth,
  } = useApi((signal) => getClusterHealth({ signal }), []);
  useLiveRefresh(() => {
    refresh();
    refreshHealth();
  });

  const rows = useMemo(
    () => mergeHostInventory(data?.hosts ?? [], healthData?.segments ?? []),
    [data, healthData],
  );
  const hostNames = useMemo(() => rows.map((host) => host.hostName).sort(), [rows]);
  const downHosts = rows.filter((host) => host.availability === "down");

  const columns = [
    {
      title: "Host",
      dataIndex: "hostName",
      fixed: "left" as const,
      width: 200,
      render: (v: string) => (
        <span style={{ fontFamily: FONT_MONO }} title={v}>
          {v}
        </span>
      ),
      sorter: (a: HostTableRow, b: HostTableRow) =>
        a.hostName.localeCompare(b.hostName),
    },
    {
      title: "Status",
      dataIndex: "availability",
      width: 110,
      render: (value: HostAvailability, host: HostTableRow) => {
        const labels: Record<HostAvailability, string> = {
          up: "Up",
          degraded: "Degraded",
          down: "Down",
          unknown: host.hasTelemetry ? "Unknown" : "No telemetry",
        };
        const colors: Record<HostAvailability, string> = {
          up: "green",
          degraded: "orange",
          down: "red",
          unknown: "default",
        };
        const title =
          host.configuredSegments > 0
            ? `${host.downSegments} of ${host.configuredSegments} segment instances down`
            : undefined;
        return (
          <Tooltip title={title}>
            <Tag color={colors[value]}>{labels[value]}</Tag>
          </Tooltip>
        );
      },
    },
    {
      title: "Segments",
      dataIndex: "segindex",
      width: 120,
      render: (segs: number[], host: HostTableRow) =>
        host.hasTelemetry ? <Tag color="blue">{segs.length}</Tag> : "—",
      sorter: (a: HostTableRow, b: HostTableRow) =>
        a.segindex.length - b.segindex.length,
    },
    {
      title: "CPU %",
      dataIndex: "cpuUsage",
      width: 100,
      render: (v: number, host: HostTableRow) =>
        host.hasTelemetry ? <CpuUsageBadge value={v} /> : "—",
      sorter: (a: HostTableRow, b: HostTableRow) =>
        a.cpuUsage - b.cpuUsage,
    },
    {
      title: "Load 5m",
      dataIndex: "avg5",
      width: 100,
      render: (v: number, host: HostTableRow) =>
        host.hasTelemetry ? v.toFixed(2) : "—",
      sorter: (a: HostTableRow, b: HostTableRow) =>
        a.avg5 - b.avg5,
    },
    {
      title: "Total Sessions",
      dataIndex: "totalSessions",
      width: 130,
      render: (v: number, host: HostTableRow) =>
        host.hasTelemetry ? v : "—",
      sorter: (a: HostTableRow, b: HostTableRow) =>
        a.totalSessions - b.totalSessions,
    },
    {
      title: "Active Queries",
      dataIndex: "activeQueries",
      width: 130,
      render: (v: number, host: HostTableRow) =>
        host.hasTelemetry ? v : "—",
      sorter: (a: HostTableRow, b: HostTableRow) =>
        a.activeQueries - b.activeQueries,
    },
    {
      title: "Active Slices",
      dataIndex: "activeSlices",
      width: 130,
      render: (v: number, host: HostTableRow) =>
        host.hasTelemetry ? v : "—",
      sorter: (a: HostTableRow, b: HostTableRow) =>
        a.activeSlices - b.activeSlices,
    },
    {
      title: "Memory RSS",
      dataIndex: "memoryUsage",
      width: 120,
      render: (v: number, host: HostTableRow) =>
        host.hasTelemetry ? formatBytes(v) : "—",
      sorter: (a: HostTableRow, b: HostTableRow) =>
        a.memoryUsage - b.memoryUsage,
    },
    {
      title: "Disk Reads",
      dataIndex: "diskReads",
      width: 120,
      render: (v: number, host: HostTableRow) =>
        host.hasTelemetry ? formatBytes(v) : "—",
      sorter: (a: HostTableRow, b: HostTableRow) =>
        a.diskReads - b.diskReads,
    },
    {
      title: "Disk Writes",
      dataIndex: "diskWrites",
      width: 120,
      render: (v: number, host: HostTableRow) =>
        host.hasTelemetry ? formatBytes(v) : "—",
      sorter: (a: HostTableRow, b: HostTableRow) =>
        a.diskWrites - b.diskWrites,
    },
    {
      title: "Spill",
      dataIndex: "spillBytes",
      width: 120,
      render: (v: number, host: HostTableRow) =>
        host.hasTelemetry ? formatBytes(v) : "—",
      sorter: (a: HostTableRow, b: HostTableRow) =>
        a.spillBytes - b.spillBytes,
    },
    {
      title: "Skew",
      dataIndex: ["skew", "skew"],
      width: 100,
      render: (v: number | undefined) => (v !== undefined ? v.toFixed(2) : "—"),
      sorter: (a: HostTableRow, b: HostTableRow) =>
        (a.skew?.skew ?? 0) - (b.skew?.skew ?? 0),
    },
    {
      title: "Data Quality",
      dataIndex: "dataQuality",
      width: 160,
      render: (dq: DataQuality | null) => formatDataQualityTag(dq),
    },
  ];

  return (
    <div>
      <Title level={3}>Hosts</Title>
      <ErrorAlert error={error} />
      <ErrorAlert error={healthError} />

      {downHosts.length > 0 && (
        <Alert
          type="error"
          showIcon
          style={{ marginBottom: 16 }}
          message={`${downHosts.length} segment host${downHosts.length === 1 ? "" : "s"} down`}
          description={
            <>
              {downHosts.map((host) => host.hostName).join(", ")} — no recent host
              telemetry. <Link to="/cluster">View Cluster Health</Link> for segment
              roles and sync status.
            </>
          }
        />
      )}

      <HostTrendsPanel hostNames={hostNames} />

      <Card style={{ marginBottom: 16 }}>
        <Space>
          <Button
            icon={<ReloadOutlined />}
            onClick={() => {
              refresh();
              refreshHealth();
            }}
          >
            Refresh
          </Button>
        </Space>
      </Card>

      <Card>
        <Table
          loading={loading || healthLoading}
          dataSource={rows}
          columns={columns}
          rowKey="hostName"
          size="small"
          pagination={false}
          scroll={{ x: 2000 }}
          expandable={{
            expandedRowRender: (record: HostTableRow) => (
              <HostQueriesExpandedRow hostName={record.hostName} />
            ),
            rowExpandable: (record: HostTableRow) => record.hasTelemetry,
          }}
        />
      </Card>
    </div>
  );
}
