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

import { useDeferredValue, useEffect, useMemo, useState, type Key } from "react";
import { Link, useSearchParams } from "react-router-dom";
import {
  Button,
  Card,
  Col,
  Descriptions,
  Empty,
  Input,
  Row,
  Space,
  Spin,
  Statistic,
  Table,
  Tabs,
  Tag,
  Tree,
  Typography,
} from "antd";
import type { DataNode } from "antd/es/tree";
import { ReloadOutlined, SearchOutlined } from "@ant-design/icons";
import { useApi } from "../hooks/useApi";
import {
  getDatabaseTree,
  getTableDetail,
  type TableDetail,
  type TableDetailResponse,
  type TableIndex,
  type TableSegment,
} from "../api/client";
import ErrorAlert from "../components/ErrorAlert";
import TableUsagePanel from "../components/TableUsagePanel";
import { useTheme } from "../contexts/ThemeContext";
import { getCodeBlockStyle } from "../theme";
import { tableBrowserPath } from "../tableLinks";
import { formatBytes } from "../format";

const { Title, Text } = Typography;

interface FlatTable {
  database: string;
  schema: string;
  table: string;
}

function tableKey(database: string, schema: string, table: string): string {
  return `table:${JSON.stringify([database, schema, table])}`;
}

function formatTime(value?: string | null): string {
  if (!value) return "Never";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString();
}

function storageColor(storageType: string): string {
  if (storageType === "AO column") return "purple";
  if (storageType === "AO row") return "blue";
  if (storageType === "Partitioned") return "gold";
  return "default";
}

