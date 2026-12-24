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

import { Card, Col, Empty, Row, Segmented, Space, Statistic, Table, Tag, Tooltip, Typography } from "antd";
import type { TableProps } from "antd";
import { getTableActivity, type TableUse, type TableUseKind } from "../api/client";
import { formatBytes } from "../format";
import { useApi } from "../hooks/useApi";
import { formatDays, tableUseLabel } from "../tableInsights";
import ActivitySetupAlert from "./ActivitySetupAlert";
import ErrorAlert from "./ErrorAlert";
import TableListFilters, { useTableListFilters } from "./TableListFilters";
import TableName from "./TableName";

const { Text } = Typography;

const DEFAULT_DAYS = 90;
const USE_COLORS: Record<TableUseKind, string> = { cold: "blue", unclear: "default", read: "green" };
const USE_KINDS: string[] = ["cold", "unclear", "read"];

function LastUse({ at, user, item }: { at: string | null; user?: string; item: TableUse }) {
  if (!at) {
    return (
      <Tooltip title={`Nothing recorded since ${new Date(item.observedSince).toLocaleString()}`}>
        <Text type="secondary">None seen</Text>
      </Tooltip>
    );
  }
  const time = new Date(at).toLocaleString();
  if (item.source === "counters") {
    return <Tooltip title="Seen by the scan at this time. The real time is earlier.">before {time}</Tooltip>;
  }
  return (
    <>
      {time}
      {user && <div><Text type="secondary">by {user}</Text></div>}
    </>
  );
}

