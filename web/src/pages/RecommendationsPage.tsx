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
import { Link } from "react-router-dom";
import { Alert, Button, Card, Descriptions, Empty, List, Select, Space, Spin, Table, Tabs, Tag, Tooltip, Typography } from "antd";
import { EditOutlined, ReloadOutlined } from "@ant-design/icons";
import { useApi } from "../hooks/useApi";
import { useCan } from "../hooks/useCan";
import { positiveParam, useUrlParams } from "../hooks/useUrlParams";
import {
  getRecommendations,
  type RecommendationItem,
  type RecommendationPart,
  type RecommendationsResponse,
} from "../api/client";
import ErrorAlert from "../components/ErrorAlert";
import ScanStatusCard from "../components/ScanStatusCard";
import { useTheme } from "../contexts/ThemeContext";
import { getCodeBlockStyle } from "../theme";
import { tableBrowserPath } from "../tableLinks";
import { measurementValue } from "../tableInsights";
import { formatBytes } from "../format";
import RecommendationLimitsDrawer from "./RecommendationLimitsDrawer";

const { Title, Text } = Typography;

const RUNNING_POLL_MS = 3000;

const KINDS: Record<string, { label: string; color: string }> = {
  VACUUM: { label: "VACUUM", color: "volcano" },
  FREEZE: { label: "Transaction age", color: "magenta" },
  ANALYZE: { label: "ANALYZE", color: "gold" },
  REINDEX: { label: "Index bloat", color: "geekblue" },
  SKEW: { label: "Data skew", color: "purple" },
};

function severityColor(severity: string): string {
  if (severity === "high") return "red";
  if (severity === "medium") return "orange";
  return "default";
}

function PartitionTable({ item }: { item: RecommendationItem }) {
  const parts = item.partitions ?? [];
  const total = item.partitionCount ?? parts.length;
  if (parts.length === 0) return null;
  return (
    <details style={{ marginTop: 10 }}>
      <summary style={{ cursor: "pointer" }}>
        {parts.length < total ? `The worst ${parts.length} of ${total.toLocaleString()} partitions` : `Partitions (${total})`}
      </summary>
      <Table<RecommendationPart>
        size="small"
        style={{ marginTop: 8 }}
        dataSource={parts}
        rowKey={(part) => JSON.stringify([part.schema, part.table, part.suggestion])}
        pagination={{ pageSize: 10, hideOnSinglePage: true }}
        scroll={{ x: 700 }}
        columns={[
          {
            title: "Partition",
            key: "table",
            render: (_, part) => (
              <Link to={tableBrowserPath(item.database, part.schema, part.table)}>
                <span className="mono">{part.table}</span>
              </Link>
            ),
          },
          { title: "Reason", dataIndex: "reason", key: "reason" },
          {
            title: "Measurements",
            key: "measurements",
            render: (_, part) =>
              part.measurements.map((entry) => (
                <div key={entry.label}>
                  {entry.label}: {measurementValue(entry.value)}
                </div>
              )),
          },
        ]}
      />
    </details>
  );
}

