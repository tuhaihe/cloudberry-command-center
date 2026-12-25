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

import { Alert, Button, Card, Progress, Space, Table, Tag, Typography } from "antd";
import { ReloadOutlined } from "@ant-design/icons";
import { Link } from "react-router-dom";
import { useApi } from "../hooks/useApi";
import { useLiveRefresh } from "../hooks/useLiveRefresh";
import {
  getClusterVacuum,
  type RecommendationItem,
  type VacuumProgressInfo,
} from "../api/client";
import ErrorAlert from "../components/ErrorAlert";

const { Title, Text } = Typography;

function formatCount(value: number | null | undefined): string {
  return value === null || value === undefined ? "—" : value.toLocaleString();
}

function progressPercent(item: VacuumProgressInfo): number {
  if (item.heapBlocksTotal <= 0) return 0;
  return Math.min(100, (item.heapBlocksScanned / item.heapBlocksTotal) * 100);
}

function severityColor(severity: string): string {
  switch (severity.toLowerCase()) {
    case "critical":
      return "red";
    case "warning":
      return "orange";
    case "info":
      return "blue";
    default:
      return "default";
  }
}

function SummaryItem({ label, value, color }: { label: string; value: string | number; color?: string }) {
  return (
    <div>
      <div style={{ fontSize: 12, color: "var(--cc-text-secondary)" }}>{label}</div>
      <div style={{ fontSize: 24, fontWeight: "bold", color }}>{value}</div>
    </div>
  );
}

export default function MaintenancePage() {
  const vacuum = useApi((signal) => getClusterVacuum({ signal }), []);
  useLiveRefresh(() => vacuum.refresh());

  const data = vacuum.data;
  const progressRows = data?.progress ?? [];
  const backlogRows = data?.backlog ?? [];

  const progressColumns = [
    {
      title: "Segment",
      dataIndex: "segmentId",
      key: "segmentId",
      width: 90,
      sorter: (a: VacuumProgressInfo, b: VacuumProgressInfo) => a.segmentId - b.segmentId,
    },
    {
      title: "PID",
      dataIndex: "pid",
      key: "pid",
      width: 90,
    },
    {
      title: "Database",
      dataIndex: "database",
      key: "database",
      width: 130,
    },
    {
      title: "Relation",
      dataIndex: "relation",
      key: "relation",
      width: 240,
      render: (relation: string) => <code>{relation}</code>,
    },
    {
      title: "Phase",
      dataIndex: "phase",
      key: "phase",
      width: 180,
    },
    {
      title: "Heap blocks",
      key: "heapBlocks",
      width: 230,
      render: (_: unknown, item: VacuumProgressInfo) => (
        <Space size={8} style={{ width: "100%" }}>
          <Progress
            percent={progressPercent(item)}
            size="small"
            style={{ width: 110, margin: 0 }}
          />
          <Text type="secondary">
            {formatCount(item.heapBlocksScanned)} / {formatCount(item.heapBlocksTotal)}
          </Text>
        </Space>
      ),
    },
    {
      title: "Dead tuples",
      key: "deadTuples",
      width: 160,
      render: (_: unknown, item: VacuumProgressInfo) =>
        `${formatCount(item.numDeadTuples)} / ${formatCount(item.maxDeadTuples)}`,
    },
    {
      title: "Index vacuum",
      dataIndex: "indexVacuumCount",
      key: "indexVacuumCount",
      width: 120,
    },
  ];

  const backlogColumns = [
    {
      title: "Severity",
      dataIndex: "severity",
      key: "severity",
      width: 100,
      render: (severity: string) => (
        <Tag color={severityColor(severity)}>{severity || "unknown"}</Tag>
      ),
    },
    {
      title: "Database",
      dataIndex: "database",
      key: "database",
      width: 130,
    },
    {
      title: "Table",
      key: "table",
      width: 240,
      render: (_: unknown, item: RecommendationItem) => (
        <code>
          {item.schema}.{item.table}
        </code>
      ),
    },
    {
      title: "Reason",
      dataIndex: "reason",
      key: "reason",
      width: 300,
    },
    {
      title: "Measurements",
      dataIndex: "measurements",
      key: "measurements",
      render: (measurements: RecommendationItem["measurements"]) =>
        measurements?.map((measurement) => (
          <div key={measurement.label}>
            <Text type="secondary">{measurement.label}: </Text>
            {measurement.value}
          </div>
        )),
    },
    {
      title: "Suggested SQL",
      dataIndex: "suggestion",
      key: "suggestion",
      width: 240,
      render: (suggestion: string) => <code style={{ whiteSpace: "pre-wrap" }}>{suggestion}</code>,
    },
  ];

  const vacuumContent = (
    <>
      <ErrorAlert error={vacuum.error} />
      <Alert
        type="info"
        showIcon
        message="The VACUUM backlog is from the last maintenance scan"
        description="This page is read-only. VACUUM/ANALYZE actions are not included yet; a backlog item is not an automatic command."
        style={{ marginBottom: 16 }}
      />
      {data?.backlogError && (
        <Alert
          type="warning"
          showIcon
          message="VACUUM backlog is temporarily unavailable"
          description={data.backlogError}
          style={{ marginBottom: 16 }}
        />
      )}
      <Card style={{ marginBottom: 16 }}>
        <Space direction="vertical" style={{ width: "100%" }}>
          <div style={{ display: "flex", flexWrap: "wrap", gap: 32 }}>
            <SummaryItem label="Vacuum in progress" value={data ? data.inProgress : "—"} />
            <SummaryItem
              label="Autovacuum workers"
              value={data ? data.autovacuumWorkers : "—"}
            />
            <SummaryItem
              label="Tables needing vacuum"
              value={data ? data.backlogTotal : "—"}
              color={(data?.backlogTotal ?? 0) > 0 ? "var(--cc-yellow)" : "var(--cc-green)"}
            />
          </div>
          <Text type="secondary">
            Running VACUUMs as of {data ? new Date(data.generatedAt).toLocaleString() : "—"}.{" "}
            <Link to="/recommendations">Time and result of the scan are in Recommendations →</Link>
          </Text>
          <Button
            icon={<ReloadOutlined />}
            onClick={vacuum.refresh}
            loading={vacuum.loading}
          >
            Refresh
          </Button>
        </Space>
      </Card>

      <Card title="Running VACUUM" style={{ marginBottom: 16 }}>
        <Table
          columns={progressColumns}
          dataSource={progressRows}
          loading={vacuum.loading}
          rowKey={(item) => `${item.segmentId}-${item.pid}-${item.relation}`}
          pagination={false}
          scroll={{ x: 1250 }}
          size="small"
          locale={{ emptyText: "No VACUUM is currently running." }}
        />
      </Card>

      <Card title="Tables needing VACUUM">
        <Table
          columns={backlogColumns}
          dataSource={backlogRows}
          loading={vacuum.loading}
          rowKey={(item) => item.id}
          pagination={{ pageSize: 20, showSizeChanger: true }}
          scroll={{ x: 1250 }}
          size="small"
          locale={{ emptyText: "No VACUUM backlog items were found." }}
        />
      </Card>
    </>
  );

  return (
    <div>
      <Title level={3}>Maintenance</Title>
      {vacuumContent}
    </div>
  );
}