function TableDetailView({ detail }: { detail: TableDetail }) {
  const { mode } = useTheme();
  const codeStyle = getCodeBlockStyle(mode);

  const segmentTotal = detail.segments.reduce((sum, segment) => sum + segment.sizeBytes, 0);

  return (
    <>
      <Card style={{ marginBottom: 16 }}>
        <Space wrap align="center" style={{ marginBottom: 8 }}>
          <Title level={4} style={{ margin: 0 }}>
            <span className="mono">
              {detail.schema}.{detail.name}
            </span>
          </Title>
          <Tag color={storageColor(detail.storageType)}>{detail.storageType || "Unknown"}</Tag>
          {detail.compression && detail.compression !== "none" && (
            <Tag color="cyan">Compression: {detail.compression}</Tag>
          )}
          {detail.isPartition && <Tag>Partition</Tag>}
          {detail.partitionBound && <Tag>{detail.partitionBound}</Tag>}
        </Space>
        <Text type="secondary">
          Database: {detail.database} · Owner: {detail.owner} · OID: {detail.oid}
        </Text>
      </Card>

      <Row gutter={[16, 16]} style={{ marginBottom: 16 }}>
        <Col xs={12} md={6}>
          <Card>
            <Statistic title="Total size" value={formatBytes(detail.totalBytes)} />
          </Card>
        </Col>
        <Col xs={12} md={6}>
          <Card>
            <Statistic title="Row estimate" value={detail.rowEstimate.toLocaleString()} />
          </Card>
        </Col>
        <Col xs={12} md={6}>
          <Card>
            <Statistic title="Dead tuples" value={detail.deadTuples.toLocaleString()} />
          </Card>
        </Col>
        <Col xs={12} md={6}>
          <Card>
            <Statistic
              title="Estimated bloat"
              value={detail.bloatExpectedPages > 0 ? `${detail.bloatRatioPercent.toFixed(1)}%` : "—"}
              suffix={
                detail.bloatBytes > 0 ? (
                  <span style={{ marginLeft: 8 }}>{formatBytes(detail.bloatBytes)}</span>
                ) : undefined
              }
            />
          </Card>
        </Col>
      </Row>

      <Tabs
        defaultActiveKey="overview"
        items={[
          {
            key: "overview",
            label: "Overview",
            children: (
              <>
                <Card title="Definition and maintenance" size="small" style={{ marginBottom: 16 }}>
                  <Descriptions bordered size="small" column={{ xs: 1, sm: 2, md: 3 }}>
                    <Descriptions.Item label="Distribution">
                      <span className="mono">{detail.distribution || "—"}</span>
                    </Descriptions.Item>
                    <Descriptions.Item label="Partition key">
                      <span className="mono">{detail.partitionKey || "—"}</span>
                    </Descriptions.Item>
                    <Descriptions.Item label="Partition bound">
                      <span className="mono">{detail.partitionBound || "—"}</span>
                    </Descriptions.Item>
                    <Descriptions.Item label="Access method">
                      {detail.accessMethod || "—"}
                    </Descriptions.Item>
                    <Descriptions.Item label="Relation kind">{detail.relKind}</Descriptions.Item>
                    <Descriptions.Item label="Relation pages">
                      {detail.relPages.toLocaleString()}
                    </Descriptions.Item>
                    <Descriptions.Item label="Data bytes">
                      {formatBytes(detail.dataBytes)}
                    </Descriptions.Item>
                    <Descriptions.Item label="Table bytes">
                      {formatBytes(detail.tableBytes)}
                    </Descriptions.Item>
                    <Descriptions.Item label="Index bytes">
                      {formatBytes(detail.indexBytes)}
                    </Descriptions.Item>
                    <Descriptions.Item label="TOAST bytes">
                      {formatBytes(detail.toastBytes)}
                    </Descriptions.Item>
                    <Descriptions.Item label="Additional bytes">
                      {formatBytes(detail.additionalBytes)}
                    </Descriptions.Item>
                    <Descriptions.Item label="Bloat pages">
                      {detail.bloatExpectedPages > 0
                        ? `${detail.bloatActualPages} actual / ${detail.bloatExpectedPages} expected`
                        : "—"}
                    </Descriptions.Item>
                    <Descriptions.Item label="Bloat diagnosis">
                      {detail.bloatDiagnosis || "—"}
                    </Descriptions.Item>
                    <Descriptions.Item label="Last vacuum">
                      {formatTime(detail.lastVacuum)}
                    </Descriptions.Item>
                    <Descriptions.Item label="Last autovacuum">
                      {formatTime(detail.lastAutovacuum)}
                    </Descriptions.Item>
                    <Descriptions.Item label="Last analyze">
                      {formatTime(detail.lastAnalyze)}
                    </Descriptions.Item>
                    <Descriptions.Item label="Last autoanalyze">
                      {formatTime(detail.lastAutoanalyze)}
                    </Descriptions.Item>
                  </Descriptions>
                </Card>
                {detail.partitions.length > 0 && (
                  <Card title={`Partitions (${detail.partitions.length})`} size="small">
                    <Table
                      size="small"
                      pagination={false}
                      dataSource={detail.partitions}
                      rowKey="oid"
                      columns={[
                        {
                          title: "Partition",
                          dataIndex: "name",
                          key: "name",
                          render: (value: string) => (
                            <Link to={tableBrowserPath(detail.database, detail.schema, value)}>
                              <span className="mono">{value}</span>
                            </Link>
                          ),
                        },
                        { title: "Level", dataIndex: "level", key: "level" },
                        {
                          title: "Bound",
                          dataIndex: "bound",
                          key: "bound",
                          render: (value: string) => <span className="mono">{value || "—"}</span>,
                        },
                      ]}
                    />
                  </Card>
                )}
              </>
            ),
          },
          {
            key: "activity",
            label: "Activity & growth",
            children: <TableUsagePanel database={detail.database} schema={detail.schema} table={detail.name} />,
          },
          {
            key: "columns",
            label: `Columns (${detail.columns.length})`,
            children: (
              <Card size="small">
                <Table
                  size="small"
                  pagination={false}
                  dataSource={detail.columns}
                  rowKey="position"
                  scroll={{ x: 800 }}
                  columns={[
                    { title: "#", dataIndex: "position", key: "position", width: 60 },
                    { title: "Column", dataIndex: "name", key: "name" },
                    {
                      title: "Type",
                      dataIndex: "dataType",
                      key: "dataType",
                      render: (value: string) => <span className="mono">{value}</span>,
                    },
                    {
                      title: "Not null",
                      dataIndex: "notNull",
                      key: "notNull",
                      render: (value: boolean) => (value ? <Tag color="green">NOT NULL</Tag> : "—"),
                    },
                    {
                      title: "Default",
                      dataIndex: "defaultExpr",
                      key: "defaultExpr",
                      render: (value: string) => <span className="mono">{value || "—"}</span>,
                    },
                  ]}
                />
              </Card>
            ),
          },
          {
            key: "ddl",
            label: "DDL",
            children: (
              <Card size="small">
                <pre style={codeStyle}>{detail.ddl}</pre>
              </Card>
            ),
          },
          {
            key: "indexes",
            label: `Indexes (${detail.indexes.length})`,
            children: (
              <Card size="small">
                {detail.indexes.length === 0 ? (
                  <Empty description="No indexes on this table" />
                ) : (
                  <Table
                    size="small"
                    pagination={false}
                    dataSource={detail.indexes}
                    rowKey="oid"
                    scroll={{ x: 1100 }}
                    columns={[
                      {
                        title: "Index",
                        key: "name",
                        render: (_: unknown, row: TableIndex) => (
                          <Space>
                            <span className="mono">{row.name}</span>
                            {row.isPrimary && <Tag color="gold">PRIMARY</Tag>}
                            {row.isUnique && !row.isPrimary && <Tag>UNIQUE</Tag>}
                            {!row.isValid && <Tag color="red">INVALID</Tag>}
                          </Space>
                        ),
                      },
                      {
                        title: "Size",
                        dataIndex: "sizeBytes",
                        key: "sizeBytes",
                        align: "right" as const,
                        render: (value: number) => formatBytes(value),
                      },
                      {
                        title: "Scans",
                        dataIndex: "scanCount",
                        key: "scanCount",
                        align: "right" as const,
                        render: (value: number) => value.toLocaleString(),
                      },
                      {
                        title: "Tuples read",
                        dataIndex: "tuplesRead",
                        key: "tuplesRead",
                        align: "right" as const,
                        render: (value: number) => value.toLocaleString(),
                      },
                      {
                        title: "Tuples fetched",
                        dataIndex: "tuplesFetched",
                        key: "tuplesFetched",
                        align: "right" as const,
                        render: (value: number) => value.toLocaleString(),
                      },
                      {
                        title: "Definition",
                        dataIndex: "definition",
                        key: "definition",
                        width: 460,
                        ellipsis: true,
                        render: (value: string) => (
                          <span className="mono" title={value}>
                            {value}
                          </span>
                        ),
                      },
                    ]}
                  />
                )}
              </Card>
            ),
          },
          {
            key: "segments",
            label: `Segments (${detail.segments.length})`,
            children: (
              <Card size="small">
                {detail.segments.length === 0 ? (
                  <Empty description="Per-segment information is unavailable" />
                ) : (
                  <Table
                    size="small"
                    pagination={false}
                    dataSource={detail.segments}
                    rowKey="segmentId"
                    columns={[
                      { title: "Segment", dataIndex: "segmentId", key: "segmentId" },
                      { title: "Host", dataIndex: "hostname", key: "hostname" },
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
                      {
                        title: "Share",
                        key: "share",
                        render: (_: unknown, row: TableSegment) =>
                          segmentTotal > 0 ? `${((row.sizeBytes / segmentTotal) * 100).toFixed(1)}%` : "—",
                      },
                    ]}
                  />
                )}
              </Card>
            ),
          },
        ]}
      />
    </>
  );
}

