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
import { Alert, Button, Card, Col, Empty, Row, Select, Space, Spin, Statistic, Table, Tabs, Tag, Typography } from "antd";
import { ReloadOutlined } from "@ant-design/icons";
import { useApi } from "../hooks/useApi";
import { getConfigAdvisor, type ConfigAdvisorCheck, type ConfigAdvisorMemoryBasis } from "../api/client";
import HostConfigAdvisorPanel from "./HostConfigAdvisorPanel";
import ErrorAlert from "../components/ErrorAlert";
import { useTheme } from "../contexts/ThemeContext";
import { getCodeBlockStyle } from "../theme";
import { formatBytes } from "../format";

const { Title, Text } = Typography;

function severityColor(severity: string): string {
  if (severity === "critical") return "red";
  if (severity === "warning") return "orange";
  if (severity === "info") return "blue";
  if (severity === "ok") return "green";
  return "default";
}

function severityLabel(severity: string): string {
  return severity === "ok" ? "OK" : severity.toUpperCase();
}

function CheckCard({ check }: { check: ConfigAdvisorCheck }) {
  const { mode } = useTheme();
  const codeStyle = getCodeBlockStyle(mode);
  return (
    <Card size="small" style={{ marginBottom: 12 }}>
      <Space wrap align="center" size={[8, 8]}>
        <Tag color={severityColor(check.severity)}>{severityLabel(check.severity)}</Tag>
        <span className="mono">{check.setting}</span>
        <Text strong>{check.title}</Text>
      </Space>

      <div style={{ marginTop: 12 }}>
        <Space wrap size={[8, 8]}>
          <Tag color="blue">Current: {check.current}</Tag>
          <Tag color="geekblue">Recommended: {check.recommended}</Tag>
        </Space>
      </div>
      <div style={{ marginTop: 10 }}>{check.reason}</div>
      {check.details && check.details.length > 0 && (
        <Space wrap size={[8, 8]} style={{ marginTop: 10 }}>
          {check.details.map((detail) => (
            <Tag key={`${check.id}-${detail.label}`}>
              {detail.label}: {detail.value}
            </Tag>
          ))}
        </Space>
      )}
      {check.fix && (
        <pre style={{ ...codeStyle, marginTop: 12, marginBottom: 0 }}>{check.fix}</pre>
      )}
      {check.docUrl && (
        <div style={{ marginTop: 10 }}>
          <a href={check.docUrl} target="_blank" rel="noreferrer">
            Documentation
          </a>
        </div>
      )}
    </Card>
  );
}

function MemoryBasisTable({ rows }: { rows: ConfigAdvisorMemoryBasis[] }) {
  return (
    <Table
      size="small"
      pagination={false}
      dataSource={rows}
      rowKey="hostname"
      scroll={{ x: 900 }}
      columns={[
        { title: "Host", dataIndex: "hostname", key: "hostname" },
        {
          title: "RAM",
          dataIndex: "memoryTotalBytes",
          key: "memoryTotalBytes",
          align: "right" as const,
          render: (value: number) => formatBytes(value),
        },
        {
          title: "Swap",
          dataIndex: "swapTotalBytes",
          key: "swapTotalBytes",
          align: "right" as const,
          render: (value: number) => formatBytes(value),
        },
        { title: "Primaries", dataIndex: "primarySegments", key: "primarySegments", align: "right" as const },
        { title: "Mirrors", dataIndex: "mirrorSegments", key: "mirrorSegments", align: "right" as const },
        {
          title: "Max acting primaries",
          dataIndex: "maxActingPrimaries",
          key: "maxActingPrimaries",
          align: "right" as const,
        },
        {
          title: "gp_vmem",
          dataIndex: "gpVmemGB",
          key: "gpVmemGB",
          align: "right" as const,
          render: (value: number) => `${value.toFixed(2)} GB`,
        },
        {
          title: "Recommended limit",
          dataIndex: "recommendedLimitMB",
          key: "recommendedLimitMB",
          align: "right" as const,
          render: (value: number) => `${value.toLocaleString()} MB`,
        },
      ]}
    />
  );
}

