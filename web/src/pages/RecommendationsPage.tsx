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
import {
  Alert,
  Button,
  Card,
  Descriptions,
  Empty,
  Space,
  Spin,
  Tabs,
  Tag,
  Tooltip,
  Typography,
} from "antd";
import { EditOutlined, ReloadOutlined } from "@ant-design/icons";
import { useApi } from "../hooks/useApi";
import { useCan } from "../hooks/useCan";
import RecommendationLimitsDrawer from "./RecommendationLimitsDrawer";
import {
  getRecommendations,
  type RecommendationItem,
  type RecommendationLimitsState,
  type RecommendationThresholds,
} from "../api/client";
import ErrorAlert from "../components/ErrorAlert";
import { useTheme } from "../contexts/ThemeContext";
import { getCodeBlockStyle } from "../theme";
import { tableBrowserPath } from "../tableLinks";
import { formatBytes } from "../format";

const { Title, Text } = Typography;

function formatCacheTTL(nanoseconds: number): string {
  const seconds = Math.round(nanoseconds / 1e9);
  if (seconds < 60) return `${seconds}s`;
  return `${Math.round(seconds / 60)} min`;
}

function kindColor(kind: string): string {
  if (kind === "VACUUM") return "volcano";
  if (kind === "ANALYZE") return "gold";
  if (kind === "SKEW") return "purple";
  return "default";
}

function kindLabel(kind: string): string {
  if (kind === "SKEW") return "DATA SKEW";
  return kind;
}

function severityColor(severity: string): string {
  if (severity === "high") return "red";
  if (severity === "medium") return "orange";
  return "default";
}

function RecommendationCards({ items }: { items: RecommendationItem[] }) {
  const { mode } = useTheme();
  const codeStyle = getCodeBlockStyle(mode);

  if (items.length === 0) {
    return (
      <Card>
        <Empty description="No maintenance recommendations match the current filter" />
      </Card>
    );
  }
  return (
    <>
      {items.map((item) => (
        <Card key={item.id} size="small" style={{ marginBottom: 12 }}>
          <Space wrap align="center" size={[8, 8]}>
            <Tag color={kindColor(item.kind)}>{kindLabel(item.kind)}</Tag>
            <Tag color={severityColor(item.severity)}>{item.severity}</Tag>
            <Link to={tableBrowserPath(item.database, item.schema, item.table)}>
              <span className="mono" style={{ fontSize: 16, fontWeight: 600 }}>
                {item.schema}.{item.table}
              </span>
            </Link>
            <Text type="secondary">Database: {item.database}</Text>
            <Text type="secondary">Impact score: {Math.round(item.score)}</Text>
          </Space>

          <div style={{ marginTop: 12 }}>
            <Text strong>Reason: </Text>
            {item.reason}
          </div>
          <Space wrap size={[8, 8]} style={{ marginTop: 10 }}>
            {item.measurements.map((measurement, index) => (
              <Tag key={`${item.id}-${index}`} style={{ whiteSpace: "normal" }}>
                {measurement.label}: {measurement.value}
              </Tag>
            ))}
          </Space>
          {item.hint && (
            <div style={{ marginTop: 10 }}>
              <Text type="secondary">{item.hint}</Text>
            </div>
          )}
          <pre style={{ ...codeStyle, marginTop: 12, marginBottom: 0 }}>
            {item.suggestion}
          </pre>
        </Card>
      ))}
    </>
  );
}

