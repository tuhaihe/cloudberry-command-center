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

import { Alert, Button, Card, Col, Empty, Progress, Row, Space, Statistic, Table, Tabs, Tooltip, Typography } from "antd";
import { ReloadOutlined } from "@ant-design/icons";
import { useNavigate } from "react-router-dom";
import { useApi } from "../hooks/useApi";
import { getStorage, type StorageSkew, type StorageTable, type StorageWorkfileQuery } from "../api/client";
import ErrorAlert from "../components/ErrorAlert";
import TableActivityPanel from "../components/TableActivityPanel";
import TableGrowthPanel from "../components/TableGrowthPanel";
import TableName from "../components/TableName";
import { useUrlParams } from "../hooks/useUrlParams";
import { forecastText, formatGrowth, urgentForecasts } from "../tableInsights";
import { formatBytes } from "../format";

const { Title, Text } = Typography;

/** A disk that may be full within this time is worth a warning. */
const FORECAST_WARNING_DAYS = 60;

function formatCollectedAt(value?: string): string {
  if (!value) return "";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString();
}

function tableTotal(table: StorageTable): number {
  return table.tableBytes + table.indexBytes;
}

export default function StoragePage() {
  const navigate = useNavigate();
  const [params, change] = useUrlParams();
  const { data, loading, refreshing, error, refresh } = useApi((signal) => getStorage({ signal }), []);

  const databases = data?.databases ?? [];
  const schemas = data?.schemas ?? [];
  const tables = data?.tables ?? [];
  const skew = data?.skew ?? [];
  const workfileSegments = data?.workfileSegments ?? [];
  const workfileQueries = data?.workfileQueries ?? [];
  const hostDisks = data?.hostDisks ?? [];
  const forecasts = data?.forecasts ?? [];
  const urgent = urgentForecasts(forecasts, FORECAST_WARNING_DAYS);
  const scanned = data?.scannedAt ? `As of the last maintenance scan, ${formatCollectedAt(data.scannedAt)}.` : "";
  const noScan = data && !data.scannedAt ? "No scan result yet. The first maintenance scan starts with Command Center." : "No data";

  const totalDatabaseBytes = databases.reduce((sum, database) => sum + database.sizeBytes, 0);
  const largestTable = tables[0];
  const worstSkew = skew[0];
  const totalWorkfileBytes = workfileSegments.reduce((sum, row) => sum + row.sizeBytes, 0);

  const flatHostDisks = hostDisks.flatMap((host) =>
    host.filesystems.map((filesystem) => ({
      hostname: host.hostname,
      ...filesystem,
      forecast: forecasts.find((item) => item.hostname === host.hostname && item.mountPoint === filesystem.mountPoint),
    })),
  );

  const databaseColumns = [
    { title: "Database", dataIndex: "name", key: "name" },
    {
      title: "Size",
      dataIndex: "sizeBytes",
      key: "sizeBytes",
      align: "right" as const,
      render: (value: number) => formatBytes(value),
    },
  ];

  const schemaColumns = [
    { title: "Database", dataIndex: "database", key: "database" },
    { title: "Schema", dataIndex: "schema", key: "schema" },
    {
      title: "Tables",
      dataIndex: "tableBytes",
      key: "tableBytes",
      align: "right" as const,
      render: (value: number) => formatBytes(value),
    },
    {
      title: "Indexes",
      dataIndex: "indexBytes",
      key: "indexBytes",
      align: "right" as const,
      render: (value: number) => formatBytes(value),
    },
    {
      title: "Total",
      key: "total",
      align: "right" as const,
      render: (_: unknown, row: (typeof schemas)[number]) =>
        formatBytes(row.tableBytes + row.indexBytes),
    },
  ];

  const tableColumns = [
    { title: "Database", dataIndex: "database", key: "database" },
    {
      title: "Table",
      key: "table",
      render: (_: unknown, row: StorageTable) => <TableName {...row} />,
    },
    {
      title: "Data",
      dataIndex: "tableBytes",
      key: "tableBytes",
      align: "right" as const,
      render: (value: number) => formatBytes(value),
    },
    {
      title: "Indexes",
      dataIndex: "indexBytes",
      key: "indexBytes",
      align: "right" as const,
      render: (value: number) => formatBytes(value),
    },
    {
      title: "Total",
      key: "total",
      align: "right" as const,
      render: (_: unknown, row: StorageTable) => formatBytes(tableTotal(row)),
    },
  ];

  const skewColumns = [
    { title: "Database", dataIndex: "database", key: "database" },
    {
      title: "Table",
      key: "table",
      render: (_: unknown, row: StorageSkew) => <TableName {...row} />,
    },
    {
      title: "Skew coefficient",
      dataIndex: "coefficient",
      key: "coefficient",
      align: "right" as const,
      render: (value: number) => value.toFixed(2),
    },
    {
      title: "Segments",
      key: "segments",
      render: (_: unknown, row: StorageSkew) => `${row.segments.length} segments`,
    },
  ];

  const workfileSegmentColumns = [
    { title: "Segment", dataIndex: "segmentId", key: "segmentId" },
    { title: "Host", dataIndex: "hostname", key: "hostname" },
    {
      title: "Spill size",
      dataIndex: "sizeBytes",
      key: "sizeBytes",
      align: "right" as const,
      render: (value: number) => formatBytes(value),
    },
    { title: "Files", dataIndex: "numFiles", key: "numFiles", align: "right" as const },
  ];

  const workfileQueryColumns = [
    {
      title: "Query",
      key: "query",
      width: 120,
      render: (_: unknown, row: StorageWorkfileQuery) =>
        row.ssid > 0 ? (
          <Button
            type="link"
            className="mono"
            onClick={() => navigate(`/query/${row.ssid}/${row.ccnt}`)}
          >
            {row.ssid}/{row.ccnt}
          </Button>
        ) : (
          "—"
        ),
    },
    { title: "User", dataIndex: "user", key: "user" },
    { title: "Database", dataIndex: "database", key: "database" },
    { title: "Segment", dataIndex: "segmentId", key: "segmentId" },
    {
      title: "Spill size",
      dataIndex: "sizeBytes",
      key: "sizeBytes",
      align: "right" as const,
      render: (value: number) => formatBytes(value),
    },
    { title: "Files", dataIndex: "numFiles", key: "numFiles", align: "right" as const },
    {
      title: "Query text",
      dataIndex: "queryText",
      key: "queryText",
      width: 420,
      ellipsis: true,
      render: (value: string) => (
        <span className="mono truncate" title={value}>
          {value}
        </span>
      ),
    },
  ];

  const hostDiskColumns = [
    { title: "Host", dataIndex: "hostname", key: "hostname" },
    {
      title: "Mount point / data directory",
      dataIndex: "mountPoint",
      key: "mountPoint",
      render: (value: string) => <code>{value}</code>,
    },
    {
      title: "Usage",
      dataIndex: "usedPercent",
      key: "usedPercent",
      width: 150,
      render: (value: number) => (
        <Progress
          percent={Math.round(value)}
          size="small"
          status={value >= 90 ? "exception" : value >= 75 ? "active" : "normal"}
        />
      ),
    },
    {
      title: "Growth",
      key: "growth",
      align: "right" as const,
      render: (_: unknown, row: (typeof flatHostDisks)[number]) =>
        row.forecast && row.forecast.status !== "too_short" ? formatGrowth(row.forecast.bytesPerDay) : "—",
    },
    {
      title: (
        <Tooltip title="Compares the usual growth of the last 7, 30 and 90 days and the average of the whole history. The range shows how far they disagree. It is an estimate: a large load or a cleanup changes it.">
          Full (estimate)
        </Tooltip>
      ),
      key: "forecast",
      width: 200,
      render: (_: unknown, row: (typeof flatHostDisks)[number]) => (
        <>
          {forecastText(row.forecast)}
          {row.forecast?.status === "filling" && (
            <div>
              <Text type="secondary">from {row.forecast.days} days of history</Text>
            </div>
          )}
        </>
      ),
    },
    { title: "Device", dataIndex: "device", key: "device", ellipsis: true },
    { title: "FS type", dataIndex: "fsType", key: "fsType" },
    {
      title: "Total",
      dataIndex: "totalBytes",
      key: "totalBytes",
      align: "right" as const,
      render: (value: number) => formatBytes(value),
    },
    {
      title: "Used",
      dataIndex: "usedBytes",
      key: "usedBytes",
      align: "right" as const,
      render: (value: number) => formatBytes(value),
    },
    {
      title: "Available",
      dataIndex: "availableBytes",
      key: "availableBytes",
      align: "right" as const,
      render: (value: number) => formatBytes(value),
    },
  ];

  return (
    <div>
      <Space align="center" style={{ marginBottom: 16 }}>
        <Title level={3} style={{ margin: 0 }}>
          Storage
        </Title>
        <Button icon={<ReloadOutlined />} onClick={refresh} loading={loading || refreshing}>
          Refresh
        </Button>
        {data?.collectedAt && (
          <Text type="secondary">Collected {formatCollectedAt(data.collectedAt)}</Text>
        )}
      </Space>

      <ErrorAlert error={error} />
      {data?.hostDisksError && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message="Host filesystem data is partially unavailable"
          description={data.hostDisksError}
        />
      )}

      {data && data.databaseErrors.length > 0 && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message="Some databases could not be scanned. Their table sizes are older or missing."
          description={data.databaseErrors.map((item) => (
            <div key={item.database}>
              {item.database}: {item.error}
            </div>
          ))}
        />
      )}
      {urgent.length > 0 && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message={urgent.length === 1 ? "A disk may be full soon" : `${urgent.length} disks may be full soon`}
          description={urgent.slice(0, 5).map((item) => (
            <div key={`${item.hostname}-${item.mountPoint}`}>
              {item.hostname} {item.mountPoint}: {forecastText(item)}, {formatGrowth(item.bytesPerDay)}
            </div>
          ))}
          action={
            <Button size="small" onClick={() => change({ tab: "growth" })}>
              What grows
            </Button>
          }
        />
      )}

      <Row gutter={[16, 16]} style={{ marginBottom: 16 }}>
        <Col xs={12} md={6}>
          <Card loading={loading}>
            <Statistic title="Total Database Size" value={formatBytes(totalDatabaseBytes)} />
          </Card>
        </Col>
        <Col xs={12} md={6}>
          <Card loading={loading}>
            <Statistic
              title="Largest Table"
              value={largestTable ? formatBytes(tableTotal(largestTable)) : "—"}
              suffix={
                largestTable ? (
                  <span style={{ marginLeft: 8 }}>{largestTable.table}</span>
                ) : undefined
              }
            />
          </Card>
        </Col>
        <Col xs={12} md={6}>
          <Card loading={loading}>
            <Statistic
              title="Worst Skew"
              value={worstSkew ? worstSkew.coefficient.toFixed(2) : "—"}
              suffix={
                worstSkew ? (
                  <span style={{ marginLeft: 8 }}>{worstSkew.table}</span>
                ) : undefined
              }
            />
          </Card>
        </Col>
        <Col xs={12} md={6}>
          <Card loading={loading}>
            <Statistic title="Workfile Spill" value={formatBytes(totalWorkfileBytes)} />
          </Card>
        </Col>
      </Row>

      <Tabs
        activeKey={params.get("tab") ?? "databases"}
        onChange={(tab) =>
          change({ tab, database: "", search: "", days: "", use: "", sort: "", order: "", page: "", pageSize: "" })
        }
        destroyInactiveTabPane
        items={[
          {
            key: "databases",
            label: "Databases & Schemas",
            children: (
              <>
                <Card title="Database sizes" style={{ marginBottom: 16 }}>
                  <Table
                    size="small"
                    loading={loading}
                    dataSource={databases}
                    columns={databaseColumns}
                    rowKey="name"
                    pagination={false}
                  />
                </Card>
                <Card title="Schema sizes (tables + indexes)" extra={<Text type="secondary">{scanned}</Text>}>
                  <Table
                    size="small"
                    loading={loading}
                    dataSource={schemas}
                    columns={schemaColumns}
                    rowKey={(row) => `${row.database}-${row.schema}`}
                    pagination={{ pageSize: 20, showSizeChanger: true, hideOnSinglePage: true }}
                    locale={{ emptyText: <Empty description={noScan} /> }}
                    scroll={{ x: 700 }}
                  />
                </Card>
              </>
            ),
          },
          {
            key: "tables",
            label: "Largest Tables",
            children: (
              <Card title="Largest tables (top 50 across databases)" extra={<Text type="secondary">{scanned}</Text>}>
                <Table
                  size="small"
                  loading={loading}
                  dataSource={tables}
                  columns={tableColumns}
                  rowKey={(row) => `${row.database}-${row.oid}`}
                  pagination={{ pageSize: 20, showSizeChanger: true }}
                  scroll={{ x: 900 }}
                  locale={{ emptyText: <Empty description={noScan} /> }}
                />
              </Card>
            ),
          },
          { key: "cold", label: "Cold Tables", children: <TableActivityPanel /> },
          { key: "growth", label: "Growth", children: <TableGrowthPanel /> },
          {
            key: "skew",
            label: "Data Skew",
            children: (
              <Card title="Data skew (worst offenders first)">
                <Alert
                  type="info"
                  showIcon
                  style={{ marginBottom: 16 }}
                  message={
                    data?.skewMaxTables === 0
                      ? "The check is turned off: recommendations.skew_max_tables is 0 in the configuration file."
                      : data?.skewCheckedAt
                        ? `Rows were counted per segment in the ${data.skewMaxTables} largest tables of each database on ${formatCollectedAt(data.skewCheckedAt)}. Expand a row to see rows and size per segment.`
                        : "Skew is not checked yet. The check reads whole tables, so it runs only in the scheduled maintenance scan or with Run now in Recommendations."
                  }
                />
                <Table
                  size="small"
                  loading={loading}
                  dataSource={skew}
                  columns={skewColumns}
                  rowKey={(row) => `${row.database}-${row.oid}`}
                  pagination={{ pageSize: 20, showSizeChanger: true, hideOnSinglePage: true }}
                  scroll={{ x: 800 }}
                  locale={{ emptyText: <Empty description={data?.skewCheckedAt ? "No skew was found" : "Not checked yet"} /> }}
                  expandable={{
                    expandedRowRender: (row: StorageSkew) => (
                      <Table
                        size="small"
                        pagination={false}
                        dataSource={row.segments}
                        rowKey="segmentId"
                        columns={[
                          { title: "Segment", dataIndex: "segmentId", key: "segmentId" },
                          {
                            title: "Rows",
                            dataIndex: "rowCount",
                            key: "rowCount",
                            align: "right" as const,
                            render: (value: number) => value.toLocaleString(),
                          },
                          {
                            title: "Size",
                            dataIndex: "sizeBytes",
                            key: "sizeBytes",
                            align: "right" as const,
                            render: (value: number) => formatBytes(value),
                          },
                        ]}
                      />
                    ),
                  }}
                />
              </Card>
            ),
          },
          {
            key: "workfiles",
            label: "Workfile Spill",
            children: (
              <>
                <Card title="Current workfiles per segment" style={{ marginBottom: 16 }}>
                  <Table
                    size="small"
                    loading={loading}
                    dataSource={workfileSegments}
                    columns={workfileSegmentColumns}
                    rowKey={(row) => `${row.segmentId}-${row.hostname}`}
                    pagination={false}
                    locale={{ emptyText: <Empty description="No current workfiles" /> }}
                  />
                </Card>
                <Card title="Current workfiles per query">
                  <Table
                    size="small"
                    loading={loading}
                    dataSource={workfileQueries}
                    columns={workfileQueryColumns}
                    rowKey={(row) => `${row.ssid}-${row.ccnt}-${row.segmentId}-${row.pid}`}
                    pagination={{ pageSize: 20, showSizeChanger: true }}
                    scroll={{ x: 1100 }}
                    locale={{ emptyText: <Empty description="No current workfile queries" /> }}
                  />
                </Card>
              </>
            ),
          },
          {
            key: "hosts",
            label: "Host Disks",
            children: (
              <Card title="Disk usage per host and mount point">
                {data?.forecastsError && (
                  <Alert type="info" showIcon style={{ marginBottom: 16 }} message={data.forecastsError} />
                )}
                {flatHostDisks.length === 0 ? (
                  <Empty description="No host filesystem data reported yet" />
                ) : (
                  <Table
                    size="small"
                    loading={loading}
                    dataSource={flatHostDisks}
                    columns={hostDiskColumns}
                    rowKey={(row) => `${row.hostname}-${row.mountPoint}`}
                    pagination={false}
                    scroll={{ x: 1400 }}
                  />
                )}
              </Card>
            ),
          },
        ]}
      />
    </div>
  );
}