export default function DatabasesPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  const [search, setSearch] = useState("");
  // Filtering the full tree on every keystroke is slow on large catalogs;
  // let React filter with the deferred value while the input stays responsive.
  const deferredSearch = useDeferredValue(search);
  const [expandedKeys, setExpandedKeys] = useState<Key[]>([]);
  const database = searchParams.get("database") ?? "";
  const schema = searchParams.get("schema") ?? "";
  const table = searchParams.get("table") ?? "";
  const hasSelection = Boolean(database && schema && table);
  const selectedKey = hasSelection ? tableKey(database, schema, table) : undefined;

  const { data: tree, loading: treeLoading, error: treeError, refresh: refreshTree } = useApi(
    () => getDatabaseTree(),
    [],
  );
  const {
    data: detailResponse,
    loading: detailLoading,
    error: detailError,
    refresh: refreshDetail,
  } = useApi<TableDetailResponse | null>(
    () =>
      hasSelection
        ? getTableDetail({ database, schema, table })
        : Promise.resolve(null),
    [database, schema, table],
  );

  const detail =
    detailResponse?.table &&
    detailResponse.table.database === database &&
    detailResponse.table.schema === schema &&
    detailResponse.table.name === table
      ? detailResponse.table
      : null;

  const tableLookup = useMemo(() => {
    const lookup = new Map<string, FlatTable>();
    for (const db of tree?.databases ?? []) {
      for (const sc of db.schemas) {
        for (const tbl of sc.tables) {
          lookup.set(tableKey(db.name, sc.name, tbl.name), {
            database: db.name,
            schema: sc.name,
            table: tbl.name,
          });
        }
      }
    }
    return lookup;
  }, [tree]);

  const filteredTree: DataNode[] = useMemo(() => {
    const needle = deferredSearch.trim().toLowerCase();
    const result: DataNode[] = [];
    for (const db of tree?.databases ?? []) {
      const dbMatch = !needle || db.name.toLowerCase().includes(needle);
      const schemaNodes: DataNode[] = [];
      let dbTableCount = 0;
      for (const sc of db.schemas) {
        const schemaMatch = dbMatch || sc.name.toLowerCase().includes(needle);
        const tables = sc.tables.filter(
          (tbl) =>
            schemaMatch ||
            tbl.name.toLowerCase().includes(needle) ||
            `${sc.name}.${tbl.name}`.toLowerCase().includes(needle),
        );
        if (tables.length === 0) continue;
        dbTableCount += tables.length;
        schemaNodes.push({
          key: `schema:${JSON.stringify([db.name, sc.name])}`,
          title: `${sc.name} (${tables.length})`,
          selectable: false,
          children: tables.map((tbl) => ({
            key: tableKey(db.name, sc.name, tbl.name),
            title: (
              <span>
                <span className="mono">{tbl.name}</span>
                {tbl.isPartition && <Tag style={{ marginLeft: 6 }}>partition</Tag>}
                {(tbl.partitionCount ?? 0) > 0 && (
                  <Tag style={{ marginLeft: 6 }}>{tbl.partitionCount} partitions</Tag>
                )}
              </span>
            ),
          })),
        });
      }
      if (db.error && dbMatch) {
        schemaNodes.push({
          key: `error:${db.name}`,
          title: <span style={{ color: "var(--cc-text-secondary)" }}>Could not read this database</span>,
          selectable: false,
          isLeaf: true,
        });
      } else if (schemaNodes.length === 0 && dbMatch) {
        schemaNodes.push({
          key: `empty:${db.name}`,
          title: <span style={{ color: "var(--cc-text-secondary)" }}>No user tables</span>,
          selectable: false,
          isLeaf: true,
        });
      }
      if (schemaNodes.length > 0) {
        result.push({
          key: `database:${db.name}`,
          title: `${db.name} (${dbTableCount})`,
          selectable: false,
          children: schemaNodes,
        });
      }
    }
    return result;
  }, [tree, deferredSearch]);

  // Expand only the database level by default; while searching, expand every
  // node that is left so matches are visible.
  useEffect(() => {
    if (deferredSearch.trim()) {
      const keys: Key[] = [];
      for (const db of filteredTree) {
        keys.push(db.key);
        for (const schema of db.children ?? []) keys.push(schema.key);
      }
      setExpandedKeys(keys);
      return;
    }
    const keys: Key[] = filteredTree.map((db) => db.key);
    const selected = selectedKey ? tableLookup.get(selectedKey) : undefined;
    if (selected) {
      keys.push(`schema:${JSON.stringify([selected.database, selected.schema])}`);
    }
    setExpandedKeys(keys);
    // Re-run only when the tree or the search changes, not on every
    // selection, so manual collapse/expand is kept while browsing.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [filteredTree, deferredSearch]);

  const handleRefresh = () => {
    refreshTree();
    if (hasSelection) refreshDetail();
  };

  const handleSelect = (keys: Key[]) => {
    const selected = tableLookup.get(String(keys[0] ?? ""));
    if (!selected) return;
    const next = new URLSearchParams(searchParams);
    next.set("database", selected.database);
    next.set("schema", selected.schema);
    next.set("table", selected.table);
    setSearchParams(next);
  };

  const totalTables = tree?.databases.reduce(
    (sum, db) => sum + db.schemas.reduce((schemaSum, sc) => schemaSum + sc.tables.length, 0),
    0,
  );

  return (
    <div>
      <Space align="center" style={{ marginBottom: 16 }}>
        <Title level={3} style={{ margin: 0 }}>
          Databases &amp; Tables
        </Title>
        <Button icon={<ReloadOutlined />} onClick={handleRefresh} loading={treeLoading || detailLoading}>
          Refresh
        </Button>
        {tree && (
          <Text type="secondary">
            {tree.databases.length} database{tree.databases.length === 1 ? "" : "s"} · {totalTables} table{totalTables === 1 ? "" : "s"}
          </Text>
        )}
      </Space>

      <ErrorAlert error={treeError} />

      <Row gutter={16}>
        <Col xs={24} lg={7} xl={6}>
          <Card
            title="Objects"
            size="small"
            style={{ position: "sticky", top: 16, alignSelf: "start" }}
          >
            <Input
              allowClear
              prefix={<SearchOutlined />}
              placeholder="Search by database, schema or table"
              value={search}
              onChange={(event) => setSearch(event.target.value)}
              style={{ marginBottom: 12 }}
            />
            <Spin spinning={treeLoading}>
              {filteredTree.length === 0 && !treeLoading ? (
                <Empty description="No matching tables" image={Empty.PRESENTED_IMAGE_SIMPLE} />
              ) : (
                <Tree
                  // A fixed height turns on antd's virtual list, so only the
                  // visible rows are rendered on catalogs with many tables.
                  height={Math.max(320, window.innerHeight - 290)}
                  treeData={filteredTree}
                  expandedKeys={expandedKeys}
                  onExpand={(keys) => setExpandedKeys(keys)}
                  selectedKeys={selectedKey ? [selectedKey] : []}
                  onSelect={handleSelect}
                  blockNode
                />
              )}
            </Spin>
          </Card>
        </Col>
        <Col xs={24} lg={17} xl={18}>
          <ErrorAlert error={detailError} />
          {!hasSelection ? (
            <Card>
              <Empty description="Select a table in the tree to view its details" />
            </Card>
          ) : (
            <Spin spinning={detailLoading}>
              {detail && <TableDetailView detail={detail} />}
              {!detail && !detailLoading && !detailError && (
                <Card>
                  <Empty description="Table not found" />
                </Card>
              )}
            </Spin>
          )}
        </Col>
      </Row>
    </div>
  );
}