function ThresholdCard({ thresholds, state, onSaved }: {
  thresholds: RecommendationThresholds;
  state: RecommendationLimitsState;
  onSaved: () => void;
}) {
  const canAdmin = useCan("admin");
  const [editing, setEditing] = useState(false);
  const why = canAdmin ? state.readOnly && `To change them here, ${state.readOnly}` : "Admin role required";
  return (
    <Card
      size="small"
      title="Active limits"
      style={{ marginTop: 16 }}
      extra={
        <Tooltip title={why}>
          <Button size="small" icon={<EditOutlined />} disabled={Boolean(why)} onClick={() => setEditing(true)}>Edit limits</Button>
        </Tooltip>
      }
    >
      <Text type="secondary">
        {state.changed
          ? `Changed here${state.updatedBy ? ` by ${state.updatedBy}` : ""}${state.updatedAt ? ` on ${new Date(state.updatedAt).toLocaleString()}` : ""}.`
          : <>Set under <span className="mono">recommendations:</span> in the config file.</>}{" "}
        A limit of 0 is off.
      </Text>
      {editing && (
        <RecommendationLimitsDrawer
          thresholds={thresholds}
          state={state}
          onClose={() => setEditing(false)}
          onSaved={() => { setEditing(false); onSaved(); }}
        />
      )}
      <Descriptions bordered size="small" column={{ xs: 1, sm: 2, md: 3 }} style={{ marginTop: 12 }}>
        <Descriptions.Item label="VACUUM dead tuples">
          ≥ {thresholds.vacuumMinDeadTuples.toLocaleString()} and ≥ {thresholds.vacuumDeadTuplePercent}%
        </Descriptions.Item>
        <Descriptions.Item label="VACUUM bloat">
          ≥ {thresholds.vacuumBloatPercent}%
        </Descriptions.Item>
        <Descriptions.Item label="VACUUM AO hidden rows">
          ≥ {thresholds.vacuumAoInvisiblePercent}%
        </Descriptions.Item>
        <Descriptions.Item label="ANALYZE changed rows">
          ≥ {thresholds.analyzeMinModifiedRows.toLocaleString()} and ≥ {thresholds.analyzeModifiedPercent}%
        </Descriptions.Item>
        <Descriptions.Item label="ANALYZE never-analyzed size">
          ≥ {formatBytes(thresholds.analyzeNeverMinTableBytes)}
        </Descriptions.Item>
        <Descriptions.Item label="Skew coefficient">
          ≥ {thresholds.skewMinCoefficient} with ≥ {thresholds.skewMinRows.toLocaleString()} rows
        </Descriptions.Item>
        <Descriptions.Item label="Snapshot cache">
          {formatCacheTTL(thresholds.cacheTtl)}
        </Descriptions.Item>
      </Descriptions>
    </Card>
  );
}

export default function RecommendationsPage() {
  const [forceTick, setForceTick] = useState(0);
  const [tab, setTab] = useState("ALL");
  const { data, loading, refreshing, error } = useApi(
    () => getRecommendations(forceTick > 0),
    [forceTick],
  );
  const items = data?.recommendations ?? [];
  const tuningItems = items.filter((item) => item.kind !== "VACUUM");
  const analyzeItems = tuningItems.filter((item) => item.kind === "ANALYZE");
  const skewItems = tuningItems.filter((item) => item.kind === "SKEW");

  return (
    <div>
      <Space align="center" wrap style={{ marginBottom: 16 }}>
        <Title level={3} style={{ margin: 0 }}>
          Recommendations
        </Title>
        <Button icon={<ReloadOutlined />} onClick={() => setForceTick((value) => value + 1)} loading={loading || refreshing}>
          Recompute
        </Button>
        {data && (
          <Text type="secondary">
            Generated {new Date(data.generatedAt).toLocaleString()} · scanned {data.scannedTables} tables in{" "}
            {data.durationMs} ms · {data.fromCache ? "cached" : "fresh"}
          </Text>
        )}
      </Space>

      <ErrorAlert error={error} />
      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 16 }}
        message="Read-only maintenance suggestions"
        description={
          <>
            These statements are suggestions only and are never executed automatically. Open a
            table to inspect it before running anything.{" "}
            <Link to="/maintenance">VACUUM backlog is in Maintenance →</Link>
          </>
        }
      />

      <Spin spinning={loading && !data}>
        {data && (
          <>
            <Tabs
              activeKey={tab}
              onChange={setTab}
              items={[
                { key: "ALL", label: `All (${tuningItems.length})`, children: <RecommendationCards items={tuningItems} /> },
                { key: "ANALYZE", label: `ANALYZE (${analyzeItems.length})`, children: <RecommendationCards items={analyzeItems} /> },
                { key: "SKEW", label: `Data Skew (${skewItems.length})`, children: <RecommendationCards items={skewItems} /> },
              ]}
            />
            <ThresholdCard thresholds={data.thresholds} state={data.limits} onSaved={() => setForceTick((value) => value + 1)} />
          </>
        )}
        {!data && !loading && !error && (
          <Card>
            <Empty description="No recommendation snapshot available" />
          </Card>
        )}
      </Spin>
    </div>
  );
}