/** Which of the largest tables nobody reads. */
export default function TableActivityPanel() {
  const { filters, params, change } = useTableListFilters(DEFAULT_DAYS);
  const rawUse = params.get("use") ?? "cold";
  const use = USE_KINDS.includes(rawUse) ? (rawUse as TableUseKind) : undefined;
  const sort = params.get("sort") ?? "size";
  const order = params.get("order") === "asc" ? "asc" : "desc";
  const request = { ...filters, use, sort, order } as const;
  const { data: loaded, loading, refreshing, error } = useApi(
    (signal) => getTableActivity(request, { signal }),
    [JSON.stringify(request)],
  );
  // After an error the loaded data may belong to other filters.
  const data = error ? null : loaded;

  const sortOrder = (key: string) => (sort === key ? (order === "asc" ? "ascend" as const : "descend" as const) : null);
  const columns: TableProps<TableUse>["columns"] = [
    { title: "Database", dataIndex: "database", key: "database", width: 130, ellipsis: true },
    {
      title: "Table",
      key: "name",
      width: 380,
      sorter: true,
      sortOrder: sortOrder("name"),
      render: (_, row) => <TableName {...row} />,
    },
    {
      title: "Size with indexes",
      dataIndex: "sizeBytes",
      key: "size",
      align: "right",
      width: 150,
      sorter: true,
      sortOrder: sortOrder("size"),
      render: (value: number) => formatBytes(value),
    },
    {
      title: "Use",
      key: "use",
      width: 170,
      render: (_, row) => (
        <>
          <Tag color={USE_COLORS[row.use]}>{tableUseLabel(row)}</Tag>
          {row.use !== "read" && (
            <div>
              <Text type="secondary">
                {row.use === "cold" ? `for ${formatDays(row.unreadDays)}` : `observed ${formatDays(row.unreadDays)}`}
              </Text>
            </div>
          )}
        </>
      ),
    },
    {
      title: "Last read",
      key: "lastRead",
      width: 200,
      sorter: true,
      sortOrder: sortOrder("lastRead"),
      render: (_, row) => <LastUse at={row.lastRead} user={row.lastReader} item={row} />,
    },
    {
      title: "Last write",
      key: "lastWrite",
      width: 200,
      sorter: true,
      sortOrder: sortOrder("lastWrite"),
      render: (_, row) => <LastUse at={row.lastWrite} user={row.lastWriter} item={row} />,
    },
    {
      title: <Tooltip title="Statements that read or wrote the table, from gp_relaccess_stats">Reads / writes</Tooltip>,
      key: "counts",
      align: "right",
      width: 130,
      render: (_, row) => `${row.reads?.toLocaleString() ?? "—"} / ${row.writes?.toLocaleString() ?? "—"}`,
    },
    {
      title: (
        <Tooltip title="Newest change of a data file, from gp_relsizes_stats. Maintenance such as VACUUM changes files too.">
          Files changed
        </Tooltip>
      ),
      dataIndex: "filesChangedAt",
      key: "filesChangedAt",
      width: 180,
      render: (value: string | null) => (value ? new Date(value).toLocaleString() : "—"),
    },
  ];

  const databases = data?.databases ?? [];
  const withTables = databases.filter((item) => item.tables > 0);
  const observed = withTables.map((item) => Date.parse(item.observedSince));
  const observedDays = observed.length > 0 ? (Date.now() - Math.max(...observed)) / 86_400_000 : 0;
  const emptyText = () => {
    if (!data) return "No data";
    if (databases.length === 0) return "No scan result yet. The first maintenance scan starts with Command Center.";
    if (use === "cold" && data.unclear.tables > 0 && data.cold.tables === 0) {
      return `No table is known to be unread for ${filters.days} days yet. ${data.unclear.tables.toLocaleString()} tables have no known read, but were observed for a shorter time.`;
    }
    return "No tables match the filters";
  };

  return (
    <>
      <ErrorAlert error={error} />
      <ActivitySetupAlert databases={withTables} />
      <Row gutter={[16, 16]} style={{ marginBottom: 16 }}>
        {(
          [
            [`Not read for ${filters.days} days`, data?.cold, "These tables can be archived or moved to cheaper storage after a check with their owner."],
            ["Too early to say", data?.unclear, `No read is known, but the table was observed for less than ${filters.days} days.`],
            [`Read in the last ${filters.days} days`, data?.read, "At least one read was recorded in this time."],
          ] as const
        ).map(([title, sum, hint]) => (
          <Col xs={24} md={8} key={title}>
            <Card loading={loading} size="small">
              <Tooltip title={hint}>
                <Statistic
                  title={title}
                  value={databases.length > 0 ? formatBytes(sum?.bytes) : "—"}
                  suffix={sum && databases.length > 0 ? <Text type="secondary">{sum.tables.toLocaleString()} tables</Text> : undefined}
                />
              </Tooltip>
            </Card>
          </Col>
        ))}
      </Row>
      <Card size="small">
        <Space wrap style={{ marginBottom: 12 }}>
          <TableListFilters
            databases={databases.map((item) => item.database)}
            days={filters.days}
            dayOptions={[7, 30, 90, 180, 365]}
            dayLabel={(value) => `Not read for ${value} days`}
          />
          <Segmented
            aria-label="Use"
            value={use ?? "all"}
            onChange={(value) => change({ use: value === "cold" ? "" : String(value), page: "" })}
            options={[
              { value: "cold", label: "Not read" },
              { value: "unclear", label: "Too early to say" },
              { value: "read", label: "Read" },
              { value: "all", label: "All" },
            ]}
          />
        </Space>
        {withTables.length > 0 && (
          <div style={{ marginBottom: 12 }}>
            <Text type="secondary">
              Observed for {formatDays(observedDays)}
              {withTables.length > 1 && " in the database with the shortest observation"}. As of the last scan,{" "}
              {new Date(Math.min(...withTables.map((item) => Date.parse(item.scannedAt)))).toLocaleString()}.
              {data && data.other.tables > 0 &&
                ` ${data.other.tables.toLocaleString()} smaller tables (${formatBytes(data.other.bytes)}) are not listed.`}
            </Text>
          </div>
        )}
        <Table
          size="small"
          loading={loading || refreshing}
          dataSource={data?.items ?? []}
          columns={columns}
          rowKey={(row) => `${row.database}-${row.oid}`}
          scroll={{ x: 1540 }}
          locale={{ emptyText: <Empty description={emptyText()} /> }}
          pagination={{
            current: filters.page,
            pageSize: filters.pageSize,
            total: data?.total ?? 0,
            showSizeChanger: true,
            showTotal: (total) => `${total.toLocaleString()} tables`,
          }}
          onChange={(pagination, _filters, sorter, { action }) => {
            if (action === "sort") {
              const next = Array.isArray(sorter) ? sorter[0] : sorter;
              change({
                sort: next?.order ? String(next.columnKey) : "",
                order: next?.order === "ascend" ? "asc" : "",
                page: "",
              });
              return;
            }
            change({ page: String(pagination.current ?? 1), pageSize: String(pagination.pageSize ?? 20) });
          }}
        />
      </Card>
    </>
  );
}
