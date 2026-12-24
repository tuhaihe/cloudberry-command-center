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

import { Alert, Button, Card, Space, Table, Tabs, Tag, Tooltip, Typography } from "antd";
import { ReloadOutlined } from "@ant-design/icons";
import { Link, useSearchParams } from "react-router-dom";
import { getWorkloadRules, type WorkloadRuleEvent, type WorkloadRuleView } from "../api/client";
import { useApi } from "../hooks/useApi";
import { useLiveRefresh } from "../hooks/useLiveRefresh";
import ErrorAlert from "../components/ErrorAlert";
import AssignmentRulesTab from "./AssignmentRulesTab";

const { Title, Text } = Typography;

function conditionLabel(condition: string): string {
  if (condition === "idle_seconds") return "Idle session";
  if (condition === "query_duration_seconds") return "Query duration";
  if (condition === "query_spill_bytes") return "Query spill";
  return condition;
}

function actionLabel(action: string): string {
  if (action === "terminate_query") return "Terminate query";
  if (action === "terminate_session") return "Terminate session";
  if (action === "move_resource_group") return "Move to resource group";
  return action;
}

function formatValue(value: number, unit: string): string {
  if (unit === "bytes") {
    const units = ["B", "KB", "MB", "GB", "TB"];
    let amount = value;
    let index = 0;
    while (amount >= 1024 && index < units.length - 1) {
      amount /= 1024;
      index++;
    }
    return `${amount.toFixed(amount >= 10 ? 1 : 2)} ${units[index]}`;
  }
  if (unit === "seconds") {
    if (value >= 3600) return `${(value / 3600).toFixed(1)}h`;
    if (value >= 60) return `${Math.round(value / 60)}m`;
    return `${Math.round(value)}s`;
  }
  return String(value);
}

function scopeLabel(rule: WorkloadRuleView): string {
  const parts: string[] = [];
  if (rule.role) parts.push(`role=${rule.role}`);
  if (rule.database) parts.push(`database=${rule.database}`);
  if (rule.resourceGroup) parts.push(`resource_group=${rule.resourceGroup}`);
  return parts.length ? parts.join(" · ") : "all sessions";
}

function resultColor(result: string): string {
  if (result === "success") return "green";
  if (result === "error") return "red";
  return "blue";
}

function Stat({ label, value, color }: { label: string; value: number; color?: string }) {
  return (
    <Card size="small" styles={{ body: { padding: "12px 16px" } }}>
      <Text type="secondary" style={{ fontSize: 12 }}>{label}</Text>
      <div style={{ fontSize: 24, fontWeight: 700, color }}>{value}</div>
    </Card>
  );
}

