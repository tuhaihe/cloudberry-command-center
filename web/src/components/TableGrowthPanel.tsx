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
import { Alert, Card, Empty, Table, Typography } from "antd";
import type { TableProps } from "antd";
import { getTableGrowth, type SizeGrowth } from "../api/client";
import { formatBytes } from "../format";
import { useApi } from "../hooks/useApi";
import { dailySizes, formatDays, formatGrowth } from "../tableInsights";
import ErrorAlert from "./ErrorAlert";
import { MetricLineChart } from "./MetricTrendCharts";
import TableListFilters, { useTableListFilters } from "./TableListFilters";
import TableName from "./TableName";

const { Text } = Typography;

const DAY_MS = 86_400_000;
const DEFAULT_DAYS = 30;

const sizeColumns: NonNullable<TableProps<SizeGrowth>["columns"]> = [
  { title: "Growth", dataIndex: "bytesPerDay", key: "bytesPerDay", align: "right", render: formatGrowth },
  { title: "First size", dataIndex: "firstBytes", key: "firstBytes", align: "right", render: (value: number) => formatBytes(value) },
  { title: "Last size", dataIndex: "lastBytes", key: "lastBytes", align: "right", render: (value: number) => formatBytes(value) },
  {
    title: "Measured over",
    key: "period",
    align: "right",
    render: (_, row) => formatDays((Date.parse(row.lastAt) - Date.parse(row.firstAt)) / DAY_MS),
  },
];

/** How the databases and the largest tables grow. */
export default function TableGrowthPanel() {
  const { filters, change } = useTableListFilters(DEFAULT_DAYS);
  const { data, loading, refreshing, error } = useApi(
    (signal) => getTableGrowth(filters, { signal }),
    [JSON.stringify(filters)],
  );
  const chart = useMemo(() => dailySizes(data?.points ?? []), [data]);
  const databases = data?.databases ?? [];

  if (!error && data && !data.history.available) {
    return (
      <Alert
        type="info"
        showIcon
        message="Growth is not available"
        description={<>{data.history.reason} The current sizes are in the tab Largest Tables.</>}
      />
    );
  }
  const now = Date.now();
  const header = (
    <>
      <ErrorAlert error={error} />
      <div style={{ marginBottom: 16 }}>
        <TableListFilters
          databases={databases.map((item) => item.database)}
          days={filters.days}
          dayOptions={[7, 30, 90, 365]}
          dayLabel={(value) => `Last ${value} days`}
        />
      </div>
    </>
  );
  // Loaded data may belong to other filters, and empty tables would look like a result.
  if (error) return header;
  return (
    <>
      {header}
      {chart.times.length > 1 && (
        <div style={{ marginBottom: 16 }}>
          <MetricLineChart
            chart={{
              title: databases.length > chart.series.length ? "Size of the largest databases" : "Database size",
              hint: "Tables and indexes of the largest databases, one value per day",
              mode: "bytes",
              series: chart.series,
            }}
            times={chart.times}
            axis={{ from: now - filters.days * DAY_MS, to: now }}
            gapMs={2.5 * DAY_MS}
          />
        </div>
      )}
      <Card title="Databases" size="small" style={{ marginBottom: 16 }}>
        <Table
          size="small"
          loading={loading}
          dataSource={databases}
          columns={[{ title: "Database", dataIndex: "database", key: "database" }, ...sizeColumns]}
          rowKey="database"
          pagination={false}
          scroll={{ x: 700 }}
          locale={{ emptyText: <Empty description="No sizes were saved in this time. Each maintenance scan saves them once." /> }}
        />
      </Card>
      <Card title="Fastest growing tables" size="small">
        <div style={{ marginBottom: 12 }}>
          <Text type="secondary">
            Sizes include indexes. Growth needs measurements of at least one day. Only the largest tables of each database
            are measured one by one; the rest is part of the database size.
          </Text>
        </div>
        <Table
          size="small"
          loading={loading || refreshing}
          dataSource={data?.items ?? []}
          columns={[
            { title: "Database", dataIndex: "database", key: "database", width: 130, ellipsis: true },
            {
              title: "Table",
              key: "table",
              width: 340,
              render: (_, row) => <TableName database={row.database} schema={row.schema ?? ""} table={row.table ?? ""} />,
            },
            ...sizeColumns,
          ]}
          rowKey={(row) => JSON.stringify([row.database, row.schema, row.table])}
          scroll={{ x: 1000 }}
          locale={{ emptyText: <Empty description="No tables match the filters" /> }}
          pagination={{
            current: filters.page,
            pageSize: filters.pageSize,
            total: data?.total ?? 0,
            showSizeChanger: true,
            showTotal: (total) => `${total.toLocaleString()} tables`,
          }}
          onChange={(pagination) =>
            change({ page: String(pagination.current ?? 1), pageSize: String(pagination.pageSize ?? 20) })
          }
        />
      </Card>
    </>
  );
}