function RecommendationCard({ item }: { item: RecommendationItem }) {
  const { mode } = useTheme();
  const kind = KINDS[item.kind];
  return (
    <Card size="small" style={{ width: "100%" }}>
      <Space wrap align="center" size={[8, 8]}>
        <Tag color={kind?.color}>{kind?.label ?? item.kind}</Tag>
        <Tag color={severityColor(item.severity)}>{item.severity}</Tag>
        <Link to={tableBrowserPath(item.database, item.schema, item.table)}>
          <span className="mono" style={{ fontSize: 16, fontWeight: 600, overflowWrap: "anywhere" }}>
            {item.schema}.{item.table}
          </span>
        </Link>
        <Text type="secondary">Database: {item.database}</Text>
        <Tooltip title="100 is the threshold, 1000 is the highest score">
          <Text type="secondary">Impact score: {Math.round(item.score)}</Text>
        </Tooltip>
      </Space>

      <div style={{ marginTop: 12 }}>
        <Text strong>Reason: </Text>
        {item.reason}
      </div>
      <Space wrap size={[8, 8]} style={{ marginTop: 10 }}>
        {item.measurements.map((measurement, index) => (
          <Tag key={`${item.id}-${index}`} style={{ whiteSpace: "normal" }}>
            {measurement.label}: {measurementValue(measurement.value)}
          </Tag>
        ))}
      </Space>
      {item.hint && (
        <div style={{ marginTop: 10 }}>
          <Text type="secondary">{item.hint}</Text>
        </div>
      )}
      <div style={{ marginTop: 10 }}>
        <Text strong>Cost: </Text>
        {item.cost}
      </div>
      <div>
        <Text strong>Lock: </Text>
        {item.lock}
      </div>
      <Typography.Paragraph copyable={{ text: item.suggestion, tooltips: ["Copy SQL", "Copied"] }} style={{ margin: "12px 0 0" }}>
        <pre style={{ ...getCodeBlockStyle(mode), margin: 0, maxHeight: 220, overflow: "auto" }}>{item.suggestion}</pre>
      </Typography.Paragraph>
      <PartitionTable item={item} />
    </Card>
  );
}

function ThresholdCard({ data, onSaved }: { data: RecommendationsResponse; onSaved: () => void }) {
  const { thresholds, limits, scan } = data;
  const canAdmin = useCan("admin");
  const [editing, setEditing] = useState(false);
  let why = "";
  if (!canAdmin) why = "Admin role required";
  else if (!limits.editable) why = "Set recommendations.state_file in the config file to change the limits here";
  const waiting = limits.updatedAt && (!scan.lastRun || Date.parse(scan.lastRun.startedAt) < Date.parse(limits.updatedAt));
  return (
    <Card
      size="small"
      title="Limits"
      style={{ marginTop: 16 }}
      extra={
        <Tooltip title={why}>
          <Button size="small" icon={<EditOutlined />} disabled={why !== ""} onClick={() => setEditing(true)}>Edit limits</Button>
        </Tooltip>
      }
    >
      {editing && (
        <RecommendationLimitsDrawer
          thresholds={thresholds}
          state={limits}
          onClose={() => setEditing(false)}
          onSaved={() => { setEditing(false); onSaved(); }}
        />
      )}
      {waiting && <Alert type="info" showIcon style={{ marginBottom: 12 }} message="The limits were changed after the last scan. The next scan uses them." />}
      <Text type="secondary">
        {limits.changed
          ? `Changed here${limits.updatedBy ? ` by ${limits.updatedBy}` : ""}${limits.updatedAt ? ` on ${new Date(limits.updatedAt).toLocaleString()}` : ""}.`
          : <>Set under <span className="mono">recommendations:</span> in the config file.</>}{" "}
        A limit of 0 is off.
      </Text>
      <Descriptions bordered size="small" column={{ xs: 1, sm: 2, md: 3 }} style={{ marginTop: 12 }}>
        <Descriptions.Item label="VACUUM dead tuples">
          ≥ {thresholds.vacuumMinDeadTuples.toLocaleString()} and ≥ {thresholds.vacuumDeadTuplePercent}%
        </Descriptions.Item>
        <Descriptions.Item label="VACUUM bloat">
          ≥ {thresholds.vacuumBloatPercent}%
        </Descriptions.Item>
        <Descriptions.Item label="VACUUM AO hidden rows">
          ≥ {thresholds.vacuumAoInvisiblePercent}% in the {thresholds.aoHiddenMaxTables} largest AO tables
        </Descriptions.Item>
        <Descriptions.Item label="Transaction age">
          ≥ {thresholds.freezeMinAge.toLocaleString()}
        </Descriptions.Item>
        <Descriptions.Item label="ANALYZE changed rows">
          ≥ {thresholds.analyzeMinModifiedRows.toLocaleString()} and ≥ {thresholds.analyzeModifiedPercent}%
        </Descriptions.Item>
        <Descriptions.Item label="ANALYZE never-analyzed size">
          ≥ {formatBytes(thresholds.analyzeNeverMinTableBytes)}
        </Descriptions.Item>
        <Descriptions.Item label="Index bloat">
          ≥ {thresholds.indexBloatPercent}% with ≥ {formatBytes(thresholds.indexMinBytes)}
        </Descriptions.Item>
        <Descriptions.Item label="Skew coefficient">
          ≥ {thresholds.skewMinCoefficient} with ≥ {thresholds.skewMinRows.toLocaleString()} rows in the{" "}
          {thresholds.skewMaxTables} largest tables
        </Descriptions.Item>
      </Descriptions>
    </Card>
  );
}