function DatabaseConfigAdvisorPanel() {
  const { data, loading, refreshing, error, refresh } = useApi((signal) => getConfigAdvisor({ signal }), []);
  const [severityFilter, setSeverityFilter] = useState("all");

  const checks = data?.checks ?? [];
  const filteredChecks =
    severityFilter === "all" ? checks : checks.filter((check) => check.severity === severityFilter);
  const severityOptions = data
    ? [
        { label: `All (${data.summary.total})`, value: "all" },
        { label: `Critical (${data.summary.critical})`, value: "critical" },
        { label: `Warning (${data.summary.warning})`, value: "warning" },
        { label: `Info (${data.summary.info})`, value: "info" },
        { label: `OK (${data.summary.ok})`, value: "ok" },
        { label: `Unknown (${data.summary.unknown})`, value: "unknown" },
      ]
    : [];

  const matrixColumns = [
    { title: "Host", dataIndex: "host", key: "host", fixed: "left" as const, width: 120 },
    {
      title: "Role",
      dataIndex: "role",
      key: "role",
      width: 110,
      render: (value: string) => <Tag color={value === "coordinator" ? "gold" : "blue"}>{value}</Tag>,
    },
    {
      title: "Segment IDs",
      dataIndex: "segmentIds",
      key: "segmentIds",
      width: 120,
      render: (value: number[]) => (value.length ? value.join(", ") : "—"),
    },
    ...(data?.matrixColumns ?? []).map((column) => ({
      title: column.unit ? `${column.label} (${column.unit})` : column.label,
      key: column.name,
      width: 150,
      render: (_: unknown, row: { values: Record<string, string> }) => (
        <span className="mono">{row.values[column.name] ?? "—"}</span>
      ),
    })),
  ];

  return (
    <div>
      <Space align="center" wrap style={{ marginBottom: 16 }}>
        <Title level={4} style={{ margin: 0 }}>
          Database settings
        </Title>
        <Button icon={<ReloadOutlined />} onClick={refresh} loading={loading || refreshing}>
          Refresh
        </Button>
        {data && (
          <Text type="secondary">Generated {new Date(data.generatedAt).toLocaleString()}</Text>
        )}
      </Space>

      <ErrorAlert error={error} />
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 16 }}
        message="Database-level configuration checks"
        description="Checks the server parameters and their consistency across segments. The Host OS checks tab covers sysctl, limits and other host settings. Suggestions are read-only and never applied automatically."
      />
      {data?.missingMemoryHosts && data.missingMemoryHosts.length > 0 && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message="Host memory data is not available yet"
          description={`Missing host memory readings for ${data.missingMemoryHosts.join(", ")}. The VMEM and shared_buffers checks will become available after the next procfs collection.`}
        />
      )}

      <Spin spinning={loading}>
        {data && (
          <>
            <Row gutter={[16, 16]} style={{ marginBottom: 16 }}>
              <Col flex="1 1 160px">
                <Card>
                  <Statistic title="Critical" value={data.summary.critical} valueStyle={{ color: data.summary.critical ? "#e05252" : undefined }} />
                </Card>
              </Col>
              <Col flex="1 1 160px">
                <Card>
                  <Statistic title="Warning" value={data.summary.warning} valueStyle={{ color: data.summary.warning ? "#d98b3a" : undefined }} />
                </Card>
              </Col>
              <Col flex="1 1 160px">
                <Card>
                  <Statistic title="Info" value={data.summary.info} />
                </Card>
              </Col>
              <Col flex="1 1 160px">
                <Card>
                  <Statistic title="OK" value={data.summary.ok} />
                </Card>
              </Col>
              <Col flex="1 1 160px">
                <Card>
                  <Statistic title="Unknown" value={data.summary.unknown} />
                </Card>
              </Col>
            </Row>

            <Card title="Hosts × settings matrix" style={{ marginBottom: 16 }}>
              <Table
                size="small"
                pagination={false}
                dataSource={data.matrixRows}
                rowKey="host"
                columns={matrixColumns}
                scroll={{ x: 1300 }}
              />
            </Card>

            <Card title="Memory basis (VMEM estimate)" style={{ marginBottom: 16 }}>
              {data.memoryBasis.length === 0 ? (
                <Empty description="No host memory basis is available yet" />
              ) : (
                <MemoryBasisTable rows={data.memoryBasis} />
              )}
              <Text type="secondary" style={{ display: "block", marginTop: 10 }}>
                The formula uses host RAM, swap, and a conservative max-acting-primaries count
                (primaries plus mirrors on each segment host).
              </Text>
            </Card>

            <Card
              title={`Checks (${filteredChecks.length} of ${data.summary.total})`}
              extra={
                <Select
                  value={severityFilter}
                  onChange={setSeverityFilter}
                  options={severityOptions}
                  style={{ width: 190 }}
                />
              }
            >
              {filteredChecks.length === 0 ? (
                <Empty description="No checks match this severity" />
              ) : (
                filteredChecks.map((check) => <CheckCard key={check.id} check={check} />)
              )}
            </Card>
          </>
        )}
        {!data && !loading && !error && (
          <Card>
            <Empty description="No Config Advisor report available" />
          </Card>
        )}
      </Spin>
    </div>
  );
}

export default function ConfigAdvisorPage() {
  return (
    <div>
      <Title level={3} style={{ marginBottom: 16 }}>
        Config Advisor
      </Title>
      <Tabs
        defaultActiveKey="database"
        items={[
          { key: "database", label: "Database settings", children: <DatabaseConfigAdvisorPanel /> },
          { key: "host", label: "Host OS checks", children: <HostConfigAdvisorPanel /> },
        ]}
      />
    </div>
  );
}