function RunningQueryRulesTab() {
  const { data, loading, refreshing, error, refresh } = useApi((signal) => getWorkloadRules({ signal }), []);
  useLiveRefresh(refresh);
  const rules = data?.rules ?? [];
  const history = data?.history ?? [];
  const summary = data?.summary;

  return (
    <div>
      <Space align="center" wrap style={{ marginBottom: 16 }}>
        <Button icon={<ReloadOutlined />} loading={loading || refreshing} onClick={refresh}>Refresh</Button>
        {data && <Text type="secondary">evaluated every {data.evaluationIntervalSeconds}s</Text>}
      </Space>
      <ErrorAlert error={error} />

      <Alert
        type="info"
        showIcon
        style={{ marginBottom: 16 }}
        message="Configuration-driven workload rules"
        description="Rules are defined in workload_rules.rules in cloudberry-command-center.yaml and restart needed to apply changes. enforce: false (default) is dry-run: only the decision is recorded. enforce: true performs the action. Supported conditions: idle_seconds, query_duration_seconds, query_spill_bytes; scope by role, database or resource_group."
      />

      {data && !data.enabled && (
        <Alert type="warning" showIcon style={{ marginBottom: 16 }} message="Workload rule evaluation is disabled"
          description="Set workload_rules.enabled: true in the config and restart." />
      )}

      <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(150px, 1fr))", gap: 12, marginBottom: 16 }}>
        <Stat label="Rules" value={summary?.total ?? 0} />
        <Stat label="Enabled" value={summary?.enabled ?? 0} />
        <Stat label="Dry-run" value={summary?.dryRun ?? 0} color="#c2410c" />
        <Stat label="Enforce" value={summary?.enforce ?? 0} color="#d4915a" />
        <Stat label="Action history" value={summary?.events ?? history.length} />
        <Stat label="Errors" value={summary?.errors ?? 0} color={summary?.errors ? "#cf6b6b" : undefined} />
      </div>

      <Card title={`Rules (${rules.length})`} style={{ marginBottom: 16 }}>
        <Table<WorkloadRuleView>
          size="small"
          dataSource={rules}
          rowKey="id"
          loading={loading}
          pagination={false}
          scroll={{ x: 1100 }}
          locale={{ emptyText: "No workload rules configured" }}
          columns={[
            {
              title: "Rule",
              dataIndex: "name",
              key: "name",
              width: 220,
              render: (name: string, rule: WorkloadRuleView) => (
                <div><Text strong>{name}</Text><div><Text type="secondary" className="mono" style={{ fontSize: 11 }}>{rule.id}</Text></div></div>
              ),
            },
            { title: "Enabled", dataIndex: "enabled", key: "enabled", width: 90,
              render: (value: boolean) => <Tag color={value ? "green" : "default"}>{value ? "Yes" : "No"}</Tag> },
            { title: "Condition", dataIndex: "condition", key: "condition", width: 150,
              render: (value: string) => conditionLabel(value) },
            { title: "Threshold", key: "threshold", width: 120,
              render: (_: unknown, rule: WorkloadRuleView) => <span className="mono">{formatValue(rule.threshold, rule.thresholdUnit)}</span> },
            { title: "For", dataIndex: "forSeconds", key: "forSeconds", width: 90,
              render: (value: number) => <span className="mono">{formatValue(value, "seconds")}</span> },
            { title: "Scope", key: "scope", width: 220, render: (_: unknown, rule: WorkloadRuleView) => scopeLabel(rule) },
            { title: "Action", key: "action", width: 190,
              render: (_: unknown, rule: WorkloadRuleView) => (
                <span>{actionLabel(rule.action)}{rule.targetResourceGroup ? ` → ${rule.targetResourceGroup}` : ""}</span>
              ) },
            { title: "Mode", dataIndex: "mode", key: "mode", width: 100,
              render: (value: string) => <Tag color={value === "enforce" ? "orange" : "blue"}>{value}</Tag> },
          ]}
        />
      </Card>

      <Card title={`Action history (${history.length})`}>
        <Table<WorkloadRuleEvent>
          size="small"
          dataSource={history}
          rowKey="id"
          loading={loading}
          pagination={history.length > 20 ? { pageSize: 20, showSizeChanger: false } : false}
          scroll={{ x: 1250 }}
          locale={{ emptyText: "No rule actions or dry-run decisions yet" }}
          columns={[
            { title: "Time", dataIndex: "time", key: "time", width: 180,
              render: (value: string) => <span className="mono" style={{ fontSize: 12 }}>{new Date(value).toLocaleString()}</span> },
            { title: "Rule", dataIndex: "ruleName", key: "ruleName", width: 180 },
            {
              title: "Target",
              key: "target",
              width: 220,
              render: (_: unknown, event: WorkloadRuleEvent) => (
                <div>
                  {event.ssid !== undefined && event.ssid > 0
                    ? <Link to={`/query/${event.ssid}/${event.ccnt ?? 0}`} className="mono">query {event.ssid}/{event.ccnt ?? 0}</Link>
                    : event.sessId
                      ? <Link to={`/session/${event.sessId}`} className="mono">session {event.sessId}</Link>
                      : "—"}
                  <div><Text type="secondary" style={{ fontSize: 11 }}>{event.user} · {event.database}</Text></div>
                </div>
              ),
            },
            { title: "Observed", key: "observed", width: 120,
              render: (_: unknown, event: WorkloadRuleEvent) => (
                <span className="mono">{formatValue(event.value, event.unit)} ≥ {formatValue(event.threshold, event.unit)}</span>
              ) },
            { title: "Action", key: "action", width: 180, render: (_: unknown, event: WorkloadRuleEvent) => actionLabel(event.action) },
            { title: "Mode", key: "mode", width: 90,
              render: (_: unknown, event: WorkloadRuleEvent) => <Tag color={event.dryRun ? "blue" : "orange"}>{event.dryRun ? "dry-run" : "enforce"}</Tag> },
            { title: "Result", key: "result", width: 100,
              render: (_: unknown, event: WorkloadRuleEvent) => (
                <Tooltip title={event.error}><Tag color={resultColor(event.result)}>{event.result}</Tag></Tooltip>
              ) },
          ]}
        />
      </Card>
    </div>
  );
}

export default function WorkloadRulesPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  return (
    <div>
      <Title level={3} style={{ marginTop: 0 }}>Workload Rules</Title>
      <Tabs
        activeKey={searchParams.get("tab") === "assignment" ? "assignment" : "running"}
        onChange={(tab) => setSearchParams(tab === "assignment" ? { tab } : {}, { replace: true })}
        destroyInactiveTabPane
        items={[
          { key: "running", label: "Running queries", children: <RunningQueryRulesTab /> },
          { key: "assignment", label: "Assignment", children: <AssignmentRulesTab /> },
        ]}
      />
    </div>
  );
}