export default function RecommendationsPage() {
  const [params, change] = useUrlParams();
  const { data, loading, refreshing, error, refresh } = useApi(
    (signal) => getRecommendations({ signal }),
    [],
    (current) => (current?.scan.running ? RUNNING_POLL_MS : 0),
  );
  const items = data?.recommendations ?? [];
  const database = params.get("database") ?? "";
  const inDatabase = items.filter((item) => !database || item.database === database);
  const kind = params.get("kind") ?? "ALL";
  const shown = inDatabase.filter((item) => kind === "ALL" || item.kind === kind);
  const databases = [...new Set([...(data?.databases ?? []).map((item) => item.database), ...(database ? [database] : [])])];
  const count = (name: string) => inDatabase.filter((item) => item.kind === name).length;

  let emptyText = "No maintenance is needed for these tables";
  if (data?.databases.length === 0) {
    emptyText = data.scan.running ? "The first scan is running" : "No scan result yet";
  }

  return (
    <div>
      <Space align="center" wrap style={{ marginBottom: 16 }}>
        <Title level={3} style={{ margin: 0 }}>
          Recommendations
        </Title>
        <Button icon={<ReloadOutlined />} onClick={refresh} loading={loading || refreshing}>
          Refresh
        </Button>
        <Text type="secondary">Statements are suggestions only and are never run by Command Center.</Text>
      </Space>

      <ErrorAlert error={error} />
      <Spin spinning={loading}>
        {data && (
          <>
            <ScanStatusCard data={data} refresh={refresh} />
            {data.scan.lastRun?.trigger === "startup" && (
              <Alert
                type="info"
                showIcon
                style={{ marginBottom: 16 }}
                message="Data skew and hidden rows of append-optimized tables are not checked yet"
                description="These checks can take long. They run in the scheduled scan or with Run now."
              />
            )}
            <Tabs
              activeKey={kind}
              onChange={(value) => change({ kind: value === "ALL" ? "" : value, page: "" })}
              tabBarExtraContent={
                <Select
                  aria-label="Database"
                  value={database}
                  onChange={(value) => change({ database: value, page: "" })}
                  options={[{ value: "", label: "All databases" }, ...databases.map((name) => ({ value: name, label: name }))]}
                  style={{ minWidth: 160 }}
                  popupMatchSelectWidth={false}
                />
              }
              items={[
                { key: "ALL", label: `All (${inDatabase.length})` },
                ...Object.entries(KINDS).map(([key, { label }]) => ({ key, label: `${label} (${count(key)})` })),
              ]}
            />
            <List
              dataSource={shown}
              rowKey="id"
              split={false}
              locale={{ emptyText: <Empty description={emptyText} /> }}
              pagination={{
                current: positiveParam(params, "page", 1),
                pageSize: 20,
                hideOnSinglePage: true,
                showSizeChanger: false,
                onChange: (page) => change({ page: String(page) }),
              }}
              renderItem={(item) => (
                <List.Item style={{ padding: "0 0 12px" }}>
                  <RecommendationCard item={item} />
                </List.Item>
              )}
            />
            <ThresholdCard data={data} onSaved={refresh} />
          </>
        )}
      </Spin>
    </div>
  );
}
